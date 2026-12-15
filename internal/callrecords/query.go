package callrecords

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Filter selects records.
type Filter struct {
	Number    string
	From, To  time.Time
	Result    string
	Direction string
	Access    string // lte, nr or wifi, on either side
	Carrier   string
	// WithSynthetic includes the built-in test phone's calls.
	WithSynthetic bool
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (f Filter) where(prefix string) (string, []any) {
	var conds []string
	var args []any
	if v := strings.TrimPrefix(strings.TrimSpace(f.Number), "+"); v != "" {
		like := "%" + escapeLike(v) + "%"
		conds = append(conds, `(`+prefix+`from_number LIKE ? OR `+prefix+`to_number LIKE ? OR `+prefix+`forwarded_to LIKE ?)`)
		args = append(args, like, like, like)
	}
	if !f.From.IsZero() {
		conds = append(conds, prefix+`started_at >= ?`)
		args = append(args, f.From.UTC())
	}
	if !f.To.IsZero() {
		conds = append(conds, prefix+`started_at < ?`)
		args = append(args, f.To.UTC())
	}
	for _, c := range []struct{ col, v string }{{"result", f.Result}, {"direction", f.Direction}, {"carrier", f.Carrier}} {
		if c.v != "" {
			conds = append(conds, prefix+c.col+` = ?`)
			args = append(args, c.v)
		}
	}
	if f.Access != "" {
		conds = append(conds, `(FIND_IN_SET(?, `+prefix+`access_from) > 0 OR FIND_IN_SET(?, `+prefix+`access_to) > 0)`)
		args = append(args, f.Access, f.Access)
	}
	if !f.WithSynthetic {
		conds = append(conds, prefix+`synthetic = FALSE`)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// CallRecordList is a page of records.
type CallRecordList struct {
	Records []CallRecord `json:"records"`
	Total   int64        `json:"total" doc:"Records matching the filter"`
	Offset  int          `json:"offset"`
	Limit   int          `json:"limit"`
}

const recordCols = `r.id, r.call_id, r.started_at, r.answered_at, r.ended_at, r.setup_ms, r.duration_s, r.from_number, r.to_number,
 r.direction, r.access_from, r.access_to, r.result, r.sip_code, r.sip_reason, r.forwarded_to, r.voicemail, r.video, r.carrier,
 r.synthetic, r.state,
 (SELECT MAX(t.id) FROM trace_dialogs t WHERE t.dkey = r.call_id),
 (SELECT MIN(c.id) FROM charging_records c WHERE c.call_id = r.call_id)`

type scanner interface{ Scan(dest ...any) error }

func scanRecord(sc scanner) (CallRecord, error) {
	var r CallRecord
	var ans, end sql.NullTime
	var setup, dur, trace, charge sql.NullInt64
	if err := sc.Scan(&r.ID, &r.CallID, &r.StartedAt, &ans, &end, &setup, &dur, &r.From, &r.To, &r.Direction, &r.AccessFrom,
		&r.AccessTo, &r.Result, &r.SIPCode, &r.SIPReason, &r.ForwardedTo, &r.Voicemail, &r.Video, &r.Carrier, &r.Synthetic,
		&r.State, &trace, &charge); err != nil {
		return r, err
	}
	r.StartedAt = r.StartedAt.UTC()
	if ans.Valid {
		t := ans.Time.UTC()
		r.AnsweredAt = &t
	}
	if end.Valid {
		t := end.Time.UTC()
		r.EndedAt = &t
	}
	if setup.Valid {
		r.SetupMS = &setup.Int64
	}
	if dur.Valid {
		r.DurationS = &dur.Int64
	}
	if trace.Valid {
		v := uint64(trace.Int64)
		r.TraceID = &v
	}
	if charge.Valid {
		v := uint64(charge.Int64)
		r.ChargingID = &v
	}
	return r, nil
}

// List returns a page of the records matching f, newest first.
func (s *Service) List(ctx context.Context, f Filter, offset, limit int) (*CallRecordList, error) {
	where, args := f.where("r.")
	p := &CallRecordList{Records: []CallRecord{}, Offset: offset, Limit: limit}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM call_records r`+where, args...).Scan(&p.Total); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+recordCols+` FROM call_records r`+where+
		` ORDER BY r.started_at DESC, r.id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		p.Records = append(p.Records, r)
	}
	return p, rows.Err()
}

// Get returns one record.
func (s *Service) Get(ctx context.Context, id uint64) (*CallRecord, error) {
	r, err := scanRecord(s.db.QueryRowContext(ctx, `SELECT `+recordCols+` FROM call_records r WHERE r.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// CSVHeader is the export's first line.
var CSVHeader = []string{"id", "call_id", "started_at", "answered_at", "ended_at", "setup_ms", "duration_s", "from", "to",
	"direction", "access_from", "access_to", "result", "sip_code", "sip_reason", "forwarded_to", "voicemail", "video",
	"carrier", "state", "in_trace", "charged"}

// numericCols are the export's number columns, which may start with "-".
var numericCols = map[int]bool{0: true, 5: true, 6: true, 13: true}

// CSVRow is a record as an export line. Times are RFC 3339 UTC with
// milliseconds; a cell a spreadsheet would read as a formula is quoted
// with a leading apostrophe.
func CSVRow(r CallRecord) []string {
	tm := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format("2006-01-02T15:04:05.000Z")
	}
	n := func(v *int64) string {
		if v == nil {
			return ""
		}
		return strconv.FormatInt(*v, 10)
	}
	b := func(v bool) string { return strconv.FormatBool(v) }
	st := r.StartedAt
	row := []string{strconv.FormatUint(r.ID, 10), r.CallID, tm(&st), tm(r.AnsweredAt), tm(r.EndedAt), n(r.SetupMS), n(r.DurationS),
		r.From, r.To, r.Direction, r.AccessFrom, r.AccessTo, r.Result, strconv.Itoa(r.SIPCode), r.SIPReason, r.ForwardedTo,
		b(r.Voicemail), b(r.Video), r.Carrier, r.State, b(r.TraceID != nil), b(r.ChargingID != nil)}
	for i := range row {
		row[i] = defuse(row[i], i)
	}
	return row
}

func defuse(v string, col int) string {
	if v == "" || numericCols[col] {
		return v
	}
	switch v[0] {
	case '=', '@', '\t', '\r':
		return "'" + v
	case '+', '-':
		if _, err := strconv.ParseInt(v[1:], 10, 64); err != nil {
			return "'" + v
		}
	}
	return v
}

// ExportCSV writes the records matching f, newest first, at most limit.
func (s *Service) ExportCSV(ctx context.Context, f Filter, limit int, w io.Writer) (int, error) {
	where, args := f.where("r.")
	rows, err := s.db.QueryContext(ctx, `SELECT `+recordCols+` FROM call_records r`+where+
		` ORDER BY r.started_at DESC, r.id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	cw := csv.NewWriter(w)
	if err := cw.Write(CSVHeader); err != nil {
		return 0, err
	}
	n := 0
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return n, err
		}
		if err := cw.Write(CSVRow(r)); err != nil {
			return n, err
		}
		n++
		if n%500 == 0 {
			cw.Flush()
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return n, err
	}
	return n, rows.Err()
}

// CallUsage is the usage report of a period.
type CallUsage struct {
	Totals        CallUsageTotals       `json:"totals"`
	PerDay        []CallDayUsage        `json:"per_day" doc:"One entry per day (UTC) of the period, including days without calls"`
	PerSubscriber []CallSubscriberUsage `json:"per_subscriber" doc:"The busiest 200 numbers"`
	TopCallers    []CallSubscriberUsage `json:"top_callers" doc:"The ten numbers that placed the most calls"`
	PSTN          []CallCarrierUsage    `json:"pstn" doc:"PSTN calls and minutes per carrier"`
}

// CallUsageTotals add up the period.
type CallUsageTotals struct {
	Calls     int64 `json:"calls"`
	Answered  int64 `json:"answered"`
	Seconds   int64 `json:"seconds" doc:"Talk time of the answered calls"`
	Video     int64 `json:"video" doc:"Answered calls with video"`
	Forwarded int64 `json:"forwarded"`
	Voicemail int64 `json:"voicemail"`
}

// CallDayUsage is a day's calls.
type CallDayUsage struct {
	Day      string `json:"day" doc:"YYYY-MM-DD, UTC"`
	Calls    int64  `json:"calls"`
	Answered int64  `json:"answered"`
	Seconds  int64  `json:"seconds"`
}

// CallSubscriberUsage is one number's calls: placed (outgoing) and received.
type CallSubscriberUsage struct {
	Number     string `json:"number"`
	Outgoing   int64  `json:"outgoing" doc:"Calls placed"`
	Incoming   int64  `json:"incoming" doc:"Calls received (dialled to the number)"`
	Answered   int64  `json:"answered" doc:"Answered calls, either way"`
	SecondsOut int64  `json:"seconds_out"`
	SecondsIn  int64  `json:"seconds_in"`
}

// CallCarrierUsage is a carrier's PSTN traffic.
type CallCarrierUsage struct {
	Carrier  string `json:"carrier" doc:"The carrier, empty for PSTN calls whose carrier is not known"`
	Out      int64  `json:"out" doc:"Calls to the PSTN"`
	In       int64  `json:"in" doc:"Calls from the PSTN"`
	Answered int64  `json:"answered"`
	Seconds  int64  `json:"seconds" doc:"Talk time of the answered calls"`
}

// CallUsage reports the calls started in [from, to) (the test phone's calls
// left out).
func (s *Service) Usage(ctx context.Context, from, to time.Time) (*CallUsage, error) {
	f := Filter{From: from, To: to}
	where, args := f.where("")
	u := &CallUsage{PerDay: []CallDayUsage{}, PerSubscriber: []CallSubscriberUsage{}, TopCallers: []CallSubscriberUsage{}, PSTN: []CallCarrierUsage{}}
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), IFNULL(SUM(result='answered'),0), IFNULL(SUM(IFNULL(duration_s,0)),0),
		IFNULL(SUM(video AND result='answered'),0), IFNULL(SUM(forwarded_to<>''),0), IFNULL(SUM(voicemail),0) FROM call_records`+where, args...).
		Scan(&u.Totals.Calls, &u.Totals.Answered, &u.Totals.Seconds, &u.Totals.Video, &u.Totals.Forwarded, &u.Totals.Voicemail)
	if err != nil {
		return nil, err
	}

	days := map[string]*CallDayUsage{}
	rows, err := s.db.QueryContext(ctx, `SELECT DATE(started_at), COUNT(*), IFNULL(SUM(result='answered'),0), IFNULL(SUM(IFNULL(duration_s,0)),0)
		FROM call_records`+where+` GROUP BY DATE(started_at) ORDER BY 1`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var d time.Time
		var x CallDayUsage
		if err := rows.Scan(&d, &x.Calls, &x.Answered, &x.Seconds); err != nil {
			rows.Close()
			return nil, err
		}
		x.Day = d.Format("2006-01-02")
		days[x.Day] = &x
	}
	rows.Close()
	// Every day of the period, so the chart has no gaps.
	if !from.IsZero() && !to.IsZero() && to.Sub(from) <= 400*24*time.Hour {
		for d := from.UTC().Truncate(24 * time.Hour); d.Before(to.UTC()); d = d.AddDate(0, 0, 1) {
			k := d.Format("2006-01-02")
			if x, ok := days[k]; ok {
				u.PerDay = append(u.PerDay, *x)
			} else {
				u.PerDay = append(u.PerDay, CallDayUsage{Day: k})
			}
		}
	} else {
		for k := range days {
			u.PerDay = append(u.PerDay, *days[k])
		}
		sortDays(u.PerDay)
	}

	// Per number: who placed the call (not a PSTN or PBX caller) and who
	// was dialled (not a PSTN or PBX number).
	perSub := `SELECT n, SUM(oc), SUM(ic), SUM(ans), SUM(so), SUM(si) FROM (
		SELECT from_number n, 1 oc, 0 ic, (result='answered') ans, IFNULL(duration_s,0) so, 0 si FROM call_records` + where +
		andIn(where, `from_number <> '' AND direction IN ('onnet','pstn_out','pbx_out','service')`) + `
		UNION ALL
		SELECT to_number, 0, 1, (result='answered'), 0, IFNULL(duration_s,0) FROM call_records` + where +
		andIn(where, `to_number <> '' AND direction IN ('onnet','pstn_in')`) + `
	) t GROUP BY n ORDER BY SUM(so)+SUM(si) DESC, SUM(oc)+SUM(ic) DESC LIMIT 200`
	rows, err = s.db.QueryContext(ctx, perSub, append(append([]any{}, args...), args...)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var x CallSubscriberUsage
		if err := rows.Scan(&x.Number, &x.Outgoing, &x.Incoming, &x.Answered, &x.SecondsOut, &x.SecondsIn); err != nil {
			rows.Close()
			return nil, err
		}
		u.PerSubscriber = append(u.PerSubscriber, x)
	}
	rows.Close()

	rows, err = s.db.QueryContext(ctx, `SELECT from_number, COUNT(*), 0, IFNULL(SUM(result='answered'),0), IFNULL(SUM(IFNULL(duration_s,0)),0), 0
		FROM call_records`+where+andIn(where, `from_number <> '' AND direction IN ('onnet','pstn_out','pbx_out','service')`)+
		` GROUP BY from_number ORDER BY COUNT(*) DESC, SUM(IFNULL(duration_s,0)) DESC LIMIT 10`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var x CallSubscriberUsage
		if err := rows.Scan(&x.Number, &x.Outgoing, &x.Incoming, &x.Answered, &x.SecondsOut, &x.SecondsIn); err != nil {
			rows.Close()
			return nil, err
		}
		u.TopCallers = append(u.TopCallers, x)
	}
	rows.Close()

	rows, err = s.db.QueryContext(ctx, `SELECT carrier, IFNULL(SUM(direction='pstn_out'),0), IFNULL(SUM(direction='pstn_in'),0),
		IFNULL(SUM(result='answered'),0), IFNULL(SUM(IFNULL(duration_s,0)),0) FROM call_records`+where+
		andIn(where, `direction IN ('pstn_out','pstn_in')`)+` GROUP BY carrier ORDER BY SUM(IFNULL(duration_s,0)) DESC`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var x CallCarrierUsage
		if err := rows.Scan(&x.Carrier, &x.Out, &x.In, &x.Answered, &x.Seconds); err != nil {
			rows.Close()
			return nil, err
		}
		u.PSTN = append(u.PSTN, x)
	}
	rows.Close()
	return u, nil
}

// andIn appends a condition to a WHERE clause (which may be empty).
func andIn(where, cond string) string {
	if where == "" {
		return " WHERE " + cond
	}
	return " AND " + cond
}

func sortDays(d []CallDayUsage) {
	for i := 1; i < len(d); i++ {
		for j := i; j > 0 && d[j].Day < d[j-1].Day; j-- {
			d[j], d[j-1] = d[j-1], d[j]
		}
	}
}

// ParseTime reads a filter time: RFC 3339, or a date (UTC midnight).
func ParseTime(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t, nil
	}
	return time.Time{}, InputError{fmt.Sprintf("%q is not a time (RFC 3339, or YYYY-MM-DD)", v)}
}

// AccessCalls counts calls of a period.
type AccessCalls struct {
	Calls    int `json:"calls" doc:"Calls started in the period"`
	Answered int `json:"answered"`
	// Failed are calls that ended unreachable or failed: not busy, no
	// answer, cancelled or declined (the user's choices).
	Failed int `json:"failed"`
}

// AccessUsage is the calls since a time, in all and split by the access
// of either side of the call. A call between two accesses counts under
// both, so the three never add up to All.
type AccessUsage struct {
	Since time.Time   `json:"since"`
	All   AccessCalls `json:"all"`
	LTE   AccessCalls `json:"lte"`
	NR    AccessCalls `json:"nr"`
	WiFi  AccessCalls `json:"wifi"`
}

// AccessUsageSince counts the calls that started at or after since, not
// the built-in test phone's.
func (s *Service) AccessUsageSince(ctx context.Context, since time.Time) (*AccessUsage, error) {
	u := &AccessUsage{Since: since.UTC()}
	for _, x := range []struct {
		access string
		dst    *AccessCalls
	}{{"", &u.All}, {"lte", &u.LTE}, {"nr", &u.NR}, {"wifi", &u.WiFi}} {
		where, args := Filter{From: since, Access: x.access}.where("")
		err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), IFNULL(SUM(result='answered'),0),
			IFNULL(SUM(result IN ('unreachable','failed')),0) FROM call_records`+where, args...).
			Scan(&x.dst.Calls, &x.dst.Answered, &x.dst.Failed)
		if err != nil {
			return nil, err
		}
	}
	return u, nil
}
