package context

import (
	"maps"
	"slices"

	"github.com/free5gc/openapi/models"
)

// Reporting accumulated usage to the PCF, TS 29.512 clause 4.2.4.10.

// AccuUsageReports returns the accumulated usage reports to send to the PCF for the usage reports
// of reports received from the UPFs: one per usage monitoring data whose monitoring is active,
// adding up the usage its monitoring URRs (one per anchor UPF) report. The usage reports of the
// other URRs are ignored. The UPF reports the usage since its last report (TS 29.244 clause
// 5.2.2.3.1), which is what the SMF reports to the PCF.
func (c *SMContext) AccuUsageReports(reports []UsageReport) []models.Pcf_SMPolCtrl_AccuUsageReport {
	c.monitoringMu.Lock()
	defer c.monitoringMu.Unlock()
	return c.accuUsageReportsLocked(reports)
}

func (c *SMContext) accuUsageReportsLocked(reports []UsageReport) []models.Pcf_SMPolCtrl_AccuUsageReport {
	if c.UsageMonitoring == nil {
		return nil
	}
	byUmID := make(map[string]*models.Pcf_SMPolCtrl_AccuUsageReport)
	for _, report := range reports {
		umID, ok := c.UsageMonitoring.umIDs[report.UrrId]
		if !ok {
			continue
		}
		if c.UsageMonitoring.UmDecs[umID] == nil {
			c.Log.Infof("UMC: usage report of URR[%d] ignored: usage monitoring of [%s] is stopped",
				report.UrrId, umID)
			continue
		}
		accu := byUmID[umID]
		if accu == nil {
			accu = &models.Pcf_SMPolCtrl_AccuUsageReport{RefUmIds: umID}
			byUmID[umID] = accu
		}
		accu.VolUsage += int64(report.TotalVolume)
		accu.VolUsageUplink += int64(report.UplinkVolume)
		accu.VolUsageDownlink += int64(report.DownlinkVolume)
	}
	accuReports := make([]models.Pcf_SMPolCtrl_AccuUsageReport, 0, len(byUmID))
	for _, umID := range slices.Sorted(maps.Keys(byUmID)) {
		accuReports = append(accuReports, *byUmID[umID])
	}
	return accuReports
}

// ApplyUsageReportResponse stops the usage monitoring of the usage monitoring data reported in
// umIDs for which the PCF provided no new threshold in its response decision: the PCF provides the
// new thresholds to continue monitoring, and no threshold to stop it (TS 29.512 clause 4.2.4.10).
// The new thresholds are enforced with the rest of the decision (ApplyUsageMonitoring). The
// monitoring URRs of a stopped usage monitoring data stay on the UPFs, their reports are ignored.
func (c *SMContext) ApplyUsageReportResponse(umIDs []string, decision *models.Pcf_SMPolCtrl_SmPolicyDecision) {
	c.monitoringMu.Lock()
	defer c.monitoringMu.Unlock()
	if c.UsageMonitoring == nil {
		return
	}
	for _, umID := range umIDs {
		if decision != nil {
			if umData := decision.UmDecs[umID]; umData != nil && umData.VolumeThreshold > 0 {
				continue
			}
		}
		if c.UsageMonitoring.UmDecs[umID] != nil {
			delete(c.UsageMonitoring.UmDecs, umID)
			c.Log.Infof("UMC: no new threshold for usage monitoring data [%s] from the PCF, "+
				"usage monitoring stopped", umID)
		}
	}
}
