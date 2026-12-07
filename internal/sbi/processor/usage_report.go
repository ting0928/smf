package processor

import (
	"errors"

	"github.com/free5gc/openapi"
	"github.com/free5gc/openapi/models"
	smf_context "github.com/free5gc/smf/internal/context"
	"github.com/free5gc/smf/internal/logger"
)

// reportAccumulatedUsage reports pending usage monitoring data to the PCF (TS 29.512 clause
// 4.2.4.10), then enforces the policy returned by the PCF. One update is in flight per session;
// policy deletion waits for the request to finish before it takes its final usage snapshot.
func (p *Processor) reportAccumulatedUsage(smContext *smf_context.SMContext) {
	update := smContext.BeginUsageMonitoringUpdate()
	if update == nil {
		return
	}
	for _, accu := range update.AccuUsageReports {
		smContext.Log.Infof("UMC: report accumulated usage of [%s] to the PCF (US_RE): "+
			"%d bytes (UL %d, DL %d)", accu.RefUmIds, accu.VolUsage, accu.VolUsageUplink, accu.VolUsageDownlink)
	}
	pcfProfile, smPolicyID, smContextRef := smContext.SelectedPCFProfile, smContext.SMPolicyID, smContext.Ref
	go func() {
		decision, err := p.Consumer().SendSMPolicyAssociationUpdateByUsageReport(
			&pcfProfile, smPolicyID, update.AccuUsageReports)
		result := smf_context.UsageMonitoringUpdateAccepted
		if err != nil {
			result = smf_context.UsageMonitoringUpdateUnknown
			var apiErr openapi.GenericOpenAPIError
			if errors.As(err, &apiErr) && apiErr.ErrorStatus >= 400 && apiErr.ErrorStatus < 500 {
				result = smf_context.UsageMonitoringUpdateRejected
			}
		}
		smContext.FinishUsageMonitoringUpdate(update, result)
		if err != nil {
			logger.PduSessLog.Errorf("UMC: report accumulated usage failed: %v", err)
			return
		}
		if !smContext.UsageMonitoringTerminating() {
			p.enforceUsageReportResponse(smContextRef, update.UmIDs, decision)
		}
		p.reportAccumulatedUsage(smContext)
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
	defer smContext.SMLock.Unlock()
	if smContext.UsageMonitoringTerminating() {
		return
	}
	smContext.ApplyUsageReportResponse(umIDs, decision)
	// New thresholds, and any other policy the PCF updated, are enforced as for any response.
	p.enforceSmPolicyUpdateResponseLocked(smContext, decision)
}
