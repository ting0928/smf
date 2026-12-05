package message

import (
	"fmt"

	"github.com/wmnsk/go-pfcp/ie"

	"github.com/free5gc/smf/internal/context"
)

// newUpdateQERIE builds the Update QER IE of a QER whose MBR changed, such as the Session-AMBR QER
// (TS 29.244 clause 7.5.4.5): the QER ID and the new MBR. The QFI, gate status and GBR are not
// changed by this update.
func newUpdateQERIE(qer *context.QER) (*ie.IE, error) {
	mbr := qer.MBR
	if mbr == nil {
		return nil, fmt.Errorf("update QER %d without MBR", qer.QERID)
	}
	if mbr.ULMBR > maxPFCPBitrate || mbr.DLMBR > maxPFCPBitrate {
		return nil, fmt.Errorf("MBR exceeds 40 bits: UL=%d DL=%d", mbr.ULMBR, mbr.DLMBR)
	}
	return ie.NewUpdateQER(ie.NewQERID(qer.QERID), ie.NewMBR(mbr.ULMBR, mbr.DLMBR)), nil
}
