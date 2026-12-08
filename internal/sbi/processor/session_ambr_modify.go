package processor

import (
	stdctx "context"
	"fmt"
	"sync"
	"time"

	"github.com/free5gc/openapi/models"
	"github.com/free5gc/smf/internal/context"
	"github.com/free5gc/smf/internal/logger"
	"github.com/free5gc/smf/pkg/factory"
)

const (
	sessionAMBRN1ContentID = "GSM_NAS"
	sessionAMBRN2ContentID = "N2SmInformation"
)

type sessionAMBRModification struct {
	supi          string
	apiPrefix     string
	amfInstanceID string
	request       models.N1N2MessageTransferRequestBody
}

type sessionAMBRModificationQueue struct {
	mu      sync.Mutex
	pending *sessionAMBRModification
	active  *sessionAMBRAcknowledgements
	running bool
	closed  bool
}

type sessionAMBRAcknowledgements struct {
	nas, ngap bool
	cancel    stdctx.CancelFunc
}

func (p *Processor) cancelSessionAMBR(ref string) {
	value, ok := p.sessionAMBRQueues.Load(ref)
	if !ok {
		return
	}
	queue := value.(*sessionAMBRModificationQueue)
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.pending = nil
	if queue.active != nil {
		queue.active.cancel()
		queue.active = nil
	}
}

func (p *Processor) acknowledgeSessionAMBR(ref string, nas, ngap, failed bool) bool {
	value, ok := p.sessionAMBRQueues.Load(ref)
	if !ok {
		return false
	}
	queue := value.(*sessionAMBRModificationQueue)
	queue.mu.Lock()
	defer queue.mu.Unlock()
	active := queue.active
	if active == nil {
		return false
	}
	active.nas = active.nas || nas
	active.ngap = active.ngap || ngap
	if failed || active.nas && active.ngap {
		if failed {
			logger.PduSessLog.Warnf("Session-AMBR modification rejected or released for SMContext[%s]", ref)
		}
		queue.active = nil
		active.cancel()
	}
	return true
}

func (p *Processor) queueSessionAMBRModification(smContext *context.SMContext) {
	modification, err := buildSessionAMBRModification(smContext)
	if err != nil {
		logger.PduSessLog.Errorf("build Session-AMBR modification failed: %v", err)
		return
	}
	for {
		candidate := new(sessionAMBRModificationQueue)
		value, _ := p.sessionAMBRQueues.LoadOrStore(smContext.Ref, candidate)
		queue := value.(*sessionAMBRModificationQueue)

		queue.mu.Lock()
		if queue.closed {
			queue.mu.Unlock()
			continue
		}
		queue.pending = &modification
		if queue.running {
			queue.mu.Unlock()
			return
		}
		queue.running = true
		queue.mu.Unlock()

		go p.runSessionAMBRModificationQueue(smContext.Ref, queue)
		return
	}
}

func buildSessionAMBRModification(smContext *context.SMContext) (sessionAMBRModification, error) {
	if smContext == nil || smContext.Smf_PDUSess_SmContextCreateData == nil {
		return sessionAMBRModification{}, fmt.Errorf("SM context create data is nil")
	}

	n1, err := context.BuildSessionAMBRModificationCommand(smContext)
	if err != nil {
		return sessionAMBRModification{}, fmt.Errorf("build Session-AMBR NAS command: %w", err)
	}
	mod := sessionAMBRModification{
		supi:          smContext.Supi,
		apiPrefix:     smContext.CommunicationClientApiPrefix,
		amfInstanceID: smContext.AMFProfile.NfInstanceId,
		request: models.N1N2MessageTransferRequestBody{
			BinaryDataN1Message: related(sessionAMBRN1ContentID, n1),
			JsonData: &models.Amf_Comm_N1N2MessageTransferReqData{
				PduSessionId: smContext.PDUSessionID,
				N1MessageContainer: &models.Amf_Comm_N1MessageContainer{
					N1MessageClass: models.Amf_Comm_N1MessageClass_SM,
					N1MessageContent: &models.RefToBinaryData{
						ContentId: sessionAMBRN1ContentID,
					},
				},
			},
		},
	}
	if smContext.UpCnxState == models.Smf_PDUSess_UpCnxState_DEACTIVATED {
		return mod, nil
	}
	n2, err := context.BuildSessionAMBRResourceModifyRequestTransfer(smContext)
	if err != nil {
		return sessionAMBRModification{}, fmt.Errorf("build Session-AMBR NGAP transfer: %w", err)
	}
	mod.request.BinaryDataN2Information = related(sessionAMBRN2ContentID, n2)
	mod.request.JsonData.N2InfoContainer = &models.Amf_Comm_N2InfoContainer{
		N2InformationClass: models.Amf_Comm_N2InformationClass_SM,
		SmInfo: &models.Amf_Comm_N2SmInformation{
			PduSessionId: smContext.PDUSessionID, SNssai: smContext.SNssai,
			N2InfoContent: &models.Amf_Comm_N2InfoContent{
				NgapIeType: models.Amf_Comm_NgapIeType_PDU_RES_MOD_REQ,
				NgapData:   &models.RefToBinaryData{ContentId: sessionAMBRN2ContentID},
			},
		},
	}
	return mod, nil
}

func (p *Processor) runSessionAMBRModificationQueue(
	smContextRef string, queue *sessionAMBRModificationQueue,
) {
	for {
		queue.mu.Lock()
		if queue.pending == nil {
			queue.running = false
			queue.closed = true
			p.sessionAMBRQueues.CompareAndDelete(smContextRef, queue)
			queue.mu.Unlock()
			return
		}
		modification := *queue.pending
		queue.pending = nil
		lifetime, cancel := stdctx.WithCancel(stdctx.Background())
		active := &sessionAMBRAcknowledgements{cancel: cancel}
		queue.active = active
		if modification.request.JsonData.N2InfoContainer == nil {
			active.ngap = true
		}
		queue.mu.Unlock()

		t3591 := factory.SmfConfig.Configuration.T3591
		for attempt := 0; lifetime.Err() == nil; attempt++ {
			sent, terminal := p.sendSessionAMBRModification(lifetime, smContextRef, modification)
			if terminal {
				break
			}
			select {
			case <-lifetime.Done():
			case <-time.After(t3591.ExpireTime):
				queue.mu.Lock()
				retry := queue.active == active && !active.nas && t3591.Enable && attempt < t3591.MaxRetryTimes
				queue.mu.Unlock()
				if retry {
					if sent {
						modification.request.JsonData.N2InfoContainer = nil
						modification.request.BinaryDataN2Information = nil
					}
					continue
				}
				logger.PduSessLog.Warnf("Session-AMBR acknowledgement timeout for SMContext[%s]", smContextRef)
			}
			break
		}
		cancel()
		queue.mu.Lock()
		queue.active = nil
		queue.mu.Unlock()
	}
}

func (p *Processor) sendSessionAMBRModification(
	lifetime stdctx.Context, smContextRef string, modification sessionAMBRModification,
) (sent, terminal bool) {
	smContext := context.GetSMContextByRef(smContextRef)
	if smContext == nil || context.GetSMContextById(modification.supi, modification.request.JsonData.PduSessionId) != smContext {
		return false, true
	}
	if state := smContext.State(); state == context.InActive || state == context.InActivePending {
		return false, true
	}

	ctx, _, err := context.GetSelf().GetTokenCtxForNFInstance(
		models.Nrf_NFMgmt_ServiceName_NAMF_COMM,
		models.Nrf_NFMgmt_NFType_AMF,
		modification.amfInstanceID,
	)
	if err != nil {
		logger.ConsumerLog.Warnf("get NAMF_COMM token for Session-AMBR modification failed: %v", err)
		return false, false
	}

	ctx, cancel := stdctx.WithTimeout(ctx, factory.SmfConfig.Configuration.T3591.ExpireTime)
	defer cancel()
	stop := stdctx.AfterFunc(lifetime, cancel)
	defer stop()
	if lifetime.Err() != nil || context.GetSMContextById(modification.supi, modification.request.JsonData.PduSessionId) != smContext {
		return false, true
	}
	response, err := p.Consumer().N1N2MessageTransfer(
		ctx, modification.supi, modification.request, modification.apiPrefix,
	)
	if err != nil {
		logger.ConsumerLog.Warnf("N1N2MessageTransfer for Session-AMBR modification failed: %v", err)
		return false, lifetime.Err() != nil
	}
	if response == nil {
		logger.ConsumerLog.Warn("N1N2MessageTransfer for Session-AMBR modification returned no response")
		return false, false
	}

	switch response.Cause {
	case models.Amf_Comm_N1N2MessageTransferCause_N1_N2_TRANSFER_INITIATED:
		logger.PduSessLog.Infof("AMF initiated Session-AMBR modification for SMContext[%s]", smContextRef)
		return true, false
	case models.Amf_Comm_N1N2MessageTransferCause_ATTEMPTING_TO_REACH_UE:
		return true, false
	case models.Amf_Comm_N1N2MessageTransferCause_N1_MSG_NOT_TRANSFERRED,
		models.Amf_Comm_N1N2MessageTransferCause_UE_NOT_RESPONDING:
		logger.PduSessLog.Warnf("AMF did not complete Session-AMBR modification for SMContext[%s]: %v",
			smContextRef, response.Cause)
		return false, false
	default:
		logger.PduSessLog.Warnf("AMF returned unexpected Session-AMBR modification cause for SMContext[%s]: %v",
			smContextRef, response.Cause)
	}
	return false, true
}
