package context_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/free5gc/openapi/models"
	smf_context "github.com/free5gc/smf/internal/context"
)

func umDecision(umID string, threshold int64) *models.Pcf_SMPolCtrl_SmPolicyDecision {
	return &models.Pcf_SMPolCtrl_SmPolicyDecision{
		UmDecs: map[string]*models.Pcf_SMPolCtrl_UsageMonitoringData{
			umID: {UmId: umID, VolumeThreshold: threshold},
		},
	}
}

func umTimeDecision(umID string, threshold int32) *models.Pcf_SMPolCtrl_SmPolicyDecision {
	return &models.Pcf_SMPolCtrl_SmPolicyDecision{
		UmDecs: map[string]*models.Pcf_SMPolCtrl_UsageMonitoringData{
			umID: {UmId: umID, TimeThreshold: threshold},
		},
	}
}

// monitoringUrrs returns, for each anchor PDR of the activated data paths, the monitoring URRs
// attached to it, and whether at least one anchor PDR was seen.
func monitoringUrrs(t *testing.T, sm *smf_context.SMContext) (map[*smf_context.PDR][]*smf_context.URR, bool) {
	t.Helper()
	result := make(map[*smf_context.PDR][]*smf_context.URR)
	seen := false
	for _, dp := range sm.Tunnel.DataPathPool {
		if !dp.Activated {
			continue
		}
		for node := dp.FirstDPNode; node != nil; node = node.Next() {
			if !node.IsAnchorUPF() {
				for _, tunnel := range []*smf_context.GTPTunnel{node.UpLinkTunnel, node.DownLinkTunnel} {
					for _, urr := range tunnel.PDR.URR {
						_, isMonitoring := sm.MonitoringUmID(urr.URRID)
						require.False(t, isMonitoring, "monitoring URR on a non-anchor UPF")
					}
				}
				continue
			}
			for _, tunnel := range []*smf_context.GTPTunnel{node.UpLinkTunnel, node.DownLinkTunnel} {
				seen = true
				result[tunnel.PDR] = nil
				for _, urr := range tunnel.PDR.URR {
					if _, ok := sm.MonitoringUmID(urr.URRID); ok {
						result[tunnel.PDR] = append(result[tunnel.PDR], urr)
					}
				}
			}
		}
	}
	return result, seen
}

func TestApplyUsageMonitoring(t *testing.T) {
	newContext := func(t *testing.T, suppFeat, refUmData string) *smf_context.SMContext {
		sm := newTIPolicyContext(t)
		installDefault(t, sm)
		sm.SmPolicySuppFeat = suppFeat
		sm.SelectedSessionRule().RefUmData = refUmData
		return sm
	}

	t.Run("installs one total volume threshold URR on every anchor PDR", func(t *testing.T) {
		sm := newContext(t, "3F", "um1")
		sm.ApplyUsageMonitoring(umDecision("um1", 1000000))

		pdrs, seen := monitoringUrrs(t, sm)
		require.True(t, seen)
		var urrID uint32
		for pdr, urrs := range pdrs {
			require.Len(t, urrs, 1, "PDR %d", pdr.PDRID)
			urr := urrs[0]
			if urrID == 0 {
				urrID = urr.URRID
			}
			require.Equal(t, urrID, urr.URRID, "one URR shared by all PDRs of the session")
			require.True(t, urr.ReportingTrigger.HasVOLTH())
			require.Equal(t, uint64(1000000), urr.VolumeThreshold)
			require.True(t, urr.VolumeThresholdIsTotal)
			require.Nil(t, sm.ChargingInfo[urr.URRID], "monitoring URR must not be a charging URR")
			umID, _ := sm.MonitoringUmID(urr.URRID)
			require.Equal(t, "um1", umID)
		}

		// Applying the same decision again attaches nothing more.
		sm.ApplyUsageMonitoring(umDecision("um1", 1000000))
		pdrs, _ = monitoringUrrs(t, sm)
		for _, urrs := range pdrs {
			require.Len(t, urrs, 1)
		}
	})

	t.Run("new threshold updates the installed URR", func(t *testing.T) {
		sm := newContext(t, "3F", "um1")
		sm.ApplyUsageMonitoring(umDecision("um1", 1000000))
		pdrs, _ := monitoringUrrs(t, sm)
		var urr *smf_context.URR
		for _, urrs := range pdrs {
			urr = urrs[0]
		}
		require.NotNil(t, urr)
		upfIDs := map[string]bool{}
		for _, dp := range sm.Tunnel.DataPathPool {
			for node := dp.FirstDPNode; node != nil; node = node.Next() {
				if node.IsAnchorUPF() {
					upfIDs[node.UPF.UUID()] = true
				}
			}
		}
		for upfID := range upfIDs {
			// As after the PFCP session establishment.
			sm.SetUrrState(upfID, urr.URRID, smf_context.RULE_CREATE)
		}

		sm.ApplyUsageMonitoring(umDecision("um1", 500000))
		require.Equal(t, uint64(500000), urr.VolumeThreshold)
		for upfID := range upfIDs {
			require.Equal(t, smf_context.RULE_UPDATE, sm.GetUrrState(upfID, urr.URRID))
		}
	})

	t.Run("UMC not negotiated", func(t *testing.T) {
		sm := newContext(t, "2F", "um1")
		sm.ApplyUsageMonitoring(umDecision("um1", 1000000))
		pdrs, _ := monitoringUrrs(t, sm)
		for _, urrs := range pdrs {
			require.Empty(t, urrs)
		}
	})

	t.Run("session rule without refUmData", func(t *testing.T) {
		sm := newContext(t, "3F", "")
		sm.ApplyUsageMonitoring(umDecision("um1", 1000000))
		pdrs, _ := monitoringUrrs(t, sm)
		for _, urrs := range pdrs {
			require.Empty(t, urrs)
		}
	})

	t.Run("no volume threshold", func(t *testing.T) {
		sm := newContext(t, "3F", "um1")
		sm.ApplyUsageMonitoring(umDecision("um1", 0))
		pdrs, _ := monitoringUrrs(t, sm)
		for _, urrs := range pdrs {
			require.Empty(t, urrs)
		}
	})
	t.Run("time threshold unsupported by gtp5g", func(t *testing.T) {
		sm := newContext(t, "3F", "um1")
		sm.ApplyUsageMonitoring(umTimeDecision("um1", 60))
		pdrs, _ := monitoringUrrs(t, sm)
		for _, urrs := range pdrs {
			require.Empty(t, urrs)
		}
	})

}
