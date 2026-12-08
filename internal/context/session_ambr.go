package context

import (
	"math"
	"strconv"
	"strings"

	"github.com/free5gc/smf/internal/pfcp/pfcptype"
)

// legacySessionAMBRKbps mirrors the old UPF QER conversion for an already
// installed rate. It is only used to recognize an unchanged legacy value that
// cannot be represented exactly on N1 and N2.
func legacySessionAMBRKbps(rate string) (uint64, bool) {
	fields := strings.Fields(rate)
	if len(fields) != 2 {
		return 0, false
	}
	digit, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || digit < 0 || math.IsNaN(digit) || math.IsInf(digit, 0) ||
		digit > float64(^uint64(0)) {
		return 0, false
	}
	value := uint64(digit)
	switch fields[1] {
	case "bps":
		return value / 1000, true
	case "Kbps":
		return value, true
	case "Mbps":
		if value > ^uint64(0)/1000 {
			return 0, false
		}
		return value * 1000, true
	case "Gbps":
		if value > ^uint64(0)/1000000 {
			return 0, false
		}
		return value * 1000000, true
	case "Tbps":
		if value > ^uint64(0)/1000000000 {
			return 0, false
		}
		return value * 1000000000, true
	default:
		return 0, false
	}
}

func unchangedLegacySessionAMBR(c *SMContext, uplink, downlink string) bool {
	ul, ulOK := legacySessionAMBRKbps(uplink)
	dl, dlOK := legacySessionAMBRKbps(downlink)
	if !ulOK || !dlOK || c == nil || c.Tunnel == nil {
		return false
	}
	found := false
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
			if qer == nil || qer.MBR == nil ||
				qer.MBR.ULMBR != ul || qer.MBR.DLMBR != dl {
				return false
			}
			found = true
		}
	}
	return found
}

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
	rates, err := selectedSessionAMBRRates(c)
	if err != nil {
		if unchangedLegacySessionAMBR(c, sessionRule.AuthSessAmbr.Uplink, sessionRule.AuthSessAmbr.Downlink) {
			return false, nil
		}
		return false, err
	}
	ul, dl := uint64(rates.uplink.bps/1000), uint64(rates.downlink.bps/1000)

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
