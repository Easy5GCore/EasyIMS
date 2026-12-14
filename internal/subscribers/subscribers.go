package subscribers

import (
	"context"
	"crypto/aes"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/paulmataruso/easyims/internal/secretstore"
)

// Subscriber is an IMS subscriber as EasyIMS shows it. It never carries
// key material.
type Subscriber struct {
	IMSI         string     `json:"imsi"`
	MSISDN       string     `json:"msisdn"`
	ExtraMSISDNs []string   `json:"extra_msisdns"`
	Enabled      bool       `json:"enabled"`
	ICCID        string     `json:"iccid,omitempty"`
	AMF          string     `json:"amf"`
	IFCPath      string     `json:"ifc_path"`
	Registered   bool       `json:"registered" doc:"An S-CSCF is assigned (the UE is IMS-registered)"`
	SCSCF        string     `json:"scscf,omitempty"`
	SCSCFAt      *time.Time `json:"scscf_at,omitempty"`
	PCSCF        string     `json:"pcscf,omitempty"`
	PCSCFAt      *time.Time `json:"pcscf_at,omitempty"`
	// Synthetic marks a built-in test phone line (ADR-0037): it lives in
	// the HSS only, and is left out of the list, the counts, the backups
	// and every report.
	Synthetic    bool `json:"synthetic,omitempty" required:"false" doc:"A built-in test phone line: not a real subscriber, left out of counts, usage reports and charging"`
	AucID        int  `json:"-"`
	SubscriberID int  `json:"-"`
	IMSID        int  `json:"-"`
}

// Input creates a subscriber.
type Input struct {
	IMSI         string   `json:"imsi" doc:"15 digits; MCC+MNC first"`
	MSISDN       string   `json:"msisdn" doc:"Phone number in international format without +, 1–14 digits"`
	ExtraMSISDNs []string `json:"extra_msisdns,omitempty"`
	ICCID        string   `json:"iccid,omitempty"`
	Keys
	Enabled *bool `json:"enabled,omitempty"`
}

// Keys are the SIM's authentication values. Give OPc, or OP (EasyIMS
// derives OPc from K and OP). They are never stored by EasyIMS.
type Keys struct {
	Ki  string `json:"ki" doc:"K, 32 hex digits"`
	OPc string `json:"opc,omitempty" doc:"OPc, 32 hex digits"`
	OP  string `json:"op,omitempty" doc:"OP, 32 hex digits, if OPc is not known"`
	AMF string `json:"amf,omitempty" doc:"4 hex digits; default 8000"`
	SQN *int64 `json:"sqn,omitempty" doc:"Initial sequence number; default 1"`
}

// ErrNotFound means no subscriber has the IMSI.
var ErrNotFound = errors.New("subscriber not found")

// ErrInvalid wraps input problems.
var ErrInvalid = errors.New("invalid subscriber")

// ErrExists means the IMSI, MSISDN or ICCID is already used.
var ErrExists = errors.New("already exists")

// Service is the subscriber manager.
type Service struct {
	secrets *secretstore.Store
	hss     *hssClient
	log     *slog.Logger

	tmplDir string // templateDir unless set (tests)

	// synthetic returns the IMSIs of the built-in test phone's lines (set
	// with SetSynthetic); nil when the test phone is not wired in.
	synthetic func(context.Context) []string

	mu sync.Mutex
	db *sql.DB
	pw string
}

// New returns a subscriber service.
func New(secrets *secretstore.Store, log *slog.Logger) *Service {
	s := &Service{secrets: secrets, log: log}
	s.hss = &hssClient{http: &http.Client{}, key: func(ctx context.Context) (string, error) {
		return secrets.Get(ctx, SecretProvisioningKey)
	}}
	return s
}

// SetSynthetic tells the service which IMSIs are the built-in test phone's
// synthetic lines (ADR-0037). The list, the counts and the backups leave
// them out; Get and Find still return them, flagged.
func (s *Service) SetSynthetic(f func(context.Context) []string) { s.synthetic = f }

func (s *Service) syntheticIMSIs(ctx context.Context) []string {
	if s.synthetic == nil {
		return nil
	}
	return s.synthetic(ctx)
}

// IsSynthetic reports whether the IMSI is a test phone line's.
func (s *Service) IsSynthetic(ctx context.Context, imsi string) bool {
	for _, i := range s.syntheticIMSIs(ctx) {
		if i == imsi {
			return true
		}
	}
	return false
}

// conn returns a connection pool to pyHSS's database, reopening it when
// the stored password changed.
func (s *Service) conn(ctx context.Context) (*sql.DB, error) {
	pw, err := s.secrets.Get(ctx, SecretDBPassword)
	if errors.Is(err, secretstore.ErrNotFound) {
		return nil, errors.New("the HSS is not set up yet: deploy the IMS core first")
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil && s.pw == pw {
		return s.db, nil
	}
	if s.db != nil {
		_ = s.db.Close()
	}
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr, cfg.DBName = "pyhss", pw, "tcp", "127.0.0.1:3306", "ims_hss_db"
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetConnMaxIdleTime(5 * time.Minute)
	s.db, s.pw = db, pw
	return db, nil
}

// selectCols never includes ki, opc or other key columns.
const selectCols = `s.subscriber_id, s.imsi, s.enabled, COALESCE(s.msisdn,''), a.auc_id, COALESCE(a.iccid,''), COALESCE(a.amf,''),
	COALESCE(i.ims_subscriber_id,0), COALESCE(i.msisdn,''), COALESCE(i.msisdn_list,''), COALESCE(i.ifc_path,''),
	COALESCE(i.scscf,''), i.scscf_timestamp, COALESCE(i.pcscf,''), i.pcscf_timestamp
	FROM subscriber s JOIN auc a ON a.auc_id = s.auc_id LEFT JOIN ims_subscriber i ON i.imsi = s.imsi`

func scanSub(r interface{ Scan(...any) error }) (Subscriber, error) {
	var x Subscriber
	var subMSISDN, imsMSISDN, list string
	var scscfAt, pcscfAt sql.NullTime
	err := r.Scan(&x.SubscriberID, &x.IMSI, &x.Enabled, &subMSISDN, &x.AucID, &x.ICCID, &x.AMF,
		&x.IMSID, &imsMSISDN, &list, &x.IFCPath, &x.SCSCF, &scscfAt, &x.PCSCF, &pcscfAt)
	if err != nil {
		return x, err
	}
	x.MSISDN = imsMSISDN
	if x.MSISDN == "" {
		x.MSISDN = subMSISDN
	}
	x.ExtraMSISDNs = []string{}
	for _, m := range strings.Split(list, ",") {
		if m = strings.TrimSpace(m); m != "" && m != x.MSISDN {
			x.ExtraMSISDNs = append(x.ExtraMSISDNs, m)
		}
	}
	if scscfAt.Valid {
		x.SCSCFAt = &scscfAt.Time
	}
	if pcscfAt.Valid {
		x.PCSCFAt = &pcscfAt.Time
	}
	x.Registered = x.SCSCF != ""
	return x, nil
}

// Page is one page of subscribers.
type Page struct {
	Items []Subscriber `json:"items"`
	Total int          `json:"total"`
}

// List searches by IMSI or MSISDN prefix/substring.
func (s *Service) List(ctx context.Context, query string, limit, offset int) (*Page, error) {
	db, err := s.conn(ctx)
	if err != nil {
		return nil, err
	}
	where, args := "", []any{}
	if q := strings.TrimSpace(strings.TrimPrefix(query, "+")); q != "" {
		like := "%" + strings.NewReplacer("%", `\%`, "_", `\_`).Replace(q) + "%"
		where = ` WHERE s.imsi LIKE ? OR s.msisdn LIKE ? OR i.msisdn LIKE ? OR i.msisdn_list LIKE ? OR a.iccid LIKE ?`
		args = append(args, like, like, like, like, like)
	}
	if syn := s.syntheticIMSIs(ctx); len(syn) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(syn)), ",")
		if where == "" {
			where = ` WHERE s.imsi NOT IN (` + ph + `)`
		} else {
			where = ` WHERE (` + strings.TrimPrefix(where, ` WHERE `) + `) AND s.imsi NOT IN (` + ph + `)`
		}
		for _, i := range syn {
			args = append(args, i)
		}
	}
	out := &Page{Items: []Subscriber{}}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscriber s JOIN auc a ON a.auc_id = s.auc_id LEFT JOIN ims_subscriber i ON i.imsi = s.imsi`+where, args...).Scan(&out.Total); err != nil {
		return nil, fmt.Errorf("HSS database: %w", err)
	}
	rows, err := db.QueryContext(ctx, `SELECT `+selectCols+where+` ORDER BY s.imsi LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("HSS database: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		x, err := scanSub(rows)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, x)
	}
	return out, rows.Err()
}

// Get returns one subscriber.
func (s *Service) Get(ctx context.Context, imsi string) (*Subscriber, error) {
	db, err := s.conn(ctx)
	if err != nil {
		return nil, err
	}
	x, err := scanSub(db.QueryRowContext(ctx, `SELECT `+selectCols+` WHERE s.imsi = ?`, imsi))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	x.Synthetic = s.IsSynthetic(ctx, x.IMSI)
	return &x, err
}

// Find returns the subscriber an IMSI or a phone number (main or extra
// MSISDN) belongs to.
func (s *Service) Find(ctx context.Context, id string) (*Subscriber, error) {
	id = strings.TrimPrefix(strings.TrimSpace(id), "+")
	if !msisdnRe.MatchString(id) && !imsiRe.MatchString(id) {
		return nil, ErrNotFound
	}
	db, err := s.conn(ctx)
	if err != nil {
		return nil, err
	}
	x, err := scanSub(db.QueryRowContext(ctx, `SELECT `+selectCols+
		` WHERE s.imsi = ? OR s.msisdn = ? OR i.msisdn = ? OR CONCAT(',', i.msisdn_list, ',') LIKE ? ORDER BY s.imsi LIMIT 1`,
		id, id, id, "%,"+id+",%"))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	x.Synthetic = s.IsSynthetic(ctx, x.IMSI)
	return &x, err
}

var (
	imsiRe   = regexp.MustCompile(`^[0-9]{15}$`)
	msisdnRe = regexp.MustCompile(`^[0-9]{1,14}$`)
	iccidRe  = regexp.MustCompile(`^[0-9]{18,20}F?$`)
	hex32    = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)
	hex4     = regexp.MustCompile(`^[0-9a-fA-F]{4}$`)
)

func normMSISDN(m string) string {
	return strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(m), " ", ""), "+")
}

// checkMSISDN rejects numbers pyHSS would misread: it treats a 15–16 digit
// identity as an IMSI when resolving SAR/LIR requests.
func checkMSISDN(m string) error {
	if !msisdnRe.MatchString(m) {
		return fmt.Errorf("%w: MSISDN %q must be 1–14 digits (international format, no +)", ErrInvalid, m)
	}
	return nil
}

// validateKeys checks key formats; messages never include the values.
func validateKeys(k *Keys, needKey bool) error {
	k.Ki, k.OPc, k.OP, k.AMF = strings.TrimSpace(k.Ki), strings.TrimSpace(k.OPc), strings.TrimSpace(k.OP), strings.TrimSpace(k.AMF)
	if !needKey && k.Ki == "" && k.OPc == "" && k.OP == "" {
		return nil
	}
	if !hex32.MatchString(k.Ki) {
		return fmt.Errorf("%w: K must be 32 hexadecimal digits", ErrInvalid)
	}
	switch {
	case k.OPc != "" && k.OP != "":
		return fmt.Errorf("%w: give OPc or OP, not both", ErrInvalid)
	case k.OPc != "":
		if !hex32.MatchString(k.OPc) {
			return fmt.Errorf("%w: OPc must be 32 hexadecimal digits", ErrInvalid)
		}
	case k.OP != "":
		if !hex32.MatchString(k.OP) {
			return fmt.Errorf("%w: OP must be 32 hexadecimal digits", ErrInvalid)
		}
		opc, err := DeriveOPc(k.Ki, k.OP)
		if err != nil {
			return err
		}
		k.OPc, k.OP = opc, ""
	default:
		return fmt.Errorf("%w: OPc (or OP) is required", ErrInvalid)
	}
	if k.AMF == "" {
		k.AMF = "8000"
	}
	if !hex4.MatchString(k.AMF) {
		return fmt.Errorf("%w: AMF must be 4 hexadecimal digits", ErrInvalid)
	}
	if k.SQN != nil && *k.SQN < 0 {
		return fmt.Errorf("%w: SQN can't be negative", ErrInvalid)
	}
	k.Ki, k.OPc, k.AMF = strings.ToUpper(k.Ki), strings.ToUpper(k.OPc), strings.ToUpper(k.AMF)
	return nil
}

// DeriveOPc computes OPc = E_K(OP) ⊕ OP (3GPP TS 35.206, Milenage).
func DeriveOPc(kiHex, opHex string) (string, error) {
	k, err1 := hex.DecodeString(kiHex)
	op, err2 := hex.DecodeString(opHex)
	if err1 != nil || err2 != nil || len(k) != 16 || len(op) != 16 {
		return "", fmt.Errorf("%w: K and OP must be 32 hexadecimal digits", ErrInvalid)
	}
	c, err := aes.NewCipher(k)
	if err != nil {
		return "", err
	}
	out := make([]byte, 16)
	c.Encrypt(out, op)
	for i := range out {
		out[i] ^= op[i]
	}
	return strings.ToUpper(hex.EncodeToString(out)), nil
}

func (s *Service) exists(ctx context.Context, db *sql.DB, in Input) error {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM auc WHERE imsi = ?) + (SELECT COUNT(*) FROM subscriber WHERE imsi = ?) + (SELECT COUNT(*) FROM ims_subscriber WHERE imsi = ?)`,
		in.IMSI, in.IMSI, in.IMSI).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("IMSI %s %w", in.IMSI, ErrExists)
	}
	for _, m := range append([]string{in.MSISDN}, in.ExtraMSISDNs...) {
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ims_subscriber WHERE msisdn = ? OR FIND_IN_SET(?, msisdn_list) > 0`, m, m).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("MSISDN %s %w", m, ErrExists)
		}
	}
	if in.ICCID != "" {
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM auc WHERE iccid = ?`, in.ICCID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("ICCID %s %w", in.ICCID, ErrExists)
		}
	}
	return nil
}

// imsAPN returns pyHSS's "ims" APN id, creating it if needed. pyHSS
// requires a default APN on every subscriber; the packet core's own
// subscriber data decides the bearers.
func (s *Service) imsAPN(ctx context.Context, db *sql.DB) (int, error) {
	var id int
	err := db.QueryRowContext(ctx, `SELECT apn_id FROM apn WHERE apn = 'ims' ORDER BY apn_id LIMIT 1`).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	r, err := s.hss.put(ctx, "/apn/", map[string]any{"apn": "ims", "apn_ambr_dl": 0, "apn_ambr_ul": 0, "qci": 5, "arp_priority": 1, "ip_version": 0})
	if err != nil {
		return 0, fmt.Errorf("create the ims APN: %w", err)
	}
	return r.APNID, nil
}

// Create adds a subscriber to pyHSS (AuC, subscriber and IMS subscriber
// records), undoing the records already created if a later step fails.
func (s *Service) Create(ctx context.Context, in Input) (*Subscriber, error) {
	in.IMSI = strings.TrimSpace(in.IMSI)
	in.MSISDN = normMSISDN(in.MSISDN)
	in.ICCID = strings.ToUpper(strings.TrimSpace(in.ICCID))
	if !imsiRe.MatchString(in.IMSI) {
		return nil, fmt.Errorf("%w: IMSI must be 15 digits", ErrInvalid)
	}
	if err := checkMSISDN(in.MSISDN); err != nil {
		return nil, err
	}
	var extras []string
	for _, m := range in.ExtraMSISDNs {
		m = normMSISDN(m)
		if m == "" || m == in.MSISDN {
			continue
		}
		if err := checkMSISDN(m); err != nil {
			return nil, err
		}
		extras = append(extras, m)
	}
	in.ExtraMSISDNs = extras
	if in.ICCID != "" && !iccidRe.MatchString(in.ICCID) {
		return nil, fmt.Errorf("%w: ICCID must be 18–20 digits", ErrInvalid)
	}
	if err := validateKeys(&in.Keys, true); err != nil {
		return nil, err
	}
	db, err := s.conn(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.exists(ctx, db, in); err != nil {
		return nil, err
	}
	apnID, err := s.imsAPN(ctx, db)
	if err != nil {
		return nil, err
	}

	var undo []func()
	rollback := func() {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
	}
	sqn := int64(1)
	if in.SQN != nil {
		sqn = *in.SQN
	}
	auc := map[string]any{"imsi": in.IMSI, "ki": in.Ki, "opc": in.OPc, "amf": in.AMF, "sqn": sqn}
	if in.ICCID != "" {
		auc["iccid"] = in.ICCID
	}
	a, err := s.hss.put(ctx, "/auc/", auc)
	if err != nil {
		return nil, fmt.Errorf("create AuC record: %w", err)
	}
	undo = append(undo, func() { _ = s.hss.del(context.WithoutCancel(ctx), "/auc/"+strconv.Itoa(a.AucID)) })

	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	sub, err := s.hss.put(ctx, "/subscriber/", map[string]any{"imsi": in.IMSI, "auc_id": a.AucID, "default_apn": apnID,
		"apn_list": strconv.Itoa(apnID), "msisdn": in.MSISDN, "enabled": enabled})
	if err != nil {
		rollback()
		return nil, fmt.Errorf("create subscriber record: %w", err)
	}
	undo = append(undo, func() { _ = s.hss.del(context.WithoutCancel(ctx), "/subscriber/"+strconv.Itoa(sub.SubscriberID)) })

	if _, err := s.hss.put(ctx, "/ims_subscriber/", map[string]any{"imsi": in.IMSI, "msisdn": in.MSISDN,
		"msisdn_list": strings.Join(append([]string{in.MSISDN}, in.ExtraMSISDNs...), ","),
		"ifc_path":    defaultIFC, "sh_template_path": defaultShTemplate}); err != nil {
		rollback()
		return nil, fmt.Errorf("create IMS subscriber record: %w", err)
	}
	return s.Get(ctx, in.IMSI)
}

// SetKeys replaces the subscriber's K/OPc (a SIM swap).
func (s *Service) SetKeys(ctx context.Context, imsi string, k Keys) error {
	cur, err := s.Get(ctx, imsi)
	if err != nil {
		return err
	}
	if err := validateKeys(&k, true); err != nil {
		return err
	}
	body := map[string]any{"ki": k.Ki, "opc": k.OPc, "amf": k.AMF}
	if k.SQN != nil {
		body["sqn"] = *k.SQN
	}
	return s.hss.patch(ctx, "/auc/"+strconv.Itoa(cur.AucID), body)
}

// Delete removes the subscriber from pyHSS.
func (s *Service) Delete(ctx context.Context, imsi string) error {
	cur, err := s.Get(ctx, imsi)
	if err != nil {
		return err
	}
	if cur.IMSID != 0 {
		if err := s.hss.del(ctx, "/ims_subscriber/"+strconv.Itoa(cur.IMSID)); err != nil {
			return err
		}
	}
	if err := s.hss.del(ctx, "/subscriber/"+strconv.Itoa(cur.SubscriberID)); err != nil {
		return err
	}
	return s.hss.del(ctx, "/auc/"+strconv.Itoa(cur.AucID))
}

// Numbers are the primary MSISDNs of the enabled subscribers that have
// one, in international digits without "+" (what an SMS to every
// subscriber goes to). Extra numbers are not included: a subscriber is
// one recipient.
func (s *Service) Numbers(ctx context.Context) ([]string, error) {
	db, err := s.conn(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT COALESCE(NULLIF(i.msisdn,''), s.msisdn, '') FROM subscriber s LEFT JOIN ims_subscriber i ON i.imsi = s.imsi WHERE s.enabled = 1 ORDER BY s.imsi`)
	if err != nil {
		return nil, fmt.Errorf("HSS database: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	return out, rows.Err()
}
