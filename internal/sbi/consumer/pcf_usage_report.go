package consumer

import (
	"context"
	"fmt"
	"time"

	"github.com/free5gc/openapi/models"
	"github.com/free5gc/openapi/pcf/SMPolCtrl"
	smf_context "github.com/free5gc/smf/internal/context"
	"github.com/free5gc/smf/internal/util"
)

// SendSMPolicyAssociationUpdateByUsageReport reports the accumulated usage of usage monitoring
// (TS 29.512 clause 4.2.4.10): the "US_RE" policy control request trigger with the accumulated
// usage reports. It returns the policies the PCF updated in its response (clause 4.2.4.2), with
// the new thresholds if the PCF continues monitoring. It takes copies of the PCF profile and SM
// policy ID so that it can run without holding the SM context lock.
func (s *npcfService) SendSMPolicyAssociationUpdateByUsageReport(
	pcfProfile *models.Nrf_NFDisc_NFProfile, smPolicyID string,
	accuUsageReports []models.Pcf_SMPolCtrl_AccuUsageReport,
) (*models.Pcf_SMPolCtrl_SmPolicyDecision, error) {
	pcfURI := util.SearchNFServiceUri(pcfProfile, models.Nrf_NFMgmt_ServiceName_NPCF_SMPOLICYCONTROL)
	client := s.getSMPolicyControlClient(pcfURI)
	if client == nil {
		return nil, fmt.Errorf("SM Policy Control PCF API root unavailable")
	}

	ctx, _, err := smf_context.GetSelf().
		GetTokenCtxForNFInstance(models.Nrf_NFMgmt_ServiceName_NPCF_SMPOLICYCONTROL,
			models.Nrf_NFMgmt_NFType_PCF, pcfProfile.NfInstanceId)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	request := &SMPolCtrl.UpdateSMPolicyRequest{
		SmPolicyId: &smPolicyID,
		RequestBody: &models.Pcf_SMPolCtrl_SmPolicyUpdateContextData{
			RepPolicyCtrlReqTriggers: []models.Pcf_SMPolCtrl_PolicyControlRequestTrigger{
				models.Pcf_SMPolCtrl_PolicyControlRequestTrigger_US_RE,
			},
			AccuUsageReports: accuUsageReports,
		},
	}
	rsp, err := client.IndividualSMPolicyDocumentApi.UpdateSMPolicy(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("update sm policy [%s] with accumulated usage reports failed: %w", smPolicyID, err)
	}
	if rsp == nil {
		return nil, nil
	}
	return rsp.Pcf_SMPolCtrl_SmPolicyDecision, nil
}
