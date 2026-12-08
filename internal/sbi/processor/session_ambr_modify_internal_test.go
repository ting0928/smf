package processor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/free5gc/openapi/models"
	smf_context "github.com/free5gc/smf/internal/context"
	"github.com/free5gc/smf/internal/pfcp/pfcptype"
)

func newSessionAMBRModificationTestContext(t *testing.T) *smf_context.SMContext {
	t.Helper()
	smContext := &smf_context.SMContext{PDUSessionID: 9, SessionRules: make(map[string]*smf_context.SessionRule)}
	smContext.Smf_PDUSess_SmContextCreateData = &models.Smf_PDUSess_SmContextCreateData{
		Supi:         "imsi-208930000009001",
		PduSessionId: 9,
		SNssai:       &models.Snssai{Sst: 1, Sd: "010203"},
	}
	smContext.Pti = 7
	smContext.SessionRules["session-rule"] = &smf_context.SessionRule{
		Pcf_SMPolCtrl_SessionRule: &models.Pcf_SMPolCtrl_SessionRule{
			SessRuleId: "session-rule",
			AuthSessAmbr: &models.Ambr{
				Uplink:   "10 Mbps",
				Downlink: "1 Mbps",
			},
		},
	}
	smContext.SelectedSessionRuleID = "session-rule"
	return smContext
}

func TestBuildSessionAMBRModificationRequest(t *testing.T) {
	smContext := newSessionAMBRModificationTestContext(t)

	modification, err := buildSessionAMBRModification(smContext)
	require.NoError(t, err)
	require.NotNil(t, modification.request.JsonData)
	require.Equal(t, int32(9), modification.request.JsonData.PduSessionId)
	require.NotNil(t, modification.request.JsonData.N1MessageContainer)
	require.Equal(t, models.Amf_Comm_N1MessageClass_SM, modification.request.JsonData.N1MessageContainer.N1MessageClass)
	require.NotNil(t, modification.request.JsonData.N2InfoContainer)
	require.Equal(t, models.Amf_Comm_N2InformationClass_SM,
		modification.request.JsonData.N2InfoContainer.N2InformationClass)
	require.NotNil(t, modification.request.JsonData.N2InfoContainer.SmInfo)
	require.Equal(t, models.Amf_Comm_NgapIeType_PDU_RES_MOD_REQ,
		modification.request.JsonData.N2InfoContainer.SmInfo.N2InfoContent.NgapIeType)
	require.NotNil(t, modification.request.BinaryDataN1Message)
	require.NotNil(t, modification.request.BinaryDataN2Information)
	require.NotEmpty(t, modification.request.BinaryDataN1Message.Content)
	require.NotNil(t, modification.request.BinaryDataN2Information.Content)
}

func TestBuildSessionAMBRModificationRequestRejectsMissingSessionRule(t *testing.T) {
	smContext := newSessionAMBRModificationTestContext(t)
	smContext.SelectedSessionRuleID = "missing"

	_, err := buildSessionAMBRModification(smContext)
	require.Error(t, err)
}

func TestQueueSessionAMBRModificationDoesNotRetainBuildFailure(t *testing.T) {
	smContext := newSessionAMBRModificationTestContext(t)
	smContext.SelectedSessionRuleID = "missing"
	processor := new(Processor)

	processor.queueSessionAMBRModification(smContext)

	_, queued := processor.sessionAMBRQueues.Load(smContext.Ref)
	require.False(t, queued)
}

func TestSessionAMBRIdleUsesNASOnly(t *testing.T) {
	sm := newSessionAMBRModificationTestContext(t)
	sm.UpCnxState = models.Smf_PDUSess_UpCnxState_DEACTIVATED
	request, err := buildSessionAMBRModification(sm)
	require.NoError(t, err)
	require.NotEmpty(t, request.request.BinaryDataN1Message.Content)
	require.Nil(t, request.request.BinaryDataN2Information)
	require.Nil(t, request.request.JsonData.N2InfoContainer)
}

func TestSessionAMBRWaitsForUEAndRAN(t *testing.T) {
	for _, nasFirst := range []bool{true, false} {
		p := new(Processor)
		ctx, cancel := context.WithCancel(context.Background())
		q := &sessionAMBRModificationQueue{active: &sessionAMBRAcknowledgements{cancel: cancel}}
		p.sessionAMBRQueues.Store("old-session", q)
		require.False(t, p.acknowledgeSessionAMBR("replacement", true, true, false))
		require.True(t, p.acknowledgeSessionAMBR("old-session", nasFirst, !nasFirst, false))
		require.NoError(t, ctx.Err())
		require.True(t, p.acknowledgeSessionAMBR("old-session", !nasFirst, nasFirst, false))
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.False(t, p.acknowledgeSessionAMBR("old-session", true, true, false))
	}
}

func TestSessionAMBRReleaseDropsPendingAndRejectStopsActive(t *testing.T) {
	for _, release := range []bool{false, true} {
		p := new(Processor)
		ctx, cancel := context.WithCancel(context.Background())
		q := &sessionAMBRModificationQueue{
			active: &sessionAMBRAcknowledgements{cancel: cancel}, pending: new(sessionAMBRModification),
		}
		p.sessionAMBRQueues.Store("session", q)
		if release {
			p.cancelSessionAMBR("session")
			require.Nil(t, q.pending)
		} else {
			require.True(t, p.acknowledgeSessionAMBR("session", false, false, true))
			require.NotNil(t, q.pending)
		}
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.False(t, p.acknowledgeSessionAMBR("session", true, true, false))
	}
}

func TestSessionAMBRReplaysRejectedQER(t *testing.T) {
	e := newModIndTestEnv(t)
	q := e.sm.Tunnel.DataPathPool[1].FirstDPNode.UpLinkTunnel.PDR.QER[0]
	q.QFI = nil
	q.MBR = &pfcptype.MBR{ULMBR: 1000, DLMBR: 1000}
	q.State = smf_context.RULE_UPDATE
	e.sm.AMBRQerMap[e.upf.GetUUID()] = q.QERID
	reject := e.refuseN4()
	require.False(t, e.p.ActivateUPFSession(e.sm, nil))
	require.Len(t, reject.requests, 1)
	require.Len(t, (<-reject.requests).UpdateQER, 1)
	e.p.SetActivePFCPClient(e.pfcp)
	require.True(t, e.p.ActivateUPFSession(e.sm, nil))
	require.Len(t, e.pfcp.requests, 1)
	require.Len(t, (<-e.pfcp.requests).UpdateQER, 1)
	require.True(t, e.p.ActivateUPFSession(e.sm, nil))
	require.Empty(t, e.pfcp.requests)
}
