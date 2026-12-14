package agentapi

import (
	"context"
	"net/http"
)

// Charging-record spools (ADR-0031, amendment "Charging records"): each
// producer appends one JSON line per charged call leg or SMS to a file of
// its own, in its own state directory; easyims-agent hands them to the
// API, which stores them.
const (
	// SCSCFRecordSpool is written by the S-CSCF (ims_charging's
	// record_file and the script's ro_record()).
	SCSCFRecordSpool = "/var/lib/kamailio_scscf/charging-records.jsonl"
	// SMSCRecordSpool is written by the SMSC (ro.records_file).
	SMSCRecordSpool = "/var/lib/vectorcore-smsc/charging-records.jsonl"
	// CHFGWRecordSpool is written by easyims-chfgw (state.records).
	CHFGWRecordSpool = "/var/lib/easyims-chfgw/records.jsonl"
)

// ChargingSpools are the spools by source; the agent reads no other file
// for this request.
var ChargingSpools = map[string]string{
	"scscf": SCSCFRecordSpool,
	"smsc":  SMSCRecordSpool,
	"chfgw": CHFGWRecordSpool,
	// The PSTN gateway's CDR file (call records, ADR-0036).
	"pstncdr": GatewayCDRSpool,
}

// ChargingRecordsRequest takes a page of a spool's records, or
// acknowledges them. Offset 0 takes the spool over (it is moved aside, and
// its producer starts a new one) unless records taken earlier were not
// acknowledged: those are handed over again. Ack removes the records taken
// once they are stored.
type ChargingRecordsRequest struct {
	Source string `json:"source"`
	Offset int64  `json:"offset"`
	Ack    bool   `json:"ack,omitempty"`
}

// ChargingRecordsResponse is a page of whole lines.
type ChargingRecordsResponse struct {
	Data string `json:"data"`
	Next int64  `json:"next"`
	EOF  bool   `json:"eof"`
}

// ChargingRecords takes or acknowledges a page of a record spool.
func (c *Client) ChargingRecords(ctx context.Context, req ChargingRecordsRequest) (*ChargingRecordsResponse, error) {
	var out ChargingRecordsResponse
	return &out, c.do(ctx, http.MethodPost, "/v1/charging/records", req, &out)
}
