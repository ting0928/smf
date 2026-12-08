package context

// AttachUsageMonitoringToPath binds the current session monitoring policy to a newly
// activated ULCL path. Call it after path activation and before sending PFCP rules.
func (c *SMContext) AttachUsageMonitoringToPath(path *DataPath) {
	if c == nil || !c.UmcSupported() {
		return
	}

	c.monitoringMu.Lock()
	defer c.monitoringMu.Unlock()

	um := c.UsageMonitoring
	if um == nil {
		return
	}
	sessionRule := c.SelectedSessionRule()
	if sessionRule == nil || sessionRule.Pcf_SMPolCtrl_SessionRule == nil || sessionRule.RefUmData == "" {
		return
	}
	umID := sessionRule.RefUmData
	umData := um.UmDecs[umID]
	if umData == nil || umData.VolumeThreshold <= 0 {
		return
	}
	urrID, ok := um.urrIDs[umID]
	if !ok {
		return
	}

	c.bindUsageMonitoringToPath(path, umID, urrID, uint64(umData.VolumeThreshold))
}
