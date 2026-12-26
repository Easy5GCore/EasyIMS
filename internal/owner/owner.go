// Package owner keeps the EasyManager that owns this EasyIMS node: the
// owner code the node shows, the claim that turns it into an owner record
// and an owner token (the protocol is EasyCore-HA's ownerclaim package, Spec
// EasyIMS), the owned areas EasyManager alone changes while it owns the node,
// single sign-on, and the release that leaves EasyIMS standalone with its
// configuration intact. The contract is docs/guides/easymanager-ownership.md.
//
// The owner record and the code live in the management database, so an
// EasyIMS HA pair (whose database is replicated) shares them.
package owner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/secrets"
)

// AccountName names the owner's service account and its token.
const AccountName = "easymanager-owner"

// Errors of the service (besides ownerclaim's protocol errors).
var (
	ErrOwned     = errors.New("this node already has an owner")
	ErrNotOwned  = errors.New("this node has no owner")
	ErrNoTLS     = errors.New("this node serves no HTTPS certificate: an owner code needs one (the manager pins it)")
	ErrAddress   = errors.New("the owner code needs the node's management address: give it (the address the core reaches this node on)")
	ErrInvalid   = errors.New("invalid owner record")
	ErrRateLimit = errors.New("too many claim attempts from this address: wait and try again")
	ErrAccount   = errors.New("a service account named " + AccountName + " exists that no claim made: rename or delete it first")
)

// Record is the owner of this node. Nothing in it is secret.
type Record struct {
	InstanceID      string        `json:"instance_id" doc:"The owning EasyManager's instance ID"`
	Name            string        `json:"name" doc:"The owning EasyManager's display name"`
	Product         string        `json:"product" doc:"easymanager"`
	Version         string        `json:"version"`
	URL             string        `json:"url" doc:"EasyManager's web URL (set by PUT /owner; the banner's Open EasyManager button opens it)"`
	Management      string        `json:"management,omitempty" doc:"EasyManager's management IP (set by PUT /owner)"`
	Transit         string        `json:"transit,omitempty" doc:"EasyManager's transit IP (set by PUT /owner)"`
	Address         string        `json:"address,omitempty" doc:"EasyManager's own address (set by PUT /owner)"`
	Nodes           []ManagerNode `json:"nodes" doc:"EasyManager's nodes: API URL and certificate pin each, and for a pair each node's role, addresses and health as EasyManager last told"`
	CallerAddresses []string      `json:"caller_addresses" doc:"The addresses EasyManager calls from: the owner token works only from them (empty: from anywhere)"`
	ClaimedAt       time.Time     `json:"claimed_at"`
	ClaimedFrom     string        `json:"claimed_from" doc:"The address the claim came from"`
	UpdatedAt       time.Time     `json:"updated_at"`
	AccountID       uint64        `json:"account_id" doc:"The owner's service account (Administration → Service accounts)"`
	Account         string        `json:"account" example:"easymanager-owner"`
	TokenPrefix     string        `json:"token_prefix" doc:"The owner token's prefix (eims_<prefix>_...); never the token"`
}

// CodeInfo describes the node's owner code without its secret.
type CodeInfo struct {
	ID          string               `json:"id"`
	State       string               `json:"state" enum:"waiting,contacted,expired,burnt,used" doc:"waiting: not used yet; contacted: a core proved it and may claim; expired; burnt (revoked, or too many wrong attempts); used (claimed)"`
	Address     string               `json:"address" doc:"The management address and port the code names" example:"192.0.2.10:443"`
	Fingerprint string               `json:"fingerprint" doc:"The HTTPS certificate fingerprint the code names"`
	CreatedAt   time.Time            `json:"created_at"`
	ExpiresAt   time.Time            `json:"expires_at"`
	CreatedBy   string               `json:"created_by"`
	Failures    int                  `json:"failures" doc:"Wrong proofs so far (the code is burnt at 5)"`
	ContactedBy *ownerclaim.CoreInfo `json:"contacted_by,omitempty" doc:"The last core that proved the code"`
	ContactedAt *time.Time           `json:"contacted_at,omitempty"`
}

// Status is who owns this node and its owner code.
type Status struct {
	Owned bool    `json:"owned"`
	Owner *Record `json:"owner,omitempty" doc:"The owning EasyManager (absent when standalone)"`
	// Areas are the owned areas (empty when standalone).
	Areas []string  `json:"areas" doc:"The areas only the owner changes while the node is owned (see the guide)"`
	Code  *CodeInfo `json:"code,omitempty" doc:"The node's owner code, without its secret (absent: none made)"`
	// InstanceID is this EasyDNS's own instance ID.
	InstanceID string `json:"instance_id" doc:"This EasyIMS's instance ID (both nodes of an EasyIMS HA pair report the same one)"`
}

// Accounts is what the service needs of auth.Service.
type Accounts interface {
	ServiceAccounts(ctx context.Context) ([]auth.ServiceAccount, error)
	CreateServiceAccount(ctx context.Context, name, description string, roles []string) (uint64, error)
	SetServiceAccountDescription(ctx context.Context, id uint64, description string) error
	DeleteServiceAccount(ctx context.Context, id uint64) error
	CreateTokenWith(ctx context.Context, userID uint64, name string, o auth.TokenOptions) (*auth.CreatedToken, error)
	ListAPITokens(ctx context.Context, userID uint64) ([]auth.APIToken, error)
	RevokeAPIToken(ctx context.Context, id, userID uint64) error
	SetTokenSources(ctx context.Context, tokenID uint64, sources []string) error
	SetTokenExpiry(ctx context.Context, tokenID uint64, at time.Time) error
}

// Options configure the service.
type Options struct {
	DB       *sql.DB
	Box      *secrets.Box
	Accounts Accounts
	// Audit records codes, claims, updates, rotations and releases (nil:
	// not recorded).
	Audit *audit.Logger
	// Instance is this EasyIMS's instance ID (nil: "").
	Instance func(ctx context.Context) (string, error)
	Version  string
	Log      *slog.Logger
	Now      func() time.Time
	// CodeTTL is how long a code is valid (0: ownerclaim.CodeTTL).
	CodeTTL time.Duration
	// ClaimRate and ClaimBurst limit the claim requests per address (0:
	// one every 10 seconds, a burst of 6).
	ClaimRate  rate.Limit
	ClaimBurst int
}

// Service keeps the owner.
type Service struct {
	o Options

	// mu serialises every change of the code and the owner record.
	mu sync.Mutex

	lmu      sync.Mutex
	limiters map[string]*limiter
}

type limiter struct {
	l    *rate.Limiter
	seen time.Time
}

// New returns the service.
func New(o Options) *Service {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.ClaimRate == 0 {
		o.ClaimRate = rate.Every(10 * time.Second)
	}
	if o.ClaimBurst == 0 {
		o.ClaimBurst = 6
	}
	return &Service{o: o, limiters: map[string]*limiter{}}
}

func (s *Service) audit(ctx context.Context, e audit.Entry) {
	if s.o.Audit == nil {
		return
	}
	if err := s.o.Audit.Write(context.WithoutCancel(ctx), e); err != nil {
		s.o.Log.Error("audit write failed", "action", e.Action, "err", err)
	}
}

func (s *Service) instance(ctx context.Context) string {
	if s.o.Instance == nil {
		return ""
	}
	id, err := s.o.Instance(ctx)
	if err != nil {
		s.o.Log.Warn("owner: instance ID", "err", err)
	}
	return id
}

// Current is the owner (nil: standalone).
func (s *Service) Current(ctx context.Context) (*Record, error) {
	return s.loadRecord(ctx, s.o.DB)
}

// IsOwner reports whether the principal is the owner's service account
// using its token.
func IsOwner(r *Record, p *auth.Principal) bool {
	return r != nil && p != nil && p.UserID == r.AccountID && (p.Via == "token" || p.ViaOwner)
}

// IsOwnerToken reports whether the principal is the owner's token itself
// (not an SSO session): only it may call the owner-only operations.
func IsOwnerToken(r *Record, p *auth.Principal) bool {
	return r != nil && p != nil && p.Via == "token" && p.UserID == r.AccountID
}

// Status says who owns the node and describes its code.
func (s *Service) Status(ctx context.Context) (*Status, error) {
	rec, err := s.Current(ctx)
	if err != nil {
		return nil, err
	}
	st := &Status{Owned: rec != nil, Owner: rec, Areas: []string{}, InstanceID: s.instance(ctx)}
	if rec != nil {
		st.Areas = AreaNames()
	}
	o, by, err := s.loadOffer(ctx, s.o.DB)
	if err != nil {
		return nil, err
	}
	if o != nil {
		st.Code = s.codeInfo(o, by)
	}
	return st, nil
}

func (s *Service) codeInfo(o *ownerclaim.Offer, by string) *CodeInfo {
	ci := &CodeInfo{ID: o.ID, State: o.State(s.now()), Address: o.Address, Fingerprint: o.Fingerprint, CreatedAt: o.Created,
		ExpiresAt: o.Expires, CreatedBy: by, Failures: o.Failures, ContactedBy: o.HelloFrom}
	if !o.HelloAt.IsZero() {
		t := o.HelloAt
		ci.ContactedAt = &t
	}
	return ci
}

// NewCode is a fresh owner code: the pasteable string (shown once) and
// its description.
type NewCode struct {
	Code string   `json:"code" doc:"The owner code: paste it into EasyManager (shown once; one use, valid one hour)" example:"eims-owner1:AQTAAAIK..."`
	Info CodeInfo `json:"info"`
}

// MakeCode makes a new owner code for the node at addr whose HTTPS
// certificate has fingerprint; it replaces the open one.
func (s *Service) MakeCode(ctx context.Context, addr netip.AddrPort, fingerprint string, actor audit.Actor) (*NewCode, error) {
	if fingerprint == "" {
		return nil, ErrNoTLS
	}
	if !addr.IsValid() || addr.Addr().IsUnspecified() || addr.Port() == 0 {
		return nil, ErrAddress
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.Current(ctx)
	if err != nil {
		return nil, err
	}
	if rec != nil {
		return nil, fmt.Errorf("%w: EasyManager %s; release it there first", ErrOwned, rec.Name)
	}
	o, err := ownerclaim.EasyIMS.NewOffer(netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port()), fingerprint, s.now(), s.o.CodeTTL)
	if err != nil {
		return nil, err
	}
	if err := s.putOffer(ctx, o, actor.Name); err != nil {
		return nil, err
	}
	s.audit(ctx, audit.Entry{Actor: actor, Action: "owner.code_create", TargetType: "owner_code", TargetID: o.ID,
		Details: map[string]any{"address": o.Address, "fingerprint": o.Fingerprint, "expires_at": o.Expires}})
	return &NewCode{Code: o.Code(), Info: *s.codeInfo(o, actor.Name)}, nil
}

// RevokeCode deletes the owner code (ownerclaim.ErrNoCode: none).
func (s *Service) RevokeCode(ctx context.Context, actor audit.Actor) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, _, err := s.loadOffer(ctx, s.o.DB)
	if err != nil {
		return err
	}
	if o == nil {
		return ownerclaim.EasyIMS.Err(ownerclaim.ErrNoCode)
	}
	if _, err := s.deleteOffer(ctx, s.o.DB); err != nil {
		return err
	}
	s.audit(ctx, audit.Entry{Actor: actor, Action: "owner.code_revoke", TargetType: "owner_code", TargetID: o.ID})
	return nil
}

// Allow reports whether a claim request from ip may go on, and if not how
// long to wait.
func (s *Service) Allow(ip string) (bool, time.Duration) {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	now := time.Now()
	for k, l := range s.limiters {
		if now.Sub(l.seen) > 30*time.Minute {
			delete(s.limiters, k)
		}
	}
	l, ok := s.limiters[ip]
	if !ok {
		l = &limiter{l: rate.NewLimiter(s.o.ClaimRate, s.o.ClaimBurst)}
		s.limiters[ip] = l
	}
	l.seen = now
	r := l.l.ReserveN(now, 1)
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return false, d
	}
	return true, 0
}

func (s *Service) self(ctx context.Context, o *ownerclaim.Offer) ownerclaim.NodeInfo {
	h, _ := os.Hostname()
	return ownerclaim.NodeInfo{InstanceID: s.instance(ctx), Hostname: h, Version: s.o.Version, Address: o.Address, Fingerprint: o.Fingerprint}
}

// Hello answers a core's hello (the first step of a claim).
func (s *Service) Hello(ctx context.Context, ip string, h ownerclaim.Hello) (*ownerclaim.HelloReply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.Current(ctx)
	if err != nil {
		return nil, err
	}
	if rec != nil {
		return nil, fmt.Errorf("%w: EasyManager %s", ErrOwned, rec.Name)
	}
	o, _, err := s.loadOffer(ctx, s.o.DB)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, ownerclaim.EasyIMS.Err(ownerclaim.ErrNoCode)
	}
	if err := s.callerOK(ctx, ip, "hello", o); err != nil {
		return nil, err
	}
	r, perr := o.AcceptHello(h, s.self(ctx, o), s.now())
	if err := s.saveOfferState(ctx, s.o.DB, o); err != nil {
		return nil, err
	}
	if perr != nil {
		s.refused(ctx, ip, "hello", h.Core, o, perr)
		return nil, perr
	}
	return &r, nil
}

// refused audits a wrong proof (each counts toward burning the code).
func (s *Service) refused(ctx context.Context, ip, step string, core ownerclaim.CoreInfo, o *ownerclaim.Offer, err error) {
	var pe *ownerclaim.Error
	if !errors.As(err, &pe) || pe.Code != ownerclaim.ErrBadProof.Code {
		return
	}
	s.audit(ctx, audit.Entry{Actor: audit.Actor{Type: "anonymous", IP: ip}, Action: "owner.claim", TargetType: "owner_code", TargetID: o.ID,
		Result: audit.ResultDenied, Error: pe.Code, Details: map[string]any{"step": step, "core": core.Name, "core_instance_id": core.InstanceID,
			"failures": o.Failures, "burnt": o.Burnt}})
}

// Claim checks a core's claim, makes the owner record, the owner's
// service account and its token, spends the code and answers with the
// token sealed.
func (s *Service) Claim(ctx context.Context, ip string, c ownerclaim.Claim) (*ownerclaim.ClaimReply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.Current(ctx)
	if err != nil {
		return nil, err
	}
	if rec != nil {
		return nil, fmt.Errorf("%w: EasyManager %s", ErrOwned, rec.Name)
	}
	o, _, err := s.loadOffer(ctx, s.o.DB)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, ownerclaim.EasyIMS.Err(ownerclaim.ErrNoCode)
	}
	if err := s.callerOK(ctx, ip, "claim", o); err != nil {
		return nil, err
	}
	now := s.now()
	acc, perr := o.AcceptClaim(c, now)
	if err := s.saveOfferState(ctx, s.o.DB, o); err != nil {
		return nil, err
	}
	if perr != nil {
		s.refused(ctx, ip, "claim", ownerclaim.CoreInfo{InstanceID: c.Owner.InstanceID, Name: c.Owner.Name}, o, perr)
		return nil, perr
	}
	r, err := checkOwner(c.Owner, "")
	if err != nil {
		return nil, err
	}
	if len(r.CallerAddresses) > 0 {
		if a, err := netip.ParseAddr(ip); err == nil && !covers(r.CallerAddresses, a) {
			return nil, fmt.Errorf("%w: the claim came from %s, which caller_addresses does not cover (the owner token would not work from there)", ErrInvalid, ip)
		}
	}
	r.ClaimedAt, r.UpdatedAt, r.ClaimedFrom = now, now, ip
	tok, err := s.makeOwner(ctx, r)
	if err != nil {
		return nil, err
	}
	o.MarkUsed(now)
	if err := s.saveOfferState(ctx, s.o.DB, o); err != nil {
		s.o.Log.Error("owner: spend the code", "err", err)
	}
	reply, err := acc.Reply(tok.Token, tok.Prefix, AccountName, s.self(ctx, o))
	if err != nil {
		return nil, err
	}
	s.audit(ctx, audit.Entry{Actor: audit.Actor{Type: "anonymous", IP: ip, Name: "EasyManager " + r.Name}, Action: "owner.claim",
		TargetType: "owner", TargetID: r.InstanceID, Details: map[string]any{"name": r.Name, "nodes": r.Nodes,
			"caller_addresses": r.CallerAddresses, "account": AccountName, "token_prefix": tok.Prefix, "code_id": o.ID}})
	s.o.Log.Info("owner: claimed", "core", r.Name, "instance_id", r.InstanceID, "from", ip, "token_prefix", tok.Prefix)
	return &reply, nil
}

// makeOwner creates the service account, its token and the owner record.
func (s *Service) makeOwner(ctx context.Context, r *Record) (*auth.CreatedToken, error) {
	accts, err := s.o.Accounts.ServiceAccounts(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range accts {
		if a.Name != AccountName {
			continue
		}
		// One left by an earlier claim (its record gone): replace it.
		if err := s.o.Accounts.DeleteServiceAccount(ctx, a.ID); err != nil {
			return nil, err
		}
	}
	id, err := s.o.Accounts.CreateServiceAccount(ctx, AccountName, describe(r), []string{"admin"})
	if errors.Is(err, auth.ErrConflict) {
		return nil, ErrAccount
	}
	if err != nil {
		return nil, err
	}
	tok, err := s.o.Accounts.CreateTokenWith(ctx, id, AccountName, auth.TokenOptions{AllowedSources: sourcesOf(r.CallerAddresses)})
	if err != nil {
		_ = s.o.Accounts.DeleteServiceAccount(ctx, id)
		return nil, err
	}
	r.AccountID, r.Account, r.TokenPrefix = id, AccountName, tok.Prefix
	if err := s.insertRecord(ctx, r); err != nil {
		_ = s.o.Accounts.DeleteServiceAccount(ctx, id)
		return nil, err
	}
	return tok, nil
}

// ManagerURL is where EasyManager's web UI is: the record's url, else its
// first node's URL.
func (r *Record) ManagerURL() string {
	if r == nil {
		return ""
	}
	if r.URL != "" {
		return r.URL
	}
	if len(r.Nodes) > 0 {
		return r.Nodes[0].URL
	}
	return ""
}

func describe(r *Record) string {
	d := "EasyManager " + r.Name + " owns this appliance (instance " + r.InstanceID + "); made by its claim"
	if len(d) > 200 {
		d = d[:200]
	}
	return d
}

// sourcesOf is a token's allowed sources: nil (anywhere) for none.
func sourcesOf(cidrs []string) []string {
	if len(cidrs) == 0 {
		return nil
	}
	return cidrs
}

func covers(cidrs []string, a netip.Addr) bool {
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil && p.Contains(a.Unmap()) {
			return true
		}
	}
	return false
}

// checkOwner validates and normalises what the core registers.
func checkOwner(o ownerclaim.Owner, rawURL string) (*Record, error) {
	bad := func(f string, a ...any) error { return fmt.Errorf("%w: "+f, append([]any{ErrInvalid}, a...)...) }
	r := &Record{InstanceID: strings.TrimSpace(o.InstanceID), Name: strings.TrimSpace(o.Name), Product: strings.TrimSpace(o.Product),
		Version: strings.TrimSpace(o.Version)}
	if r.Product == "" {
		r.Product = "easymanager"
	}
	if u := strings.TrimSpace(rawURL); u != "" {
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" || len(u) > 255 {
			return nil, bad("url is an http(s) URL of at most 255 characters")
		}
		r.URL = strings.TrimRight(pu.String(), "/")
	}
	switch {
	case r.InstanceID == "" || len(r.InstanceID) > 64:
		return nil, bad("instance_id is 1-64 characters")
	case r.Name == "" || len(r.Name) > 128:
		return nil, bad("name is 1-128 characters")
	case len(r.Product) > 64 || len(r.Version) > 64:
		return nil, bad("product and version are at most 64 characters")
	case len(o.Nodes) == 0 || len(o.Nodes) > 4:
		return nil, bad("nodes lists the core's 1-4 nodes")
	case len(o.CallerAddresses) > 16:
		return nil, bad("caller_addresses has at most 16 entries")
	}
	var nodes []ownerclaim.OwnerNode
	for i, n := range o.Nodes {
		u, err := url.Parse(strings.TrimSpace(n.URL))
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, bad("nodes[%d].url is an https URL", i)
		}
		fp, err := ownerclaim.NormFingerprint(n.Fingerprint)
		if err != nil {
			return nil, bad("nodes[%d].fingerprint: %v", i, err)
		}
		nodes = append(nodes, ownerclaim.OwnerNode{Name: strings.TrimSpace(n.Name), URL: strings.TrimRight(u.String(), "/"), Fingerprint: fp})
	}
	calls, err := auth.NormalizeSources(o.CallerAddresses)
	if err != nil {
		return nil, bad("caller_addresses: %v", err)
	}
	r.CallerAddresses = calls
	r.Nodes = []ManagerNode{}
	for _, n := range nodes {
		r.Nodes = append(r.Nodes, ManagerNode{Name: n.Name, URL: n.URL, Fingerprint: n.Fingerprint})
	}
	return r, nil
}

// Update is what the owner changes in its record later (a standalone
// core that became an HA pair, a renamed core, new certificates).
type Update struct {
	Name            string        `json:"name" minLength:"1" maxLength:"128"`
	Product         string        `json:"product,omitempty" required:"false" maxLength:"64"`
	Version         string        `json:"version,omitempty" required:"false" maxLength:"64"`
	URL             string        `json:"url,omitempty" required:"false" maxLength:"255" doc:"EasyManager's web URL (https://manager.example.net): the Open EasyManager button and the 409's manager_url"`
	Management      string        `json:"management,omitempty" required:"false" maxLength:"64" doc:"EasyManager's management IP address (optional)" example:"192.0.2.20"`
	Transit         string        `json:"transit,omitempty" required:"false" maxLength:"64" doc:"EasyManager's transit IP address (optional)" example:"198.51.100.20"`
	Address         string        `json:"address,omitempty" required:"false" maxLength:"64" doc:"EasyManager's own IP address (optional)" example:"192.0.2.20"`
	Nodes           []ManagerNode `json:"nodes" minItems:"1" maxItems:"4"`
	CallerAddresses []string      `json:"caller_addresses" maxItems:"16" doc:"The owner token's allowed sources are replaced with these (empty: from anywhere)"`
}

// UpdateRecord replaces the owner's name, nodes and caller addresses; the
// owner token's allowed sources follow the caller addresses.
func (s *Service) UpdateRecord(ctx context.Context, u Update, actor audit.Actor) (*Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.Current(ctx)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, ErrNotOwned
	}
	n, err := checkUpdate(rec.InstanceID, u)
	if err != nil {
		return nil, err
	}
	var ips [3]string
	for i, v := range []struct{ name, val string }{{"management", u.Management}, {"transit", u.Transit}, {"address", u.Address}} {
		if v.val = strings.TrimSpace(v.val); v.val != "" {
			a, err := netip.ParseAddr(v.val)
			if err != nil {
				return nil, fmt.Errorf("%w: %s is an IP address", ErrInvalid, v.name)
			}
			v.val = a.String()
		}
		ips[i] = v.val
	}
	toks, err := s.activeTokens(ctx, rec)
	if err != nil {
		return nil, err
	}
	for _, t := range toks {
		if err := s.o.Accounts.SetTokenSources(ctx, t.ID, sourcesOf(n.CallerAddresses)); err != nil {
			return nil, err
		}
	}
	rec.Name, rec.Product, rec.Version, rec.URL, rec.Nodes, rec.CallerAddresses, rec.UpdatedAt = n.Name, n.Product, n.Version, n.URL, n.Nodes, n.CallerAddresses, s.now()
	rec.Management, rec.Transit, rec.Address = ips[0], ips[1], ips[2]
	if err := s.updateRecord(ctx, rec); err != nil {
		return nil, err
	}
	_ = s.o.Accounts.SetServiceAccountDescription(ctx, rec.AccountID, describe(rec))
	s.audit(ctx, audit.Entry{Actor: actor, Action: "owner.update", TargetType: "owner", TargetID: rec.InstanceID,
		Details: map[string]any{"name": rec.Name, "url": rec.URL, "management": rec.Management, "transit": rec.Transit, "address": rec.Address, "nodes": rec.Nodes, "caller_addresses": rec.CallerAddresses}})
	return rec, nil
}

func (s *Service) activeTokens(ctx context.Context, rec *Record) ([]auth.APIToken, error) {
	all, err := s.o.Accounts.ListAPITokens(ctx, rec.AccountID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var out []auth.APIToken
	for _, t := range all {
		if !t.Revoked && (t.ExpiresAt == nil || t.ExpiresAt.After(now)) {
			out = append(out, t)
		}
	}
	return out, nil
}

// Rotated is a rotated owner token (shown once).
type Rotated struct {
	Token         string     `json:"token" doc:"The new owner token (shown once): send it as Authorization: Bearer"`
	TokenPrefix   string     `json:"token_prefix"`
	OldPrefix     string     `json:"old_prefix"`
	OldValidUntil *time.Time `json:"old_valid_until" nullable:"true" doc:"When the old token stops working (null: it was revoked at once)"`
}

// RotateToken issues a new owner token; the old one stops at once or
// after graceMinutes (0-60).
func (s *Service) RotateToken(ctx context.Context, graceMinutes int, actor audit.Actor) (*Rotated, error) {
	if graceMinutes < 0 || graceMinutes > 60 {
		return nil, fmt.Errorf("%w: grace_minutes is 0-60", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.Current(ctx)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, ErrNotOwned
	}
	old, err := s.activeTokens(ctx, rec)
	if err != nil {
		return nil, err
	}
	tok, err := s.o.Accounts.CreateTokenWith(ctx, rec.AccountID, AccountName, auth.TokenOptions{AllowedSources: sourcesOf(rec.CallerAddresses)})
	if err != nil {
		return nil, err
	}
	out := &Rotated{Token: tok.Token, TokenPrefix: tok.Prefix, OldPrefix: rec.TokenPrefix}
	until := s.now().Add(time.Duration(graceMinutes) * time.Minute)
	for _, t := range old {
		if graceMinutes == 0 {
			err = s.o.Accounts.RevokeAPIToken(ctx, t.ID, rec.AccountID)
		} else {
			err = s.o.Accounts.SetTokenExpiry(ctx, t.ID, until)
			out.OldValidUntil = &until
		}
		if err != nil {
			return nil, err
		}
	}
	rec.TokenPrefix, rec.UpdatedAt = tok.Prefix, s.now()
	if err := s.updateRecord(ctx, rec); err != nil {
		return nil, err
	}
	s.audit(ctx, audit.Entry{Actor: actor, Action: "owner.token_rotate", TargetType: "token", TargetID: tok.Prefix,
		Details: map[string]any{"account": AccountName, "old_prefix": out.OldPrefix, "grace_minutes": graceMinutes}})
	return out, nil
}

// Release ends the ownership: the owner record, the owner's service
// account (with its tokens) and the code go; every setting stays, and
// EasyDNS runs standalone. how is "owner" (the core) or "cli" (easydnsctl,
// the emergency path).
func (s *Service) Release(ctx context.Context, how string, actor audit.Actor) (*Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.Current(ctx)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, ErrNotOwned
	}
	if err := s.deleteRecord(ctx); err != nil {
		return nil, err
	}
	if err := s.o.Accounts.DeleteServiceAccount(ctx, rec.AccountID); err != nil && !errors.Is(err, auth.ErrNotFound) {
		return nil, err
	}
	if _, err := s.deleteOffer(ctx, s.o.DB); err != nil {
		return nil, err
	}
	s.audit(ctx, audit.Entry{Actor: actor, Action: "owner.release", TargetType: "owner", TargetID: rec.InstanceID,
		Details: map[string]any{"name": rec.Name, "by": how, "account": rec.Account, "token_prefix": rec.TokenPrefix}})
	s.o.Log.Info("owner: released", "core", rec.Name, "instance_id", rec.InstanceID, "by", how)
	return rec, nil
}

// SSO single sign-on (docs/guides/easymanager-ownership.md).

// SSOTTL is how long a single sign-on ticket is valid.
const SSOTTL = 60 * time.Second

// SSORequest is what the owner asks for: a one-time sign-in of a person.
type SSORequest struct {
	User        string `json:"user" minLength:"1" maxLength:"128" doc:"The person's user name in EasyManager (audited as \"<user> via EasyManager\")"`
	DisplayName string `json:"display_name,omitempty" required:"false" maxLength:"128"`
	Role        string `json:"role" enum:"admin,operator,viewer" doc:"The role the session acts with (admin at most)"`
	ReturnTo    string `json:"return_to,omitempty" required:"false" maxLength:"512" doc:"Where the session lands: a same-origin path starting with a single / (default /)"`
}

// SSOTicket is a one-time sign-in link.
type SSOTicket struct {
	URL       string    `json:"url" doc:"The one-time sign-in path (/sso?ticket=...): open it on this node; valid 60 seconds, single use" example:"/sso?ticket=3f9a..."`
	ExpiresAt time.Time `json:"expires_at"`
}

// SafeReturnTo reports whether p is a same-origin path: one slash, then
// anything but a second slash or a backslash (so //host and /\host are out).
func SafeReturnTo(p string) bool {
	if p == "" || p[0] != '/' || len(p) > 512 {
		return false
	}
	if len(p) > 1 && (p[1] == '/' || p[1] == '\\') {
		return false
	}
	for _, c := range p {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return false
		}
	}
	return true
}

// MakeSSO makes a one-time sign-in ticket for a person.
func (s *Service) MakeSSO(ctx context.Context, req SSORequest, actor audit.Actor) (*SSOTicket, error) {
	rec, err := s.Current(ctx)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, ErrNotOwned
	}
	if req.ReturnTo == "" {
		req.ReturnTo = "/"
	}
	if !SafeReturnTo(req.ReturnTo) {
		return nil, fmt.Errorf("%w: return_to is a path on this node (one leading /, no host)", ErrInvalid)
	}
	if !slices.Contains(auth.SSORoles, req.Role) {
		return nil, fmt.Errorf("%w: role is admin, operator or viewer", ErrInvalid)
	}
	user := strings.TrimSpace(req.User)
	if user == "" || len(user) > 128 {
		return nil, fmt.Errorf("%w: user is 1-128 characters", ErrInvalid)
	}
	tok, err := s.o.Accounts.(SSOStore).MakeSSOTicket(ctx, auth.SSOTicket{Username: user, Display: strings.TrimSpace(req.DisplayName), Role: req.Role, ReturnTo: req.ReturnTo}, SSOTTL)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, audit.Entry{Actor: actor, Action: "owner.sso_ticket", TargetType: "owner", TargetID: rec.InstanceID,
		Details: map[string]any{"user": user, "role": req.Role, "return_to": req.ReturnTo}})
	return &SSOTicket{URL: "/sso?ticket=" + tok, ExpiresAt: s.now().Add(SSOTTL)}, nil
}

// SSOStore is the part of auth.Service that keeps SSO tickets and opens
// the sessions.
type SSOStore interface {
	MakeSSOTicket(ctx context.Context, t auth.SSOTicket, ttl time.Duration) (string, error)
	SpendSSOTicket(ctx context.Context, tok string) (*auth.SSOTicket, error)
	CreateOwnerSession(ctx context.Context, ownerID uint64, user, display, role, ip, ua string) (*auth.LoginResult, error)
}

// OpenSSO spends a ticket and opens the via-owner session. A ticket works
// only while the node is owned.
func (s *Service) OpenSSO(ctx context.Context, ticket, ip, ua string) (*auth.LoginResult, string, error) {
	rec, err := s.Current(ctx)
	if err != nil {
		return nil, "", err
	}
	if rec == nil {
		return nil, "", ErrNotOwned
	}
	st := s.o.Accounts.(SSOStore)
	t, err := st.SpendSSOTicket(ctx, ticket)
	if err != nil {
		s.audit(ctx, audit.Entry{Actor: audit.Actor{Type: "anonymous", IP: ip}, Action: "owner.sso", TargetType: "owner", TargetID: rec.InstanceID,
			Result: audit.ResultDenied, Error: "invalid, spent or expired ticket"})
		return nil, "", err
	}
	res, err := st.CreateOwnerSession(ctx, rec.AccountID, t.Username, t.Display, t.Role, ip, ua)
	if err != nil {
		return nil, "", err
	}
	s.audit(ctx, audit.Entry{Actor: audit.Actor{Type: "user", ID: rec.AccountID, Name: t.Username + " via EasyManager", IP: ip}, Action: "owner.sso", TargetType: "owner", TargetID: rec.InstanceID,
		Details: map[string]any{"user": t.Username, "role": t.Role, "return_to": t.ReturnTo}})
	return res, t.ReturnTo, nil
}

// checkUpdate validates and normalises a PUT /owner body: the plain record
// (checkOwner), then each node's role, addresses and health.
func checkUpdate(instanceID string, u Update) (*Record, error) {
	plain := make([]ownerclaim.OwnerNode, 0, len(u.Nodes))
	for _, x := range u.Nodes {
		plain = append(plain, ownerclaim.OwnerNode{Name: x.Name, URL: x.URL, Fingerprint: x.Fingerprint})
	}
	n, err := checkOwner(ownerclaim.Owner{InstanceID: instanceID, Name: u.Name, Product: u.Product, Version: u.Version, Nodes: plain,
		CallerAddresses: u.CallerAddresses}, u.URL)
	if err != nil {
		return nil, err
	}
	for i := range n.Nodes {
		x, err := checkNodeExtras(u.Nodes[i], i)
		if err != nil {
			return nil, err
		}
		n.Nodes[i].Role, n.Nodes[i].Management, n.Nodes[i].Transit, n.Nodes[i].Loopback, n.Nodes[i].Health = x.Role, x.Management, x.Transit, x.Loopback, x.Health
	}
	return n, nil
}

// CheckUpdate is checkUpdate for tests in other packages (the round trip from
// EasyManager's record to the cluster model).
func CheckUpdate(u Update) (*Record, error) { return checkUpdate("test", u) }
