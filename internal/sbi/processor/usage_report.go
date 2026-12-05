package processor

import (
	"github.com/free5gc/openapi/models"
	smf_context "github.com/free5gc/smf/internal/context"
	"github.com/free5gc/smf/internal/logger"
)

// reportAccumulatedUsage reports the accumulated usage of the usage monitoring data in the usage
// reports received from a UPF to the PCF (TS 29.512 clause 4.2.4.10), then enforces the policies
// the PCF updated in its response: new thresholds continue the monitoring, no threshold stops it.
// It is sent asynchronously, without the SM context lock held by the caller.
func (p *Processor) reportAccumulatedUsage(smContext *smf_context.SMContext, reports []smf_context.UsageReport) {
	accuReports := smContext.AccuUsageReports(reports)
	if len(accuReports) == 0 {
		return
	}
	umIDs := make([]string, 0, len(accuReports))
	for _, accu := range accuReports {
		umIDs = append(umIDs, accu.RefUmIds)
		smContext.Log.Infof("UMC: report accumulated usage of [%s] to the PCF (US_RE): "+
			"%d bytes (UL %d, DL %d)", accu.RefUmIds, accu.VolUsage, accu.VolUsageUplink, accu.VolUsageDownlink)
	}
	pcfProfile, smPolicyID, smContextRef := smContext.SelectedPCFProfile, smContext.SMPolicyID, smContext.Ref
	go func() {
		decision, err := p.Consumer().SendSMPolicyAssociationUpdateByUsageReport(
			&pcfProfile, smPolicyID, accuReports)
		if err != nil {
			// The monitoring goes on: the UPF reports again when the threshold is reached again.
			logger.PduSessLog.Errorf("UMC: report accumulated usage failed: %v", err)
			return
		}
		p.enforceUsageReportResponse(smContextRef, umIDs, decision)
	}()
}

// enforceUsageReportResponse enforces the response of the PCF to an accumulated usage report.
func (p *Processor) enforceUsageReportResponse(
	smContextRef string, umIDs []string, decision *models.Pcf_SMPolCtrl_SmPolicyDecision,
) {
	smContext := smf_context.GetSMContextByRef(smContextRef)
	if smContext == nil {
		logger.PduSessLog.Warnf("SMContext[%s] released before the PCF response to the usage report",
			smContextRef)
		return
	}
	smContext.SMLock.Lock()
	smContext.ApplyUsageReportResponse(umIDs, decision)
	smContext.SMLock.Unlock()
	// New thresholds, and any other policy the PCF updated, are enforced as for any response.
	p.enforceSmPolicyUpdateResponse(smContextRef, decision)
}
