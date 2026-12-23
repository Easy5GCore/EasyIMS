package ims

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/aymanbagabas/go-udiff"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// Agent is the subset of the agent client provisioning uses.
type Agent interface {
	ReadFile(ctx context.Context, path string) (*agentapi.FileInfo, error)
	StatFiles(ctx context.Context, paths []string) ([]agentapi.FileInfo, error)
	ListFiles(ctx context.Context, dir string) ([]agentapi.FileInfo, error)
	WriteFiles(ctx context.Context, req agentapi.FileWriteBatchRequest) ([]agentapi.FileInfo, error)
	Validate(ctx context.Context, req agentapi.ValidateRequest) (*agentapi.ValidateResponse, error)
	Units(ctx context.Context, names []string) ([]agentapi.UnitStatus, error)
	UnitAction(ctx context.Context, unit, action string) (*agentapi.UnitActionResponse, error)
	ProvisionDB(ctx context.Context, req agentapi.DBProvisionRequest) (*agentapi.DBProvisionResponse, error)
	Prerequisites(ctx context.Context) ([]agentapi.Prerequisite, error)
	// Ringback writes the ringback tone file of a tone zone.
	Ringback(ctx context.Context, zone string) (*agentapi.RingbackResponse, error)
}

// Provisioner deploys and reconfigures the IMS core.
type Provisioner struct {
	db      *sql.DB
	agent   Agent
	secrets *secretstore.Store
	jobs    *jobs.Runner
	audit   *audit.Logger
	engine  *configengine.Engine
	log     *slog.Logger
	// firewall reloads the host firewall after a deployment changed the
	// services it guards; it reports whether the ruleset changed.
	firewall func(ctx context.Context, actor audit.Actor) (bool, error)
	// hist is the Overview's own record of calls and IPsec SAs.
	hist overviewHistory
	// net is the host network service: firewall snapshots and restores,
	// and the network change waiting for confirmation.
	net Network
	// addr runs service-address changes (confirm or roll back).
	addr *AddressTxs
	// uePools reads the UE pools declared under Network, which the
	// P-CSCF's Wi-Fi check uses (nil: none known, no check).
	uePools func(ctx context.Context) ([]string, error)
	// epdgProbe keeps the last ePDG check for a short while (Health).
	epdgProbe probeCache
}

// Network is what provisioning needs from the host network service.
type Network interface {
	RefreshFirewall(ctx context.Context, actor audit.Actor) (bool, error)
	FirewallSnapshot(ctx context.Context) (network.FirewallState, error)
	RestoreFirewall(ctx context.Context, fs network.FirewallState, actor audit.Actor) error
	PendingChange(ctx context.Context) (string, error)
	PlanServices(ctx context.Context, before, after []network.Binding, admin network.Admin) (*network.FirewallPlan, error)
}

// SetNetwork connects the host network service: the firewall follows the
// deployed services, and service-address changes and network changes
// wait for confirmation one at a time.
func (p *Provisioner) SetNetwork(n Network) {
	p.net = n
	p.firewall = n.RefreshFirewall
	if up, ok := n.(interface {
		UEPools(ctx context.Context) ([]string, error)
	}); ok {
		p.uePools = up.UEPools
	}
}

// SetFirewallRefresh sets the hook that refreshes the host firewall after
// a deployment.
func (p *Provisioner) SetFirewallRefresh(fn func(ctx context.Context, actor audit.Actor) (bool, error)) {
	p.firewall = fn
}

// NewProvisioner returns a provisioner.
func NewProvisioner(db *sql.DB, agent Agent, st *secretstore.Store, runner *jobs.Runner, al *audit.Logger, eng *configengine.Engine, log *slog.Logger) *Provisioner {
	p := &Provisioner{db: db, agent: agent, secrets: st, jobs: runner, audit: al, engine: eng, log: log}
	p.addr = newAddressTxs(&addrBackend{p: p}, time.Now, afterFunc)
	return p
}

const siteSetting = "ims.site"

// Components are the config-engine components provisioning writes.
var Components = []string{"pcscf", "icscf", "scscf", "pyhss", "rtpengine", "dns", "hosts", MonitoringComponent, GrafanaComponent, asteriskComponent, smscComponent, TASComponent, MMTelComponent, ConferenceComponent, chfgwComponent, MMSComponent, MM1Component}

// startOrder is the order services are started in (dependencies first).
func startOrder(s Site) []string {
	var out []string
	if s.DNS.Mode == "bind" || s.DNS.Mode == "easydns" {
		out = append(out, "named.service")
	}
	if s.CHFGateway() {
		// Before the S-CSCF, which connects to it at start.
		out = append(out, CHFGWUnit)
	}
	out = append(out, StartOrder...)
	if s.PSTN.Enabled {
		out = append(out, AsteriskUnit)
	}
	if s.SMSC.Builtin() {
		out = append(out, SMSCUnit)
	}
	if s.MMTel.Enabled {
		out = append(out, MMTelUnits...)
	}
	if focusOn(s) {
		// After easyims-mmtel, which then finds ARI at its first try.
		out = append(out, ConferenceUnit)
	}
	if s.MMS.Enabled {
		// After the SMSC, which carries the MMSC's notifications.
		out = append(out, MMSUnits...)
	}
	if VoicemailOn(s) {
		out = append(out, VoicemailUnit)
	}
	if s.Metrics.Enabled {
		out = append(out, MonitoringUnits...)
	}
	return out
}

// StartOrder is the order the IMS services are started in.
var StartOrder = []string{
	"rtpengine-daemon.service",
	"pyhss-hss.service", "pyhss-diameter.service", "pyhss-api.service",
	"kamailio-scscf.service", "kamailio-icscf.service", "kamailio-pcscf.service",
}

// State is the saved site plus whether it was deployed.
type State struct {
	// Site is the draft: what the next deployment writes.
	Site       Site       `json:"site"`
	Deployed   bool       `json:"deployed"`
	DeployedAt *time.Time `json:"deployed_at,omitempty"`
	// Applied is the site in force: the last one deployed (or put back by
	// a rollback). Absent on sites deployed before it was recorded.
	Applied *Site `json:"applied,omitempty" required:"false"`
}

// Live is the site in force: Applied when known, else the saved site.
// (A pointer receiver: State is embedded in API types, whose schema
// generation can't embed a type with value methods.)
func (st *State) Live() Site {
	if st.Applied == nil {
		return st.Site
	}
	s := *st.Applied
	s.Metrics.normalize()
	return s
}

// liveSite is the site in force (the last one deployed); nil when none
// was or it can't be read.
func (p *Provisioner) liveSite(ctx context.Context) *Site {
	st, err := p.Load(ctx)
	if err != nil || !st.Deployed {
		return nil
	}
	s := st.Live()
	return &s
}

// Load returns the saved state, or defaults when nothing was saved.
func (p *Provisioner) Load(ctx context.Context) (State, error) {
	var raw string
	err := p.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, siteSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return State{Site: Defaults()}, nil
	}
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return State{}, err
	}
	backfillSite(&st.Site, []byte(raw))
	if st.Applied != nil {
		// The site in force, saved before online charging existed: off.
		var keys struct {
			Applied map[string]json.RawMessage `json:"applied"`
		}
		if json.Unmarshal([]byte(raw), &keys) == nil {
			if _, ok := keys.Applied["charging"]; !ok {
				st.Applied.Charging = DefaultCharging()
			}
		}
	}
	return st, nil
}

// backfillSite gives a site saved by an older version the defaults of the
// settings it did not have yet; raw is the saved state.
func backfillSite(s *Site, raw []byte) {
	var keys struct {
		Site map[string]json.RawMessage `json:"site"`
	}
	if json.Unmarshal(raw, &keys) == nil {
		// Saved before the PSTN gateway existed: it is installed (on, no
		// carriers), so it answers the test short codes.
		if _, ok := keys.Site["pstn"]; !ok {
			s.PSTN = DefaultPSTN()
		}
		// Saved before EasyIMS had its own SMSC (no smsc.mode): SMS that
		// was off gets the built-in SMSC, like the PSTN gateway above; an
		// SMSC that was set stays as the external SMSC it was.
		var smsc map[string]json.RawMessage
		if json.Unmarshal(keys.Site["smsc"], &smsc) != nil || smsc["mode"] == nil {
			if s.SMSC.Enabled {
				s.SMSC.Mode = SMSCModeExternal
			} else {
				// The address it had (127.0.1.5:5060 by default) is kept
				// when the built-in SMSC can use it: a loopback address.
				ip, port := s.SMSC.IP, s.SMSC.Port
				s.SMSC = DefaultSMSC()
				if a, err := netip.ParseAddr(ip); err == nil && a.IsLoopback() && port > 0 {
					s.SMSC.IP, s.SMSC.Port = ip, port
				}
			}
			s.SMSC.RetentionDays = defaultSMSRetentionDays
		}
		// Saved before online charging existed: off, with its defaults.
		if _, ok := keys.Site["charging"]; !ok {
			s.Charging = DefaultCharging()
		}
		// Saved before AKAv2-MD5 was accepted: on, its default.
		var scscf map[string]json.RawMessage
		if json.Unmarshal(keys.Site["scscf"], &scscf) != nil || scscf["allow_akav2"] == nil {
			s.SCSCF.AllowAKAv2 = true
		}
		// Saved before the N5 registration session existed: on, its default.
		var n5 map[string]json.RawMessage
		if json.Unmarshal(keys.Site["n5"], &n5) != nil || n5["registration_session"] == nil {
			s.N5.RegistrationSession = true
		}
	}
	// MD5 is no longer offered (see SCSCF.AuthAlgorithm). The S-CSCF has
	// always challenged with AKAv1-MD5 whatever was chosen, so a site saved
	// with MD5 keeps exactly what it had.
	if s.SCSCF.AuthAlgorithm == "MD5" {
		s.SCSCF.AuthAlgorithm = "AKAv1-MD5"
	}
	// A site saved before monitoring existed has no metrics section: show
	// it with the defaults, so saving it again keeps monitoring on.
	s.Metrics.normalize()
	// Saved before Wi-Fi calling settings existed: QoS off (the default).
	if s.WiFi.QoS == "" {
		s.WiFi.QoS = WiFiQoSOff
	}
}

func (p *Provisioner) save(ctx context.Context, st State) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = p.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, siteSetting, string(b))
	return err
}

// SaveDraft stores wizard input without deploying it. Carrier passwords
// go to the secret store, never into the saved site.
func (p *Provisioner) SaveDraft(ctx context.Context, s Site) error {
	st, err := p.Load(ctx)
	if err != nil {
		return err
	}
	if err := p.storeCarrierSecrets(ctx, &s, st.Site); err != nil {
		return err
	}
	if err := p.storeChargingSecrets(ctx, &s, st.Site); err != nil {
		return err
	}
	if st.Deployed && st.Applied == nil {
		// Deployed before the site in force was recorded: until now the
		// saved site was it (unless an undeployed draft was saved before).
		prev := st.Site
		st.Applied = &prev
	}
	st.Site = s
	return p.save(ctx, st)
}

// storeCarrierSecrets moves entered carrier passwords into the secret
// store (encrypted) and removes the passwords of carriers that are gone.
func (p *Provisioner) storeCarrierSecrets(ctx context.Context, s *Site, prev Site) error {
	keep := map[string]bool{}
	for i := range s.PSTN.Carriers {
		c := &s.PSTN.Carriers[i]
		id := strings.ToLower(strings.TrimSpace(c.ID))
		keep[id] = true
		if c.Password == "" {
			continue
		}
		if strings.ContainsAny(c.Password, "\r\n") {
			return fmt.Errorf("carrier %s: the password can't contain line breaks", id)
		}
		if _, err := p.secrets.Put(ctx, CarrierSecretName(id), c.Password, "PSTN carrier "+id+" password"); err != nil {
			return err
		}
		c.Password, c.HasPassword = "", true
	}
	for _, c := range prev.PSTN.Carriers {
		if !keep[c.ID] && c.HasPassword {
			if err := p.secrets.Delete(ctx, CarrierSecretName(c.ID)); err != nil && !errors.Is(err, secretstore.ErrNotFound) {
				return err
			}
		}
	}
	return nil
}

// storeChargingSecrets moves the secrets entered on the Charging page (the
// CHF's OAuth2 client secret, the SigScale API password) into the secret
// store, encrypted; the site keeps only "one is stored". A secret left
// blank keeps the stored one (turning OAuth2 off and on again doesn't lose
// it).
func (p *Provisioner) storeChargingSecrets(ctx context.Context, s *Site, prev Site) error {
	put := func(name, v, what string, has *bool) error {
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("Charging: the %s can't contain line breaks", what)
		}
		if _, err := p.secrets.Put(ctx, name, v, "Charging: "+what); err != nil {
			return err
		}
		*has = true
		return nil
	}
	o := &s.Charging.CHF.OAuth2
	if o.ClientSecret != "" {
		if err := put(CHFOAuthSecret(), o.ClientSecret, "CHF OAuth2 client secret", &o.HasClientSecret); err != nil {
			return err
		}
		o.ClientSecret = ""
	} else {
		o.HasClientSecret = prev.Charging.CHF.OAuth2.HasClientSecret
	}
	g := &s.Charging.SigScale
	if g.Password != "" {
		if err := put(SigScaleSecret(), g.Password, "SigScale API password", &g.HasPassword); err != nil {
			return err
		}
		g.Password = ""
	} else {
		g.HasPassword = prev.Charging.SigScale.HasPassword
	}
	return nil
}

// PreviewFile is a rendered file compared with the live one.
type PreviewFile struct {
	Path      string `json:"path"`
	Component string `json:"component"`
	Status    string `json:"status"` // new | changed | unchanged | delete | conflict
	// Edits says what happens to the admin's own edits: kept (the new
	// configuration doesn't touch this file), merged, conflict, or overwrite.
	Edits     string   `json:"edits,omitempty" required:"false"`
	Conflicts []string `json:"conflicts,omitempty" required:"false"`
	Diff      string   `json:"diff,omitempty"`
	Added     int      `json:"added"`
	Removed   int      `json:"removed"`
	Language  string   `json:"language"`
	Original  string   `json:"original"`
	Modified  string   `json:"modified"`
}

// Preview is what a deployment would do.
type Preview struct {
	Site          Site                    `json:"site"`
	Files         []PreviewFile           `json:"files"`
	Prerequisites []agentapi.Prerequisite `json:"prerequisites"`
	Ready         bool                    `json:"ready"`
	Validation    []RoleValidation        `json:"validation"`
	// Services is what deploying would do to each service, judged from the
	// files that change and what runs now. The deployment decides again
	// when it runs (a database that gets new tables restarts its CSCF too).
	Services []ServiceAction `json:"services"`
}

// RoleValidation is a native config check of one Kamailio role.
type RoleValidation struct {
	Component string                     `json:"component"`
	Result    *agentapi.ValidateResponse `json:"result,omitempty"`
	Error     string                     `json:"error,omitempty"`
}

func countDiff(d string) (a, r int) {
	for _, l := range strings.Split(d, "\n") {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
		case strings.HasPrefix(l, "+"):
			a++
		case strings.HasPrefix(l, "-"):
			r++
		}
	}
	return
}

// renderAll renders the files plus the /etc/hosts splice against live content.
func (p *Provisioner) renderAll(ctx context.Context, s Site) ([]File, error) {
	if p.uePools != nil {
		pools, err := p.uePools(ctx)
		if err != nil {
			return nil, fmt.Errorf("read the UE pools declared under Network: %w", err)
		}
		s = s.WithUEPools(pools)
	}
	files, err := Render(s)
	if err != nil {
		return nil, err
	}
	hosts, err := p.agent.ReadFile(ctx, "/etc/hosts")
	if err != nil {
		return nil, fmt.Errorf("read /etc/hosts: %w", err)
	}
	files = append(files, File{Path: "/etc/hosts", Component: "hosts", Content: SpliceHosts(hosts.Content, HostsBlock(s)), Mode: 0o644, Owner: "root", Group: "root"})
	// Zone serials: keep the live one when nothing changed, else bump it.
	for i, f := range files {
		if !IsZoneFile(f.Path) {
			continue
		}
		live, err := p.agent.ReadFile(ctx, f.Path)
		if err != nil && !agentapi.IsCode(err, "not_found") {
			return nil, err
		}
		lc := ""
		if err == nil && live.Exists {
			lc = live.Content
		}
		files[i].Content = withSerial(f.Content, lc, time.Now())
	}
	return files, nil
}

// secretsFor returns the values the rendered files reference, generating
// missing ones when create is true.
func (p *Provisioner) secretsFor(ctx context.Context, files []File, create bool) (map[string]string, error) {
	names := map[string]bool{}
	for _, f := range files {
		for _, n := range configengine.Placeholders(f.Content) {
			names[n] = true
		}
	}
	// Copies take their source's value: the source is resolved (or
	// generated) like any other secret, the copy after the loop.
	copies := map[string]string{}
	for c, src := range secretCopies() {
		if names[c] {
			copies[c] = src
			delete(names, c)
			names[src] = true
		}
	}
	// Database passwords EasyIMS sets itself: a weak stored value (for
	// example one picked up from a sample config) is replaced, which is
	// safe because the account and every file using it are rewritten by
	// the same deployment.
	owned := map[string]bool{}
	for _, d := range databases(Site{MMTel: MMTel{Enabled: true}, MMS: MMS{Enabled: true}}) {
		owned[configengine.SecretName(d.component, d.secretPath, d.secretKey)] = true
	}
	out := map[string]string{}
	jl := jobs.From(ctx)
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, n := range sorted {
		v, err := p.secrets.Get(ctx, n)
		weak := false
		if err == nil && create && owned[n] && len(v) < 16 {
			jl.Secret(n, v)
			err, weak = secretstore.ErrNotFound, true
		}
		if errors.Is(err, secretstore.ErrNotFound) && userSecret(n) {
			if !create {
				out[n] = "preview-secret-" + strings.Repeat("x", 16)
				continue
			}
			if chargingUserSecret(n) {
				return nil, fmt.Errorf("no client secret is stored for «secret:%s»: enter the CHF's OAuth2 client secret on the Charging page", n)
			}
			return nil, fmt.Errorf("no password is stored for «secret:%s»: enter the carrier's password in PSTN → Carriers", n)
		}
		if errors.Is(err, secretstore.ErrNotFound) {
			if !create {
				// Preview only: a stand-in that has the right shape.
				out[n] = "preview-secret-" + strings.Repeat("x", 16)
				continue
			}
			if v, err = randomSecret(); err != nil {
				return nil, err
			}
			jl.Secret(n, v)
			if _, err := p.secrets.Put(ctx, n, v, "generated by IMS setup"); err != nil {
				return nil, err
			}
			if weak {
				jl.SecretEvent(n, fmt.Sprintf("Replaced the weak stored value of «secret:%s» (shorter than 16 characters) with a new random one; its account and every file using it are rewritten by this deployment", n))
			} else {
				jl.SecretEvent(n, fmt.Sprintf("Generated a new random value for «secret:%s» and stored it encrypted in the secret store", n))
			}
		} else if err != nil {
			return nil, err
		}
		out[n] = v
	}
	copyNames := make([]string, 0, len(copies))
	for c := range copies {
		copyNames = append(copyNames, c)
	}
	sort.Strings(copyNames)
	for _, c := range copyNames {
		v := out[copies[c]]
		out[c] = v
		if !create {
			continue
		}
		cur, err := p.secrets.Get(ctx, c)
		if err != nil && !errors.Is(err, secretstore.ErrNotFound) {
			return nil, err
		}
		if err == nil && cur == v {
			continue
		}
		if _, err := p.secrets.Put(ctx, c, v, "copy of «secret:"+copies[c]+"», set by IMS setup"); err != nil {
			return nil, err
		}
		jl.SecretEvent(c, fmt.Sprintf("Set «secret:%s» to the value of «secret:%s» (the same secret, under the name %s uses)", c, copies[c], mmtelConfig))
	}
	jl.Secrets(out)
	return out, nil
}

// randomSecret is a new generated secret value: 24 random bytes, base64url.
func randomSecret() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// staleSecret returns the name of a secret whose value in a live file
// (found, read back under the rendering's placeholders) differs from the
// value to write, or "".
func staleSecret(rendered string, found, values map[string]string) string {
	for _, n := range configengine.Placeholders(rendered) {
		if v, ok := found[n]; ok && v != values[n] {
			return n
		}
	}
	return ""
}

// validateRoles runs kamailio -c for each role against the rendered files.
func (p *Provisioner) validateRoles(ctx context.Context, files []File, secrets map[string]string) []RoleValidation {
	var out []RoleValidation
	roles := []string{"pcscf", "icscf", "scscf"}
	if len(overlayUnder(files, "/etc/kamailio_tas/")) > 0 {
		roles = append(roles, TASComponent)
	}
	for _, role := range roles {
		root := "/etc/kamailio_" + role
		overlay := map[string]string{}
		for _, f := range files {
			if strings.HasPrefix(f.Path, root+"/") {
				overlay[strings.TrimPrefix(f.Path, root+"/")] = f.Content
			}
		}
		rv := RoleValidation{Component: role}
		res, err := p.agent.Validate(ctx, agentapi.ValidateRequest{Validator: "kamailio", Root: root, Entry: "kamailio_" + role + ".cfg", Overlay: overlay, Secrets: secrets})
		if err != nil {
			rv.Error = err.Error()
		} else {
			rv.Result = res
		}
		out = append(out, rv)
	}
	overlay := map[string]string{}
	for _, f := range files {
		if strings.HasPrefix(f.Path, "/etc/bind/") && !f.Delete {
			overlay[strings.TrimPrefix(f.Path, "/etc/bind/")] = f.Content
		}
	}
	if mm := overlayUnder(files, mmtelDir); len(mm) > 0 {
		rv := RoleValidation{Component: MMTelComponent}
		res, err := p.agent.Validate(ctx, agentapi.ValidateRequest{Validator: "easyims-mmtel", Root: strings.TrimSuffix(mmtelDir, "/"), Entry: "mmtel.yaml", Overlay: mm, Secrets: secrets})
		if err != nil {
			rv.Error = err.Error()
		} else {
			rv.Result = res
		}
		out = append(out, rv)
	}
	if prom := overlayUnder(files, "/etc/prometheus/"); len(prom) > 0 {
		rv := RoleValidation{Component: MonitoringComponent}
		res, err := p.agent.Validate(ctx, agentapi.ValidateRequest{Validator: "promtool", Root: "/etc/prometheus", Entry: "prometheus.yml", Overlay: prom})
		if err != nil {
			rv.Error = err.Error()
		} else {
			rv.Result = res
		}
		out = append(out, rv)
	}
	if len(overlay) > 0 {
		rv := RoleValidation{Component: dnsComponentName}
		res, err := p.agent.Validate(ctx, agentapi.ValidateRequest{Validator: "named-checkconf", Root: "/etc/bind", Entry: "named.conf", Overlay: overlay})
		if err != nil {
			rv.Error = err.Error()
		} else {
			rv.Result = res
		}
		out = append(out, rv)
	}
	if sms := overlayUnder(files, smscDir); len(sms) > 0 {
		rv := RoleValidation{Component: smscComponent}
		res, err := p.agent.Validate(ctx, agentapi.ValidateRequest{Validator: "vectorcore-smsc", Root: strings.TrimSuffix(smscDir, "/"), Entry: "smsc.yaml", Overlay: sms})
		if err != nil {
			rv.Error = err.Error()
		} else {
			rv.Result = res
		}
		out = append(out, rv)
	}
	return out
}

// overlayUnder returns the rendered files below dir, keyed by relative path.
func overlayUnder(files []File, dir string) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		if strings.HasPrefix(f.Path, dir) && !f.Delete {
			out[strings.TrimPrefix(f.Path, dir)] = f.Content
		}
	}
	return out
}

// Preview renders the site and compares it with the live files.
func (p *Provisioner) Preview(ctx context.Context, s Site, validate bool, overwrite []string) (*Preview, error) {
	s.Normalize()
	files, err := p.renderAll(ctx, s)
	if err != nil {
		return nil, err
	}
	ow := map[string]bool{}
	for _, x := range overwrite {
		ow[x] = true
	}
	edits, err := p.mergeEdits(ctx, files, ow, false)
	if err != nil {
		return nil, err
	}
	stale, err := p.staleZoneFiles(ctx, files)
	if err != nil {
		return nil, err
	}
	files = append(files, stale...)
	pre, err := p.prerequisitesFor(ctx, s)
	if err != nil {
		return nil, err
	}
	out := &Preview{Site: s, Prerequisites: pre, Ready: true, Files: []PreviewFile{}, Validation: []RoleValidation{}}
	for _, x := range pre {
		if !x.Installed {
			out.Ready = false
		}
	}
	for _, f := range files {
		pf := PreviewFile{Path: f.Path, Component: f.Component, Language: languageOf(f.Path), Modified: f.Content}
		live, err := p.agent.ReadFile(ctx, f.Path)
		if err != nil && !agentapi.IsCode(err, "not_found") {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		exists := err == nil && live.Exists
		if f.Delete {
			if !exists {
				continue
			}
			masked, _ := configengine.Mask(f.Component, f.Path, live.Content)
			pf.Status, pf.Original, pf.Modified = "delete", masked, ""
			pf.Removed = strings.Count(masked, "\n")
			out.Files = append(out.Files, pf)
			continue
		}
		if !exists {
			pf.Status = "new"
		} else {
			masked, _ := configengine.Mask(f.Component, f.Path, live.Content)
			pf.Original = masked
			if masked == f.Content {
				pf.Status = "unchanged"
			} else {
				pf.Status = "changed"
				pf.Diff = udiff.Unified("live"+f.Path, "new"+f.Path, masked, f.Content)
				pf.Added, pf.Removed = countDiff(pf.Diff)
			}
			if e, ok := edits[f.Path]; ok {
				pf.Edits, pf.Conflicts = e.status, e.conflicts
				if e.status == "conflict" {
					pf.Status = "conflict"
					out.Ready = false
				}
			}
		}
		if pf.Status == "new" {
			pf.Added = strings.Count(f.Content, "\n")
		}
		out.Files = append(out.Files, pf)
	}
	sort.SliceStable(out.Files, func(i, j int) bool { return out.Files[i].Component < out.Files[j].Component })
	in := planInput{Site: s, Changed: map[string]bool{}, Status: p.unitStates(ctx, planUnits(s)), Old: map[string]string{}, OldSite: p.liveSite(ctx)}
	for _, f := range files {
		in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component, Delete: f.Delete, Content: f.Content})
	}
	for _, pf := range out.Files {
		if pf.Status != "unchanged" {
			in.Old[pf.Path] = pf.Original
			in.Changed[pf.Path] = true
		}
	}
	out.Services = planServices(in)
	if validate {
		secrets, err := p.secretsFor(ctx, files, false)
		if err != nil {
			return nil, err
		}
		out.Validation = p.validateRoles(ctx, files, secrets)
	}
	return out, nil
}

// editOutcome is what a deployment does with one file the admin may have edited.
type editOutcome struct {
	status    string // "" (no admin edits involved), kept, merged, conflict, overwrite
	live      string
	conflicts []string
}

// mergeEdits keeps the admin's own edits: for each file that differs from
// what EasyIMS last rendered (its base revision), the admin's changes are
// merged into the new rendering. Files whose rendering didn't change keep
// the admin's version as is. Overlapping changes are conflicts unless the
// path is in overwrite. f.Content is replaced by the outcome.
//
// After a full restore (restored), the configuration history is the
// backup's. A live file that history doesn't know (changed on this host
// after the backup was made, or a new host's own) is not taken as the
// admin's edits: the file as the backup's host last had it stands in for
// it, so the backup's own edits are kept, and a file the history never
// recorded is replaced by the rendering.
func (p *Provisioner) mergeEdits(ctx context.Context, files []File, overwrite map[string]bool, restored bool) (map[string]editOutcome, error) {
	out := map[string]editOutcome{}
	for i := range files {
		f := &files[i]
		if f.Delete {
			continue
		}
		live, err := p.agent.ReadFile(ctx, f.Path)
		if err != nil {
			if agentapi.IsCode(err, "not_found") {
				continue
			}
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		if !live.Exists {
			continue
		}
		masked, _ := configengine.Mask(f.Component, f.Path, live.Content)
		if restored {
			known, err := p.engine.LiveRecorded(ctx, f.Component, f.Path, live.SHA256)
			if err != nil {
				return nil, err
			}
			if !known {
				rev, err := p.engine.LatestState(ctx, f.Component, f.Path)
				if err != nil {
					return nil, err
				}
				if rev == nil || rev.Deleted {
					continue // the rendering replaces the file
				}
				masked = rev.Content
			}
		}
		if masked == f.Content {
			continue
		}
		base, ok, err := p.engine.LastBase(ctx, f.Component, f.Path)
		if err != nil {
			return nil, err
		}
		if !ok || masked == base {
			continue // no admin edits: the new rendering replaces the file
		}
		o := editOutcome{live: masked}
		switch {
		case overwrite[f.Path]:
			o.status = "overwrite"
		case f.Content == base:
			o.status = "kept"
			f.rendered, f.Content = f.Content, masked
		default:
			merged, conflicts := merge3(base, masked, f.Content)
			if len(conflicts) > 0 {
				o.status, o.conflicts = "conflict", conflicts
			} else {
				o.status = "merged"
				f.rendered, f.Content = f.Content, merged
			}
		}
		out[f.Path] = o
	}
	return out, nil
}

func languageOf(path string) string {
	switch {
	case strings.HasSuffix(path, ".cfg"):
		return "kamailio"
	case strings.HasSuffix(path, ".yaml"), strings.HasSuffix(path, ".yml"):
		return "yaml"
	case strings.HasSuffix(path, ".json"):
		return "json"
	case strings.HasSuffix(path, ".ini"), strings.HasSuffix(path, ".cnf"):
		return "ini"
	case strings.HasSuffix(path, ".xml"), strings.HasSuffix(path, ".xsd"):
		return "xml"
	case strings.HasSuffix(path, ".service"), strings.HasSuffix(path, ".conf"):
		return "ini"
	case path == "/etc/hosts":
		return "hosts"
	}
	return "plaintext"
}

func shaOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// DeployRequest starts a deployment.
type DeployRequest struct {
	Site Site
	// Overwrite lists files where EasyIMS's rendering replaces the admin's conflicting edits.
	Overwrite []string
	ActorID   uint64
	ActorName string
	ActorIP   string
	// Source is recorded with the deployed version (VersionIMSDeploy when
	// empty); Title and Trigger name the job.
	Source, Title, Trigger string
	// Before are steps run first (a service-address change records what
	// is in force there).
	Before []jobs.Step
	// After are steps run once the services are verified, before the
	// version is recorded (the DNS handover's checks); a failed one rolls
	// the whole deployment back.
	After []jobs.Step
	// Done is called once the job has finished (rolled back or not).
	Done func(ctx context.Context, j *jobs.Job)
	// reserved is set when the caller already reserved the components;
	// releasing them is then the caller's job.
	reserved bool
	// inTx marks the deployment of a service-address change, which runs
	// while that change is the pending one.
	inTx bool
	// strictFirewall fails the deployment (and rolls it back) when the
	// firewall can't be brought in line with the new services.
	strictFirewall bool
	// rotate names secrets that get new random values first (RotateSecret).
	rotate []string
	// keepDraft deploys the site in force again without touching the saved
	// draft (or the carrier passwords it holds).
	keepDraft bool
	// restored deploys after a full restore (see mergeEdits).
	restored bool
	// Setup marks a deployment from the IMS setup wizard: it needs the
	// acknowledgement that there is no emergency calling (ADR-0020), as
	// does the first deployment of a site from anywhere.
	Setup bool
}

type snapshot struct {
	path, content string
	existed       bool
	sha           string
	// component and the base revision before this deployment, restored
	// on rollback so the restored file isn't taken for the admin's edits.
	component string
	prevBase  string
	hadBase   bool
}

// Deploy provisions databases, writes every file, and starts the services
// as a job with compensation: if a step fails, files are restored and the
// services restarted with the previous configuration.
func (p *Provisioner) Deploy(ctx context.Context, req DeployRequest) (uint64, error) {
	if err := p.checkEmergencyAck(ctx, req.Setup); err != nil {
		return 0, err
	}
	s := req.Site
	if prev, err := p.Load(ctx); err == nil && !req.keepDraft {
		if err := p.storeCarrierSecrets(ctx, &s, prev.Site); err != nil {
			return 0, err
		}
		if err := p.storeChargingSecrets(ctx, &s, prev.Site); err != nil {
			return 0, err
		}
	}
	s.Normalize()
	if err := s.Validate(); err != nil {
		return 0, err
	}
	if !req.inTx {
		if err := p.addr.Busy(ctx); err != nil {
			return 0, err
		}
	}
	release := func() {}
	if !req.reserved {
		r, err := p.engine.Reserve(Components...)
		if err != nil {
			return 0, err
		}
		release = r
	}
	jobID, err := p.jobs.Start(ctx, p.deploySpec(req, s))
	if err != nil {
		release()
		return 0, err
	}
	actor := audit.Actor{Type: "user", ID: req.ActorID, Name: req.ActorName, IP: req.ActorIP}
	go func() {
		defer release()
		bg := context.WithoutCancel(ctx)
		for {
			time.Sleep(time.Second)
			j, err := p.jobs.Get(bg, jobID)
			if err != nil || j.FinishedAt == nil {
				if err != nil {
					return
				}
				continue
			}
			result := audit.ResultSuccess
			if j.Status != jobs.StatusSucceeded {
				result = audit.ResultFailure
			}
			_ = p.audit.Write(bg, audit.Entry{Actor: actor, Action: "ims.deploy", TargetType: "ims", TargetID: s.Domain, Result: result, Error: j.Error,
				Details: map[string]any{"job_id": jobID, "status": j.Status, "pcscf_ip": s.PCSCF.IP, "rx": s.Rx.Enabled, "n5": s.N5.Enabled, "source": req.Source}})
			if req.Done != nil {
				req.Done(bg, j)
			}
			return
		}
	}()
	return jobID, nil
}

// deploySpec is the deployment job for the normalized, validated site s.
func (p *Provisioner) deploySpec(req DeployRequest, s Site) jobs.Spec {
	if req.Source == "" {
		req.Source = VersionIMSDeploy
	}
	var (
		files   []File
		secrets map[string]string
		snaps   []snapshot
		written []agentapi.FileInfo
		changed = map[string]bool{}
	)
	var (
		prevState State
		fwBefore  *network.FirewallState
		fileSHA   = map[string]string{}
		// started is set once services may have been (re)started with the
		// new files.
		started bool
		// dbChanged names the CSCFs whose database got new tables or seed
		// rows; done is what the start step did, undone on a rollback.
		dbChanged = map[string]string{}
		done      []ServiceAction
		// touched is set once database accounts or files may use new
		// secret values: a rotation is no longer undone after that.
		touched bool
		// rotated holds the values rotated secrets had before.
		rotated = map[string]string{}
	)
	actor := audit.Actor{Type: "user", ID: req.ActorID, Name: req.ActorName, IP: req.ActorIP}
	step := func(name string, do func(*jobs.StepContext) error, undo func(*jobs.StepContext) error) jobs.Step {
		return jobs.Step{Name: name, Do: do, Undo: undo}
	}
	steps := []jobs.Step{
		step("Check installed software", func(sc *jobs.StepContext) error {
			pre, err := p.prerequisitesFor(sc, s)
			if err != nil {
				return err
			}
			var missing []string
			var list strings.Builder
			for _, x := range pre {
				mark := "installed"
				if !x.Installed {
					missing = append(missing, x.Name+" ("+x.Detail+")")
					mark = "MISSING"
				}
				fmt.Fprintf(&list, "%-9s %-22s %s\n", mark, x.Name, x.Detail)
			}
			sc.Log.Record(jobs.Event{Kind: jobs.KindInfo, Level: jobs.LevelInfo, Output: list.String(),
				Message: fmt.Sprintf("%d of %d packages this site needs are installed", len(pre)-len(missing), len(pre))})
			if len(missing) > 0 {
				return fmt.Errorf("missing: %s", strings.Join(missing, "; "))
			}
			return nil
		}, nil),
		step("Render configuration", func(sc *jobs.StepContext) error {
			var err error
			files, err = p.renderAll(sc, s)
			if err != nil {
				return err
			}
			var list strings.Builder
			for _, f := range files {
				if f.Delete {
					fmt.Fprintf(&list, "%-12s %s (to be removed)\n", f.Component, f.Path)
					continue
				}
				fmt.Fprintf(&list, "%-12s %s (%d bytes)\n", f.Component, f.Path, len(f.Content))
			}
			sc.Log.Record(jobs.Event{Kind: jobs.KindInfo, Level: jobs.LevelInfo, Output: list.String(),
				Message: fmt.Sprintf("Rendered %d files for %s (P-CSCF %s, DNS %s, Rx %v, N5 %v, monitoring %v)",
					len(files), s.Domain, s.PCSCF.IP, s.DNS.Mode, s.Rx.Enabled, s.N5.Enabled, s.Metrics.Enabled)})
			ow := map[string]bool{}
			for _, x := range req.Overwrite {
				ow[x] = true
			}
			edits, err := p.mergeEdits(sc, files, ow, req.restored)
			if err != nil {
				return err
			}
			var conflicted, kept []string
			editPaths := make([]string, 0, len(edits))
			for path := range edits {
				editPaths = append(editPaths, path)
			}
			sort.Strings(editPaths)
			for _, path := range editPaths {
				e := edits[path]
				switch e.status {
				case "conflict":
					conflicted = append(conflicted, fmt.Sprintf("%s (%s)", path, strings.Join(e.conflicts, "; ")))
					sc.Log.Record(jobs.Event{Kind: jobs.KindError, Level: jobs.LevelError, Path: path,
						Message: "Your edits in " + path + " conflict with the new configuration: " + strings.Join(e.conflicts, "; ")})
				case "kept":
					kept = append(kept, path)
					sc.Log.Infof("Kept your edits in %s (the new configuration doesn't change this file)", path)
				case "merged":
					kept = append(kept, path)
					sc.Log.Infof("Merged your edits in %s into the new configuration", path)
				case "overwrite":
					sc.Log.Warn("Replacing your edits in " + path + " with the new configuration, as requested")
				}
			}
			if len(conflicted) > 0 {
				sort.Strings(conflicted)
				return fmt.Errorf("your edits conflict with the new configuration in %s; review them, or choose to replace them", strings.Join(conflicted, ", "))
			}
			keptNote := ""
			if len(kept) > 0 {
				sort.Strings(kept)
				keptNote = "; kept your edits in " + strings.Join(kept, ", ")
			}
			stale, err := p.staleZoneFiles(sc, files)
			if err != nil {
				return err
			}
			for _, f := range stale {
				sc.Log.Infof("%s is the zone file of a zone BIND no longer serves (named.conf.local doesn't name it): it is removed", f.Path)
			}
			files = append(files, stale...)
			secrets, err = p.secretsFor(sc, files, true)
			if err != nil {
				return err
			}
			sc.Detail(fmt.Sprintf("%d files%s", len(files), keptNote))
			return nil
		}, nil),
		step("Validate the configuration (kamailio -c, named-checkconf, promtool)", func(sc *jobs.StepContext) error {
			rvs := p.validateRoles(sc, files, secrets)
			for _, rv := range rvs {
				if rv.Error != "" {
					return fmt.Errorf("%s: %s", rv.Component, rv.Error)
				}
				if !rv.Result.OK {
					return fmt.Errorf("%s: %s failed: %s", rv.Component, rv.Result.Command, firstLine(rv.Result.Output))
				}
			}
			sc.Log.Infof("All %d validations passed", len(rvs))
			return nil
		}, nil),
		step("Create databases and accounts", func(sc *jobs.StepContext) error {
			touched = true
			for _, d := range databases(s) {
				pw := secrets[configengine.SecretName(d.component, d.secretPath, d.secretKey)]
				if pw == "" {
					return fmt.Errorf("no password for %s", d.req.Database)
				}
				d.req.Password = pw
				d.req.MaxConnections = s.Database.MaxConnections
				res, err := p.agent.ProvisionDB(sc, d.req)
				if err != nil {
					return fmt.Errorf("%s: %w", d.req.Database, err)
				}
				sc.Detail(fmt.Sprintf("%s: schemas %v", d.req.Database, res.LoadedSchemas))
				switch {
				case d.component != "pcscf" && d.component != "icscf" && d.component != "scscf":
				case len(res.LoadedSchemas) > 0:
					dbChanged[d.component] = "its database got new tables"
				case len(res.SeededTables) > 0:
					dbChanged[d.component] = "its database was filled in"
				}
			}
			return nil
		}, nil),
		step("Install the ringback tone", func(sc *jobs.StepContext) error {
			if s.PSTN.Ringback != RingbackNetwork {
				sc.Detail("the phones play their own ringback")
				return nil
			}
			// Before the files: the S-CSCF that starts with the new
			// script finds the tone where it names it.
			res, err := p.agent.Ringback(sc, s.PSTN.RingbackZone())
			if err != nil {
				return fmt.Errorf("ringback tone %q: %w", s.PSTN.RingbackZone(), err)
			}
			if len(res.NoEncoder) > 0 {
				sc.Log.Warn("rtpengine on this host cannot encode " + strings.Join(res.NoEncoder, ", ") + ", so a call that uses it cannot be played the network ringback (the caller's phone then makes its own tone): install libavcodec-extra (the EasyIMS installer does) and restart rtpengine")
			}
			if res.RtpengineStale {
				sc.Log.Warn("rtpengine still runs the libavcodec that was replaced after it started: restart rtpengine-daemon.service (calls in progress lose their media) for the ringback to reach AMR calls")
			}
			if res.Changed {
				sc.Detail(fmt.Sprintf("wrote the %q ringback tone to %s (%d bytes)", s.PSTN.RingbackZone(), res.Path, res.Bytes))
			} else {
				sc.Detail(fmt.Sprintf("the %q ringback tone in %s is up to date", s.PSTN.RingbackZone(), res.Path))
			}
			return nil
		}, nil),
		step("Write configuration files", func(sc *jobs.StepContext) error {
			paths := make([]string, len(files))
			for i, f := range files {
				paths[i] = f.Path
			}
			st, err := p.agent.StatFiles(sc, paths)
			if err != nil {
				return err
			}
			cur := map[string]agentapi.FileInfo{}
			for _, x := range st {
				cur[x.Path] = x
				if x.Exists {
					fileSHA[x.Path] = x.SHA256
				}
			}
			var items []agentapi.FileWrite
			var changedFiles []File
			for _, f := range files {
				x := cur[f.Path]
				if f.Delete && !x.Exists {
					sc.Log.Debug("Nothing to remove: " + f.Path + " does not exist")
					continue
				}
				sn := snapshot{path: f.Path, existed: x.Exists, sha: x.SHA256, component: f.Component}
				if x.Exists {
					live, err := p.agent.ReadFile(sc, f.Path)
					if err != nil {
						return err
					}
					masked, found := configengine.Mask(f.Component, f.Path, live.Content)
					sc.Log.Secrets(found)
					if !f.Delete && masked == f.Content {
						if n := staleSecret(f.Content, found, secrets); n != "" {
							// As rendered, but a secret's value changed
							// (a rotation): the file is written again.
							sc.Log.Infof("%s holds an earlier value of «secret:%s»: writing it again", f.Path, n)
						} else {
							sc.Log.File(jobs.FileDiff{Component: f.Component, Path: f.Path, Language: languageOf(f.Path), Unchanged: true,
								Note: "already as rendered"})
							// A file with no base yet (written before bases were
							// kept, or by hand) gets one now, so the next
							// deployment can tell the admin's edits from its own.
							if _, hasBase, err := p.engine.LastBase(sc, f.Component, f.Path); err != nil {
								return err
							} else if !hasBase {
								if err := p.engine.RecordWrite(sc, f.Component, f.Path, f.Content, x.SHA256, configengine.SourceBase, req.ActorName, req.ActorID, "IMS setup (already as rendered)"); err != nil {
									return err
								}
							}
							continue // already as rendered
						}
					}
					for n, v := range found {
						if _, ok := secrets[n]; !ok {
							secrets[n] = v // needed to restore the old file
						}
					}
					sn.content = masked
					if sn.prevBase, sn.hadBase, err = p.engine.LastBase(sc, f.Component, f.Path); err != nil {
						return err
					}
					// Keep what was there in the history before replacing it.
					if err := p.engine.RecordWrite(sc, f.Component, f.Path, masked, x.SHA256, configengine.SourceExternal, "", 0, "before IMS setup"); err != nil {
						return err
					}
					sc.Log.Debug("Saved the current " + f.Path + " to the configuration history before replacing it")
				}
				snaps = append(snaps, sn)
				changedFiles = append(changedFiles, f)
				changed[f.Path] = true
				if f.Delete {
					items = append(items, agentapi.FileWrite{Path: f.Path, Delete: true, ExpectSHA256: x.SHA256})
					continue
				}
				items = append(items, agentapi.FileWrite{Path: f.Path, Content: f.Content, Mode: f.Mode, Owner: f.Owner, Group: f.Group,
					ExpectSHA256: x.SHA256, ExpectAbsent: !x.Exists})
			}
			if len(items) == 0 {
				sc.Detail("all files already up to date")
				return nil
			}
			written, err = p.agent.WriteFiles(sc, agentapi.FileWriteBatchRequest{Files: items, Secrets: secrets})
			if err != nil {
				return err
			}
			for i, f := range changedFiles {
				sn := snaps[i]
				after := f.Content
				if f.Delete {
					after = ""
				}
				note := ""
				if sn.existed && !f.Delete && sn.content == after {
					note = "a secret's value changed (placeholders look the same)"
				}
				sc.Log.File(jobs.FileDiff{Component: f.Component, Path: f.Path, Language: languageOf(f.Path),
					Before: sn.content, After: after, Existed: sn.existed, Removed: f.Delete, Note: note})
			}
			byPath := map[string]string{}
			for _, w := range written {
				byPath[w.Path] = w.SHA256
				fileSHA[w.Path] = w.SHA256
			}
			revisions := 0
			defer func() { sc.Log.Infof("Saved %d revisions to the configuration history", revisions) }()
			for _, f := range changedFiles {
				if f.Delete {
					if err := p.engine.RecordDelete(sc, f.Component, f.Path, configengine.SourceEasyIMS, req.ActorName, req.ActorID, "IMS setup (removed)"); err != nil {
						return err
					}
					revisions++
					continue
				}
				if f.rendered != "" {
					// The file holds the admin's edits merged into the new rendering:
					// the rendering is the next base, the merge is what was written.
					if err := p.engine.RecordWrite(sc, f.Component, f.Path, f.rendered, "", configengine.SourceBase, req.ActorName, req.ActorID, "IMS setup (rendered)"); err != nil {
						return err
					}
					if err := p.engine.RecordWrite(sc, f.Component, f.Path, f.Content, byPath[f.Path], configengine.SourceEasyIMS, req.ActorName, req.ActorID, "IMS setup, keeping your edits"); err != nil {
						return err
					}
					revisions += 2
					continue
				}
				if err := p.engine.RecordWrite(sc, f.Component, f.Path, f.Content, byPath[f.Path], configengine.SourceBase, req.ActorName, req.ActorID, "IMS setup"); err != nil {
					return err
				}
				revisions++
			}
			sc.Detail(fmt.Sprintf("%d files written", len(items)))
			return nil
		}, func(sc *jobs.StepContext) error {
			cur := map[string]string{}
			for _, w := range written {
				cur[w.Path] = w.SHA256
			}
			var items []agentapi.FileWrite
			for _, sn := range snaps {
				it := agentapi.FileWrite{Path: sn.path, ExpectSHA256: cur[sn.path]}
				if _, ok := cur[sn.path]; !ok && sn.existed {
					it.ExpectAbsent = true // it was deleted
				}
				if sn.existed {
					it.Content = sn.content
				} else {
					it.Delete = true
				}
				items = append(items, it)
			}
			if len(items) == 0 {
				return nil
			}
			_, err := p.agent.WriteFiles(sc, agentapi.FileWriteBatchRequest{Files: items, Secrets: secrets})
			if err != nil {
				return err
			}
			_, _ = p.agent.UnitAction(jobs.Tolerant(sc), StartOrder[0], "daemon-reload")
			// The files are back as they were: so is their base, or the next
			// deployment would take the restored content for the admin's edits
			// and keep it instead of writing the new rendering.
			for _, sn := range snaps {
				if !sn.existed {
					continue
				}
				base := sn.content
				if sn.hadBase {
					base = sn.prevBase
				}
				if err := p.engine.RecordWrite(sc, sn.component, sn.path, base, "", configengine.SourceBase, req.ActorName, req.ActorID, "IMS setup rolled back"); err != nil {
					return err
				}
			}
			if started {
				// Compensation runs in reverse step order, so the services
				// are restarted here, once their files are back: the ones
				// the start step restarted or reloaded (and started with
				// changed files), in reverse. The others never saw the new
				// files.
				sc.Log.Info("Restarting the services the deployment restarted, with the restored configuration (failures are recorded and ignored)")
				tc := jobs.Tolerant(sc)
				for i := len(done) - 1; i >= 0; i-- {
					a := done[i]
					if a.Action == actNone || a.Action == actStop || (a.Action == actStart && len(a.Files) == 0) {
						continue
					}
					action := actRestart
					if a.Action == actReload {
						action = actReload
					}
					p.settleKamailio(tc, a.Unit)
					_, _ = p.agent.UnitAction(tc, a.Unit, action)
				}
			}
			return nil
		}),
		step("Reload systemd unit definitions", func(sc *jobs.StepContext) error {
			// On a node of a high-availability pair the IMS services are
			// tied to the HA target (their drop-ins exist before they are
			// enabled: the agent then links them there).
			if changed, err := p.ensureHAUnits(sc, s); err != nil {
				return err
			} else if changed {
				sc.Detail("the IMS services' HA drop-ins written")
			}
			_, err := p.agent.UnitAction(sc, StartOrder[0], "daemon-reload")
			return err
		}, nil),
		step("Start the IMS services", func(sc *jobs.StepContext) error {
			started = true
			// What changed decides what restarts: only the services whose
			// files changed restart (or reload), so a change to one part
			// (the PSTN gateway, say) leaves the calls and registrations
			// the others carry up.
			in := planInput{Site: s, Changed: changed, DB: dbChanged, Status: p.unitStates(sc, planUnits(s)), Old: map[string]string{}, OldSite: p.liveSite(sc)}
			for _, f := range files {
				in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component, Delete: f.Delete, Content: f.Content})
			}
			for _, sn := range snaps {
				if sn.existed {
					in.Old[sn.path] = sn.content
				}
			}
			plan := planServices(in)
			var list strings.Builder
			for _, a := range plan {
				fmt.Fprintf(&list, "%-8s %-36s %s\n", a.Action, a.Unit, a.Reason)
			}
			msg := "Nothing a running service reads changed: every service keeps running"
			if sum := PlanSummary(plan); sum != "" {
				msg = "This deployment " + sum
			}
			sc.Log.Record(jobs.Event{Kind: jobs.KindInfo, Level: jobs.LevelInfo, Output: list.String(), Message: msg})
			var err error
			done, err = p.runPlan(sc, plan)
			return err
		}, nil),
		step("Verify the services stay up", func(sc *jobs.StepContext) error {
			return p.verify(sc, startOrder(s), 15*time.Second)
		}, nil),
		step("Save the site settings", func(sc *jobs.StepContext) error {
			var err error
			if prevState, err = p.Load(sc); err != nil {
				return err
			}
			now := time.Now().UTC()
			applied := s
			next := State{Site: s, Deployed: true, DeployedAt: &now, Applied: &applied}
			if req.keepDraft {
				next.Site = prevState.Site // the saved draft stays as it is
			}
			if err := p.save(sc, next); err != nil {
				return err
			}
			sc.Log.Info("Saved the site settings and marked the IMS core deployed")
			return nil
		}, func(sc *jobs.StepContext) error {
			// The previous site is in force again; the draft keeps the
			// settings that were tried.
			st := prevState
			if !req.keepDraft {
				st.Site = s
			}
			return p.save(sc, st)
		}),
		step("Refresh the firewall", func(sc *jobs.StepContext) error {
			if p.firewall == nil {
				sc.Detail("the firewall isn't managed here")
				return nil
			}
			if p.net != nil {
				fs, err := p.net.FirewallSnapshot(sc)
				if err != nil && req.strictFirewall {
					return fmt.Errorf("read the firewall in force: %w", err)
				}
				if err == nil {
					fwBefore = &fs
				}
			}
			changed, err := p.firewall(sc, actor)
			switch {
			case err != nil && req.strictFirewall:
				return fmt.Errorf("the firewall could not be updated for the new service addresses: %w", err)
			case err != nil:
				// The IMS is deployed; say so rather than undo it.
				sc.Detail("not refreshed: " + err.Error() + " (apply it from Network → Firewall)")
			case changed:
				sc.Detail("rules updated for the new service addresses")
			default:
				sc.Detail("no change needed")
			}
			return nil
		}, func(sc *jobs.StepContext) error {
			if fwBefore == nil || p.net == nil {
				return nil
			}
			sc.Detail("putting the previous firewall rules back")
			return p.net.RestoreFirewall(sc, *fwBefore, actor)
		}),
		step("Record the deployed version", func(sc *jobs.StepContext) error {
			v := &SiteVersion{SiteVersionMeta: SiteVersionMeta{Source: req.Source, JobID: sc.JobID, ActorID: req.ActorID, ActorName: req.ActorName,
				Summary: versionSummary(req.Source, s)}, Site: s}
			for _, f := range files {
				vf := VersionFile{Path: f.Path, Component: f.Component, Exists: !f.Delete, Mode: f.Mode, Owner: f.Owner, Group: f.Group}
				if !f.Delete {
					vf.Content, vf.SHA256 = f.Content, fileSHA[f.Path]
				}
				var err error
				if vf.Base, vf.HasBase, err = p.engine.LastBase(sc, f.Component, f.Path); err != nil {
					sc.Log.Warn("Not recorded in the deployment history: " + err.Error())
					return nil
				}
				v.Files = append(v.Files, vf)
			}
			if u, err := p.captureUnits(sc, managedUnits(s)); err == nil {
				v.Units = u
			}
			if fw, err := p.captureFirewall(sc); err == nil {
				v.Firewall = fw
			}
			id, err := p.recordVersion(sc, v, nil)
			if err != nil {
				// The IMS is deployed; a missing history entry doesn't undo it.
				sc.Log.Warn("Not recorded in the deployment history: " + err.Error())
				return nil
			}
			sc.Values["version"] = id
			sc.Detail(fmt.Sprintf("version %d", id))
			return nil
		}, nil),
	}
	if len(req.rotate) > 0 {
		// New values go into the secret store before the rendering reads
		// them. Undone only while no database account or file can use
		// them yet; after that the new values stay (a restored file is
		// filled with them too) and the next deployment finishes the job.
		rot := step("Generate new secret values", func(sc *jobs.StepContext) error {
			for _, n := range req.rotate {
				old, err := p.secrets.Get(sc, n)
				if err != nil {
					return fmt.Errorf("«secret:%s»: %w", n, err)
				}
				v, err := randomSecret()
				if err != nil {
					return err
				}
				sc.Log.Secret(n, old)
				sc.Log.Secret(n, v)
				if _, err := p.secrets.Put(sc, n, v, "generated by IMS setup (rotated)"); err != nil {
					return err
				}
				rotated[n] = old
				sc.Log.SecretEvent(n, fmt.Sprintf("Generated a new random value for «secret:%s» and stored it encrypted in the secret store; the previous one is no longer kept", n))
			}
			sc.Detail(fmt.Sprintf("%d new values", len(req.rotate)))
			return nil
		}, func(sc *jobs.StepContext) error {
			if touched {
				sc.Log.Warn("The new secret values stay: database accounts or files may already use them. The next deployment writes them wherever they are still missing.")
				return nil
			}
			for n, old := range rotated {
				if _, err := p.secrets.Put(sc, n, old, "generated by IMS setup"); err != nil {
					return err
				}
				sc.Log.SecretEvent(n, fmt.Sprintf("Put back the previous value of «secret:%s»: nothing used the new one yet", n))
			}
			return nil
		})
		for i, st := range steps {
			if st.Name == "Render configuration" {
				steps = append(steps[:i], append([]jobs.Step{rot}, steps[i:]...)...)
				break
			}
		}
	}
	if len(req.After) > 0 {
		at := len(steps)
		for i, st := range steps {
			if st.Name == "Record the deployed version" {
				at = i
			}
		}
		steps = append(steps[:at], append(append([]jobs.Step{}, req.After...), steps[at:]...)...)
	}
	steps = append(append([]jobs.Step{}, req.Before...), steps...)
	pre := jobs.NewPrelude()
	if len(req.Overwrite) > 0 {
		ow := append([]string(nil), req.Overwrite...)
		sort.Strings(ow)
		pre.Warn("Requested: replace your own edits with the new configuration in " + strings.Join(ow, ", "))
	}
	title, trigger := req.Title, req.Trigger
	if title == "" {
		title = "Deploy the IMS core"
	}
	if trigger == "" {
		trigger = "Deploy in IMS setup"
	}
	return jobs.Spec{
		Kind: "ims.deploy", Title: title, CreatedBy: req.ActorID,
		Trigger: trigger,
		Input:   map[string]any{"domain": s.Domain, "pcscf_ip": s.PCSCF.IP, "rx": s.Rx.Enabled, "n5": s.N5.Enabled, "source": req.Source},
		Prelude: pre,
		Steps:   steps,
	}
}

// versionSummary describes a deployed site in one line.
func versionSummary(source string, s Site) string {
	what := map[string]string{VersionIMSDeploy: "IMS deployment", VersionPSTNDeploy: "PSTN deployment", VersionSMSDeploy: "SMS deployment", VersionMMTelDeploy: "MMTel deployment", VersionWiFiDeploy: "Wi-Fi calling deployment", VersionChargingDeploy: "Charging deployment", VersionMMSDeploy: "MMS deployment", VersionAddresses: "Service-address change",
		VersionSnapshot: "Configuration in force before a change", VersionRollback: "Rollback", VersionAutoRollback: "Automatic rollback"}[source]
	if what == "" {
		what = source
	}
	carriers := 0
	for _, c := range s.PSTN.Carriers {
		if c.Enabled {
			carriers++
		}
	}
	return fmt.Sprintf("%s: P-CSCF %s:%d, media %s, %d carrier(s)", what, s.PCSCF.IP, s.PCSCF.Port, s.Media.IP, carriers)
}

func (p *Provisioner) verify(ctx context.Context, units []string, settle time.Duration) error {
	deadline := time.Now().Add(settle + 30*time.Second)
	var stable time.Time
	jl := jobs.From(ctx)
	jl.Infof("Watching %d services until they have all been active for %s (state changes are recorded)", len(units), settle)
	for {
		us, err := p.agent.Units(ctx, units)
		if err != nil {
			return err
		}
		ok := true
		var problem string
		for _, u := range us {
			if u.ActiveState != "active" {
				ok = false
				problem = fmt.Sprintf("%s is %s (%s); see its log", u.Name, u.ActiveState, u.SubState)
				if u.ActiveState == "failed" {
					return errors.New(problem)
				}
			}
		}
		now := time.Now()
		if ok {
			if stable.IsZero() {
				stable = now
			}
			if now.Sub(stable) >= settle {
				jl.Infof("All %d services stayed active for %s", len(units), settle)
				return nil
			}
		} else {
			stable = time.Time{}
		}
		if now.After(deadline) {
			jl.Error("Gave up waiting for the services to settle: " + problem)
			return errors.New(problem)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

type dbSpec struct {
	component, secretPath, secretKey string
	req                              agentapi.DBProvisionRequest
}

func databases(s Site) []dbSpec {
	out := []dbSpec{
		{"pcscf", "/etc/kamailio_pcscf/pcscf.cfg", "url_pcscf", agentapi.DBProvisionRequest{Database: "pcscf", User: "pcscf",
			Schemas: []string{"standard", "presence", "usrloc", "ims_usrloc_pcscf", "ims_dialog", "htable"},
			// The tables N5 registration sessions (htable n5_reg) and the
			// UEs' access records (htable ue_acc) are saved to.
			Fixups: []string{"pcscf_n5_reg_table", "pcscf_ue_acc_table"}}},
		{"icscf", "/etc/kamailio_icscf/icscf.cfg", "url_icscf", agentapi.DBProvisionRequest{Database: "icscf", User: "icscf",
			Schemas: []string{"standard", "ims_icscf"},
			Seed: []agentapi.DBSeed{
				{Table: "nds_trusted_domains", Columns: []string{"id", "trusted_domain"}, Rows: [][]string{{"1", s.Domain}}},
				{Table: "s_cscf", Columns: []string{"id", "name", "s_cscf_uri"}, Rows: [][]string{{"1", "default", fmt.Sprintf("sip:scscf.%s:%d", s.Domain, s.SCSCF.Port)}}},
				{Table: "s_cscf_capabilities", Columns: []string{"id", "id_s_cscf", "capability"}, Rows: [][]string{{"1", "1", "0"}, {"2", "1", "1"}}},
			}}},
		{"scscf", "/etc/kamailio_scscf/scscf.cfg", "url_scscf", agentapi.DBProvisionRequest{Database: "scscf", User: "scscf",
			// No auth_db: the S-CSCF authenticates over Cx, and auth_db's
			// "subscriber" table broke ims_usrloc_scscf (see the fixups).
			Schemas: []string{"standard", "presence", "ims_usrloc_scscf", "ims_dialog", "ims_charging", "acc"},
			Fixups:  []string{"scscf_subscriber_view", "scscf_acc_extra"}}},
		{"pyhss", "/etc/pyhss/config.yaml", "password", agentapi.DBProvisionRequest{Database: "ims_hss_db", User: "pyhss"}},
	}
	if s.MMTel.Enabled {
		// easyims-mmtel creates its own tables (goose migrations).
		// The key is database.password in mmtel.yaml (MMTelDBSecret).
		out = append(out, dbSpec{MMTelComponent, mmtelConfig, "password", agentapi.DBProvisionRequest{Database: "mmtel", User: "mmtel"}})
	}
	if s.MMS.Enabled {
		// easyims-mm1 creates its own table (goose); easyims-api mirrors
		// the subscribers into it. The key is database.password in
		// mm1.yaml (MM1DBSecret).
		out = append(out, dbSpec{MM1Component, mm1Config, "password", agentapi.DBProvisionRequest{Database: "mms", User: "mms"}})
	}
	return out
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// Prerequisites returns the software checks for the saved site.
func (p *Provisioner) Prerequisites(ctx context.Context) ([]agentapi.Prerequisite, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return nil, err
	}
	st.Site.Normalize()
	return p.prerequisitesFor(ctx, st.Site)
}

// prerequisitesFor drops checks the site doesn't need (BIND in hosts mode).
func (p *Provisioner) prerequisitesFor(ctx context.Context, s Site) ([]agentapi.Prerequisite, error) {
	pre, err := p.agent.Prerequisites(ctx)
	if err != nil {
		return nil, err
	}
	out := pre[:0]
	for _, x := range pre {
		if x.Name == "bind" && s.DNS.Mode != "bind" && s.DNS.Mode != "easydns" {
			continue
		}
		if x.Group == agentapi.PrereqMonitoring && !s.Metrics.Enabled {
			continue
		}
		if x.Group == agentapi.PrereqMMTel && !s.MMTel.Enabled {
			continue
		}
		if x.Group == agentapi.PrereqPSTN && !s.PSTN.Enabled {
			continue
		}
		if x.Group == agentapi.PrereqSMSC && !s.SMSC.Builtin() {
			continue
		}
		if x.Group == agentapi.PrereqMMS && !s.MMS.Enabled {
			continue
		}
		out = append(out, x)
	}
	return out, nil
}

// ShaOf is exported for tests and callers comparing content.
func ShaOf(s string) string { return shaOf(s) }
