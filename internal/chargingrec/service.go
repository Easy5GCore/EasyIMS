package chargingrec

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Agent is what the collector needs from easyims-agent.
type Agent interface {
	ChargingRecords(ctx context.Context, req agentapi.ChargingRecordsRequest) (*agentapi.ChargingRecordsResponse, error)
}

// SiteInfo returns the deployed charging mode ("" when charging is off)
// and easyims-chfgw's Diameter identity.
type SiteInfo func(ctx context.Context) (mode, gateway string)

// settingName is the retention settings' app_settings row.
const settingName = "charging.records"

// Settings is how long records are kept.
type ChargingRecordSettings struct {
	RetentionDays int `json:"retention_days" minimum:"1" maximum:"3650" doc:"Records older than this are deleted"`
	MaxRecords    int `json:"max_records" minimum:"1000" maximum:"5000000" doc:"The oldest records are deleted beyond this count"`
}

// DefaultSettings keep 90 days, at most a million records.
var DefaultSettings = ChargingRecordSettings{RetentionDays: 90, MaxRecords: 1000000}

// InputError is a request the caller can fix.
type InputError struct{ Msg string }

func (e InputError) Error() string { return e.Msg }

// Validate checks the limits.
func (st ChargingRecordSettings) Validate() error {
	if st.RetentionDays < 1 || st.RetentionDays > 3650 {
		return InputError{"retention_days must be between 1 and 3,650"}
	}
	if st.MaxRecords < 1000 || st.MaxRecords > 5000000 {
		return InputError{"max_records must be between 1,000 and 5,000,000"}
	}
	return nil
}

// Service stores charging records: it collects the producers' spools
// through easyims-agent, merges and stores their lines, answers queries
// and prunes by the retention settings.
type Service struct {
	db    *sql.DB
	agent Agent
	site  SiteInfo
	log   *slog.Logger

	// Interval between collections (default 15 s).
	Interval time.Duration

	collecting sync.Mutex // one collection at a time
	mu         sync.Mutex
	status     ChargingRecordCollector
	kick       chan struct{}
}

// ChargingRecordCollector is the collector's latest state.
type ChargingRecordCollector struct {
	LastRun *time.Time `json:"last_run,omitempty" required:"false" doc:"When the spools were last collected"`
	Stored  int64      `json:"stored" doc:"Lines stored since easyims-api started"`
	Bad     int64      `json:"bad" doc:"Lines that could not be read (skipped) since easyims-api started"`
	// Errors are the sources whose spool could not be collected last time.
	Errors []string `json:"errors"`
}

// New returns the service.
func New(db *sql.DB, agent Agent, site SiteInfo, log *slog.Logger) *Service {
	return &Service{db: db, agent: agent, site: site, log: log, Interval: 15 * time.Second,
		kick: make(chan struct{}, 1), status: ChargingRecordCollector{Errors: []string{}}}
}

// Status returns the collector's state.
func (s *Service) Status() ChargingRecordCollector {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	st.Errors = append([]string{}, st.Errors...)
	return st
}

// Run collects every Interval and prunes hourly until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	lastPrune := time.Time{}
	for {
		s.Collect(ctx)
		if time.Since(lastPrune) > time.Hour {
			s.Prune(ctx)
			lastPrune = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kick:
		}
	}
}

// Kick asks for a collection now.
func (s *Service) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Sources in the order collected.
var collectOrder = []string{SourceSCSCF, SourceSMSC, SourceCHFGW}

// Collect takes every spool once.
func (s *Service) Collect(ctx context.Context) {
	s.collecting.Lock()
	defer s.collecting.Unlock()
	var errs []string
	for _, src := range collectOrder {
		if err := s.collect(ctx, src); err != nil {
			errs = append(errs, src+": "+err.Error())
		}
	}
	now := time.Now().UTC()
	s.mu.Lock()
	if len(errs) > 0 && !equalStrings(errs, s.status.Errors) {
		s.log.Warn("charging records: collecting failed", "errors", strings.Join(errs, "; "))
	}
	s.status.LastRun = &now
	s.status.Errors = append([]string{}, errs...)
	s.mu.Unlock()
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// collect takes one spool: pages of lines, stored, then acknowledged.
func (s *Service) collect(ctx context.Context, src string) error {
	mode, gateway := s.siteInfo(ctx)
	off := int64(0)
	for {
		page, err := s.agent.ChargingRecords(ctx, agentapi.ChargingRecordsRequest{Source: src, Offset: off})
		if err != nil {
			return err
		}
		if page.Data != "" {
			lines, bad := ParseLines(page.Data, src)
			if bad > 0 {
				s.log.Warn("charging records: unreadable lines skipped", "source", src, "count", bad)
			}
			if err := s.Store(ctx, lines, mode, gateway); err != nil {
				return err
			}
			s.mu.Lock()
			s.status.Stored += int64(len(lines))
			s.status.Bad += int64(bad)
			s.mu.Unlock()
		}
		if page.EOF {
			if off == 0 && page.Data == "" {
				return nil // nothing was taken
			}
			break
		}
		if page.Next <= off {
			return errors.New("the spool did not advance")
		}
		off = page.Next
	}
	_, err := s.agent.ChargingRecords(ctx, agentapi.ChargingRecordsRequest{Source: src, Ack: true})
	return err
}

func (s *Service) siteInfo(ctx context.Context) (string, string) {
	if s.site == nil {
		return "", ""
	}
	return s.site(ctx)
}

// ParseLines reads a spool's lines; a line that isn't a valid record of
// that source is counted and skipped.
func ParseLines(data, src string) (out []Line, bad int) {
	sc := bufio.NewScanner(strings.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), MaxLineBytes*2)
	for sc.Scan() {
		b := sc.Bytes()
		if len(strings.TrimSpace(string(b))) == 0 {
			continue
		}
		var l Line
		if err := json.Unmarshal(b, &l); err != nil || l.Validate() != nil || l.Src != src {
			bad++
			continue
		}
		out = append(out, l)
	}
	if sc.Err() != nil {
		bad++
	}
	return out, bad
}

// Store merges lines into their records. Storing a line again changes
// nothing.
func (s *Service) Store(ctx context.Context, lines []Line, mode, gateway string) error {
	for _, l := range lines {
		if err := s.storeOne(ctx, l, mode, gateway); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) storeOne(ctx context.Context, l Line, mode, gateway string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	key := l.Key()
	all := map[string]Line{}
	var raw string
	var oldMode string
	err = tx.QueryRowContext(ctx, `SELECT src_lines, mode FROM charging_records WHERE rkey = ? FOR UPDATE`, key).Scan(&raw, &oldMode)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	default:
		_ = json.Unmarshal([]byte(raw), &all)
		if oldMode != "" {
			mode = oldMode // the mode in force when it was first stored
		}
	}
	all[l.Src] = l
	r := Merge(all, mode, gateway)
	b, _ := json.Marshal(all)
	_, err = tx.ExecContext(ctx, `INSERT INTO charging_records
 (rkey, kind, mode, direction, subscriber, other_party, started_at, answered_at, ended_at, duration_s,
  requested, granted, used, result, policy, rc_initial, rc_update, rc_final, ccr_count, ro_peer, chf_root,
  chf_resource, reason, session_id, call_id, sources, src_lines)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON DUPLICATE KEY UPDATE kind=VALUES(kind), mode=VALUES(mode), direction=VALUES(direction),
  subscriber=VALUES(subscriber), other_party=VALUES(other_party), started_at=VALUES(started_at),
  answered_at=VALUES(answered_at), ended_at=VALUES(ended_at), duration_s=VALUES(duration_s),
  requested=VALUES(requested), granted=VALUES(granted), used=VALUES(used), result=VALUES(result),
  policy=VALUES(policy), rc_initial=VALUES(rc_initial), rc_update=VALUES(rc_update), rc_final=VALUES(rc_final),
  ccr_count=VALUES(ccr_count), ro_peer=VALUES(ro_peer), chf_root=VALUES(chf_root),
  chf_resource=VALUES(chf_resource), reason=VALUES(reason), session_id=VALUES(session_id),
  call_id=VALUES(call_id), sources=VALUES(sources), src_lines=VALUES(src_lines), received_at=CURRENT_TIMESTAMP(3)`,
		key, r.Kind, r.Mode, clip(r.Direction, 8), clip(r.Subscriber, 255), clip(r.OtherParty, 255), r.StartedAt,
		r.AnsweredAt, r.EndedAt, r.DurationS, nonNeg(r.Requested), nonNeg(r.Granted), nonNeg(r.Used),
		clip(r.Result, 24), clip(r.Policy, 24), r.RCInitial, r.RCUpdate, r.RCFinal, max(r.CCRs, 0), clip(r.Peer, 255),
		clip(r.CHF, 512), clip(r.Resource, 255), clip(r.Reason, 512), clip(r.SessionID, 512), clip(r.CallID, 512),
		strings.Join(r.Sources, ","), string(b))
	if err != nil {
		return err
	}
	return tx.Commit()
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// Cut on a rune boundary.
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

func nonNeg(v int64) int64 { return max(v, 0) }

// Filter selects records.
type Filter struct {
	// Subscriber matches the subscriber or the other party (contains).
	Subscriber string
	From, To   time.Time
	Mode       string
	Result     string
	Kind       string
}

func (f Filter) where() (string, []any) {
	var conds []string
	var args []any
	if v := strings.TrimSpace(f.Subscriber); v != "" {
		like := "%" + escapeLike(v) + "%"
		conds = append(conds, `(subscriber LIKE ? OR other_party LIKE ?)`)
		args = append(args, like, like)
	}
	if !f.From.IsZero() {
		conds = append(conds, `started_at >= ?`)
		args = append(args, f.From.UTC())
	}
	if !f.To.IsZero() {
		conds = append(conds, `started_at < ?`)
		args = append(args, f.To.UTC())
	}
	for _, c := range []struct{ col, v string }{{"mode", f.Mode}, {"result", f.Result}, {"kind", f.Kind}} {
		if c.v != "" {
			conds = append(conds, c.col+` = ?`)
			args = append(args, c.v)
		}
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

const recordCols = `id, kind, mode, direction, subscriber, other_party, started_at, answered_at, ended_at, duration_s,
 requested, granted, used, result, policy, rc_initial, rc_update, rc_final, ccr_count, ro_peer, chf_root,
 chf_resource, reason, session_id, call_id, sources`

type scanner interface{ Scan(dest ...any) error }

func scanRecord(sc scanner) (ChargingRecord, error) {
	var r ChargingRecord
	var ans, end sql.NullTime
	var dur sql.NullInt64
	var sources string
	err := sc.Scan(&r.ID, &r.Kind, &r.Mode, &r.Direction, &r.Subscriber, &r.OtherParty, &r.StartedAt, &ans, &end, &dur,
		&r.Requested, &r.Granted, &r.Used, &r.Result, &r.Policy, &r.RCInitial, &r.RCUpdate, &r.RCFinal, &r.CCRs,
		&r.Peer, &r.CHF, &r.Resource, &r.Reason, &r.SessionID, &r.CallID, &sources)
	if err != nil {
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
	if dur.Valid {
		d := dur.Int64
		r.DurationS = &d
	}
	r.Units = "seconds"
	if r.Kind == KindSMS {
		r.Units = "messages"
	}
	r.Sources = []string{}
	if sources != "" {
		r.Sources = strings.Split(sources, ",")
	}
	return r, nil
}

// Page is one page of records, newest first.
type ChargingRecordList struct {
	Records []ChargingRecord `json:"records"`
	Total   int64            `json:"total" doc:"Records matching the filter"`
	Offset  int              `json:"offset"`
	Limit   int              `json:"limit"`
}

// List returns a page of records matching f, newest first.
func (s *Service) List(ctx context.Context, f Filter, offset, limit int) (*ChargingRecordList, error) {
	where, args := f.where()
	p := &ChargingRecordList{Records: []ChargingRecord{}, Offset: offset, Limit: limit}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM charging_records`+where, args...).Scan(&p.Total); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+recordCols+` FROM charging_records`+where+
		` ORDER BY started_at DESC, id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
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

// CSVHeader is the export's first line.
var CSVHeader = []string{"id", "kind", "mode", "direction", "subscriber", "other_party", "started_at", "answered_at",
	"ended_at", "duration_s", "units", "requested", "granted", "used", "result", "policy", "rc_initial", "rc_update",
	"rc_final", "ccrs", "peer", "chf", "resource", "reason", "session_id", "call_id", "sources"}

// ExportCSV writes the records matching f, newest first, at most limit.
func (s *Service) ExportCSV(ctx context.Context, f Filter, limit int, w io.Writer) (int, error) {
	where, args := f.where()
	rows, err := s.db.QueryContext(ctx, `SELECT `+recordCols+` FROM charging_records`+where+
		` ORDER BY started_at DESC, id DESC LIMIT ?`, append(args, limit)...)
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

// CSVRow is a record as an export line. Times are RFC 3339 UTC with
// milliseconds; a cell a spreadsheet would read as a formula is quoted
// with a leading apostrophe.
func CSVRow(r ChargingRecord) []string {
	tm := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format("2006-01-02T15:04:05.000Z")
	}
	dur := ""
	if r.DurationS != nil {
		dur = strconv.FormatInt(*r.DurationS, 10)
	}
	itoa := strconv.Itoa
	i64 := func(v int64) string { return strconv.FormatInt(v, 10) }
	row := []string{i64(int64(r.ID)), r.Kind, r.Mode, r.Direction, r.Subscriber, r.OtherParty, tm(&r.StartedAt),
		tm(r.AnsweredAt), tm(r.EndedAt), dur, r.Units, i64(r.Requested), i64(r.Granted), i64(r.Used), r.Result, r.Policy,
		itoa(r.RCInitial), itoa(r.RCUpdate), itoa(r.RCFinal), itoa(r.CCRs), r.Peer, r.CHF, r.Resource, r.Reason,
		r.SessionID, r.CallID, strings.Join(r.Sources, " ")}
	for i := range row {
		row[i] = defuse(row[i], i)
	}
	return row
}

// numericCols are the export's number columns, which may start with "-".
var numericCols = map[int]bool{0: true, 9: true, 11: true, 12: true, 13: true, 16: true, 17: true, 18: true, 19: true}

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

// Settings returns the retention settings.
func (s *Service) Settings(ctx context.Context) (ChargingRecordSettings, error) {
	st := DefaultSettings
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, settingName).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(raw, &st)
}

// SaveSettings validates and stores the retention settings, and prunes
// by them at once.
func (s *Service) SaveSettings(ctx context.Context, st ChargingRecordSettings) error {
	if err := st.Validate(); err != nil {
		return err
	}
	b, _ := json.Marshal(st)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`,
		settingName, string(b)); err != nil {
		return err
	}
	go s.Prune(context.WithoutCancel(ctx))
	return nil
}

// Prune deletes records beyond the retention settings.
func (s *Service) Prune(ctx context.Context) int64 {
	st, err := s.Settings(ctx)
	if err != nil {
		return 0
	}
	var deleted int64
	del := func(q string, args ...any) {
		for range 1000 {
			res, err := s.db.ExecContext(ctx, q, args...)
			if err != nil {
				s.log.Warn("charging records: pruning", "err", err)
				return
			}
			n, _ := res.RowsAffected()
			deleted += n
			if n < 5000 {
				return
			}
		}
	}
	cut := time.Now().UTC().Add(-time.Duration(st.RetentionDays) * 24 * time.Hour)
	del(`DELETE FROM charging_records WHERE started_at < ? ORDER BY started_at LIMIT 5000`, cut)
	var edge time.Time
	var edgeID uint64
	err = s.db.QueryRowContext(ctx, `SELECT started_at, id FROM charging_records ORDER BY started_at DESC, id DESC LIMIT 1 OFFSET ?`,
		st.MaxRecords).Scan(&edge, &edgeID)
	if err == nil {
		del(`DELETE FROM charging_records WHERE started_at < ? OR (started_at = ? AND id <= ?) ORDER BY started_at LIMIT 5000`,
			edge, edge, edgeID)
	}
	if deleted > 0 {
		s.log.Info("charging records: pruned", "deleted", deleted, "retention_days", st.RetentionDays, "max_records", st.MaxRecords)
	}
	return deleted
}

// Clear deletes every record.
func (s *Service) Clear(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM charging_records`)
	return err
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
