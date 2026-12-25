package testphone

// Supplementary services on the test phone: the read-only view of what a
// subscriber's forwarding is (this file) and the test that proves the network
// applies it (services_test_run.go).

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
)

// ServicesDoc is a subscriber's supplementary services as the Ut server holds
// them (the same document a phone reads and writes over XCAP).
type ServicesDoc struct {
	IMSI    string
	MSISDN  string
	Exists  bool
	XML     string
	Version int
	Form    simservs.Form
	DND     bool
	// UpdatedBy is "source:actor" of the last change (ut, gui, provision, ...).
	UpdatedBy   string
	UpdatedAt   *time.Time
	LastUtAt    *time.Time
	LastUtIP    string
	LastUtAgent string
}

// ServicesChange is one saved version of the document.
type ServicesChange struct {
	Version int       `json:"version" doc:"The version number of the saved document"`
	Source  string    `json:"source" doc:"Who changed it: ut (a phone over XCAP), gui, provision, rollback, code or restore"`
	Actor   string    `json:"actor" doc:"The user or phone address that made the change"`
	Summary string    `json:"summary" doc:"What changed, in words"`
	At      time.Time `json:"at" doc:"When it was saved"`
}

// ServicesAccess is the part of the MMTel admin service the test uses. It
// reads and writes the document the Ut (XCAP) server serves; a phone's XCAP
// PUT lands in the same store.
type ServicesAccess interface {
	Get(ctx context.Context, imsi string) (*ServicesDoc, error)
	PutForm(ctx context.Context, imsi string, f simservs.Form, expect int, actor string) (*ServicesDoc, error)
	PutXML(ctx context.Context, imsi, xml string, expect int, actor string) (*ServicesDoc, error)
	Delete(ctx context.Context, imsi string) error
	History(ctx context.Context, imsi string, n int) ([]ServicesChange, error)
	Env(ctx context.Context) (ims.MMTelEnv, error)
}

// SetServices gives the test phone access to the subscribers' services.
func (s *Service) SetServices(a ServicesAccess) {
	s.mu.Lock()
	s.services = a
	s.mu.Unlock()
}

func (s *Service) servicesAccess() ServicesAccess {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.services
}

// ForwardRow is one forwarding rule of a subscriber.
type ForwardRow struct {
	Service    string `json:"service" doc:"CFU, CFB, CFNRy, CFNRc or CFNL"`
	Label      string `json:"label" doc:"What the rule does, in words"`
	Target     string `json:"target" doc:"The forward-to number or URI stored; blank when none"`
	Active     bool   `json:"active" doc:"The rule is switched on in the document"`
	InForce    bool   `json:"in_force" doc:"The network will apply it: the rule is on, has a target, and the forwarding service is on for this subscriber and for the whole network"`
	Note       string `json:"note" doc:"Why the rule is not in force, or what it applies to; blank when there is nothing to add"`
	Configured bool   `json:"configured" doc:"A target is stored or the rule is on"`
}

// UtProbe is what a real XCAP GET of the document, made from this host,
// returned.
type UtProbe struct {
	Checked bool   `json:"checked" doc:"A GET was sent to the Ut server"`
	URL     string `json:"url,omitempty" required:"false" doc:"The XCAP document URL asked for"`
	Status  int    `json:"status" doc:"The HTTP status the Ut server answered (0: no answer)"`
	Matches bool   `json:"matches" doc:"The document the Ut server returned has the same settings as the stored one"`
	Note    string `json:"note" doc:"What the answer means"`
}

// ForwardingView is the read-only answer to "is this subscriber's forward
// saved, and will it work?".
type ForwardingView struct {
	IMSI    string `json:"imsi"`
	MSISDN  string `json:"msisdn"`
	Verdict string `json:"verdict" doc:"One sentence: what happens to a call to this subscriber"`
	InForce bool   `json:"in_force" doc:"At least one forwarding rule will be applied"`
	// Document state.
	Exists       bool             `json:"exists" doc:"The subscriber has a services document (a phone or EasyIMS has saved one)"`
	Version      int              `json:"version" doc:"The document's version number"`
	UpdatedBy    string           `json:"updated_by" doc:"Who last changed it: source:actor (ut means a phone, over XCAP)"`
	UpdatedAt    *time.Time       `json:"updated_at,omitempty" required:"false" doc:"When it was last saved"`
	LastUtAt     *time.Time       `json:"last_ut_at,omitempty" required:"false" doc:"The last time a phone asked the Ut server for this document"`
	LastUtIP     string           `json:"last_ut_ip" doc:"The address that last used Ut for this subscriber"`
	LastUtAgent  string           `json:"last_ut_agent" doc:"The User-Agent that last used Ut for this subscriber"`
	ServiceOn    bool             `json:"service_on" doc:"The communication-diversion service is switched on in this subscriber's document"`
	NetworkOn    bool             `json:"network_on" doc:"MMTel and its forwarding service are on in this IMS"`
	NoReplyTimer int              `json:"no_reply_timer" doc:"Seconds of ringing before a no-reply forward"`
	Rows         []ForwardRow     `json:"rows"`
	Blocks       []string         `json:"blocks" doc:"Other settings that stop or change calls: Do Not Disturb, barring incoming calls, anonymous call rejection, call waiting"`
	History      []ServicesChange `json:"history" doc:"The last saved versions, newest first"`
	Ut           UtProbe          `json:"ut"`
	XML          string           `json:"xml" doc:"The services document as the Ut server holds it"`
}

// BuildForwardingView turns the stored document and the site's MMTel
// environment into the view. It is a pure function: the probe and the history
// are added by the caller.
func BuildForwardingView(d *ServicesDoc, env ims.MMTelEnv) ForwardingView {
	f := d.Form
	v := ForwardingView{IMSI: d.IMSI, MSISDN: d.MSISDN, Exists: d.Exists, Version: d.Version, UpdatedBy: d.UpdatedBy, UpdatedAt: d.UpdatedAt,
		LastUtAt: d.LastUtAt, LastUtIP: d.LastUtIP, LastUtAgent: d.LastUtAgent, NoReplyTimer: f.NoReplyTimer,
		Rows: []ForwardRow{}, Blocks: []string{}, History: []ServicesChange{}, XML: d.XML}
	provisioned := false
	for _, p := range f.Provisioned {
		if p == simservs.CDIV {
			provisioned = true
		}
	}
	v.NetworkOn = env.Enabled && env.CDIV
	v.ServiceOn = provisioned && f.CDIVActive
	general := ""
	switch {
	case !env.Enabled:
		general = "MMTel is off in this IMS, so no forwarding is applied."
	case !env.CDIV:
		general = "The forwarding service is switched off for the whole network (MMTel, Services)."
	case !d.Exists:
		general = "This subscriber has no services document yet: nothing has been saved, by a phone or by EasyIMS."
	case !provisioned:
		general = "This subscriber's document has no forwarding service."
	case !f.CDIVActive:
		general = "The forwarding service is switched off in this subscriber's document, so none of the rules below apply even if they hold a number."
	}
	rows := []struct {
		svc, label string
		fw         simservs.Forward
	}{
		{"CFU", "Forward all calls (unconditional)", f.CFU},
		{"CFB", "Forward when busy", f.CFB},
		{"CFNRy", "Forward when not answered", f.CFNR},
		{"CFNRc", "Forward when not reachable", f.CFNRc},
		{"CFNL", "Forward when not registered", f.CFNL},
	}
	for _, r := range rows {
		row := ForwardRow{Service: r.svc, Label: r.label, Target: r.fw.Target, Active: r.fw.Active, Configured: r.fw.Active || r.fw.Target != ""}
		switch {
		case !row.Configured:
		case general != "":
			row.Note = general
		case r.fw.Active && r.fw.Target == "":
			row.Note = "The rule is on but holds no number."
		case !r.fw.Active:
			row.Note = "A number is stored but the rule is switched off."
		default:
			row.InForce = true
			if r.svc == "CFNRy" {
				row.Note = "after " + itoa(f.NoReplyTimer) + " s of ringing"
			}
		}
		if row.InForce {
			v.InForce = true
		}
		v.Rows = append(v.Rows, row)
	}
	if d.DND {
		v.Blocks = append(v.Blocks, "Do Not Disturb is on: calls to the subscriber are refused with the configured response.")
	}
	if f.ICBActive && f.BAIC {
		v.Blocks = append(v.Blocks, "Barring of all incoming calls is on.")
	}
	if f.ICBActive && f.ACR {
		v.Blocks = append(v.Blocks, "Anonymous call rejection is on.")
	}
	if f.CW {
		v.Blocks = append(v.Blocks, "Call waiting is on.")
	}
	switch {
	case v.InForce:
		var on []string
		for _, r := range v.Rows {
			if r.InForce {
				on = append(on, r.Service+" to "+r.Target)
			}
		}
		v.Verdict = "Forwarding is in force: " + strings.Join(on, ", ") + "."
	case general != "":
		v.Verdict = "No forwarding is in force. " + general
	default:
		anyCfg := false
		for _, r := range v.Rows {
			anyCfg = anyCfg || r.Configured
		}
		if anyCfg {
			v.Verdict = "No forwarding is in force: a rule holds a number but is switched off."
		} else {
			v.Verdict = "No forwarding is set: calls ring the subscriber's phone."
		}
	}
	return v
}

func itoa(n int) string { return strconv.Itoa(n) }

// HTTPDoer is the part of http.Client the Ut probe uses.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// ProbeUt sends the XCAP GET a phone sends for the whole simservs document
// and compares the answer to the stored settings. It is informational: the
// Ut server accepts only the subscriber's phone (registered from its address),
// a Digest password or a trusted subnet, so a refusal from this host is
// expected unless "subnet" authentication covers it.
func ProbeUt(ctx context.Context, c HTTPDoer, env ims.MMTelEnv, d *ServicesDoc) UtProbe {
	if env.UtBase == "" {
		return UtProbe{Note: "Ut (XCAP) is off in MMTel settings: phones cannot read or change their settings."}
	}
	impu := "sip:+" + strings.TrimPrefix(digitsOf(d.MSISDN), "+") + "@" + env.HomeDomainOf(d.IMSI)
	if d.MSISDN == "" {
		return UtProbe{Note: "The subscriber has no phone number, so there is no XCAP document URL."}
	}
	u := env.UtBase + "/" + simservs.AUID + "/users/" + url.PathEscape(impu) + "/simservs.xml"
	p := UtProbe{Checked: true, URL: u}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		p.Note = err.Error()
		return p
	}
	req.Header.Set("X-3GPP-Intended-Identity", impu)
	req.Header.Set("Accept", "application/vnd.etsi.simservs+xml")
	req.Header.Set("User-Agent", "EasyIMS-TestPhone/1")
	resp, err := c.Do(req)
	if err != nil {
		p.Note = "The Ut server did not answer: " + err.Error()
		return p
	}
	defer resp.Body.Close()
	p.Status = resp.StatusCode
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusOK:
		if got, err := simservs.ParseDocument(body); err != nil {
			p.Note = "The Ut server answered 200 but the document did not parse: " + err.Error()
		} else if want, err := simservs.ParseDocument([]byte(d.XML)); err != nil {
			p.Note = "The stored document did not parse: " + err.Error()
		} else if reflect.DeepEqual(simservs.FormOf(got), simservs.FormOf(want)) {
			p.Matches = true
			p.Note = "The Ut server serves these settings: a phone reading them over XCAP sees the same."
		} else {
			p.Note = "The Ut server served settings that differ from the stored ones."
		}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		p.Note = "The Ut server is up and refused this host (HTTP " + itoa(resp.StatusCode) + "), as it refuses anything but the subscriber's own phone. The stored settings above are what it serves to that phone."
	case resp.StatusCode == http.StatusNotFound:
		p.Note = "The Ut server has no document for this subscriber."
	default:
		p.Note = "The Ut server answered HTTP " + itoa(resp.StatusCode) + "."
	}
	return p
}

func digitsOf(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Forwarding reads a subscriber's settings and says whether the forward is
// saved and in force. Nothing is changed.
func (s *Service) Forwarding(ctx context.Context, imsi string, c HTTPDoer) (*ForwardingView, error) {
	a := s.servicesAccess()
	if a == nil {
		return nil, InputError{"supplementary services are not available"}
	}
	d, err := a.Get(ctx, imsi)
	if err != nil {
		return nil, err
	}
	env, err := a.Env(ctx)
	if err != nil {
		return nil, err
	}
	v := BuildForwardingView(d, env)
	if h, err := a.History(ctx, imsi, 5); err == nil && h != nil {
		v.History = h
	}
	if c == nil {
		c = &http.Client{Timeout: 4 * time.Second}
	}
	v.Ut = ProbeUt(ctx, c, env, d)
	return &v, nil
}
