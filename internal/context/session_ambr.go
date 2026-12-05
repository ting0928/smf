package context

import (
	"fmt"

	"github.com/free5gc/smf/internal/pfcp/pfcptype"
	"github.com/free5gc/smf/internal/util"
)

// ApplySessionAmbr enforces on the UPFs the authorized Session-AMBR of the selected session rule,
// e.g. after the PCF changed it (TS 29.512 clause 4.2.6.3, TS 23.502 clause 4.3.3.2): the MBR of
// the Session-AMBR QER of each UPF of the PDU session is updated, to be sent in an Update QER of
// the next PFCP Session Modification Request (TS 29.244 clause 7.5.4.5). It reports whether the
// Session-AMBR changed.
func (c *SMContext) ApplySessionAmbr() (bool, error) {
	sessionRule := c.SelectedSessionRule()
	if sessionRule == nil || sessionRule.Pcf_SMPolCtrl_SessionRule == nil || sessionRule.AuthSessAmbr == nil {
		return false, nil
	}
	ul, err := util.BitRateTokbps(sessionRule.AuthSessAmbr.Uplink)
	if err != nil {
		return false, fmt.Errorf("session-AMBR uplink %q: %w", sessionRule.AuthSessAmbr.Uplink, err)
	}
	dl, err := util.BitRateTokbps(sessionRule.AuthSessAmbr.Downlink)
	if err != nil {
		return false, fmt.Errorf("session-AMBR downlink %q: %w", sessionRule.AuthSessAmbr.Downlink, err)
	}

	changed := false
	updated := make(map[*QER]bool)
	for _, dataPath := range c.Tunnel.DataPathPool {
		if dataPath == nil || !dataPath.Activated {
			continue
		}
		for node := dataPath.FirstDPNode; node != nil; node = node.Next() {
			qerID, ok := c.AMBRQerMap[node.UPF.GetUUID()]
			if !ok {
				continue
			}
			qer := node.UPF.GetQERById(qerID)
			if qer == nil || updated[qer] {
				continue
			}
			updated[qer] = true
			if qer.MBR != nil && qer.MBR.ULMBR == ul && qer.MBR.DLMBR == dl {
				continue
			}
			qer.MBR = &pfcptype.MBR{ULMBR: ul, DLMBR: dl}
			if qer.State == RULE_CREATE {
				// Installed on the UPF: modified with an Update QER. A QER not installed yet is
				// created with the new MBR.
				qer.State = RULE_UPDATE
			}
			changed = true
			c.Log.Infof("Session-AMBR QER[%d] on UPF[%s] updated: UL %s DL %s",
				qer.QERID, node.UPF.UUID(), sessionRule.AuthSessAmbr.Uplink, sessionRule.AuthSessAmbr.Downlink)
		}
	}
	return changed, nil
}
