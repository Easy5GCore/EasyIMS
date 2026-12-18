package testphone

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/subscribers"
)

// StepProvision is the step before the run itself: the two test lines exist
// in the HSS with keys the phone holds.
const StepProvision = "provision"

func init() { StepLabels[StepProvision] = "Test lines in the HSS" }

const (
	settingName = "testphone.settings"
	stateName   = "testphone.state"
	secretLineA = "testphone.line_a"
	secretLineB = "testphone.line_b"
)

// Defaults of the settings.
const (
	DefaultMSISDNA = ims.TestPhoneMSISDNA
	DefaultMSISDNB = ims.TestPhoneMSISDNB
	DefaultSourceA = "127.77.0.1"
	DefaultSourceB = "127.77.0.2"
)

// TestPhoneSettings are the test phone's settings (Test phone page).
type TestPhoneSettings struct {
	Enabled         bool   `json:"enabled" doc:"Run the test call on a schedule"`
	IntervalMinutes int    `json:"interval_minutes" minimum:"1" maximum:"1440" doc:"Minutes between scheduled runs"`
	CheckSMS        bool   `json:"check_sms" doc:"Also send an SMS from line A to line B through the SMSC (needs the built-in SMSC)"`
	MSISDNA         string `json:"msisdn_a" doc:"Phone number of test line A, digits only, international format without +. Choose a number that is not in your numbering plan; the default is in the unassigned country code 999"`
	MSISDNB         string `json:"msisdn_b" doc:"Phone number of test line B"`
	SourceA         string `json:"source_a" doc:"The IPv4 address line A sends from (the P-CSCF sees a phone there). Default is a loopback address, which no real phone can use"`
	SourceB         string `json:"source_b" doc:"The IPv4 address line B sends from"`
	RetentionDays   int    `json:"retention_days" minimum:"1" maximum:"365" doc:"Days the run history is kept"`
}

// DefaultSettings are off, every 5 minutes.
var DefaultSettings = TestPhoneSettings{IntervalMinutes: 5, MSISDNA: DefaultMSISDNA, MSISDNB: DefaultMSISDNB, SourceA: DefaultSourceA, SourceB: DefaultSourceB, RetentionDays: 14}

var msisdnRe = regexp.MustCompile(`^[1-9][0-9]{4,14}$`)

// InputError is a problem with what was asked.
type InputError struct{ Msg string }

func (e InputError) Error() string { return e.Msg }

// Validate checks the settings.
func (s TestPhoneSettings) Validate() error {
	bad := func(f string, a ...any) error { return InputError{fmt.Sprintf(f, a...)} }
	if s.IntervalMinutes < 1 || s.IntervalMinutes > 1440 {
		return bad("the interval must be between 1 and 1440 minutes")
	}
	if s.RetentionDays < 1 || s.RetentionDays > 365 {
		return bad("the history is kept for 1 to 365 days")
	}
	if !msisdnRe.MatchString(s.MSISDNA) || !msisdnRe.MatchString(s.MSISDNB) {
		return bad("the test lines' numbers must be 5 to 15 digits, without a leading 0 or +")
	}
	if s.MSISDNA == s.MSISDNB {
		return bad("the two test lines need different numbers")
	}
	for _, a := range []string{s.SourceA, s.SourceB} {
		ip := net.ParseIP(a)
		if ip == nil || ip.To4() == nil {
			return bad("source address %q is not an IPv4 address", a)
		}
	}
	if s.SourceA == s.SourceB {
		return bad("the two test lines need different source addresses")
	}
	for _, a := range []string{s.SourceA, s.SourceB} {
		c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(a)})
		if err != nil {
			return bad("this host cannot send from %s: %v", a, err)
		}
		_ = c.Close()
	}
	return nil
}

// SiteInfo is what the test phone needs to know about the deployed IMS.
type SiteInfo struct {
	Deployed    bool
	Domain      string
	MCC, MNC    string
	ProxyAddr   string // the P-CSCF, ip:port
	SMSCBuiltin bool
	SMSCNumber  string
	// EmergencyNumbers are the site's emergency numbers: the test phone
	// never calls them.
	EmergencyNumbers []string
}

// SiteFunc returns the site in force.
type SiteFunc func(ctx context.Context) (SiteInfo, error)

// HSS is the part of the subscriber service the test phone uses.
type HSS interface {
	Get(ctx context.Context, imsi string) (*subscribers.Subscriber, error)
	Create(ctx context.Context, in subscribers.Input) (*subscribers.Subscriber, error)
	SetKeys(ctx context.Context, imsi string, k subscribers.Keys) error
	Delete(ctx context.Context, imsi string) error
}

// lineState is what the service keeps of a line between runs. No key.
type lineState struct {
	IMSI   string `json:"imsi"`
	MSISDN string `json:"msisdn"`
	SQN    uint64 `json:"sqn"`
}

type state struct {
	A lineState `json:"a"`
	B lineState `json:"b"`
}

// Service runs and stores the test phone.
type Service struct {
	db      *sql.DB
	secrets *secretstore.Store
	hss     HSS
	site    SiteFunc
	log     *slog.Logger

	mu      sync.Mutex
	running bool
	startAt time.Time
	call    *liveCall // the call to a phone in progress, or the last one
	notify  func()    // told of every change of the call (the GUI's live view)

	services ServicesAccess // the subscribers' supplementary services (SetServices)
	ss       *liveSS        // the supplementary-services test in progress, or the last one

	synth atomic.Pointer[[]string]
	nums  *synthSet // cache of IsSyntheticNumber, guarded by synthMu

	okRuns, failedRuns atomic.Int64
}

// New returns the service.
func New(db *sql.DB, secrets *secretstore.Store, hss HSS, site SiteFunc, log *slog.Logger) *Service {
	return &Service{db: db, secrets: secrets, hss: hss, site: site, log: log}
}

// ErrBusy means a run is already going.
var ErrBusy = errors.New("a test run is already in progress")

func (s *Service) loadJSON(ctx context.Context, name string, v any) (bool, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, v)
}

func (s *Service) saveJSON(ctx context.Context, name string, v any) error {
	b, _ := json.Marshal(v)
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, name, string(b))
	return err
}

// Settings returns the settings.
func (s *Service) Settings(ctx context.Context) (TestPhoneSettings, error) {
	st := DefaultSettings
	_, err := s.loadJSON(ctx, settingName, &st)
	return st, err
}

// SaveSettings validates and stores the settings.
func (s *Service) SaveSettings(ctx context.Context, st TestPhoneSettings) error {
	if err := st.Validate(); err != nil {
		return err
	}
	return s.saveJSON(ctx, settingName, st)
}

func (s *Service) loadState(ctx context.Context) (state, error) {
	var st state
	_, err := s.loadJSON(ctx, stateName, &st)
	return st, err
}

// Synthetic returns the IMSIs of the test lines. They are subscribers of the
// HSS only, flagged here as synthetic: the subscriber list, counts, exports
// and every report leave them out (ADR-0037).
func (s *Service) Synthetic(ctx context.Context) []string {
	if p := s.synth.Load(); p != nil {
		return *p
	}
	return s.refreshSynthetic(ctx)
}

func (s *Service) refreshSynthetic(ctx context.Context) []string {
	st, err := s.loadState(ctx)
	out := []string{}
	if err == nil {
		for _, l := range []lineState{st.A, st.B} {
			if l.IMSI != "" {
				out = append(out, l.IMSI)
			}
		}
		s.synth.Store(&out)
	}
	return out
}

// IsSynthetic reports whether the IMSI is a test line's.
func (s *Service) IsSynthetic(ctx context.Context, imsi string) bool {
	for _, i := range s.Synthetic(ctx) {
		if i == imsi {
			return true
		}
	}
	return false
}

// imsiFor builds the test line's IMSI from the home PLMN: the MSIN is nines
// ending in the line's number, so it is out of the way of SIM ranges.
func imsiFor(mcc, mnc string, n int) (string, error) {
	msinLen := 15 - len(mcc) - len(mnc)
	if msinLen < 6 || mcc == "" || mnc == "" {
		return "", errors.New("the site has no usable MCC and MNC yet")
	}
	return mcc + mnc + strings.Repeat("9", msinLen-2) + fmt.Sprintf("%02d", n), nil
}

func randHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// creds reads a line's K and OPc from the secret store. They are held as
// one value, "<K hex>:<OPc hex>", written only by this package.
func (s *Service) creds(ctx context.Context, name string) (Credentials, string, string, bool, error) {
	v, err := s.secrets.Get(ctx, name)
	if errors.Is(err, secretstore.ErrNotFound) {
		return Credentials{}, "", "", false, nil
	}
	if err != nil {
		return Credentials{}, "", "", false, err
	}
	k, opc, ok := strings.Cut(v, ":")
	kb, e1 := hex.DecodeString(k)
	ob, e2 := hex.DecodeString(opc)
	if !ok || e1 != nil || e2 != nil || len(kb) != 16 || len(ob) != 16 {
		return Credentials{}, "", "", false, nil // unusable: made again
	}
	return Credentials{K: kb, OPc: ob, AMF: [2]byte{0x80, 0x00}}, k, opc, true, nil
}

// ensureLine makes sure the test line exists in the HSS (and only there)
// with keys held in the secret store. It returns the line for a run.
func (s *Service) ensureLine(ctx context.Context, secret string, ls *lineState, imsi, msisdn string) (Credentials, error) {
	cred, k, opc, have, err := s.creds(ctx, secret)
	if err != nil {
		return Credentials{}, err
	}
	cur, gerr := s.hss.Get(ctx, imsi)
	if gerr != nil && !errors.Is(gerr, subscribers.ErrNotFound) {
		return Credentials{}, fmt.Errorf("HSS: %w", gerr)
	}
	exists := gerr == nil
	if exists && (cur.MSISDN != msisdn || cur.IMSID == 0) {
		// The number was changed, or an interrupted delete left the
		// subscriber without its IMS record: the line is made again.
		if err := s.hss.Delete(ctx, imsi); err != nil {
			return Credentials{}, fmt.Errorf("HSS: %w", err)
		}
		exists = false
	}
	if !have {
		if k, err = randHex(16); err != nil {
			return Credentials{}, err
		}
		if opc, err = randHex(16); err != nil {
			return Credentials{}, err
		}
		if _, err := s.secrets.Put(ctx, secret, k+":"+opc, "Keys of a built-in test phone line (ADR-0037); never shown"); err != nil {
			return Credentials{}, err
		}
		if cred, _, _, _, err = s.creds(ctx, secret); err != nil {
			return Credentials{}, err
		}
	}
	one := int64(1)
	switch {
	case !exists:
		if _, err := s.hss.Create(ctx, subscribers.Input{IMSI: imsi, MSISDN: msisdn, Keys: subscribers.Keys{Ki: k, OPc: opc, AMF: "8000", SQN: &one}}); err != nil {
			return Credentials{}, fmt.Errorf("creating the test line in the HSS: %w", err)
		}
		ls.SQN = 0
	case !have:
		// The HSS has the line but the keys were lost (a restore): both sides get new ones.
		if err := s.hss.SetKeys(ctx, imsi, subscribers.Keys{Ki: k, OPc: opc, AMF: "8000", SQN: &one}); err != nil {
			return Credentials{}, fmt.Errorf("setting the test line's keys in the HSS: %w", err)
		}
		ls.SQN = 0
	}
	ls.IMSI, ls.MSISDN = imsi, msisdn
	return cred, nil
}

// Provision creates the test lines in the HSS when they are missing. Called
// at the start of every run, so a restored HSS or a changed number heals.
func (s *Service) provision(ctx context.Context, set TestPhoneSettings, site SiteInfo) (state, Credentials, Credentials, error) {
	st, err := s.loadState(ctx)
	if err != nil {
		return st, Credentials{}, Credentials{}, err
	}
	ia, err := imsiFor(site.MCC, site.MNC, 1)
	if err != nil {
		return st, Credentials{}, Credentials{}, err
	}
	ib, _ := imsiFor(site.MCC, site.MNC, 2)
	ca, err := s.ensureLine(ctx, secretLineA, &st.A, ia, set.MSISDNA)
	if err != nil {
		return st, ca, Credentials{}, fmt.Errorf("line A: %w", err)
	}
	cb, err := s.ensureLine(ctx, secretLineB, &st.B, ib, set.MSISDNB)
	if err != nil {
		return st, ca, cb, fmt.Errorf("line B: %w", err)
	}
	if err := s.saveJSON(ctx, stateName, st); err != nil {
		return st, ca, cb, err
	}
	s.refreshSynthetic(ctx)
	return st, ca, cb, nil
}

// Reprovision removes the test lines from the HSS and the secret store, so
// the next run makes new ones with new keys (when the HSS and the phone have
// drifted apart).
func (s *Service) Reprovision(ctx context.Context) error {
	st, err := s.loadState(ctx)
	if err != nil {
		return err
	}
	for _, l := range []lineState{st.A, st.B} {
		if l.IMSI == "" {
			continue
		}
		if err := s.hss.Delete(ctx, l.IMSI); err != nil && !errors.Is(err, subscribers.ErrNotFound) {
			return fmt.Errorf("HSS: %w", err)
		}
	}
	for _, n := range []string{secretLineA, secretLineB} {
		if err := s.secrets.Delete(ctx, n); err != nil && !errors.Is(err, secretstore.ErrNotFound) {
			return err
		}
	}
	return nil
}

// Remove deletes the test lines and all state, as when the feature is not
// wanted any more. The run history stays until it ages out.
func (s *Service) Remove(ctx context.Context) error {
	if err := s.Reprovision(ctx); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM app_settings WHERE name = ?`, stateName); err != nil {
		return err
	}
	empty := []string{}
	s.synth.Store(&empty)
	return nil
}

// TestPhoneRun is a run as the lists show it.
type TestPhoneRun struct {
	ID          uint64          `json:"id"`
	StartedAt   time.Time       `json:"started_at"`
	FinishedAt  time.Time       `json:"finished_at"`
	DurationMS  int64           `json:"duration_ms"`
	OK          bool            `json:"ok"`
	By          string          `json:"by" doc:"schedule, or the user who pressed Run now or placed the call"`
	Kind        string          `json:"kind" enum:"self_test,call,services" doc:"self_test: lines A and B call each other (on the schedule or Run now); call: a test line called a phone; services: the supplementary-services test (a forward set, a call placed, the settings restored)"`
	Target      string          `json:"target,omitempty" required:"false" doc:"Who a call went to, as given"`
	Hidden      bool            `json:"target_hidden,omitempty" required:"false" doc:"Who was called is hidden: it needs subscribers.read"`
	FailedStep  string          `json:"failed_step,omitempty" required:"false"`
	FailedLabel string          `json:"failed_label,omitempty" required:"false"`
	Error       string          `json:"error,omitempty" required:"false"`
	Steps       []TestPhoneStep `json:"steps"`
}

// TestPhoneRunDetail is a run with the SIP messages of its test lines.
type TestPhoneRunDetail struct {
	TestPhoneRun
	Trace       []TraceMessage `json:"trace"`
	TraceHidden bool           `json:"trace_hidden,omitempty" required:"false" doc:"The SIP messages of a call to a phone are hidden: they need subscribers.read"`
	Call        *TestPhoneCall `json:"call,omitempty" required:"false" doc:"A call to a phone: progress, codec, who answered, audio both ways"`
}

func summarise(id uint64, by string, r *Result, steps []TestPhoneStep) TestPhoneRun {
	rs := TestPhoneRun{ID: id, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, DurationMS: r.FinishedAt.Sub(r.StartedAt).Milliseconds(),
		OK: r.OK, By: by, FailedStep: r.FailedStep, Error: r.Error, Steps: steps}
	rs.FailedLabel = StepLabels[r.FailedStep]
	return rs
}

// Running reports whether a run is in progress.
func (s *Service) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// RunNow starts a run in the background.
func (s *Service) RunNow(by string) error {
	s.mu.Lock()
	if s.running || s.callActiveLocked() {
		s.mu.Unlock()
		return ErrBusy
	}
	s.running, s.startAt = true, time.Now()
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			s.running = false
			s.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if _, err := s.execute(ctx, by); err != nil {
			s.log.Error("test phone run could not be recorded", "err", err)
		}
	}()
	return nil
}

// execute runs once and stores the result.
func (s *Service) execute(ctx context.Context, by string) (*TestPhoneRun, error) {
	set, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	start := time.Now().UTC()
	fail := func(step string, err error, dur time.Duration, trace []TraceMessage) (*TestPhoneRun, error) {
		r := &Result{StartedAt: start, FinishedAt: time.Now().UTC(), FailedStep: step, Error: StepLabels[step] + ": " + err.Error()}
		steps := []TestPhoneStep{{Name: step, Label: StepLabels[step], Status: StatusFailed, DurationMS: dur.Milliseconds(), Detail: err.Error()}}
		for _, n := range stepNames(set.CheckSMS) {
			steps = append(steps, TestPhoneStep{Name: n, Label: StepLabels[n], Status: StatusSkipped})
		}
		return s.store(ctx, by, r, steps, trace)
	}
	site, err := s.site(ctx)
	if err != nil {
		return fail(StepProvision, err, 0, nil)
	}
	if !site.Deployed {
		return fail(StepProvision, errors.New("the IMS is not deployed yet"), 0, nil)
	}
	t0 := time.Now()
	st, ca, cb, err := s.provision(ctx, set, site)
	if err != nil {
		return fail(StepProvision, err, time.Since(t0), nil)
	}
	provTook := time.Since(t0)
	proxy, err := net.ResolveUDPAddr("udp", site.ProxyAddr)
	if err != nil {
		return fail(StepProvision, fmt.Errorf("the P-CSCF address %q: %w", site.ProxyAddr, err), provTook, nil)
	}
	cfg := RunConfig{Domain: site.Domain, Proxy: proxy,
		A:   Line{IMSI: st.A.IMSI, MSISDN: set.MSISDNA, Cred: ca, SQN: st.A.SQN, SrcIP: set.SourceA},
		B:   Line{IMSI: st.B.IMSI, MSISDN: set.MSISDNB, Cred: cb, SQN: st.B.SQN, SrcIP: set.SourceB},
		SMS: set.CheckSMS && site.SMSCBuiltin, SMSC: site.SMSCNumber}
	res := Run(ctx, cfg)
	steps := append([]TestPhoneStep{{Name: StepProvision, Label: StepLabels[StepProvision], Status: StatusOK, DurationMS: provTook.Milliseconds()}}, res.Steps...)
	if v, ok := res.SQN["A"]; ok && v > st.A.SQN {
		st.A.SQN = v
	}
	if v, ok := res.SQN["B"]; ok && v > st.B.SQN {
		st.B.SQN = v
	}
	if err := s.saveJSON(ctx, stateName, st); err != nil {
		s.log.Warn("test phone state not saved", "err", err)
	}
	return s.store(ctx, by, res, steps, res.Trace)
}

func (s *Service) store(ctx context.Context, by string, r *Result, steps []TestPhoneStep, trace []TraceMessage) (*TestPhoneRun, error) {
	return s.storeRun(ctx, runRecord{by: by, kind: KindSelfTest, res: r, steps: steps, trace: trace})
}

// runRecord is a finished run to store.
type runRecord struct {
	by, kind, target string
	res              *Result
	steps            []TestPhoneStep
	trace            []TraceMessage
	call             *TestPhoneCall // a call to a phone: its summary
}

func (s *Service) storeRun(ctx context.Context, rr runRecord) (*TestPhoneRun, error) {
	r, by, steps, trace := rr.res, rr.by, rr.steps, rr.trace
	r.OK = r.FailedStep == ""
	sb, _ := json.Marshal(steps)
	if trace == nil {
		trace = []TraceMessage{}
	}
	tb, _ := json.Marshal(trace)
	errText := r.Error
	if len(errText) > 1000 {
		errText = errText[:1000]
	}
	dur := r.FinishedAt.Sub(r.StartedAt).Milliseconds()
	ok := 0
	if r.OK {
		ok = 1
	}
	if rr.kind == KindSelfTest {
		// The counters (easyims_testphone_runs_total) are the self-test's.
		if r.OK {
			s.okRuns.Add(1)
		} else {
			s.failedRuns.Add(1)
		}
	}
	if len(by) > 64 {
		by = by[:64]
	}
	target := rr.target
	if len(target) > 255 {
		target = target[:255]
	}
	var call any
	if rr.call != nil {
		c := *rr.call
		c.Trace, c.Active = nil, false
		cb, _ := json.Marshal(c)
		call = string(cb)
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO testphone_runs (started_at, finished_at, trigger_by, kind, target, ok, failed_step, error, duration_ms, steps, trace, call_info) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.StartedAt, r.FinishedAt, by, rr.kind, target, ok, r.FailedStep, errText, dur, string(sb), string(tb), call)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	sum := summarise(uint64(id), by, r, steps)
	sum.Kind, sum.Target = rr.kind, target
	s.log.Info("test phone run", "kind", rr.kind, "ok", r.OK, "failed_step", r.FailedStep, "duration_ms", dur)
	go s.prune(context.WithoutCancel(ctx))
	return &sum, nil
}

func (s *Service) prune(ctx context.Context) {
	set, err := s.Settings(ctx)
	if err != nil {
		return
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM testphone_runs WHERE started_at < ?`, time.Now().UTC().AddDate(0, 0, -set.RetentionDays)); err != nil {
		s.log.Warn("test phone history not pruned", "err", err)
	}
}

type scanner interface{ Scan(...any) error }

func scanRun(sc scanner, withTrace bool) (*TestPhoneRunDetail, error) {
	var d TestPhoneRunDetail
	var ok int
	var steps, trace string
	var call sql.NullString
	if err := sc.Scan(&d.ID, &d.StartedAt, &d.FinishedAt, &d.By, &d.Kind, &d.Target, &ok, &d.FailedStep, &d.Error, &d.DurationMS, &steps, &trace, &call); err != nil {
		return nil, err
	}
	if withTrace && call.Valid && call.String != "" {
		var c TestPhoneCall
		if json.Unmarshal([]byte(call.String), &c) == nil {
			d.Call = &c
		}
	}
	d.OK = ok == 1
	d.StartedAt, d.FinishedAt = d.StartedAt.UTC(), d.FinishedAt.UTC()
	d.FailedLabel = StepLabels[d.FailedStep]
	d.Steps = []TestPhoneStep{}
	_ = json.Unmarshal([]byte(steps), &d.Steps)
	if withTrace {
		d.Trace = []TraceMessage{}
		_ = json.Unmarshal([]byte(trace), &d.Trace)
	}
	return &d, nil
}

const runCols = `id, started_at, finished_at, trigger_by, kind, target, ok, failed_step, error, duration_ms, steps, trace, call_info`

// Runs lists the runs, newest first; onlyFailed leaves out the green ones,
// kind (self_test or call) the other kind.
func (s *Service) Runs(ctx context.Context, limit, offset int, onlyFailed bool, kind string) ([]TestPhoneRun, int, error) {
	var conds []string
	var args []any
	if onlyFailed {
		conds = append(conds, "ok = 0")
	}
	if kind != "" {
		conds = append(conds, "kind = ?")
		args = append(args, kind)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM testphone_runs`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+runCols+` FROM testphone_runs`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []TestPhoneRun{}
	for rows.Next() {
		d, err := scanRun(rows, false)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, d.TestPhoneRun)
	}
	return out, total, rows.Err()
}

// ErrNotFound means no run has the id.
var ErrNotFound = errors.New("run not found")

// Run returns one run with its trace.
func (s *Service) Run(ctx context.Context, id uint64) (*TestPhoneRunDetail, error) {
	d, err := scanRun(s.db.QueryRowContext(ctx, `SELECT `+runCols+` FROM testphone_runs WHERE id = ?`, id), true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

// Overall states of the test phone.
const (
	StateDisabled = "disabled"
	StateNever    = "never_run"
	StateOK       = "ok"
	StateFailing  = "failing"
	StateStale    = "stale"
)

// TestPhoneLine is a test line as the page shows it. No key.
type TestPhoneLine struct {
	Name        string `json:"name"`
	IMSI        string `json:"imsi,omitempty" required:"false"`
	MSISDN      string `json:"msisdn"`
	Source      string `json:"source"`
	Provisioned bool   `json:"provisioned" doc:"The line exists in the HSS (made by the first run)"`
}

// Status is everything the Test phone page, the Health page and the
// Overview show.
type TestPhoneStatus struct {
	Settings   TestPhoneSettings `json:"settings"`
	State      string            `json:"state" enum:"disabled,never_run,ok,failing,stale" doc:"disabled; never_run; ok (the last run passed and is recent); failing (the last run failed); stale (no run for three intervals)"`
	Running    bool              `json:"running" doc:"The test between lines A and B is running"`
	CallActive bool              `json:"call_active" doc:"A test line is calling a phone"`
	Last       *TestPhoneRun     `json:"last,omitempty" required:"false"`
	LastOKAt   *time.Time        `json:"last_ok_at,omitempty" required:"false" doc:"When the last passing run finished"`
	NextRunAt  *time.Time        `json:"next_run_at,omitempty" required:"false"`
	Runs24h    int               `json:"runs_24h" doc:"Runs of the test between lines A and B in the last 24 hours (calls to phones are not counted)"`
	OK24h      int               `json:"ok_24h"`
	Lines      []TestPhoneLine   `json:"lines"`
	Message    string            `json:"message" doc:"One line for the Health page"`
}

// Status returns the current state.
func (s *Service) Status(ctx context.Context) (*TestPhoneStatus, error) {
	set, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	out := &TestPhoneStatus{Settings: set, Running: s.Running(), CallActive: s.CallActive(), Lines: []TestPhoneLine{}}
	st, _ := s.loadState(ctx)
	out.Lines = []TestPhoneLine{
		{Name: "A", IMSI: st.A.IMSI, MSISDN: set.MSISDNA, Source: set.SourceA, Provisioned: st.A.IMSI != ""},
		{Name: "B", IMSI: st.B.IMSI, MSISDN: set.MSISDNB, Source: set.SourceB, Provisioned: st.B.IMSI != ""},
	}
	runs, _, err := s.Runs(ctx, 1, 0, false, KindSelfTest)
	if err != nil {
		return nil, err
	}
	if len(runs) > 0 {
		out.Last = &runs[0]
	}
	var lastOK sql.NullTime
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(finished_at) FROM testphone_runs WHERE ok = 1 AND kind = 'self_test'`).Scan(&lastOK); err == nil && lastOK.Valid {
		t := lastOK.Time.UTC()
		out.LastOKAt = &t
	}
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(ok),0) FROM testphone_runs WHERE started_at > ? AND kind = 'self_test'`, time.Now().UTC().Add(-24*time.Hour)).Scan(&out.Runs24h, &out.OK24h)
	interval := time.Duration(set.IntervalMinutes) * time.Minute
	if out.Last != nil && set.Enabled {
		t := out.Last.StartedAt.Add(interval)
		out.NextRunAt = &t
	}
	switch {
	case !set.Enabled:
		out.State, out.Message = StateDisabled, "The test phone is off"
	case out.Last == nil:
		out.State, out.Message = StateNever, "The test phone has not run yet"
	case time.Since(out.Last.FinishedAt) > 3*interval+time.Minute:
		out.State, out.Message = StateStale, "The test phone has not run for "+humanAge(time.Since(out.Last.FinishedAt))
	case !out.Last.OK:
		out.State, out.Message = StateFailing, "The last test call failed at: "+out.Last.FailedLabel
	default:
		out.State, out.Message = StateOK, "Test call OK "+humanAge(time.Since(out.Last.FinishedAt))+" ago"
	}
	return out, nil
}

func humanAge(d time.Duration) string {
	switch {
	case d < 90*time.Second:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < 90*time.Minute:
		return fmt.Sprintf("%d min", int(d.Minutes()+0.5))
	default:
		return fmt.Sprintf("%d h", int(d.Hours()+0.5))
	}
}

// Loop runs the schedule until ctx ends: a run when one is due.
func (s *Service) Loop(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	// A services test cut short by a restart left the subscriber's settings
	// changed: put them back first.
	s.RecoverServices(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		set, err := s.Settings(ctx)
		if err != nil || !set.Enabled || s.Running() {
			continue
		}
		var last sql.NullTime
		if err := s.db.QueryRowContext(ctx, `SELECT MAX(started_at) FROM testphone_runs WHERE kind = 'self_test'`).Scan(&last); err != nil {
			continue
		}
		if last.Valid && time.Since(last.Time) < time.Duration(set.IntervalMinutes)*time.Minute {
			continue
		}
		if err := s.RunNow("schedule"); err != nil && !errors.Is(err, ErrBusy) {
			s.log.Warn("test phone run not started", "err", err)
		}
	}
}
