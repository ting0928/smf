package context_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/free5gc/openapi/models"
	smf_context "github.com/free5gc/smf/internal/context"
)

// monitoringUrr returns the monitoring URR installed for the session, failing if there is none.
func monitoringUrr(t *testing.T, sm *smf_context.SMContext) *smf_context.URR {
	t.Helper()
	pdrs, _ := monitoringUrrs(t, sm)
	for _, urrs := range pdrs {
		if len(urrs) > 0 {
			return urrs[0]
		}
	}
	t.Fatal("no monitoring URR installed")
	return nil
}

func TestAccuUsageReports(t *testing.T) {
	newMonitoredContext := func(t *testing.T) (*smf_context.SMContext, *smf_context.URR) {
		sm := newTIPolicyContext(t)
		installDefault(t, sm)
		sm.SmPolicySuppFeat = "3F"
		sm.SelectedSessionRule().RefUmData = "um1"
		sm.ApplyUsageMonitoring(umDecision("um1", 1000000))
		return sm, monitoringUrr(t, sm)
	}

	t.Run("monitoring URR is not taken for a charging URR", func(t *testing.T) {
		_, urr := newMonitoredContext(t)
		require.False(t, smf_context.IsChargingRelatedUrr(urr))
	})

	t.Run("usage of the monitoring URRs is added up per umId", func(t *testing.T) {
		sm, urr := newMonitoredContext(t)
		reports := []smf_context.UsageReport{
			{UrrId: urr.URRID, UpfId: "upf-a", TotalVolume: 1000, UplinkVolume: 100, DownlinkVolume: 900},
			{UrrId: urr.URRID + 1000, TotalVolume: 5555}, // not a monitoring URR
			{UrrId: urr.URRID, UpfId: "upf-b", TotalVolume: 500, UplinkVolume: 200, DownlinkVolume: 300},
		}
		require.Equal(t, []models.Pcf_SMPolCtrl_AccuUsageReport{{
			RefUmIds: "um1", VolUsage: 1500, VolUsageUplink: 300, VolUsageDownlink: 1200,
		}}, sm.AccuUsageReports(reports))
	})

	t.Run("no report without monitoring URR usage", func(t *testing.T) {
		sm, urr := newMonitoredContext(t)
		require.Empty(t, sm.AccuUsageReports([]smf_context.UsageReport{{UrrId: urr.URRID + 1000, TotalVolume: 1}}))
	})

	t.Run("new threshold in the response continues the monitoring", func(t *testing.T) {
		sm, urr := newMonitoredContext(t)
		sm.ApplyUsageReportResponse([]string{"um1"}, umDecision("um1", 400000))
		require.Len(t, sm.AccuUsageReports([]smf_context.UsageReport{{UrrId: urr.URRID, TotalVolume: 1}}), 1)
	})

	t.Run("no threshold in the response stops the monitoring", func(t *testing.T) {
		for name, decision := range map[string]*models.Pcf_SMPolCtrl_SmPolicyDecision{
			"no decision":      nil,
			"empty decision":   {},
			"other umId":       umDecision("um2", 400000),
			"no volume thresh": umDecision("um1", 0),
		} {
			t.Run(name, func(t *testing.T) {
				sm, urr := newMonitoredContext(t)
				sm.ApplyUsageReportResponse([]string{"um1"}, decision)
				require.Empty(t, sm.AccuUsageReports([]smf_context.UsageReport{{UrrId: urr.URRID, TotalVolume: 1}}))
			})
		}
	})
}
