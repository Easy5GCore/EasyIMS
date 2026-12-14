package callrecords

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Agent is what the correlator needs from easyims-agent.
type Agent interface {
	CallAccounting(ctx context.Context, req agentapi.CallAccountingRequest) (*agentapi.CallAccountingResponse, error)
	ChargingRecords(ctx context.Context, req agentapi.ChargingRecordsRequest) (*agentapi.ChargingRecordsResponse, error)
}

const (
	settingName = "calls.records"
	cursorName  = "calls.cursor"
	// gatewaySource is the agent's name for the gateway's CDR file.
	gatewaySource = "pstncdr"
	// accRetainDays is how long the S-CSCF's own accounting rows are kept
	// after they were read (the records are the durable copy).
	accRetainDays = 7
	// matchWindow is how far back unmatched PSTN calls are looked at again.
	matchWindow = 24 * time.Hour
)

// CallRecordSettings is how long records are kept.
type CallRecordSettings struct {
	RetentionDays int `json:"retention_days" minimum:"1" maximum:"3650" doc:"Call records older than this are deleted (default 365)"`
}

// DefaultSettings keep a year.
var DefaultSettings = CallRecordSettings{RetentionDays: 365}

// InputError is a request the caller can fix.
type InputError struct{ Msg string }

func (e InputError) Error() string { return e.Msg }

// Validate checks the limits.
func (st CallRecordSettings) Validate() error {
	if st.RetentionDays < 1 || st.RetentionDays > 3650 {
		return InputError{"retention_days must be between 1 and 3,650"}
	}
	return nil
}

// CollectorStatus is the correlator's state.
type CollectorStatus struct {
	LastRun *time.Time `json:"last_run,omitempty" required:"false" doc:"When the accounting was last collected"`
	Stored  int64      `json:"stored" doc:"Accounting rows stored since easyims-api started"`
	Errors  []string   `json:"errors" doc:"Why the last collection failed, empty when it did not"`
}

// Service builds call records.
type Service struct {
	db    *sql.DB
	agent Agent
	log   *slog.Logger

	// Interval between collections (default 20 s).
	Interval time.Duration
	// Synthetic says a number belongs to the built-in test phone, whose
	// calls are left out of usage reports (nil: none does).
	Synthetic func(ctx context.Context, number string) bool

	collecting sync.Mutex
	mu         sync.Mutex
	status     CollectorStatus
	kick       chan struct{}
	lastPrune  time.Time
}

// New returns the service.
func New(db *sql.DB, agent Agent, log *slog.Logger) *Service {
	return &Service{db: db, agent: agent, log: log, Interval: 20 * time.Second,
		kick: make(chan struct{}, 1), status: CollectorStatus{Errors: []string{}}}
}

// CollectorStatus returns the correlator's state.
func (s *Service) Status() CollectorStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	st.Errors = append([]string{}, st.Errors...)
	return st
}

// Run collects every Interval until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	for {
		s.Collect(ctx)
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

type cursors struct {
	Acc    int64 `json:"acc"`
	Missed int64 `json:"missed"`
}

func (s *Service) loadCursors(ctx context.Context) (cursors, error) {
	var c cursors
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, cursorName).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(raw, &c)
}

func (s *Service) saveCursors(ctx context.Context, c cursors) error {
	b, _ := json.Marshal(c)
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`,
		cursorName, string(b))
	return err
}

// Collect reads the accounting and the gateway's CDR once, stores what
// is new, matches carriers, and prunes hourly.
func (s *Service) Collect(ctx context.Context) {
	s.collecting.Lock()
	defer s.collecting.Unlock()
	var errs []string
	if err := s.collectAccounting(ctx); err != nil {
		errs = append(errs, "accounting: "+err.Error())
	}
	if err := s.collectGateway(ctx); err != nil {
		errs = append(errs, "gateway: "+err.Error())
	}
	if err := s.matchCarriers(ctx); err != nil {
		errs = append(errs, "carriers: "+err.Error())
	}
	// Answered calls whose BYE never came are final after openLimit.
	if _, err := s.db.ExecContext(ctx, `UPDATE call_records SET state = 'final' WHERE state = 'open' AND answered_at < ?`,
		time.Now().UTC().Add(-openLimit)); err != nil {
		errs = append(errs, "open calls: "+err.Error())
	}
	if time.Since(s.lastPrune) > time.Hour {
		s.Prune(ctx)
		s.lastPrune = time.Now()
	}
	now := time.Now().UTC()
	s.mu.Lock()
	if len(errs) > 0 && strings.Join(errs, ";") != strings.Join(s.status.Errors, ";") {
		s.log.Warn("call records: collecting failed", "errors", strings.Join(errs, "; "))
	}
	s.status.LastRun = &now
	s.status.Errors = append([]string{}, errs...)
	s.mu.Unlock()
}

func (s *Service) collectAccounting(ctx context.Context) error {
	cur, err := s.loadCursors(ctx)
	if err != nil {
		return err
	}
	for range 50 {
		req := agentapi.CallAccountingRequest{AccAfter: cur.Acc, MissedAfter: cur.Missed, Limit: 2000}
		if time.Since(s.lastPrune) > time.Hour {
			// Only rows already read are removed.
			req.PruneAcc, req.PruneMissed, req.PruneDays = cur.Acc, cur.Missed, accRetainDays
		}
		resp, err := s.agent.CallAccounting(ctx, req)
		if err != nil {
			return err
		}
		if err := s.storeRows(ctx, resp.Acc, resp.Missed); err != nil {
			return err
		}
		cur = cursors{Acc: resp.NextAcc, Missed: resp.NextMissed}
		if err := s.saveCursors(ctx, cur); err != nil {
			return err
		}
		s.mu.Lock()
		s.status.Stored += int64(len(resp.Acc) + len(resp.Missed))
		s.mu.Unlock()
		if !resp.More {
			return nil
		}
	}
	return nil
}

// storeRows groups rows by call and stores each call.
func (s *Service) storeRows(ctx context.Context, acc, missed []agentapi.AccountingRow) error {
	type group struct{ l Lines }
	groups := map[string]*group{}
	var order []string
	add := func(r agentapi.AccountingRow, missed bool) {
		if r.CallID == "" {
			return
		}
		g := groups[r.CallID]
		if g == nil {
			g = &group{}
			groups[r.CallID] = g
			order = append(order, r.CallID)
		}
		if missed {
			g.l.Missed = append(g.l.Missed, r)
		} else {
			g.l.Acc = append(g.l.Acc, r)
		}
	}
	for _, r := range acc {
		add(r, false)
	}
	for _, r := range missed {
		add(r, true)
	}
	for _, id := range order {
		if err := s.storeCall(ctx, id, groups[id].l); err != nil {
			return err
		}
	}
	return nil
}

// mergeLines adds the rows of b to a, once each.
func mergeLines(a, b Lines) Lines {
	seen := func(rows []agentapi.AccountingRow, id int64) bool {
		for _, r := range rows {
			if r.ID == id {
				return true
			}
		}
		return false
	}
	for _, r := range b.Acc {
		if !seen(a.Acc, r.ID) {
			a.Acc = append(a.Acc, r)
		}
	}
	for _, r := range b.Missed {
		if !seen(a.Missed, r.ID) {
			a.Missed = append(a.Missed, r)
		}
	}
	for _, c := range b.CDR {
		dup := false
		for _, x := range a.CDR {
			dup = dup || x.UniqueID == c.UniqueID
		}
		if !dup {
			a.CDR = append(a.CDR, c)
		}
	}
	return a
}

func (s *Service) isSynthetic(ctx context.Context) func(string) bool {
	if s.Synthetic == nil {
		return nil
	}
	return func(n string) bool { return n != "" && s.Synthetic(ctx, n) }
}

// storeCall merges rows into a call's record (creating it) and derives
// the record's columns again.
func (s *Service) storeCall(ctx context.Context, callID string, add Lines) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var have Lines
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT src_lines FROM call_records WHERE call_id = ? FOR UPDATE`, callID).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if err := json.Unmarshal(raw, &have); err != nil {
			have = Lines{}
		}
	}
	lines := mergeLines(have, add)
	rec, ok := Derive(callID, lines, Options{Now: time.Now(), Synthetic: s.isSynthetic(ctx)})
	if !ok {
		return nil
	}
	s.fromTrace(ctx, tx, &rec)
	if err := upsert(ctx, tx, rec, lines); err != nil {
		return err
	}
	return tx.Commit()
}

type execer interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// fromTrace fills the accesses from the SIP trace when the accounting had
// none (a UE that sent no P-Access-Network-Info on the INVITE).
func (s *Service) fromTrace(ctx context.Context, q execer, r *CallRecord) {
	if r.AccessFrom != "" && r.AccessTo != "" {
		return
	}
	var mo, mt sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT access_mo, access_mt FROM trace_dialogs WHERE dkey = ?`, r.CallID).Scan(&mo, &mt); err != nil {
		return
	}
	if r.AccessFrom == "" {
		r.AccessFrom = mo.String
	}
	if r.AccessTo == "" {
		r.AccessTo = mt.String
	}
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

func nullInt(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func upsert(ctx context.Context, q execer, r CallRecord, l Lines) error {
	b, _ := json.Marshal(l)
	_, err := q.ExecContext(ctx, `INSERT INTO call_records (call_id, started_at, answered_at, ended_at, setup_ms, duration_s,
		from_number, to_number, direction, access_from, access_to, result, sip_code, sip_reason, forwarded_to, voicemail, video,
		carrier, synthetic, state, src_lines) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE started_at=VALUES(started_at), answered_at=VALUES(answered_at), ended_at=VALUES(ended_at),
		setup_ms=VALUES(setup_ms), duration_s=VALUES(duration_s), from_number=VALUES(from_number), to_number=VALUES(to_number),
		direction=VALUES(direction), access_from=VALUES(access_from), access_to=VALUES(access_to), result=VALUES(result),
		sip_code=VALUES(sip_code), sip_reason=VALUES(sip_reason), forwarded_to=VALUES(forwarded_to), voicemail=VALUES(voicemail),
		video=VALUES(video), carrier=VALUES(carrier), synthetic=VALUES(synthetic), state=VALUES(state),
		src_lines=VALUES(src_lines), updated_at=CURRENT_TIMESTAMP(3)`,
		r.CallID, r.StartedAt.UTC(), nullTime(r.AnsweredAt), nullTime(r.EndedAt), nullInt(r.SetupMS), nullInt(r.DurationS),
		clip(r.From, 128), clip(r.To, 128), r.Direction, clip(r.AccessFrom, 16), clip(r.AccessTo, 16), r.Result, r.SIPCode,
		clip(r.SIPReason, 128), clip(r.ForwardedTo, 128), r.Voicemail, r.Video, clip(r.Carrier, 64), r.Synthetic, r.State, string(b))
	return err
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// ParseGatewayCDR reads the gateway's CDR lines: start, answer, end (Unix
// seconds, empty when absent), billsec, disposition, src, dst, carrier,
// ims_callid and uniqueid.
func ParseGatewayCDR(data string) (rows []GatewayCDR, bad int) {
	r := csv.NewReader(strings.NewReader(data))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	for {
		f, err := r.Read()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			bad++
			continue
		}
		if len(f) < 10 {
			bad++
			continue
		}
		fl := func(v string) float64 { x, _ := strconv.ParseFloat(strings.TrimSpace(v), 64); return x }
		bs, _ := strconv.Atoi(strings.TrimSpace(f[3]))
		c := GatewayCDR{Start: fl(f[0]), Answer: fl(f[1]), End: fl(f[2]), BillSec: bs, Disp: f[4], Src: f[5], Dst: f[6],
			Carrier: f[7], IMSCallID: f[8], UniqueID: strings.TrimSpace(f[9])}
		if c.UniqueID == "" || c.Start <= 0 {
			bad++
			continue
		}
		rows = append(rows, c)
	}
}

func epoch(v float64) any {
	if v <= 0 {
		return nil
	}
	return time.Unix(int64(v), int64((v-float64(int64(v)))*1e9)).UTC()
}

func (s *Service) collectGateway(ctx context.Context) error {
	off := int64(0)
	for {
		page, err := s.agent.ChargingRecords(ctx, agentapi.ChargingRecordsRequest{Source: gatewaySource, Offset: off})
		if err != nil {
			return err
		}
		if page.Data != "" {
			rows, bad := ParseGatewayCDR(page.Data)
			if bad > 0 {
				s.log.Warn("call records: unreadable gateway CDR lines skipped", "count", bad)
			}
			for _, c := range rows {
				if _, err := s.db.ExecContext(ctx, `INSERT IGNORE INTO call_gateway_cdr (uniqueid, started_at, answered_at, ended_at,
					billsec, disposition, src, dst, carrier, ims_callid) VALUES (?,?,?,?,?,?,?,?,?,?)`,
					c.UniqueID, epoch(c.Start), epoch(c.Answer), epoch(c.End), c.BillSec, clip(c.Disp, 16), clip(c.Src, 128),
					clip(c.Dst, 128), clip(c.Carrier, 64), clip(c.IMSCallID, 255)); err != nil {
					return err
				}
			}
		}
		if page.EOF {
			if off == 0 && page.Data == "" {
				return nil
			}
			break
		}
		if page.Next <= off {
			return errors.New("the spool did not advance")
		}
		off = page.Next
	}
	_, err := s.agent.ChargingRecords(ctx, agentapi.ChargingRecordsRequest{Source: gatewaySource, Ack: true})
	return err
}

// matchCarriers gives the PSTN calls without a carrier theirs, from the
// gateway's CDR: an outgoing call by the IMS leg's Call-ID, an incoming
// one (the gateway's own leg into the IMS has another Call-ID) by time and
// the caller's number.
func (s *Service) matchCarriers(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT call_id, started_at, from_number, direction FROM call_records
		WHERE direction IN ('pstn_out','pstn_in') AND carrier = '' AND started_at > ? ORDER BY started_at LIMIT 500`,
		time.Now().UTC().Add(-matchWindow))
	if err != nil {
		return err
	}
	type cand struct {
		callID, from, dir string
		start             time.Time
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.callID, &c.start, &c.from, &c.dir); err != nil {
			rows.Close()
			return err
		}
		cands = append(cands, c)
	}
	rows.Close()
	// Outgoing calls logged as on-net whose Call-ID the gateway's CDR has.
	orows, err := s.db.QueryContext(ctx, `SELECT c.call_id FROM call_records c JOIN call_gateway_cdr g ON g.ims_callid = c.call_id
		WHERE c.direction = 'onnet' AND c.carrier = '' AND g.carrier <> '' AND c.started_at > ? LIMIT 200`,
		time.Now().UTC().Add(-matchWindow))
	if err != nil {
		return err
	}
	for orows.Next() {
		var id string
		if err := orows.Scan(&id); err != nil {
			orows.Close()
			return err
		}
		cands = append(cands, cand{callID: id, dir: DirPSTNOut})
	}
	orows.Close()
	for _, c := range cands {
		var cdr *GatewayCDR
		if c.dir == DirPSTNOut {
			cdr, err = s.cdrWhere(ctx, `ims_callid = ? AND carrier <> '' ORDER BY id LIMIT 1`, c.callID)
		} else {
			cdr, err = s.cdrIn(ctx, c.start, c.from)
		}
		if err != nil {
			return err
		}
		if cdr == nil {
			continue
		}
		if err := s.storeCall(ctx, c.callID, Lines{CDR: []GatewayCDR{*cdr}}); err != nil {
			return err
		}
	}
	return nil
}

const cdrCols = `uniqueid, UNIX_TIMESTAMP(started_at), billsec, disposition, src, dst, carrier, ims_callid`

func scanCDR(row *sql.Row) (*GatewayCDR, error) {
	var c GatewayCDR
	var start float64
	if err := row.Scan(&c.UniqueID, &start, &c.BillSec, &c.Disp, &c.Src, &c.Dst, &c.Carrier, &c.IMSCallID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	c.Start = start
	return &c, nil
}

func (s *Service) cdrWhere(ctx context.Context, where string, args ...any) (*GatewayCDR, error) {
	return scanCDR(s.db.QueryRowContext(ctx, `SELECT `+cdrCols+` FROM call_gateway_cdr WHERE `+where, args...))
}

func (s *Service) cdrIn(ctx context.Context, start time.Time, from string) (*GatewayCDR, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cdrCols+` FROM call_gateway_cdr WHERE ims_callid = '' AND carrier <> ''
		AND started_at BETWEEN ? AND ? ORDER BY started_at DESC LIMIT 20`, start.Add(-90*time.Second), start.Add(10*time.Second))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c GatewayCDR
		if err := rows.Scan(&c.UniqueID, &c.Start, &c.BillSec, &c.Disp, &c.Src, &c.Dst, &c.Carrier, &c.IMSCallID); err != nil {
			return nil, err
		}
		if sameNumber(c.Src, from) {
			return &c, nil
		}
	}
	return nil, rows.Err()
}

// CallRecordSettings returns the retention setting.
func (s *Service) Settings(ctx context.Context) (CallRecordSettings, error) {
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

// SaveSettings validates and stores the retention, and prunes by it.
func (s *Service) SaveSettings(ctx context.Context, st CallRecordSettings) error {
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

// Prune deletes records beyond the retention, and the gateway's CDR lines
// older than a week (they are only kept to be matched).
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
				s.log.Warn("call records: pruning", "err", err)
				return
			}
			n, _ := res.RowsAffected()
			deleted += n
			if n < 5000 {
				return
			}
		}
	}
	now := time.Now().UTC()
	del(`DELETE FROM call_records WHERE started_at < ? ORDER BY started_at LIMIT 5000`, now.Add(-time.Duration(st.RetentionDays)*24*time.Hour))
	del(`DELETE FROM call_gateway_cdr WHERE started_at < ? ORDER BY started_at LIMIT 5000`, now.Add(-7*24*time.Hour))
	if deleted > 0 {
		s.log.Info("call records: pruned", "deleted", deleted, "retention_days", st.RetentionDays)
	}
	return deleted
}

// ErrNotFound means there is no such record.
var ErrNotFound = errors.New("call record not found")
