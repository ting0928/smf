package context

import (
	"github.com/free5gc/openapi"
	"github.com/free5gc/openapi/models"
)

// Usage monitoring control (UMC), TS 29.512 clause 4.2.6.5.3.
//
// The PCF provides the thresholds in the umDecs of an SM policy decision and refers to the
// session-level one from the refUmData of the session rule. With ULCL enabled, the first UPF
// on each path meters its traffic. Paths that share that UPF share one volume counter.
// Without ULCL, the session is metered at the anchors. Separate metering UPFs apply the
// threshold independently.
//
// The monitoring URRs are kept apart from the URRs used for charging: they have their own URR IDs
// and no ChargingInfo, so the charging procedures ignore their usage reports.

// umcFeature is the number of the "UMC" feature of Npcf_SMPolicyControl (TS 29.512 clause 5.8).
const umcFeature = 5

// UsageMonitoring keeps the usage monitoring control state of a PDU session.
type UsageMonitoring struct {
	// UmDecs holds the usage monitoring data provided by the PCF, by umId.
	UmDecs map[string]*models.Pcf_SMPolCtrl_UsageMonitoringData
	// urrIDs holds the ID of the monitoring URR of each umId (the same ID on every UPF).
	urrIDs map[string]uint32
	// umIDs maps a monitoring URR ID back to its umId.
	umIDs map[uint32]string

	pending     map[usageMonitoringReportKey]models.Pcf_SMPolCtrl_AccuUsageReport
	terminal    map[usageMonitoringReportKey]models.Pcf_SMPolCtrl_AccuUsageReport
	seen        map[usageMonitoringReportKey]struct{}
	inFlight    *UsageMonitoringUpdate
	terminating bool
}

func (c *SMContext) usageMonitoring() *UsageMonitoring {
	if c.UsageMonitoring == nil {
		c.UsageMonitoring = &UsageMonitoring{
			UmDecs: make(map[string]*models.Pcf_SMPolCtrl_UsageMonitoringData),
			urrIDs: make(map[string]uint32),
			umIDs:  make(map[uint32]string),
		}
	}
	return c.UsageMonitoring
}

// UmcSupported reports whether the UMC feature is negotiated with the PCF.
func (c *SMContext) UmcSupported() bool {
	suppFeat, err := openapi.NewSupportedFeature(c.SmPolicySuppFeat)
	return err == nil && suppFeat.GetFeature(umcFeature)
}

// MonitoringUmID returns the umId monitored by the URR urrID, or false if urrID is not a
// usage monitoring URR.
func (c *SMContext) MonitoringUmID(urrID uint32) (string, bool) {
	c.monitoringMu.Lock()
	defer c.monitoringMu.Unlock()
	if c.UsageMonitoring == nil {
		return "", false
	}
	umID, ok := c.UsageMonitoring.umIDs[urrID]
	return umID, ok
}

// ApplyUsageMonitoring records the usage monitoring data of an SM policy decision and binds
// the selected session rule's monitoring URR to the live data paths. Call it after applying
// the session and PCC rules and before establishing or modifying the PFCP session.
func (c *SMContext) ApplyUsageMonitoring(decision *models.Pcf_SMPolCtrl_SmPolicyDecision) {
	if decision == nil || !c.UmcSupported() {
		return
	}
	c.monitoringMu.Lock()
	defer c.monitoringMu.Unlock()
	um := c.usageMonitoring()
	for umID, umData := range decision.UmDecs {
		if umData == nil {
			// Disabling monitoring (TS 29.512 clause 4.2.6.5.3.2) is handled with the usage report.
			delete(um.UmDecs, umID)
			continue
		}
		um.UmDecs[umID] = umData
	}

	sessionRule := c.SelectedSessionRule()
	if sessionRule == nil || sessionRule.Pcf_SMPolCtrl_SessionRule == nil || sessionRule.RefUmData == "" {
		return
	}
	umID := sessionRule.RefUmData
	umData := um.UmDecs[umID]
	if umData == nil {
		// Nothing to do either if the monitoring was stopped (see ApplyUsageReportResponse).
		if _, stopped := um.urrIDs[umID]; !stopped {
			c.Log.Warnf("UMC: session rule refers to unknown usage monitoring data [%s]", umID)
		}
		return
	}
	if umData.TimeThreshold > 0 {
		// The pinned gtp5g kernel has no TIMTH trigger, Time Threshold netlink
		// attribute, or duration measurement in usage reports. Never turn this
		// model field into a stand-in timer or advertise time support.
		c.Log.Warnf("UMC: TimeThreshold %d seconds for usage monitoring data [%s] is unsupported by gtp5g; ignoring it",
			umData.TimeThreshold, umID)
	}
	if umData.VolumeThreshold <= 0 {
		// Only the total volume threshold is supported (no UL/DL-only threshold).
		c.Log.Warnf("UMC: usage monitoring data [%s] has no total volume threshold", umID)
		return
	}
	threshold := uint64(umData.VolumeThreshold)

	urrID, ok := um.urrIDs[umID]
	if !ok {
		id, err := c.UrrIDGenerator.Allocate()
		if err != nil {
			c.Log.Errorf("UMC: allocate URR ID for [%s]: %v", umID, err)
			return
		}
		urrID = uint32(id)
		um.urrIDs[umID] = urrID
		um.umIDs[urrID] = umID
	}

	for _, dataPath := range c.Tunnel.DataPathPool {
		c.bindUsageMonitoringToPath(dataPath, umID, urrID, threshold)
	}
}

func (c *SMContext) bindUsageMonitoringToPath(path *DataPath, umID string, urrID uint32, threshold uint64) {
	if path == nil || !path.Activated || path.FirstDPNode == nil {
		return
	}
	if _, retiring := c.DataPathToBeRemoved[path.PathID]; retiring {
		return
	}

	node := path.FirstDPNode
	if !GetSelf().ULCLSupport {
		for !node.IsAnchorUPF() {
			node = node.Next()
		}
	}
	upfID := node.UPF.UUID()
	var urr *URR
	for _, tunnel := range []*GTPTunnel{node.UpLinkTunnel, node.DownLinkTunnel} {
		if tunnel == nil {
			continue
		}
		for _, pdrs := range [...][]*PDR{{tunnel.PDR}, tunnel.AdditionalPDRs} {
			for _, pdr := range pdrs {
				if pdr == nil || pdr.Disabled || pdr.State == RULE_REMOVE {
					continue
				}
				if urr == nil {
					urr = c.GetUrrRule(upfID, urrID)
					if urr == nil {
						var err error
						urr, err = node.UPF.AddURR(urrID,
							// Measure after QoS enforcement. MNOP distinguishes this URR from charging.
							NewMeasureInformation(true, false),
							newTotalVolumeThreshold(threshold))
						if err != nil {
							c.Log.Errorf("UMC: add URR[%d] on UPF[%s]: %v", urrID, upfID, err)
							return
						}
						urr = c.RegisterUrr(upfID, urr)
						c.Log.Infof("UMC: install monitoring URR[%d] for usage monitoring data [%s] on UPF[%s], "+
							"volume threshold %d bytes", urrID, umID, upfID, threshold)
					}
				}
				if !pdrHasUrr(pdr, urrID) {
					c.PDRAppendURRs(upfID, pdr, []*URR{urr})
					if pdr.State == RULE_CREATE {
						pdr.State = RULE_UPDATE
					}
				}
			}
		}
	}

	// New references can restore a shared URR from RULE_REMOVE. Set its pending update afterward.
	if urr != nil && urr.VolumeThreshold != threshold {
		urr.VolumeThreshold = threshold
		if c.GetUrrState(upfID, urrID) == RULE_CREATE {
			c.SetUrrState(upfID, urrID, RULE_UPDATE)
		}
		c.Log.Infof("UMC: update monitoring URR[%d] for usage monitoring data [%s] on UPF[%s], "+
			"volume threshold %d bytes", urrID, umID, upfID, threshold)
	}
}

// newTotalVolumeThreshold sets a Volume Threshold on the total (UL + DL) volume (TS 29.244
// clause 8.2.13, TOVOL flag).
func newTotalVolumeThreshold(threshold uint64) UrrOpt {
	return func(urr *URR) {
		urr.ReportingTrigger.SetVOLTH()
		urr.VolumeThreshold = threshold
		urr.VolumeThresholdIsTotal = true
	}
}

func pdrHasUrr(pdr *PDR, urrID uint32) bool {
	for _, urr := range pdr.URR {
		if urr != nil && urr.URRID == urrID {
			return true
		}
	}
	return false
}
