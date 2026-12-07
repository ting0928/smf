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

	t.Run("pending reports are idempotent and commit once", func(t *testing.T) {
		sm, urr := newMonitoredContext(t)
		identity := smf_context.UsageReportIdentity{
			UsageReportSequenceNumber: 4, HasUsageReportSequenceNumber: true,
		}
		report := smf_context.UsageReport{
			UrrId: urr.URRID, UpfId: "upf-a", TotalVolume: 100,
			UplinkVolume: 40, DownlinkVolume: 60, ReportIdentity: identity,
		}
		next := report
		next.TotalVolume, next.UplinkVolume, next.DownlinkVolume = 50, 20, 30
		next.ReportIdentity.UsageReportSequenceNumber = 5
		sm.RecordUsageMonitoringReports([]smf_context.UsageReport{
			report, report, next, {UrrId: urr.URRID + 1000, TotalVolume: 900},
		})
		update := sm.BeginUsageMonitoringUpdate()
		require.NotNil(t, update)
		require.Equal(t, []models.Pcf_SMPolCtrl_AccuUsageReport{{
			RefUmIds: "um1", VolUsage: 150, VolUsageUplink: 60, VolUsageDownlink: 90,
		}}, update.AccuUsageReports)
		report.ReportTpye = models.Chf_ConvCharging_TriggerType_FINAL
		sm.RecordUsageMonitoringReports([]smf_context.UsageReport{report})
		sm.FinishUsageMonitoringUpdate(update, smf_context.UsageMonitoringUpdateAccepted)
		require.Empty(t, sm.UsageMonitoringDeleteReports())
	})

	t.Run("explicit threshold rejection stays in the delete payload", func(t *testing.T) {
		sm, urr := newMonitoredContext(t)
		sm.RecordUsageMonitoringReports([]smf_context.UsageReport{
			{UrrId: urr.URRID, UpfId: "upf-a", TotalVolume: 250,
				ReportIdentity: smf_context.UsageReportIdentity{
					UsageReportSequenceNumber: 31, HasUsageReportSequenceNumber: true,
				}},
		})
		update := sm.BeginUsageMonitoringUpdate()
		require.NotNil(t, update)
		sm.FinishUsageMonitoringUpdate(update, smf_context.UsageMonitoringUpdateRejected)
		require.Equal(t, []models.Pcf_SMPolCtrl_AccuUsageReport{{
			RefUmIds: "um1", VolUsage: 250,
		}}, sm.SmPolicyDeleteData().AccuUsageReports)
		sm.CompleteUsageMonitoringDelete()
	})
	t.Run("unknown threshold delivery is excluded from the delete payload", func(t *testing.T) {
		sm, urr := newMonitoredContext(t)
		sm.RecordUsageMonitoringReports([]smf_context.UsageReport{
			{UrrId: urr.URRID, UpfId: "upf-a", TotalVolume: 250,
				ReportIdentity: smf_context.UsageReportIdentity{
					UsageReportSequenceNumber: 23, HasUsageReportSequenceNumber: true,
				}},
		})
		update := sm.BeginUsageMonitoringUpdate()
		require.NotNil(t, update)
		sm.FinishUsageMonitoringUpdate(update, smf_context.UsageMonitoringUpdateUnknown)
		sm.RecordUsageMonitoringReports([]smf_context.UsageReport{
			{UrrId: urr.URRID, UpfId: "upf-a", TotalVolume: 30,
				ReportIdentity: smf_context.UsageReportIdentity{
					UsageReportSequenceNumber: 24, HasUsageReportSequenceNumber: true,
				}},
		})
		want := []models.Pcf_SMPolCtrl_AccuUsageReport{{
			RefUmIds: "um1", VolUsage: 30,
		}}
		require.Equal(t, want, sm.SmPolicyDeleteData().AccuUsageReports)
		require.Equal(t, want, sm.SmPolicyDeleteData().AccuUsageReports)
		sm.CompleteUsageMonitoringDelete()
		require.Empty(t, sm.SmPolicyDeleteData().AccuUsageReports)
	})

	t.Run("delete waits for an acknowledged threshold update", func(t *testing.T) {
		sm, urr := newMonitoredContext(t)
		sm.RecordUsageMonitoringReports([]smf_context.UsageReport{
			{UrrId: urr.URRID, UpfId: "upf-a", TotalVolume: 300,
				ReportIdentity: smf_context.UsageReportIdentity{
					UsageReportSequenceNumber: 29, HasUsageReportSequenceNumber: true,
				}},
		})
		update := sm.BeginUsageMonitoringUpdate()
		require.NotNil(t, update)
		reports := make(chan []models.Pcf_SMPolCtrl_AccuUsageReport, 1)
		started := make(chan struct{})
		go func() {
			close(started)
			reports <- sm.UsageMonitoringDeleteReports()
		}()
		<-started
		select {
		case <-reports:
			t.Fatal("policy deletion did not wait for the in-flight threshold update")
		default:
		}
		sm.FinishUsageMonitoringUpdate(update, smf_context.UsageMonitoringUpdateAccepted)
		require.Empty(t, <-reports)
	})

	t.Run("terminal reports stay in policy delete during threshold delivery", func(t *testing.T) {
		sm, urr := newMonitoredContext(t)
		sm.RecordUsageMonitoringReports([]smf_context.UsageReport{
			{UrrId: urr.URRID, UpfId: "upf-a", TotalVolume: 300,
				ReportIdentity: smf_context.UsageReportIdentity{
					UsageReportSequenceNumber: 29, HasUsageReportSequenceNumber: true,
				}},
		})
		update := sm.BeginUsageMonitoringUpdate()
		require.NotNil(t, update)
		require.Equal(t, int64(300), update.AccuUsageReports[0].VolUsage)

		sm.RecordUsageMonitoringReports([]smf_context.UsageReport{
			{UrrId: urr.URRID, UpfId: "upf-a", TotalVolume: 40,
				ReportTpye: models.Chf_ConvCharging_TriggerType_FINAL,
				ReportIdentity: smf_context.UsageReportIdentity{
					UsageReportSequenceNumber: 30, HasUsageReportSequenceNumber: true,
				}},
			{UrrId: urr.URRID, UpfId: "upf-b", TotalVolume: 60,
				ReportTpye: models.Chf_ConvCharging_TriggerType_FINAL,
				ReportIdentity: smf_context.UsageReportIdentity{
					UsageReportSequenceNumber: 31, HasUsageReportSequenceNumber: true,
				}},
		})

		reports := make(chan []models.Pcf_SMPolCtrl_AccuUsageReport, 1)
		go func() {
			reports <- sm.UsageMonitoringDeleteReports()
		}()
		sm.FinishUsageMonitoringUpdate(update, smf_context.UsageMonitoringUpdateAccepted)
		require.Equal(t, []models.Pcf_SMPolCtrl_AccuUsageReport{{
			RefUmIds: "um1", VolUsage: 100,
		}}, <-reports)
		require.Nil(t, sm.BeginUsageMonitoringUpdate())
	})
}
