package context_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	smf_context "github.com/free5gc/smf/internal/context"
)

// sessionAmbrQERs returns the Session-AMBR QER of each UPF of the activated data paths.
func sessionAmbrQERs(t *testing.T, sm *smf_context.SMContext) []*smf_context.QER {
	t.Helper()
	seen := make(map[*smf_context.QER]bool)
	var qers []*smf_context.QER
	for _, dp := range sm.Tunnel.DataPathPool {
		if !dp.Activated {
			continue
		}
		for node := dp.FirstDPNode; node != nil; node = node.Next() {
			qerID, ok := sm.AMBRQerMap[node.UPF.GetUUID()]
			require.True(t, ok, "no Session-AMBR QER on UPF %s", node.UPF.UUID())
			qer := node.UPF.GetQERById(qerID)
			require.NotNil(t, qer)
			if !seen[qer] {
				seen[qer] = true
				qers = append(qers, qer)
			}
		}
	}
	require.NotEmpty(t, qers)
	return qers
}

func TestApplySessionAmbr(t *testing.T) {
	sm := newTIPolicyContext(t) // session rule with a 1000 Kbps Session-AMBR
	installDefault(t, sm)
	qers := sessionAmbrQERs(t, sm)
	for _, qer := range qers {
		require.Equal(t, uint64(1000), qer.MBR.ULMBR)
		require.Equal(t, uint64(1000), qer.MBR.DLMBR)
	}

	t.Run("unchanged Session-AMBR", func(t *testing.T) {
		changed, err := sm.ApplySessionAmbr()
		require.NoError(t, err)
		require.False(t, changed)
	})

	t.Run("QER not installed yet gets the new MBR", func(t *testing.T) {
		sm.SelectedSessionRule().AuthSessAmbr.Uplink = "5 Mbps"
		sm.SelectedSessionRule().AuthSessAmbr.Downlink = "10 Mbps"
		changed, err := sm.ApplySessionAmbr()
		require.NoError(t, err)
		require.True(t, changed)
		for _, qer := range qers {
			require.Equal(t, uint64(5000), qer.MBR.ULMBR)
			require.Equal(t, uint64(10000), qer.MBR.DLMBR)
			require.Equal(t, smf_context.RULE_INITIAL, qer.State, "created with the new MBR")
		}
	})

	t.Run("installed QER is updated", func(t *testing.T) {
		for _, qer := range qers {
			qer.State = smf_context.RULE_CREATE // as after the PFCP session establishment
		}
		sm.SelectedSessionRule().AuthSessAmbr.Uplink = "1 Mbps"
		sm.SelectedSessionRule().AuthSessAmbr.Downlink = "1 Mbps"
		changed, err := sm.ApplySessionAmbr()
		require.NoError(t, err)
		require.True(t, changed)
		for _, qer := range qers {
			require.Equal(t, uint64(1000), qer.MBR.ULMBR)
			require.Equal(t, uint64(1000), qer.MBR.DLMBR)
			require.Equal(t, smf_context.RULE_UPDATE, qer.State)
		}
	})

	t.Run("invalid Session-AMBR", func(t *testing.T) {
		sm.SelectedSessionRule().AuthSessAmbr.Downlink = "fast"
		_, err := sm.ApplySessionAmbr()
		require.Error(t, err)
	})
}

func TestApplySessionAmbrUsesExactFractionalRatesForFreshAndModifiedPaths(t *testing.T) {
	sm := newTIPolicyContext(t)
	sm.SelectedSessionRule().AuthSessAmbr.Uplink = "0.125 Mbps"
	sm.SelectedSessionRule().AuthSessAmbr.Downlink = "1.5 Mbps"
	installDefault(t, sm)
	qers := sessionAmbrQERs(t, sm)
	for _, qer := range qers {
		require.Equal(t, uint64(125), qer.MBR.ULMBR)
		require.Equal(t, uint64(1500), qer.MBR.DLMBR)
	}

	sm.SelectedSessionRule().AuthSessAmbr.Uplink = "1.5 Mbps"
	sm.SelectedSessionRule().AuthSessAmbr.Downlink = "0.125 Mbps"
	changed, err := sm.ApplySessionAmbr()
	require.NoError(t, err)
	require.True(t, changed)
	for _, qer := range qers {
		require.Equal(t, uint64(1500), qer.MBR.ULMBR)
		require.Equal(t, uint64(125), qer.MBR.DLMBR)
	}
}

func TestApplySessionAmbrIgnoresUnchangedLegacyUnrepresentableRate(t *testing.T) {
	sm := newTIPolicyContext(t)
	sm.SelectedSessionRule().AuthSessAmbr.Uplink = "125 Kbps"
	sm.SelectedSessionRule().AuthSessAmbr.Downlink = "125 Kbps"
	installDefault(t, sm)
	sm.SelectedSessionRule().AuthSessAmbr.Uplink = "125001 bps"
	sm.SelectedSessionRule().AuthSessAmbr.Downlink = "125001 bps"

	changed, err := sm.ApplySessionAmbr()
	require.NoError(t, err)
	require.False(t, changed)
}
