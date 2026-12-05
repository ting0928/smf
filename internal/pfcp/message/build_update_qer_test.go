package message_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wmnsk/go-pfcp/ie"
	goPfcpMessage "github.com/wmnsk/go-pfcp/message"

	"github.com/free5gc/smf/internal/context"
	pfcp_message "github.com/free5gc/smf/internal/pfcp/message"
	"github.com/free5gc/smf/internal/pfcp/pfcptype"
)

func TestBuildSessionModificationUpdateQERCarriesNewMBR(t *testing.T) {
	initDirectBuilderTestContext(t)
	const (
		upfIP      = "10.4.0.4"
		upfUUID    = "modification-ambr-upf"
		localSEID  = uint64(505)
		remoteSEID = uint64(606)
	)
	smContext := context.NewSMContext("imsi-208930000000105", 10)
	smContext.PFCPContext[upfIP] = &context.PFCPSessionContext{
		LocalSEID: localSEID, RemoteSEID: remoteSEID,
	}
	// Session-AMBR QER installed with 1 Gbps, then throttled to 10 Mbps.
	qer := &context.QER{
		QERID:      7,
		GateStatus: &pfcptype.GateStatus{ULGate: pfcptype.GateOpen, DLGate: pfcptype.GateOpen},
		MBR:        &pfcptype.MBR{ULMBR: 10_000, DLMBR: 20_000},
		State:      context.RULE_UPDATE,
	}

	request, err := pfcp_message.BuildSessionModificationRequest(
		upfIP, upfUUID, smContext, nil, nil, nil, []*context.QER{qer}, nil,
	)
	require.NoError(t, err)
	wire, err := request.Marshal()
	require.NoError(t, err)
	parsedMessage, err := goPfcpMessage.Parse(wire)
	require.NoError(t, err)
	parsed, ok := parsedMessage.(*goPfcpMessage.SessionModificationRequest)
	require.True(t, ok, "parsed message type = %T", parsedMessage)

	require.Empty(t, parsed.CreateQER)
	require.Len(t, parsed.UpdateQER, 1)
	qerChildren, err := parsed.UpdateQER[0].UpdateQER()
	require.NoError(t, err)
	requireIEUint32(t, findIE(t, qerChildren, ie.QERID), qer.QERID, (*ie.IE).QERID)
	requireIEUint64(t, findIE(t, qerChildren, ie.MBR), 10_000, (*ie.IE).MBRUL)
	requireIEUint64(t, findIE(t, qerChildren, ie.MBR), 20_000, (*ie.IE).MBRDL)
	require.Equal(t, context.RULE_CREATE, qer.State, "the update is sent once")
}
