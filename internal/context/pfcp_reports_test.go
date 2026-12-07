package context_test

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wmnsk/go-pfcp/ie"

	"github.com/free5gc/smf/internal/context"
	"github.com/free5gc/smf/internal/pfcp/pfcptype"
)

func TestHandleReportsPreservesValidReportsWhenOneIsMalformed(t *testing.T) {
	nodeID := pfcptype.NodeID{
		NodeIdType: pfcptype.NodeIdTypeIpv4Address,
		IP:         net.ParseIP("192.0.2.101").To4(),
	}
	context.NewUPF(&nodeID, nil)
	t.Cleanup(func() { context.RemoveUPFNodeByNodeID(nodeID) })

	smContext := &context.SMContext{}
	reports := []*ie.IE{
		validUsageReport(101),
		ie.NewUsageReportWithinSessionModificationResponse(
			ie.NewUsageReportTrigger(0, 0x08),
		),
		validUsageReport(102),
	}

	err := smContext.HandleReports(reports, nodeID, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "usage report[1]")
	require.Len(t, smContext.UrrReports, 2)
	require.Equal(t, uint32(101), smContext.UrrReports[0].UrrId)
	require.Equal(t, uint32(102), smContext.UrrReports[1].UrrId)
}

func TestHandleReportsAtomicallyRejectsPartialBatch(t *testing.T) {
	nodeID := pfcptype.NodeID{
		NodeIdType: pfcptype.NodeIdTypeIpv4Address,
		IP:         net.ParseIP("192.0.2.102").To4(),
	}
	context.NewUPF(&nodeID, nil)
	t.Cleanup(func() { context.RemoveUPFNodeByNodeID(nodeID) })

	smContext := &context.SMContext{}
	err := smContext.HandleReportsAtomically([]*ie.IE{
		validUsageReport(201),
		ie.NewUsageReportWithinSessionReportRequest(
			ie.NewUsageReportTrigger(0, 0x08),
		),
	}, nodeID, "")

	require.Error(t, err)
	require.Contains(t, err.Error(), "usage report[1]")
	require.Empty(t, smContext.UrrReports)
}

func TestHandleReportsPreservesPFCPIdentity(t *testing.T) {
	nodeID := pfcptype.NodeID{
		NodeIdType: pfcptype.NodeIdTypeIpv4Address,
		IP:         net.ParseIP("192.0.2.103").To4(),
	}
	context.NewUPF(&nodeID, nil)
	t.Cleanup(func() { context.RemoveUPFNodeByNodeID(nodeID) })

	smContext := &context.SMContext{}
	require.NoError(t, smContext.HandleReports(
		[]*ie.IE{usageReportWithSequence(301, 19), usageReportWithSequence(302, 0)},
		nodeID, "",
	))
	require.Equal(t, context.UsageReportIdentity{
		UsageReportSequenceNumber: 19, HasUsageReportSequenceNumber: true,
	}, smContext.UrrReports[0].ReportIdentity)
	require.Equal(t, uint32(0), smContext.UrrReports[1].ReportIdentity.UsageReportSequenceNumber)
	require.True(t, smContext.UrrReports[1].ReportIdentity.HasUsageReportSequenceNumber)
}

func TestHandleReportsRejectsUnsequencedMonitoringReports(t *testing.T) {
	smContext, monitoring := newPFCPMonitoredContext(t)
	nodeID := monitoringNodeID(t, smContext)

	err := smContext.HandleReports([]*ie.IE{
		validUsageReport(monitoring.URRID),
		validUsageReport(monitoring.URRID + 1000),
	}, nodeID, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing UR-SEQN for monitoring URR ID")
	require.Len(t, smContext.UrrReports, 1)
	require.Equal(t, monitoring.URRID+1000, smContext.UrrReports[0].UrrId)
}

func TestHandleReportsAcceptsZeroMonitoringSequence(t *testing.T) {
	smContext, monitoring := newPFCPMonitoredContext(t)
	nodeID := monitoringNodeID(t, smContext)

	require.NoError(t, smContext.HandleReports(
		[]*ie.IE{usageReportWithSequence(monitoring.URRID, 0)}, nodeID, ""))
	require.Len(t, smContext.UrrReports, 1)
	require.True(t, smContext.UrrReports[0].ReportIdentity.HasUsageReportSequenceNumber)
	require.Zero(t, smContext.UrrReports[0].ReportIdentity.UsageReportSequenceNumber)
}

func newPFCPMonitoredContext(t *testing.T) (*context.SMContext, *context.URR) {
	t.Helper()
	smContext := newTIPolicyContext(t)
	installDefault(t, smContext)
	smContext.SmPolicySuppFeat = "3F"
	smContext.SelectedSessionRule().RefUmData = "um1"
	smContext.ApplyUsageMonitoring(umDecision("um1", 1000000))
	return smContext, monitoringUrr(t, smContext)
}

func monitoringNodeID(t *testing.T, smContext *context.SMContext) pfcptype.NodeID {
	t.Helper()
	for _, dataPath := range smContext.Tunnel.DataPathPool {
		for node := dataPath.FirstDPNode; node != nil; node = node.Next() {
			if node.IsAnchorUPF() {
				return node.UPF.NodeID
			}
		}
	}
	t.Fatal("no anchor UPF")
	return pfcptype.NodeID{}
}

func validUsageReport(urrID uint32) *ie.IE {
	return ie.NewUsageReportWithinSessionModificationResponse(
		ie.NewURRID(urrID),
		ie.NewUsageReportTrigger(0, 0x08),
		ie.NewVolumeMeasurement(0x07, 300, 100, 200, 0, 0, 0),
	)
}

func usageReportWithSequence(urrID, sequence uint32) *ie.IE {
	return ie.NewUsageReportWithinSessionModificationResponse(
		ie.NewURRID(urrID),
		ie.NewUsageReportTrigger(0, 0x08),
		ie.NewVolumeMeasurement(0x07, 300, 100, 200, 0, 0, 0),
		ie.NewURSEQN(sequence),
	)
}
