package agent

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// scscfDB is the S-CSCF's database, which holds acc and missed_calls.
const scscfDB = "scscf"

// accountingSelect is the row as JSON, in hex so the batch output's
// escaping cannot touch it. Only the call methods are read.
const accountingSelect = "SELECT HEX(JSON_OBJECT('id',id,'method',method,'callid',callid,'from_tag',from_tag," +
	"'to_tag',to_tag,'sip_code',sip_code,'sip_reason',sip_reason,'time',UNIX_TIMESTAMP(`time`)," +
	"'src_user',src_user,'dst_user',dst_user,'start_ts',start_ts,'pani_a',pani_a,'pani_b',pani_b," +
	"'video_o',video_o,'video_a',video_a,'hist',hist,'dir',dir)) FROM `%s` WHERE id > %d AND method IN ('INVITE','BYE') ORDER BY id LIMIT %d;\n"

func (s *Server) handleCallAccounting(w http.ResponseWriter, r *http.Request) {
	var req agentapi.CallAccountingRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if req.Limit < 1 || req.Limit > 5000 {
		req.Limit = 2000
	}
	if req.AccAfter < 0 || req.MissedAfter < 0 || req.PruneAcc < 0 || req.PruneMissed < 0 || req.PruneDays < 0 {
		writeErr(w, http.StatusUnprocessableEntity, "bad_request", fmt.Errorf("negative cursor"))
		return
	}
	res, err := readAccounting(r.Context(), req)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "accounting", err)
		return
	}
	writeJSON(w, res)
}

func readAccounting(ctx context.Context, req agentapi.CallAccountingRequest) (*agentapi.CallAccountingResponse, error) {
	res := &agentapi.CallAccountingResponse{Acc: []agentapi.AccountingRow{}, Missed: []agentapi.AccountingRow{}}
	for _, t := range []struct {
		table string
		after int64
		rows  *[]agentapi.AccountingRow
		next  *int64
		prune int64
	}{{"acc", req.AccAfter, &res.Acc, &res.NextAcc, req.PruneAcc}, {"missed_calls", req.MissedAfter, &res.Missed, &res.NextMissed, req.PruneMissed}} {
		if t.prune > 0 && req.PruneDays > 0 {
			if _, err := mariadb(ctx, scscfDB, fmt.Sprintf(
				"DELETE FROM `%s` WHERE id <= %d AND `time` < NOW() - INTERVAL %d DAY LIMIT 20000;\n", t.table, t.prune, req.PruneDays)); err != nil {
				return nil, err
			}
		}
		// The tip first: rows written meanwhile are read next time.
		tipOut, err := mariadb(ctx, scscfDB, fmt.Sprintf("SELECT IFNULL(MAX(id),0) FROM `%s`;\n", t.table))
		if err != nil {
			return nil, err
		}
		tip, _ := strconv.ParseInt(strings.TrimSpace(tipOut), 10, 64)
		out, err := mariadb(ctx, scscfDB, fmt.Sprintf(accountingSelect, t.table, t.after, req.Limit))
		if err != nil {
			return nil, err
		}
		next := t.after
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			raw, err := hex.DecodeString(line)
			if err != nil {
				return nil, fmt.Errorf("%s: unreadable row", t.table)
			}
			var row agentapi.AccountingRow
			if err := json.Unmarshal(raw, &row); err != nil {
				return nil, fmt.Errorf("%s: unreadable row: %w", t.table, err)
			}
			*t.rows = append(*t.rows, row)
			next = max(next, row.ID)
		}
		if len(*t.rows) >= req.Limit {
			res.More = true
		} else {
			next = max(next, tip)
		}
		*t.next = next
	}
	return res, nil
}
