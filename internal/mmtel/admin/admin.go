// Package admin is EasyIMS's side of the MMTel services: what the GUI and
// API read and change in a subscriber's supplementary-service document.
// easyims-mmtel serves the same documents to phones over Ut; both write
// through the store's versioned Put, so a phone's change and an
// operator's never overwrite each other unseen.
package admin

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
	"github.com/paulmataruso/easyims/internal/mmtel/store"
	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

// Errors the API maps to HTTP statuses.
var (
	// ErrNotDeployed means the mmtel database does not exist yet.
	ErrNotDeployed = errors.New("MMTel services are not deployed yet: turn them on in MMTel settings and deploy")
	// ErrConflict means the document changed since it was read.
	ErrConflict = errors.New("the services changed since you loaded them (a phone or another administrator): reload and try again")
	// ErrInvalid wraps a document or form the rules refuse.
	ErrInvalid = errors.New("invalid")
	// ErrNotFound means there is no such version.
	ErrNotFound = errors.New("not found")
)

// Store is what the service needs from the mmtel database.
type Store interface {
	Get(ctx context.Context, imsi string) (store.Record, error)
	Put(ctx context.Context, c store.Change) (store.Record, error)
	SetMSISDN(ctx context.Context, imsi, msisdn string) error
	SetUtPassword(ctx context.Context, imsi, ha1, realm string) error
	Delete(ctx context.Context, imsi string) error
	History(ctx context.Context, imsi string, limit int) ([]store.Version, error)
	SubscriberBindings(ctx context.Context, imsi string) ([]store.Binding, error)
	All(ctx context.Context, fn func(store.Record) error) error
}

// Settings are the site's MMTel rules the service applies.
type Settings struct {
	// Domain is the IMS domain (the Ut Digest realm).
	Domain string
	// UserDomain is the home domain of the subscriber with an IMSI: the
	// domain of its private identity (Ut Digest usernames). Nil: Domain.
	UserDomain func(imsi string) string
	Provision  simservs.Provision
	// Forbidden are numbers no forwarding may target (emergency numbers).
	Forbidden   []string
	NumbersOnly bool
	// StoreUnsupported keeps rules with conditions the TAS cannot evaluate
	// (the site's "store unsupported conditions" option).
	StoreUnsupported bool
}

// userDomain is the home domain of the subscriber with imsi.
func (s Settings) userDomain(imsi string) string {
	if s.UserDomain != nil {
		if d := s.UserDomain(imsi); d != "" {
			return d
		}
	}
	return s.Domain
}

// policy is the document policy for an operator edit of existing, which
// may already hold rules with unsupported conditions (kept as they are).
func (s Settings) policy(existing *xcap.Element, own ...string) simservs.Policy {
	return simservs.Policy{Own: own, Forbidden: s.Forbidden, NumbersOnly: s.NumbersOnly, StoreUnsupported: s.StoreUnsupported, Existing: existing}
}

// Service reads and writes subscribers' MMTel documents.
type Service struct {
	open func(ctx context.Context) (Store, error)

	mu sync.Mutex
	st Store
	pw string
	// password and addr open the real database (New).
	password func(ctx context.Context) (string, error)
	addr     string
}

// New returns a service on the mmtel database at addr; password returns
// its password (ErrNotDeployed-wrapping errors when there is none yet).
func New(addr string, password func(ctx context.Context) (string, error)) *Service {
	s := &Service{password: password, addr: addr}
	s.open = s.openDB
	return s
}

// NewWith returns a service on a given store (tests).
func NewWith(st Store) *Service {
	return &Service{open: func(context.Context) (Store, error) { return st, nil }}
}

func (s *Service) openDB(ctx context.Context) (Store, error) {
	pw, err := s.password(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st != nil && s.pw == pw {
		return s.st, nil
	}
	if c, ok := s.st.(*store.Store); ok && c != nil {
		_ = c.Close()
	}
	st, err := store.Open(ctx, s.addr, pw)
	if err != nil {
		return nil, fmt.Errorf("%w (%v)", ErrNotDeployed, err)
	}
	// easyims-mmtel creates the tables on start; doing it here too lets
	// the GUI work before its first start.
	if err := st.Migrate(ctx); err != nil {
		_ = st.Close()
		return nil, err
	}
	s.st, s.pw = st, pw
	return st, nil
}

// Binding is an address a subscriber's phone registered from (Ut
// requests from it need no password).
type UtBinding struct {
	Address string    `json:"address"`
	IMPU    string    `json:"impu"`
	Expires time.Time `json:"expires"`
}

// SubscriberServices is one subscriber's services as the GUI shows them.
type SubscriberServices struct {
	IMSI   string `json:"imsi"`
	MSISDN string `json:"msisdn"`
	// Exists is false until the services are first written (by the GUI,
	// provisioning or the phone's first Ut request); the form then shows
	// the defaults.
	Exists    bool          `json:"exists"`
	Form      simservs.Form `json:"form"`
	XML       string        `json:"xml" doc:"The simservs document (TS 24.623) as phones read it over Ut"`
	ETag      string        `json:"etag"`
	Version   int           `json:"version" doc:"Pass back as expect when saving"`
	DND       bool          `json:"dnd" doc:"Do Not Disturb (network-side, not part of the document)"`
	UpdatedAt *time.Time    `json:"updated_at,omitempty" required:"false"`
	UpdatedBy string        `json:"updated_by" doc:"source:actor of the last change (ut, gui, provision, rollback)"`
	// Ut access.
	HasUtPassword bool        `json:"has_ut_password"`
	LastUtAt      *time.Time  `json:"last_ut_at,omitempty" required:"false"`
	LastUtIP      string      `json:"last_ut_ip"`
	LastUtAgent   string      `json:"last_ut_agent"`
	Bindings      []UtBinding `json:"bindings"`
}

func provisioned(set Settings) []byte {
	d := simservs.NewDocument(set.Provision)
	xcap.Indent(d)
	return xcap.MarshalDocument(d)
}

func (s *Service) view(ctx context.Context, st Store, imsi, msisdn string, set Settings) (*SubscriberServices, error) {
	rec, err := st.Get(ctx, imsi)
	out := &SubscriberServices{IMSI: imsi, MSISDN: msisdn, Bindings: []UtBinding{}}
	switch {
	case errors.Is(err, store.ErrNotFound):
		out.XML = string(provisioned(set))
	case err != nil:
		return nil, err
	default:
		out.Exists, out.XML, out.ETag, out.Version, out.DND = true, string(rec.Doc), rec.ETag, rec.Version, rec.DND
		t := rec.UpdatedAt
		out.UpdatedAt, out.UpdatedBy = &t, rec.UpdatedBy
		out.HasUtPassword, out.LastUtAt, out.LastUtIP, out.LastUtAgent = rec.HasUtPass, rec.LastUtAt, rec.LastUtIP, rec.LastUtUA
		if out.MSISDN == "" {
			out.MSISDN = rec.MSISDN
		}
	}
	doc, err := simservs.ParseDocument([]byte(out.XML))
	if err != nil {
		return nil, fmt.Errorf("stored document of %s: %w", imsi, err)
	}
	out.Form = simservs.FormOf(doc)
	bs, err := st.SubscriberBindings(ctx, imsi)
	if err != nil {
		return nil, err
	}
	for _, b := range bs {
		out.Bindings = append(out.Bindings, UtBinding{Address: b.Addr, IMPU: b.IMPU, Expires: b.Expires})
	}
	return out, nil
}

// Get returns a subscriber's services (the defaults when none are stored).
func (s *Service) Get(ctx context.Context, imsi, msisdn string, set Settings) (*SubscriberServices, error) {
	st, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	return s.view(ctx, st, imsi, msisdn, set)
}

// write stores doc (already checked) based on version expect, or creates
// the record when exists is false.
func (s *Service) write(ctx context.Context, st Store, cur *SubscriberServices, doc *xcap.Element, dnd bool, source, actor, summary string) (*SubscriberServices, error) {
	xcap.Indent(doc)
	b := xcap.MarshalDocument(doc)
	if cur.Exists && string(b) == cur.XML && dnd == cur.DND {
		return cur, nil
	}
	expect := cur.Version
	if !cur.Exists {
		expect = 0
	}
	_, err := st.Put(ctx, store.Change{IMSI: cur.IMSI, MSISDN: digits(cur.MSISDN), Doc: b, DND: dnd, Expect: expect,
		Source: source, Actor: actor, Summary: summary})
	if errors.Is(err, store.ErrConflict) {
		return nil, ErrConflict
	}
	if err != nil {
		return nil, err
	}
	return s.view(ctx, st, cur.IMSI, cur.MSISDN, Settings{})
}

func (s *Service) current(ctx context.Context, imsi, msisdn string, expect int, set Settings) (Store, *SubscriberServices, *xcap.Element, error) {
	st, err := s.open(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	cur, err := s.view(ctx, st, imsi, msisdn, set)
	if err != nil {
		return nil, nil, nil, err
	}
	if cur.Exists && expect != cur.Version {
		return nil, nil, nil, ErrConflict
	}
	doc, err := simservs.ParseDocument([]byte(cur.XML))
	if err != nil {
		return nil, nil, nil, err
	}
	return st, cur, doc, nil
}

func invalid(err error) error { return fmt.Errorf("%w: %v", ErrInvalid, err) }

func own(cur *SubscriberServices) []string {
	out := []string{cur.IMSI}
	if cur.MSISDN != "" {
		out = append(out, cur.MSISDN, "+"+digits(cur.MSISDN))
	}
	return out
}

// PutForm saves the GUI form. Services listed in form.Provisioned are
// added or removed (an operator may; a phone may not).
func (s *Service) PutForm(ctx context.Context, imsi, msisdn string, f simservs.Form, expect int, actor string, set Settings) (*SubscriberServices, error) {
	st, cur, doc, err := s.current(ctx, imsi, msisdn, expect, set)
	if err != nil {
		return nil, err
	}
	for _, p := range f.Provisioned {
		if !contains(simservs.ServiceNames, p) {
			return nil, invalid(fmt.Errorf("unknown service %q", p))
		}
	}
	nd := simservs.Reprovision(doc, f.Provisioned, set.Provision)
	nd, err = simservs.ApplyForm(nd, f)
	if err != nil {
		return nil, invalid(err)
	}
	if err := simservs.Check(nd, nil, set.policy(doc, own(cur)...)); err != nil {
		return nil, invalid(err)
	}
	summary := simservs.DescribeChange(cur.Form, simservs.FormOf(nd))
	if !cur.Exists {
		summary = "Created in EasyIMS: " + summary
	}
	return s.write(ctx, st, cur, nd, cur.DND, store.SourceGUI, actor, summary)
}

// PutXML saves a whole document edited as XML.
func (s *Service) PutXML(ctx context.Context, imsi, msisdn, xml string, expect int, actor string, set Settings) (*SubscriberServices, error) {
	st, cur, existing, err := s.current(ctx, imsi, msisdn, expect, set)
	if err != nil {
		return nil, err
	}
	nd, err := simservs.ParseDocument([]byte(xml))
	if err != nil {
		return nil, invalid(err)
	}
	if err := simservs.Check(nd, nil, set.policy(existing, own(cur)...)); err != nil {
		return nil, invalid(err)
	}
	return s.write(ctx, st, cur, nd, cur.DND, store.SourceGUI, actor, "Edited as XML: "+simservs.DescribeChange(cur.Form, simservs.FormOf(nd)))
}

// SetDND switches Do Not Disturb.
func (s *Service) SetDND(ctx context.Context, imsi, msisdn string, on bool, expect int, actor string, set Settings) (*SubscriberServices, error) {
	st, cur, doc, err := s.current(ctx, imsi, msisdn, expect, set)
	if err != nil {
		return nil, err
	}
	return s.write(ctx, st, cur, doc, on, store.SourceGUI, actor, "Do Not Disturb "+map[bool]string{true: "on", false: "off"}[on])
}

// Version is one entry of a subscriber's history.
type ServicesVersion struct {
	Version   int       `json:"version"`
	Source    string    `json:"source" enum:"ut,gui,provision,rollback,code,restore"`
	Actor     string    `json:"actor"`
	Summary   string    `json:"summary"`
	DND       bool      `json:"dnd"`
	XML       string    `json:"xml"`
	CreatedAt time.Time `json:"created_at"`
}

// History lists the last changes, newest first.
func (s *Service) History(ctx context.Context, imsi string) ([]ServicesVersion, error) {
	st, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	vs, err := st.History(ctx, imsi, 50)
	if err != nil {
		return nil, err
	}
	out := make([]ServicesVersion, 0, len(vs))
	for _, v := range vs {
		out = append(out, ServicesVersion{Version: v.Version, Source: v.Source, Actor: v.Actor, Summary: v.Summary, DND: v.DND, XML: string(v.Doc), CreatedAt: v.CreatedAt})
	}
	return out, nil
}

// Rollback restores an earlier version (as a new version).
func (s *Service) Rollback(ctx context.Context, imsi, msisdn string, version, expect int, actor string, set Settings) (*SubscriberServices, error) {
	st, cur, existing, err := s.current(ctx, imsi, msisdn, expect, set)
	if err != nil {
		return nil, err
	}
	if !cur.Exists {
		return nil, ErrNotFound
	}
	vs, err := st.History(ctx, imsi, 50)
	if err != nil {
		return nil, err
	}
	for _, v := range vs {
		if v.Version != version {
			continue
		}
		nd, err := simservs.ParseDocument(v.Doc)
		if err != nil {
			return nil, err
		}
		// The rules may have changed since (a newly forbidden target).
		if err := simservs.Check(nd, nil, set.policy(existing, own(cur)...)); err != nil {
			return nil, invalid(err)
		}
		return s.write(ctx, st, cur, nd, v.DND, store.SourceRollback, actor, fmt.Sprintf("Restored version %d", version))
	}
	return nil, ErrNotFound
}

// UtUsernames are the Digest usernames a phone may use: its IMSI, MSISDN
// with and without +, and the private identity (domain: the subscriber's
// home domain).
func UtUsernames(imsi, msisdn, domain string) []string {
	out := []string{imsi, imsi + "@" + domain}
	if m := digits(msisdn); m != "" {
		out = append(out, m, "+"+m, "sip:+"+m+"@"+domain, "tel:+"+m)
	}
	return out
}

// SetUtPassword sets (or with "" clears) the subscriber's Ut password:
// for phones that use Ut from an address they did not register from.
func (s *Service) SetUtPassword(ctx context.Context, imsi, msisdn, password string, set Settings) error {
	st, err := s.open(ctx)
	if err != nil {
		return err
	}
	if _, err := st.Get(ctx, imsi); errors.Is(err, store.ErrNotFound) {
		if _, err := st.Put(ctx, store.Change{IMSI: imsi, MSISDN: digits(msisdn), Doc: provisioned(set), Source: store.SourceProvision,
			Summary: "Created with the Ut password"}); err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
	} else if err != nil {
		return err
	}
	if password == "" {
		return st.SetUtPassword(ctx, imsi, "", "")
	}
	if len(password) < 8 || len(password) > 128 {
		return invalid(errors.New("the Ut password must be 8–128 characters"))
	}
	return st.SetUtPassword(ctx, imsi, store.HA1Set(set.Domain, password, UtUsernames(imsi, msisdn, set.userDomain(imsi))...), set.Domain)
}

// Provision creates the default document for each subscriber without one
// and returns how many it created.
func (s *Service) Provision(ctx context.Context, subs map[string]string, actor string, set Settings) (int, error) {
	st, err := s.open(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	doc := provisioned(set)
	for imsi, msisdn := range subs {
		_, err := st.Put(ctx, store.Change{IMSI: imsi, MSISDN: digits(msisdn), Doc: doc, Source: store.SourceProvision, Actor: actor,
			Summary: "Provisioned with the default services"})
		switch {
		case errors.Is(err, store.ErrConflict):
		case err != nil:
			return n, err
		default:
			n++
		}
	}
	return n, nil
}

// ServicesBackup is one subscriber's MMTel data as a subscriber backup
// holds it. UtHA1 is password-equivalent: it exists only inside encrypted
// backups and in memory.
type ServicesBackup struct {
	Doc     string `json:"doc"`
	DND     bool   `json:"dnd"`
	UtHA1   string `json:"ut_ha1,omitempty"`
	UtRealm string `json:"ut_realm,omitempty"`
}

// Export reads every stored subscriber's services, by IMSI.
func (s *Service) Export(ctx context.Context) (map[string]ServicesBackup, error) {
	st, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	all, ok := st.(interface {
		All(ctx context.Context, fn func(store.Record) error) error
	})
	if !ok {
		return nil, errors.New("the MMTel store can't list its records")
	}
	out := map[string]ServicesBackup{}
	err = all.All(ctx, func(r store.Record) error {
		b := ServicesBackup{Doc: string(r.Doc), DND: r.DND}
		if h := r.HA1(); h != "" {
			b.UtHA1, b.UtRealm = h, r.UtRealm
		}
		out[r.IMSI] = b
		return nil
	})
	return out, err
}

// RestoreServices makes a subscriber's services those of b (from a
// subscriber backup). The document is checked against the same rules as
// any other change; it reports whether anything changed.
func (s *Service) RestoreServices(ctx context.Context, imsi, msisdn string, b ServicesBackup, actor string, set Settings) (bool, error) {
	st, err := s.open(ctx)
	if err != nil {
		return false, err
	}
	doc, err := simservs.ParseDocument([]byte(b.Doc))
	if err != nil {
		return false, invalid(err)
	}
	own := []string{imsi}
	if m := digits(msisdn); m != "" {
		own = append(own, m, "+"+m)
	}
	if err := simservs.Check(doc, nil, set.policy(nil, own...)); err != nil {
		return false, invalid(err)
	}
	cur, err := st.Get(ctx, imsi)
	changed := false
	switch {
	case errors.Is(err, store.ErrNotFound):
		if _, err := st.Put(ctx, store.Change{IMSI: imsi, MSISDN: digits(msisdn), Doc: []byte(b.Doc), DND: b.DND, Source: store.SourceRestore,
			Actor: actor, Summary: "Restored from a subscriber backup"}); err != nil {
			return false, err
		}
		changed = true
	case err != nil:
		return false, err
	case string(cur.Doc) != b.Doc || cur.DND != b.DND:
		if _, err := st.Put(ctx, store.Change{IMSI: imsi, MSISDN: digits(msisdn), Doc: []byte(b.Doc), DND: b.DND, Expect: cur.Version,
			Source: store.SourceRestore, Actor: actor, Summary: "Restored from a subscriber backup"}); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return false, ErrConflict
			}
			return false, err
		}
		changed = true
	}
	if cur.HA1() != b.UtHA1 || (b.UtHA1 != "" && cur.UtRealm != b.UtRealm) {
		if err := st.SetUtPassword(ctx, imsi, b.UtHA1, b.UtRealm); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

// Delete removes a subscriber's services (the subscriber was deleted).
func (s *Service) Delete(ctx context.Context, imsi string) error {
	st, err := s.open(ctx)
	if err != nil {
		return err
	}
	return st.Delete(ctx, imsi)
}

// SyncMSISDN keeps the number phones are found by in step with the HSS.
func (s *Service) SyncMSISDN(ctx context.Context, imsi, msisdn string) error {
	st, err := s.open(ctx)
	if err != nil {
		return err
	}
	return st.SetMSISDN(ctx, imsi, digits(msisdn))
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// UnsupportedSubscriber is a subscriber whose services hold rules the TAS
// cannot evaluate.
type UnsupportedSubscriber struct {
	IMSI   string                     `json:"imsi"`
	MSISDN string                     `json:"msisdn"`
	Rules  []simservs.UnsupportedRule `json:"rules"`
}

// Unsupported lists the subscribers that have stored rules with conditions
// the TAS cannot evaluate: a barring rule among them does not bar (unless
// the site treats unknown barring conditions as a match), a forwarding
// rule never forwards.
func (s *Service) Unsupported(ctx context.Context) ([]UnsupportedSubscriber, error) {
	st, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	out := []UnsupportedSubscriber{}
	err = st.All(ctx, func(r store.Record) error {
		doc, err := simservs.ParseDocument(r.Doc)
		if err != nil {
			return nil // a document that does not parse is reported elsewhere
		}
		if rules := simservs.FindUnsupported(doc); len(rules) > 0 {
			out = append(out, UnsupportedSubscriber{IMSI: r.IMSI, MSISDN: r.MSISDN, Rules: rules})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IMSI < out[j].IMSI })
	return out, nil
}
