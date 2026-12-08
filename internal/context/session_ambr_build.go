package context

import (
	"fmt"
	"strconv"
	"strings"

	nasie "github.com/free5gc/nas/ie"
	"github.com/free5gc/nas/message"
	ngapie "github.com/free5gc/ngap/ie"
	"github.com/free5gc/openapi/models"
)

const ngapSessionAMBRMaxBps int64 = 4000000000000

type sessionAMBRRate struct {
	bps   int64
	unit  nasie.BitRateType
	value uint16
}

type sessionAMBRRates struct {
	uplink   sessionAMBRRate
	downlink sessionAMBRRate
}

func selectedSessionAMBRRates(smContext *SMContext) (sessionAMBRRates, error) {
	if smContext == nil {
		return sessionAMBRRates{}, fmt.Errorf("SM context is nil")
	}

	sessionRule := smContext.SelectedSessionRule()
	if sessionRule == nil || sessionRule.Pcf_SMPolCtrl_SessionRule == nil {
		return sessionAMBRRates{}, fmt.Errorf("selected session rule is missing")
	}
	if sessionRule.AuthSessAmbr == nil {
		return sessionAMBRRates{}, fmt.Errorf("selected session rule Session-AMBR is missing")
	}

	return sessionAMBRRatesFor(sessionRule.AuthSessAmbr)
}

func sessionAMBRRatesFor(ambr *models.Ambr) (sessionAMBRRates, error) {
	if ambr == nil {
		return sessionAMBRRates{}, fmt.Errorf("Session-AMBR is missing")
	}

	uplink, err := parseSessionAMBRRate("uplink", ambr.Uplink)
	if err != nil {
		return sessionAMBRRates{}, err
	}
	downlink, err := parseSessionAMBRRate("downlink", ambr.Downlink)
	if err != nil {
		return sessionAMBRRates{}, err
	}
	return sessionAMBRRates{uplink: uplink, downlink: downlink}, nil
}

func validateSessionAMBR(ambr *models.Ambr) error {
	_, err := sessionAMBRRatesFor(ambr)
	return err
}

var sessionAMBRUnits = [...]string{"bps", "Kbps", "Mbps", "Gbps", "Tbps"}

func parseSessionAMBRRate(direction, rate string) (sessionAMBRRate, error) {
	bps, err := parseSessionAMBRBps(rate)
	if err != nil {
		return sessionAMBRRate{}, fmt.Errorf("invalid %s Session-AMBR %q", direction, rate)
	}
	if bps > ngapSessionAMBRMaxBps {
		return sessionAMBRRate{}, fmt.Errorf("%s Session-AMBR %q cannot be represented on N1, N2 and N4", direction, rate)
	}
	if bps == 0 {
		// The NAS library has always encoded zero as a zero value with the
		// 1 Kbps unit. Keep that accepted establishment behavior.
		return sessionAMBRRate{unit: nasie.Rate_1Kbps}, nil
	}
	// TS 24.501 table 9.11.4.14.1 encodes a 16-bit multiple of a bitrate unit.
	for group, scale := 3, int64(1e12); group >= 0; group, scale = group-1, scale/1000 {
		for shift := 0; shift <= 4; shift++ {
			step := scale << (2 * shift)
			if bps%step == 0 && bps/step <= 65535 {
				return sessionAMBRRate{bps, nasie.BitRateType(1 + 5*group + shift), uint16(bps / step)}, nil
			}
		}
	}
	return sessionAMBRRate{}, fmt.Errorf("%s Session-AMBR %q cannot be represented on N1, N2 and N4", direction, rate)
}

func parseSessionAMBRBps(rate string) (int64, error) {
	fields := strings.Fields(rate)
	if len(fields) != 2 {
		return 0, fmt.Errorf("invalid bitrate")
	}
	number, unit := fields[0], fields[1]
	whole, frac, dot := strings.Cut(number, ".")
	if whole == "" || (dot && frac == "") || strings.Trim(whole+frac, "0123456789") != "" {
		return 0, fmt.Errorf("invalid bitrate")
	}
	frac = strings.TrimRight(frac, "0")
	for magnitude, name := range sessionAMBRUnits {
		if name != unit || len(frac) > 3*magnitude {
			continue
		}
		bps, err := strconv.ParseInt(whole+frac+strings.Repeat("0", 3*magnitude-len(frac)), 10, 64)
		if err != nil {
			return 0, err
		}
		return bps, nil
	}
	return 0, fmt.Errorf("unknown bitrate unit")
}

// BuildSessionAMBRModificationCommand builds the network-requested NAS
// PDU SESSION MODIFICATION COMMAND with only the Session-AMBR IE.
func BuildSessionAMBRModificationCommand(smContext *SMContext) ([]byte, error) {
	rates, err := selectedSessionAMBRRates(smContext)
	if err != nil {
		return nil, err
	}
	if smContext.PDUSessionID < 1 || smContext.PDUSessionID > 15 {
		return nil, fmt.Errorf("PDU session ID %d is out of range", smContext.PDUSessionID)
	}

	sessionAMBR := &nasie.SessAMBR{
		UnitUplink: rates.uplink.unit, ValueUplink: rates.uplink.value,
		UnitDownlink: rates.downlink.unit, ValueDownlink: rates.downlink.value,
	}

	command := &message.PDUSessModCmd{
		PDUSessId: uint8(smContext.PDUSessionID),
		PTI:       0,
		SessAMBR:  sessionAMBR,
	}
	return command.MarshalBinary()
}

// BuildSessionAMBRResourceModifyRequestTransfer builds the NGAP PDU Session
// Resource Modify Request Transfer with only the aggregate maximum bitrate IE.
func BuildSessionAMBRResourceModifyRequestTransfer(smContext *SMContext) ([]byte, error) {
	rates, err := selectedSessionAMBRRates(smContext)
	if err != nil {
		return nil, err
	}

	transfer := ngapie.PDUSessionResourceModifyRequestTransfer{
		ProtocolIEs: &ngapie.ProtocolIEContainerPDUSessionResourceModifyRequestTransferIEs{
			List: []ngapie.PDUSessionResourceModifyRequestTransferIEs{{
				PDUSessionAggregateMaximumBitRate: &ngapie.PDUSessionAggregateMaximumBitRate{
					PDUSessionAggregateMaximumBitRateDL: &ngapie.BitRate{Value: rates.downlink.bps},
					PDUSessionAggregateMaximumBitRateUL: &ngapie.BitRate{Value: rates.uplink.bps},
				},
			}},
		},
	}
	buf, err := ngapie.MarshalBinary(&transfer)
	if err != nil {
		return nil, fmt.Errorf("encode Session-AMBR resource modify request transfer: %w", err)
	}
	return buf, nil
}
