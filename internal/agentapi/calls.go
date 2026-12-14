package agentapi

import (
	"context"
	"net/http"
)

// Call records (ADR-0036): the S-CSCF's accounting tables (acc and
// missed_calls in its database) are read by the agent, which alone has
// access to that database, and handed to the API in pages.

// GatewayCDRSpool is the PSTN gateway's internal CDR file (Asterisk
// cdr_custom). It is taken over like the charging spools: see
// ChargingRecords, source "pstncdr".
const GatewayCDRSpool = "/var/log/asterisk/cdr-custom/easyims-cdr.csv"

// CallAccountingRequest asks for the accounting rows after two cursors
// (the highest ids already read from each table). Prune* deletes rows at
// or below that id that are older than PruneDays (0 deletes nothing).
type CallAccountingRequest struct {
	AccAfter    int64 `json:"acc_after"`
	MissedAfter int64 `json:"missed_after"`
	Limit       int   `json:"limit"`
	PruneAcc    int64 `json:"prune_acc,omitempty"`
	PruneMissed int64 `json:"prune_missed,omitempty"`
	PruneDays   int   `json:"prune_days,omitempty"`
}

// AccountingRow is one row of acc or missed_calls. Times are Unix
// seconds. The user parts and the extras are what the S-CSCF's db_extra
// wrote (see kamailio_scscf.cfg, the db_extra comment).
type AccountingRow struct {
	ID        int64  `json:"id"`
	Method    string `json:"method"`
	CallID    string `json:"callid"`
	FromTag   string `json:"from_tag"`
	ToTag     string `json:"to_tag"`
	SIPCode   string `json:"sip_code"`
	SIPReason string `json:"sip_reason"`
	Time      int64  `json:"time"`
	SrcUser   string `json:"src_user"`
	DstUser   string `json:"dst_user"`
	StartTS   string `json:"start_ts"`
	PaniA     string `json:"pani_a"`
	PaniB     string `json:"pani_b"`
	VideoO    string `json:"video_o"`
	VideoA    string `json:"video_a"`
	Hist      string `json:"hist"`
	Dir       string `json:"dir"`
}

// CallAccountingResponse is the rows after the cursors, oldest first, and
// the cursors to ask for next. More says a page was full.
type CallAccountingResponse struct {
	Acc        []AccountingRow `json:"acc"`
	Missed     []AccountingRow `json:"missed"`
	NextAcc    int64           `json:"next_acc"`
	NextMissed int64           `json:"next_missed"`
	More       bool            `json:"more"`
}

// CallAccounting reads (and optionally prunes) the S-CSCF's accounting.
func (c *Client) CallAccounting(ctx context.Context, req CallAccountingRequest) (*CallAccountingResponse, error) {
	var out CallAccountingResponse
	return &out, c.do(ctx, http.MethodPost, "/v1/calls/accounting", req, &out)
}
