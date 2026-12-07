package context

import (
	"sort"

	"github.com/free5gc/openapi/models"
)

// UR-SEQN zero is valid.
type UsageReportIdentity struct {
	UsageReportSequenceNumber    uint32
	HasUsageReportSequenceNumber bool
}

func (id UsageReportIdentity) valid() bool {
	return id.HasUsageReportSequenceNumber
}

type usageMonitoringReportKey struct {
	umID                 string
	upfID                string
	urrID                uint32
	reportSequenceNumber uint32
}

type UsageMonitoringUpdateResult uint8

const (
	UsageMonitoringUpdateAccepted UsageMonitoringUpdateResult = iota
	UsageMonitoringUpdateRejected
	UsageMonitoringUpdateUnknown
)

// UsageMonitoringUpdate is one serialized US_RE request. The SMF keeps its
// interval keys until the request outcome is known.
type UsageMonitoringUpdate struct {
	AccuUsageReports []models.Pcf_SMPolCtrl_AccuUsageReport
	UmIDs            []string
	keys             []usageMonitoringReportKey
	done             chan struct{}
}

// RecordUsageMonitoringReports stores only reports belonging to monitoring URRs.
// UR-SEQN identifies an interval within its UPF and URR.
func (c *SMContext) RecordUsageMonitoringReports(reports []UsageReport) {
	c.monitoringMu.Lock()
	defer c.monitoringMu.Unlock()

	if c.UsageMonitoring == nil {
		return
	}
	um := c.UsageMonitoring
	if um.terminating {
		return
	}
	if um.pending == nil {
		um.pending = make(map[usageMonitoringReportKey]models.Pcf_SMPolCtrl_AccuUsageReport)
	}
	if um.terminal == nil {
		um.terminal = make(map[usageMonitoringReportKey]models.Pcf_SMPolCtrl_AccuUsageReport)
	}
	if um.seen == nil {
		um.seen = make(map[usageMonitoringReportKey]struct{})
	}
	for _, report := range reports {
		umID, ok := um.umIDs[report.UrrId]
		if !ok || um.UmDecs[umID] == nil || !report.ReportIdentity.valid() {
			continue
		}
		key := usageMonitoringReportKey{
			umID:                 umID,
			upfID:                report.UpfId,
			urrID:                report.UrrId,
			reportSequenceNumber: report.ReportIdentity.UsageReportSequenceNumber,
		}
		accu := models.Pcf_SMPolCtrl_AccuUsageReport{
			RefUmIds:         umID,
			VolUsage:         int64(report.TotalVolume),
			VolUsageUplink:   int64(report.UplinkVolume),
			VolUsageDownlink: int64(report.DownlinkVolume),
		}
		if _, duplicate := um.seen[key]; duplicate {
			continue
		}
		um.seen[key] = struct{}{}
		if report.ReportTpye == models.Chf_ConvCharging_TriggerType_FINAL {
			um.terminal[key] = accu
		} else {
			um.pending[key] = accu
		}
	}
}

// BeginUsageMonitoringUpdate claims pending nonterminal monitoring usage for one US_RE request.
func (c *SMContext) BeginUsageMonitoringUpdate() *UsageMonitoringUpdate {
	c.monitoringMu.Lock()
	defer c.monitoringMu.Unlock()

	um := c.UsageMonitoring
	if um == nil || um.terminating || um.inFlight != nil {
		return nil
	}
	reports, keys := usageMonitoringReportsLocked(um.pending)
	if len(reports) == 0 {
		return nil
	}
	umIDs := make([]string, 0, len(reports))
	for _, report := range reports {
		umIDs = append(umIDs, report.RefUmIds)
	}
	update := &UsageMonitoringUpdate{
		AccuUsageReports: reports,
		UmIDs:            umIDs,
		keys:             keys,
		done:             make(chan struct{}),
	}
	um.inFlight = update
	return update
}

// FinishUsageMonitoringUpdate records the result of a US_RE request. A rejected
// update stays for policy deletion. An unknown outcome is excluded from automatic debit.
func (c *SMContext) FinishUsageMonitoringUpdate(
	update *UsageMonitoringUpdate, result UsageMonitoringUpdateResult,
) {
	if update == nil {
		return
	}
	c.monitoringMu.Lock()
	defer c.monitoringMu.Unlock()

	um := c.UsageMonitoring
	if um == nil || um.inFlight != update {
		return
	}
	switch result {
	case UsageMonitoringUpdateAccepted:
		for _, key := range update.keys {
			delete(um.pending, key)
		}
	case UsageMonitoringUpdateUnknown:
		c.Log.Warnf("UMC: US_RE outcome is unknown; excluding %d interval(s) from automatic debit",
			len(update.keys))
		for _, key := range update.keys {
			delete(um.pending, key)
		}
	}
	um.inFlight = nil
	close(update.done)
}

// UsageMonitoringDeleteReports stops threshold sends and returns usage for policy deletion.
// It waits for an in-flight US_RE request first.
func (c *SMContext) UsageMonitoringDeleteReports() []models.Pcf_SMPolCtrl_AccuUsageReport {
	c.monitoringMu.Lock()
	um := c.UsageMonitoring
	if um == nil {
		c.monitoringMu.Unlock()
		return nil
	}
	um.terminating = true
	for um.inFlight != nil {
		done := um.inFlight.done
		c.monitoringMu.Unlock()
		<-done
		c.monitoringMu.Lock()
		um = c.UsageMonitoring
		if um == nil {
			c.monitoringMu.Unlock()
			return nil
		}
	}
	reports, _ := usageMonitoringReportsLocked(um.pending, um.terminal)
	c.monitoringMu.Unlock()
	return reports
}

// CompleteUsageMonitoringDelete clears saved usage after the policy deletion request completes.
func (c *SMContext) CompleteUsageMonitoringDelete() {
	c.monitoringMu.Lock()
	defer c.monitoringMu.Unlock()
	if c.UsageMonitoring != nil {
		clear(c.UsageMonitoring.pending)
		clear(c.UsageMonitoring.terminal)
		c.UsageMonitoring.terminating = true
	}
}

// UsageMonitoringTerminating reports whether policy deletion has started.
func (c *SMContext) UsageMonitoringTerminating() bool {
	c.monitoringMu.Lock()
	defer c.monitoringMu.Unlock()
	return c.UsageMonitoring != nil && c.UsageMonitoring.terminating
}

func usageMonitoringReportsLocked(
	reportSets ...map[usageMonitoringReportKey]models.Pcf_SMPolCtrl_AccuUsageReport,
) ([]models.Pcf_SMPolCtrl_AccuUsageReport, []usageMonitoringReportKey) {
	totalReports := 0
	for _, reports := range reportSets {
		totalReports += len(reports)
	}
	if totalReports == 0 {
		return nil, nil
	}
	byUmID := make(map[string]*models.Pcf_SMPolCtrl_AccuUsageReport)
	keys := make([]usageMonitoringReportKey, 0, totalReports)
	for _, reports := range reportSets {
		for key, report := range reports {
			accu := byUmID[report.RefUmIds]
			if accu == nil {
				accu = &models.Pcf_SMPolCtrl_AccuUsageReport{RefUmIds: report.RefUmIds}
				byUmID[report.RefUmIds] = accu
			}
			accu.VolUsage += report.VolUsage
			accu.VolUsageUplink += report.VolUsageUplink
			accu.VolUsageDownlink += report.VolUsageDownlink
			keys = append(keys, key)
		}
	}
	umIDs := make([]string, 0, len(byUmID))
	for umID := range byUmID {
		umIDs = append(umIDs, umID)
	}
	sort.Strings(umIDs)
	reports := make([]models.Pcf_SMPolCtrl_AccuUsageReport, 0, len(umIDs))
	for _, umID := range umIDs {
		reports = append(reports, *byUmID[umID])
	}
	return reports, keys
}
