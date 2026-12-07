package context

import (
	"github.com/free5gc/openapi"
	"github.com/free5gc/openapi/models"
)

// Usage monitoring control (UMC), TS 29.512 clause 4.2.6.5.3.
//
// The PCF provides the thresholds in the umDecs of an SM policy decision and refers to the
// session-level one from the refUmData of the session rule. The SMF installs, on every UPF that
// anchors the PDU session, one URR measuring the volume of the whole session (all PDRs of the
// session on that UPF) and reports its usage to the PCF when the threshold is reached.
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

// ApplyUsageMonitoring records the usage monitoring data of an SM policy decision and installs
// the session-level monitoring URR referred to by the selected session rule on the anchor UPFs
// of every activated data path. It must be called after the session rules and PCC rules of the
// decision are applied, before the PFCP session is established or modified. Calling it again is
// harmless: URRs already attached to a PDR are not attached twice, and a changed threshold
// updates the URR.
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
	if umData.VolumeThreshold <= 0 {
		// Only the total volume threshold is supported (no UL/DL-only or time thresholds).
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
		if dataPath == nil || !dataPath.Activated {
			continue
		}
		for node := dataPath.FirstDPNode; node != nil; node = node.Next() {
			if node.IsAnchorUPF() {
				c.installMonitoringUrr(node, umID, urrID, threshold)
			}
		}
	}
}

// installMonitoringUrr creates (or updates) the monitoring URR on the UPF of node and attaches
// it to the PDRs of node that do not have it yet.
func (c *SMContext) installMonitoringUrr(node *DataPathNode, umID string, urrID uint32, threshold uint64) {
	upfID := node.UPF.UUID()
	urr := c.GetUrrRule(upfID, urrID)
	if urr == nil {
		var err error
		urr, err = node.UPF.AddURR(urrID,
			// Measured after QoS enforcement. MNOP (packet counts) also keeps the URR from being
			// mistaken for a charging URR (IsChargingRelatedUrr).
			NewMeasureInformation(true, false),
			newTotalVolumeThreshold(threshold))
		if err != nil {
			c.Log.Errorf("UMC: add URR[%d] on UPF[%s]: %v", urrID, upfID, err)
			return
		}
		urr = c.RegisterUrr(upfID, urr)
		c.Log.Infof("UMC: install monitoring URR[%d] for usage monitoring data [%s] on UPF[%s], "+
			"volume threshold %d bytes", urrID, umID, upfID, threshold)
	} else if urr.VolumeThreshold != threshold {
		urr.VolumeThreshold = threshold
		if c.GetUrrState(upfID, urrID) == RULE_CREATE {
			c.SetUrrState(upfID, urrID, RULE_UPDATE)
		}
		c.Log.Infof("UMC: update monitoring URR[%d] for usage monitoring data [%s] on UPF[%s], "+
			"volume threshold %d bytes", urrID, umID, upfID, threshold)
	}

	for _, tunnel := range []*GTPTunnel{node.UpLinkTunnel, node.DownLinkTunnel} {
		if tunnel == nil {
			continue
		}
		pdrs := append([]*PDR{tunnel.PDR}, tunnel.AdditionalPDRs...)
		for _, pdr := range pdrs {
			if pdr != nil && !pdrHasUrr(pdr, urrID) {
				c.PDRAppendURRs(upfID, pdr, []*URR{urr})
			}
		}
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
