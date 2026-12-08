package context

import (
	"testing"

	"github.com/stretchr/testify/require"

	nasie "github.com/free5gc/nas/ie"
	"github.com/free5gc/nas/message"
	ngapie "github.com/free5gc/ngap/ie"
	"github.com/free5gc/openapi/models"
)

func TestBuildSessionAMBRModificationCommand(t *testing.T) {
	smContext := newGSMTestContext()
	smContext.Pti = 23
	smContext.SelectedSessionRule().AuthSessAmbr = &models.Ambr{
		Uplink: "10 Mbps", Downlink: "1 Mbps",
	}

	encoded, err := BuildSessionAMBRModificationCommand(smContext)
	require.NoError(t, err)

	decodedMessage, err := message.ParseGSM(encoded)
	require.NoError(t, err)
	command, ok := decodedMessage.(*message.PDUSessModCmd)
	require.True(t, ok)
	require.Equal(t, message.MsgTypePDUSessModCmd, command.MsgType())
	require.Equal(t, uint8(0), command.ProcedureTransactionID())
	require.Equal(t, uint8(10), command.PDUSessionID())
	require.NotNil(t, command.SessAMBR)
	require.Equal(t, nasie.Rate_1Mbps, command.SessAMBR.UnitUplink)
	require.Equal(t, uint16(10), command.SessAMBR.ValueUplink)
	require.Equal(t, nasie.Rate_1Mbps, command.SessAMBR.UnitDownlink)
	require.Equal(t, uint16(1), command.SessAMBR.ValueDownlink)
	require.Nil(t, command.Cause5GSM)
}

func TestBuildSessionAMBRResourceModifyRequestTransfer(t *testing.T) {
	smContext := newGSMTestContext()
	smContext.SelectedSessionRule().AuthSessAmbr = &models.Ambr{
		Uplink: "10 Mbps", Downlink: "1 Mbps",
	}

	encoded, err := BuildSessionAMBRResourceModifyRequestTransfer(smContext)
	require.NoError(t, err)

	var transfer ngapie.PDUSessionResourceModifyRequestTransfer
	require.NoError(t, ngapie.UnmarshalBinary(encoded, &transfer))
	require.NotNil(t, transfer.ProtocolIEs)
	require.Len(t, transfer.ProtocolIEs.List, 1)

	ie := transfer.ProtocolIEs.List[0]
	require.NotNil(t, ie.PDUSessionAggregateMaximumBitRate)
	require.Equal(t, ngapie.CriticalityPresentReject, ie.Criticality().Value)
	require.Nil(t, ie.QosFlowAddOrModifyRequestList)
	require.Equal(t, int64(10000000), ie.PDUSessionAggregateMaximumBitRate.PDUSessionAggregateMaximumBitRateUL.Value)
	require.Equal(t, int64(1000000), ie.PDUSessionAggregateMaximumBitRate.PDUSessionAggregateMaximumBitRateDL.Value)
}

func TestSessionAMBRFractionalRate(t *testing.T) {
	sm := newGSMTestContext()
	sm.SelectedSessionRule().AuthSessAmbr = &models.Ambr{Uplink: "0.125 Mbps", Downlink: "1.5 Mbps"}
	n1, err := BuildSessionAMBRModificationCommand(sm)
	require.NoError(t, err)
	decoded, err := message.ParseGSM(n1)
	require.NoError(t, err)
	rate := decoded.(*message.PDUSessModCmd).SessAMBR
	require.Equal(t, nasie.Rate_1Kbps, rate.UnitUplink)
	require.Equal(t, uint16(125), rate.ValueUplink)
	n2, err := BuildSessionAMBRResourceModifyRequestTransfer(sm)
	require.NoError(t, err)
	var transfer ngapie.PDUSessionResourceModifyRequestTransfer
	require.NoError(t, ngapie.UnmarshalBinary(n2, &transfer))
	ambr := transfer.ProtocolIEs.List[0].PDUSessionAggregateMaximumBitRate
	require.EqualValues(t, 125000, ambr.PDUSessionAggregateMaximumBitRateUL.Value)
	require.EqualValues(t, 1500000, ambr.PDUSessionAggregateMaximumBitRateDL.Value)
	sm.SelectedSessionRule().AuthSessAmbr.Uplink = "125001 bps"
	_, err = BuildSessionAMBRModificationCommand(sm)
	require.Error(t, err)
}

func TestBuildSessionAMBRRequestsRejectMissingOrMalformedAMBR(t *testing.T) {
	cases := []struct {
		name        string
		makeContext func() *SMContext
	}{
		{
			name:        "nil context",
			makeContext: func() *SMContext { return nil },
		},
		{
			name: "missing selected rule",
			makeContext: func() *SMContext {
				smContext := newGSMTestContext()
				smContext.SelectedSessionRuleID = "missing"
				return smContext
			},
		},
		{
			name: "missing AMBR",
			makeContext: func() *SMContext {
				smContext := newGSMTestContext()
				smContext.SelectedSessionRule().AuthSessAmbr = nil
				return smContext
			},
		},
		{
			name: "malformed uplink",
			makeContext: func() *SMContext {
				smContext := newGSMTestContext()
				smContext.SelectedSessionRule().AuthSessAmbr.Uplink = "not-a-rate"
				return smContext
			},
		},
		{
			name: "malformed downlink",
			makeContext: func() *SMContext {
				smContext := newGSMTestContext()
				smContext.SelectedSessionRule().AuthSessAmbr.Downlink = "10 bananas"
				return smContext
			},
		},
	}

	builders := []struct {
		name  string
		build func(*SMContext) ([]byte, error)
	}{
		{name: "NAS", build: BuildSessionAMBRModificationCommand},
		{name: "NGAP", build: BuildSessionAMBRResourceModifyRequestTransfer},
	}
	for _, builder := range builders {
		t.Run(builder.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					var err error
					require.NotPanics(t, func() {
						_, err = builder.build(tc.makeContext())
					})
					require.Error(t, err)
				})
			}
		})
	}
}
