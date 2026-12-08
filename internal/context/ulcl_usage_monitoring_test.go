package context_test

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wmnsk/go-pfcp/ie"
	goPfcpMessage "github.com/wmnsk/go-pfcp/message"

	"github.com/free5gc/openapi/models"
	smf_context "github.com/free5gc/smf/internal/context"
	pfcp_message "github.com/free5gc/smf/internal/pfcp/message"
	"github.com/free5gc/smf/internal/pfcp/pfcptype"
	"github.com/free5gc/smf/pkg/factory"
	"github.com/free5gc/util/idgenerator"
)

func TestULCLMonitoringPathSwitchAttachesAndAccountsAnchorsOnce(t *testing.T) {
	sm := newTIPolicyContext(t)
	installDefault(t, sm)
	sm.SmPolicySuppFeat = "3F"
	sm.SelectedSessionRule().RefUmData = "um1"
	sm.ApplyUsageMonitoring(umDecision("um1", 1000000))

	oldPath := sm.Tunnel.DataPathPool.GetDefaultPath()
	oldAnchor := oldPath.FirstDPNode
	for !oldAnchor.IsAnchorUPF() {
		oldAnchor = oldAnchor.Next()
	}
	oldUrr := monitoringUrr(t, sm)

	newAnchor := smf_context.NewDataPathNode()
	for _, candidate := range smf_context.GetSelf().UserPlaneInformation.UPFs {
		if candidate.UPF.UUID() != oldAnchor.UPF.UUID() {
			newAnchor.UPF = candidate.UPF
			break
		}
	}
	require.NotNil(t, newAnchor.UPF)
	newAnchor.UpLinkTunnel.PDR = &smf_context.PDR{PDRID: 101}
	newAnchor.DownLinkTunnel.PDR = &smf_context.PDR{PDRID: 102}
	newPath := &smf_context.DataPath{Activated: true, FirstDPNode: newAnchor}
	sm.Tunnel.AddDataPath(newPath)

	// The ULCL procedure calls this after activating the path and before PFCP.
	sm.AttachUsageMonitoringToPath(newPath)
	sm.AttachUsageMonitoringToPath(newPath)
	for _, tunnel := range []*smf_context.GTPTunnel{newAnchor.UpLinkTunnel, newAnchor.DownLinkTunnel} {
		require.Len(t, tunnel.PDR.URR, 1)
		require.Equal(t, oldUrr.URRID, tunnel.PDR.URR[0].URRID)
	}

	// Removing the old path releases its monitoring URR. The PFCP remove response
	// supplies the final report; no report is synthesized during the switch.
	sm.PreRemoveDataPath(oldPath)
	require.Equal(t, smf_context.RULE_REMOVE, sm.GetUrrState(oldAnchor.UPF.UUID(), oldUrr.URRID))
	require.Nil(t, sm.BeginUsageMonitoringUpdate())

	identity := smf_context.UsageReportIdentity{UsageReportSequenceNumber: 7, HasUsageReportSequenceNumber: true}
	sm.RecordUsageMonitoringReports([]smf_context.UsageReport{
		{UrrId: oldUrr.URRID, UpfId: oldAnchor.UPF.UUID(), TotalVolume: 32,
			ReportTpye: models.Chf_ConvCharging_TriggerType_FINAL, ReportIdentity: identity},
		{UrrId: oldUrr.URRID, UpfId: oldAnchor.UPF.UUID(), TotalVolume: 32,
			ReportTpye: models.Chf_ConvCharging_TriggerType_FINAL, ReportIdentity: identity},
		{UrrId: oldUrr.URRID, UpfId: newAnchor.UPF.UUID(), TotalVolume: 16,
			ReportIdentity: identity},
	})
	require.Equal(t, []models.Pcf_SMPolCtrl_AccuUsageReport{{RefUmIds: "um1", VolUsage: 48}},
		sm.UsageMonitoringDeleteReports())
}

func TestULCLMonitoringSharesAccessCounterAcrossPSAs(t *testing.T) {
	self := smf_context.GetSelf()
	oldULCL, oldAddr := self.ULCLSupport, self.ExternalAddr
	oldConfig, oldTEIDs := factory.SmfConfig, smf_context.TeidGenerator
	t.Cleanup(func() {
		self.ULCLSupport, self.ExternalAddr = oldULCL, oldAddr
		factory.SmfConfig, smf_context.TeidGenerator = oldConfig, oldTEIDs
	})
	self.ULCLSupport, self.ExternalAddr = true, "127.0.0.1"
	factory.SmfConfig = &testConfig
	smf_context.TeidGenerator = idgenerator.NewGenerator(1, 65535)

	const dnn = "internet"
	newUPNode := func(ip string, interfaces ...models.Nrf_NFMgmt_UPInterfaceType) *smf_context.UPNode {
		nodeID := pfcptype.NodeID{NodeIdType: pfcptype.NodeIdTypeIpv4Address, IP: net.ParseIP(ip).To4()}
		ifaces := make([]*factory.InterfaceUpfInfoItem, 0, len(interfaces))
		for _, iface := range interfaces {
			ifaces = append(ifaces, &factory.InterfaceUpfInfoItem{
				InterfaceType: iface, Endpoints: []string{ip}, NetworkInstances: []string{dnn},
			})
		}
		upf := smf_context.NewUPF(&nodeID, ifaces)
		t.Cleanup(func() {
			upf.CancelAssociation()
			smf_context.RemoveUPFNodeByNodeID(nodeID)
		})
		upf.EstablishAssociation(context.Background())
		return &smf_context.UPNode{NodeID: nodeID, UPF: upf}
	}
	access := newUPNode("192.0.2.241", "N3", "N9")
	psa1 := newUPNode("192.0.2.242", "N9")
	psa2 := newUPNode("192.0.2.243", "N9")

	sm := smf_context.NewSMContext("imsi-208930000002641", 10)
	t.Cleanup(func() { smf_context.RemoveSMContext(sm.Ref) })
	sm.Smf_PDUSess_SmContextCreateData = &models.Smf_PDUSess_SmContextCreateData{Dnn: dnn}
	sm.PDUAddress = net.ParseIP("198.51.100.23").To4()
	sm.SelectedPDUSessionType = 1
	sm.SmPolicySuppFeat = "3F"
	sm.SelectedSessionRuleID = "session"
	sm.SessionRules["session"] = smf_context.NewSessionRule(&models.Pcf_SMPolCtrl_SessionRule{
		SessRuleId: "session", RefUmData: "um1",
		AuthSessAmbr: &models.Ambr{Uplink: "1000 Kbps", Downlink: "1000 Kbps"},
	})

	activatePath := func(psa *smf_context.UPNode, precedence uint32) *smf_context.DataPath {
		path := smf_context.GenerateDataPath(smf_context.UPPath{access, psa})
		path.IsDefaultPath = precedence == 255
		require.NoError(t, path.ActivateTunnelAndPDR(sm, precedence,
			smf_context.PathQoSBinding{QFI: sm.SelectedSessionRule().DefQosQFI}))
		sm.Tunnel.AddDataPath(path)
		return path
	}
	pdrsAt := func(node *smf_context.DataPathNode) []*smf_context.PDR {
		return append(node.UpLinkTunnel.PDRs(), node.DownLinkTunnel.PDRs()...)
	}
	monitoringRefs := func(pdr *smf_context.PDR) []*smf_context.URR {
		var refs []*smf_context.URR
		for _, urr := range pdr.URR {
			if _, ok := sm.MonitoringUmID(urr.URRID); ok {
				refs = append(refs, urr)
			}
		}
		return refs
	}
	oldPath := activatePath(psa1, 255)
	oldPDRs := pdrsAt(oldPath.FirstDPNode)
	for _, pdr := range oldPDRs {
		pdr.State = smf_context.RULE_CREATE
	}
	const threshold = 26_214_400
	sm.ApplyUsageMonitoring(umDecision("um1", threshold))
	newPath := activatePath(psa2, 100)
	sm.AttachUsageMonitoringToPath(newPath)
	sm.AttachUsageMonitoringToPath(newPath)

	refs := monitoringRefs(oldPDRs[0])
	require.Len(t, refs, 1)
	urr := refs[0]
	accessID := access.UPF.UUID()
	require.Same(t, urr, sm.GetUrrRule(accessID, urr.URRID))
	require.True(t, urr.ReportingTrigger.HasVOLTH())
	require.True(t, urr.VolumeThresholdIsTotal)
	require.Equal(t, uint64(threshold), urr.VolumeThreshold)
	for _, path := range []*smf_context.DataPath{oldPath, newPath} {
		for _, pdr := range pdrsAt(path.FirstDPNode) {
			refs := monitoringRefs(pdr)
			require.Len(t, refs, 1, "access PDR %d", pdr.PDRID)
			require.Same(t, urr, refs[0])
		}
		psa := path.FirstDPNode.Next()
		require.Nil(t, sm.GetUrrRule(psa.UPF.UUID(), urr.URRID))
		for _, pdr := range pdrsAt(psa) {
			require.Empty(t, monitoringRefs(pdr), "PSA PDR %d", pdr.PDRID)
		}
	}

	accessIP := oldPath.FirstDPNode.GetNodeIP()
	sm.PFCPContext[accessIP].RemoteSEID = 123
	buildRequest := func(pdrs []*smf_context.PDR) *goPfcpMessage.SessionModificationRequest {
		var urrs []*smf_context.URR
		for _, pdr := range pdrs {
			urrs = append(urrs, pdr.URR...)
		}
		request, err := pfcp_message.BuildSessionModificationRequest(accessIP, accessID, sm,
			pdrs, nil, nil, nil, urrs)
		require.NoError(t, err)
		wire, err := request.Marshal()
		require.NoError(t, err)
		parsed, err := goPfcpMessage.ParseSessionModificationRequest(wire)
		require.NoError(t, err)
		return parsed
	}
	newPDRs := pdrsAt(newPath.FirstDPNode)
	request := buildRequest(append(oldPDRs, newPDRs...))
	require.Len(t, request.CreateURR, 1)
	require.Len(t, request.CreatePDR, len(newPDRs))
	updates := make(map[uint16][]uint32)
	for _, update := range request.UpdatePDR {
		children, err := update.UpdatePDR()
		require.NoError(t, err)
		var id uint16
		var urrIDs []uint32
		for _, child := range children {
			switch child.Type {
			case ie.PDRID:
				id, err = child.PDRID()
			case ie.URRID:
				var urrID uint32
				urrID, err = child.URRID()
				urrIDs = append(urrIDs, urrID)
			}
			require.NoError(t, err)
		}
		updates[id] = urrIDs
	}
	require.Len(t, request.UpdatePDR, len(oldPDRs))
	for _, pdr := range oldPDRs {
		require.Equal(t, []uint32{urr.URRID}, updates[pdr.PDRID])
	}

	sm.PreRemoveDataPath(oldPath)
	request = buildRequest(oldPDRs)
	require.Len(t, request.RemovePDR, len(oldPDRs))
	require.Empty(t, request.RemoveURR)
	sm.PostRemoveDataPath()
	require.Same(t, urr, sm.GetUrrRule(accessID, urr.URRID))
	require.Nil(t, sm.BeginUsageMonitoringUpdate())

	sm.PreRemoveDataPath(newPath)
	require.Len(t, buildRequest(newPDRs).RemoveURR, 1)
	final := smf_context.UsageReport{
		UrrId: urr.URRID, UpfId: accessID, TotalVolume: 32,
		ReportTpye: models.Chf_ConvCharging_TriggerType_FINAL,
		ReportIdentity: smf_context.UsageReportIdentity{
			UsageReportSequenceNumber: 7, HasUsageReportSequenceNumber: true,
		},
	}
	sm.RecordUsageMonitoringReports([]smf_context.UsageReport{final})
	sm.PostRemoveDataPath()
	sm.RecordUsageMonitoringReports([]smf_context.UsageReport{final})
	require.Equal(t, []models.Pcf_SMPolCtrl_AccuUsageReport{{RefUmIds: "um1", VolUsage: 32}},
		sm.UsageMonitoringDeleteReports())
}
