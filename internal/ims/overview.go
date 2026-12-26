package ims

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/observability"
)

// OverviewWindow is how far back the error count and the trends look.
const OverviewWindow = time.Hour

const (
	gaugeStep  = time.Minute     // trend resolution of the levels
	errorStep  = 5 * time.Minute // width of an error-count bucket
	liveBudget = 3 * time.Second // per live source
	promBudget = 4 * time.Second // per Prometheus query
)

// OverviewAgent is what the Overview figures need from the agent.
type OverviewAgent interface {
	Units(ctx context.Context, names []string) ([]agentapi.UnitStatus, error)
	KamailioRPC(ctx context.Context, role, method string, params ...any) (json.RawMessage, error)
	Rtpengine(ctx context.Context, command string) (json.RawMessage, error)
	IPsec(ctx context.Context, req agentapi.IPsecRequest) (*agentapi.IPsecCounts, error)
}

// PromQuerier reads Prometheus (observability.Prom).
type PromQuerier interface {
	Query(ctx context.Context, q string) (float64, error)
	QueryRange(ctx context.Context, q string, start, end time.Time, step time.Duration) ([]observability.Point, error)
}

// IMSOverview is the traffic at a glance: the figures at the top of the
// Overview page. Each card degrades on its own: a stopped function or
// monitoring being off makes one card unavailable, not the page.
type IMSOverview struct {
	CheckedAt time.Time `json:"checked_at"`
	// WindowSeconds is the span of the error count and of every trend.
	WindowSeconds int `json:"window_seconds"`
	// Monitoring says Prometheus is on for this site; without it there is
	// no error count and fewer trends.
	Monitoring bool         `json:"monitoring"`
	Registered OverviewCard `json:"registered"`
	Calls      OverviewCard `json:"calls"`
	Media      OverviewCard `json:"media"`
	SIPErrors  OverviewCard `json:"sip_errors"`
	IPsec      OverviewCard `json:"ipsec"`
	// Messages is the SIP MESSAGE requests (SMS over IMS) the P-CSCF
	// received in the window, with the 4xx-6xx replies it saw to them.
	// Prometheus only, and not split by access.
	Messages OverviewCard `json:"messages"`
	// Charging is the calls being charged now, with the uncharged and
	// refused ones since the S-CSCF started; absent while online charging
	// is off (ADR-0031).
	Charging *OverviewCard `json:"charging,omitempty" required:"false"`
	// Access splits the registered UEs by access, as the P-CSCF saw their
	// last REGISTER (ADR-0028).
	Access AccessSplit `json:"access"`
	// SMS is the built-in SMSC's counters, read from its own API; absent
	// while the built-in SMSC isn't on. New in this version: a client
	// that doesn't know it ignores it.
	SMS *SMSOverview `json:"sms,omitempty" required:"false"`
}

// SMSOverview is the SMS over IMS service at a glance.
type SMSOverview struct {
	// Available is false when the SMSC can't be read; Reason says why.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty" required:"false"`
	// Registered counts the subscribers whose SMS registration is current.
	Registered int `json:"registered"`
	// Queued counts the messages waiting (queued, dispatched or waiting for
	// a retry or the recipient).
	Queued int `json:"queued"`
	// Delivered and Failed (failed or expired) count the messages since the
	// SMSC started: its API keeps no per-day counts.
	Delivered int `json:"delivered"`
	Failed    int `json:"failed"`
}

// AccessSplit is the registered UEs by access.
type AccessSplit struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty" required:"false"`
	LTE       int    `json:"lte"`
	NR        int    `json:"nr"`
	WiFi      int    `json:"wifi"`
	// LTEIMPUs, NRIMPUs and WiFiIMPUs count the distinct public identities
	// registered on each access.
	LTEIMPUs  int `json:"lte_impus"`
	NRIMPUs   int `json:"nr_impus"`
	WiFiIMPUs int `json:"wifi_impus"`
	// WrongAPN counts the phones refused in the last day because they
	// registered over Wi-Fi from outside the UE pools (Health explains).
	WrongAPN int `json:"wrong_apn"`
}

// OverviewCard is one figure.
type OverviewCard struct {
	// Available is false when the figure can't be read; Reason says why.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty" required:"false"`
	Value     int64  `json:"value"`
	// Figures are related numbers shown under the value.
	Figures []OverviewFigure `json:"figures"`
	// Trend covers up to WindowSeconds, a point every TrendStep seconds.
	// When it is empty TrendNote may say why.
	Trend     []OverviewPoint `json:"trend"`
	TrendStep int             `json:"trend_step"`
	TrendNote string          `json:"trend_note,omitempty" required:"false"`
	// Note qualifies an available value, e.g. how it was counted.
	Note string `json:"note,omitempty" required:"false"`
	// TrendKind is level (a value over time) or count (events per step).
	TrendKind string `json:"trend_kind" enum:"level,count"`
}

// OverviewFigure is a secondary number of a card.
type OverviewFigure struct {
	Label string `json:"label"`
	Value int64  `json:"value"`
}

// OverviewPoint is one trend sample: Unix seconds and a value.
type OverviewPoint struct {
	T int64   `json:"t"`
	V float64 `json:"v"`
}

// overviewUnits are the units whose state explains a missing figure.
var overviewUnits = map[string]string{
	"pcscf": "kamailio-pcscf.service", "scscf": "kamailio-scscf.service",
	"media": "rtpengine-daemon.service", "prometheus": "prometheus.service",
}

var overviewNames = map[string]string{
	"pcscf": "P-CSCF", "scscf": "S-CSCF", "media": "rtpengine", "prometheus": "Prometheus",
}

// Overview gathers the five figures. Live values come from the functions
// themselves (Kamailio statistics and dialogs, rtpengine, the kernel's
// IPsec SAs); the error count and most trends come from Prometheus.
func (p *Provisioner) Overview(ctx context.Context, ag OverviewAgent) (*IMSOverview, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return nil, err
	}
	s := st.Site
	s.Normalize()
	var prom PromQuerier
	if s.Metrics.Enabled {
		prom = observability.Prom{URL: s.Metrics.PrometheusURL(), Client: &http.Client{Timeout: promBudget}}
	}
	now := time.Now()
	o := BuildOverview(ctx, s, st.Deployed, ag, prom, now)
	p.hist.attach(o, now)
	return o, nil
}

// BuildOverview is Overview with its sources given; prom is nil when
// monitoring is off.
func BuildOverview(ctx context.Context, s Site, deployed bool, ag OverviewAgent, prom PromQuerier, now time.Time) *IMSOverview {
	o := &IMSOverview{CheckedAt: now.UTC(), WindowSeconds: int(OverviewWindow.Seconds()), Monitoring: prom != nil}
	cards := []*OverviewCard{&o.Registered, &o.Calls, &o.Media, &o.SIPErrors, &o.IPsec, &o.Messages}
	if s.Charging.Enabled {
		o.Charging = &OverviewCard{}
		cards = append(cards, o.Charging)
	}
	for _, c := range cards {
		c.Figures, c.Trend, c.TrendKind = []OverviewFigure{}, []OverviewPoint{}, "level"
	}
	o.SIPErrors.TrendKind = "count"
	if !deployed {
		for _, c := range cards {
			c.Reason = "IMS isn't deployed yet"
		}
		o.Access.Reason = "IMS isn't deployed yet"
		return o
	}
	down := unitsDown(ctx, ag)

	var wg sync.WaitGroup
	run := func(budget time.Duration, fn func(ctx context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, budget)
			defer cancel()
			fn(c)
		}()
	}

	// Registered: the UEs the P-CSCF holds a registered contact for (one per
	// UE; patch 0034 counts the registered state only), so a UE the P-CSCF
	// dropped (10 failed keepalives, the packet core ending its signalling
	// path) leaves the figure at once. The S-CSCF isn't told of those: no
	// procedure in TS 24.229 has the P-CSCF de-register a UE at the S-CSCF,
	// which keeps the binding until it expires or the UE registers again.
	// Its bindings are the "at the S-CSCF" figure; more there than here
	// means UEs the network can no longer reach.
	if r := down["pcscf"]; r != "" {
		o.Registered.Reason = r
	} else {
		run(liveBudget, func(ctx context.Context) {
			st, err := kamStats(ctx, ag, "pcscf", "ims_usrloc_pcscf:")
			if err != nil {
				o.Registered.Reason = "P-CSCF isn't answering"
				return
			}
			o.Registered.Available, o.Registered.Value = true, st["ims_usrloc_pcscf.registered_contacts"]
			o.Registered.Figures = append(o.Registered.Figures, OverviewFigure{Label: "IMPUs", Value: st["ims_usrloc_pcscf.registered_impus"]})
			if down["scscf"] != "" {
				return
			}
			if sc, err := kamStats(ctx, ag, "scscf", "ims_usrloc_scscf:"); err == nil {
				o.Registered.Figures = append(o.Registered.Figures, OverviewFigure{Label: "at the S-CSCF", Value: sc["ims_usrloc_scscf.active_contacts"]})
			}
		})
	}

	// Registered by access: the P-CSCF's record of each UE's last REGISTER.
	if r := down["pcscf"]; r != "" {
		o.Access.Reason = r
	} else {
		run(liveBudget, func(ctx context.Context) {
			a := ReadAccess(ctx, ag, s, nil, now)
			o.Access = AccessSplit{Available: a.Available, Reason: a.Reason, LTE: a.LTE, NR: a.NR, WiFi: a.WiFi, WrongAPN: len(a.WrongAPN)}
			impus := map[string]map[string]bool{}
			for _, u := range a.UEs {
				if impus[u.Access] == nil {
					impus[u.Access] = map[string]bool{}
				}
				impus[u.Access][u.IMPU] = true
			}
			// A UE with no access yet counts as LTE, as in the totals.
			o.Access.NRIMPUs, o.Access.WiFiIMPUs = len(impus[AccessNR]), len(impus[AccessWiFi])
			o.Access.LTEIMPUs = len(impus[AccessLTE])
			for k, m := range impus {
				if k != AccessNR && k != AccessWiFi && k != AccessLTE {
					o.Access.LTEIMPUs += len(m)
				}
			}
		})
	}

	// Calls: the P-CSCF's dialogs counted by Call-ID.
	if r := down["pcscf"]; r != "" {
		o.Calls.Reason = r
	} else {
		run(liveBudget, func(ctx context.Context) {
			n, err := liveCalls(ctx, ag, down["media"] == "")
			if err != nil {
				o.Calls.Reason = "P-CSCF isn't answering"
				return
			}
			o.Calls.Available, o.Calls.Value = true, int64(n.Active)
			if n.FromStats {
				o.Calls.Note = "dialogs: the P-CSCF's dialog list is too large to read; an on-net call counts twice"
			}
			o.Calls.Figures = append(o.Calls.Figures, OverviewFigure{Label: "setting up", Value: int64(n.Setup)})
		})
	}

	// Media sessions: rtpengine's current sessions.
	if r := down["media"]; r != "" {
		o.Media.Reason = r
	} else {
		run(liveBudget, func(ctx context.Context) {
			raw, err := ag.Rtpengine(ctx, "statistics")
			if err != nil {
				o.Media.Reason = "rtpengine isn't answering"
				return
			}
			cur, ok := rtpCurrent(raw)
			if !ok {
				o.Media.Reason = "rtpengine's statistics are unreadable"
				return
			}
			o.Media.Available, o.Media.Value = true, cur["sessionstotal"]
			o.Media.Figures = append(o.Media.Figures, OverviewFigure{Label: "packets/s", Value: cur["packetrate"]})
		})
	}

	// Charging: the S-CSCF's Ro sessions and its script's decisions.
	if o.Charging != nil {
		if r := down["scscf"]; r != "" {
			o.Charging.Reason = r
		} else {
			run(liveBudget, func(ctx context.Context) {
				mod, err := kamStats(ctx, ag, "scscf", "ims_charging:")
				if err != nil {
					o.Charging.Reason = "S-CSCF isn't answering"
					return
				}
				script, _ := kamStats(ctx, ag, "scscf", "script:")
				var refused int64
				for k, v := range script {
					if strings.HasPrefix(k, "script.charging_refused_") {
						refused += v
					}
				}
				o.Charging.Available, o.Charging.Value = true, mod["ims_charging.active_ro_sessions"]
				o.Charging.Figures = append(o.Charging.Figures,
					OverviewFigure{Label: "uncharged", Value: script["script.charging_uncharged"]},
					OverviewFigure{Label: "refused", Value: refused})
			})
		}
	}

	// IPsec: the P-CSCF's security associations with UEs.
	if r := ipsecUnavailable(s, down); r != "" {
		o.IPsec.Reason = r
	} else {
		run(liveBudget, func(ctx context.Context) {
			c, err := ag.IPsec(ctx, ipsecRequest(s))
			if err != nil {
				o.IPsec.Reason = "The IPsec SAs couldn't be read"
				return
			}
			o.IPsec.Available, o.IPsec.Value = true, int64(c.UEs)
			o.IPsec.Figures = append(o.IPsec.Figures, OverviewFigure{Label: "SAs", Value: int64(c.SAs)})
		})
	}

	// Prometheus: the error count and the trends it keeps.
	promNote := ""
	switch {
	case prom == nil:
		promNote = "Monitoring is off"
	case down["prometheus"] != "":
		promNote = down["prometheus"]
	}
	if promNote != "" {
		o.SIPErrors.Reason = promNote
		o.Messages.Reason = promNote
		o.Registered.TrendNote, o.Media.TrendNote = promNote, promNote
		if o.Charging != nil {
			o.Charging.TrendNote = promNote
		}
		wg.Wait()
		return o
	}
	trend := func(c *OverviewCard, q string, step time.Duration) {
		start := now.Add(-OverviewWindow)
		if c.TrendKind == "count" {
			// Each point counts the step that ends at it: the first one
			// ends a step into the window, so the buckets tile it.
			start = start.Add(step)
		}
		run(promBudget, func(ctx context.Context) {
			pts, err := prom.QueryRange(ctx, q, start, now, step)
			if err != nil {
				c.TrendNote = "Prometheus isn't answering"
				return
			}
			c.TrendStep = int(step.Seconds())
			for _, pt := range pts {
				c.Trend = append(c.Trend, OverviewPoint{T: pt.T.Unix(), V: pt.V})
			}
		})
	}
	trend(&o.Registered, `sum(kamailio_ims_usrloc_pcscf_registered_contacts)`, gaugeStep)
	trend(&o.Media, `sum(rtpengine_sessions)`, gaugeStep)
	if o.Charging != nil {
		trend(o.Charging, `sum(kamailio_ims_charging_active_ro_sessions)`, gaugeStep)
	}
	trend(&o.SIPErrors, ErrorsExpr(s, errorStep), errorStep)
	var msgReq, msgRefused float64
	var msgErrs [2]error
	w := promDuration(OverviewWindow)
	run(promBudget, func(ctx context.Context) {
		msgReq, msgErrs[0] = prom.Query(ctx, fmt.Sprintf(`sum(increase(kamailio_core_rcv_requests_message{role="pcscf"}[%s])) or vector(0)`, w))
	})
	run(promBudget, func(ctx context.Context) {
		msgRefused, msgErrs[1] = prom.Query(ctx, fmt.Sprintf(`(sum(increase(kamailio_core_rcv_replies_4xx_message{role="pcscf"}[%[1]s])) or vector(0)) + (sum(increase(kamailio_core_rcv_replies_5xx_message{role="pcscf"}[%[1]s])) or vector(0)) + (sum(increase(kamailio_core_rcv_replies_6xx_message{role="pcscf"}[%[1]s])) or vector(0))`, w))
	})
	parts := ErrorParts(s, OverviewWindow)
	vals := make([]int64, len(parts))
	errs := make([]error, len(parts))
	for i, pt := range parts {
		run(promBudget, func(ctx context.Context) {
			v, err := prom.Query(ctx, pt.Expr)
			if errors.Is(err, observability.ErrNoData) {
				v, err = 0, nil
			}
			vals[i], errs[i] = int64(math.Round(v)), err
		})
	}
	wg.Wait()
	if msgErrs[0] != nil || msgErrs[1] != nil {
		o.Messages.Reason = "Prometheus isn't answering"
	} else {
		o.Messages.Available, o.Messages.Value = true, int64(math.Round(msgReq))
		o.Messages.Figures = append(o.Messages.Figures, OverviewFigure{Label: "refused", Value: int64(math.Round(msgRefused))})
	}
	if err := errors.Join(errs...); err != nil {
		o.SIPErrors.Reason = "Prometheus isn't answering"
		return o
	}
	o.SIPErrors.Available = true
	for i, pt := range parts {
		o.SIPErrors.Value += vals[i]
		o.SIPErrors.Figures = append(o.SIPErrors.Figures, OverviewFigure{Label: pt.Label, Value: vals[i]})
	}
	for i := range o.SIPErrors.Trend {
		// increase() extrapolates to the edges of its window.
		o.SIPErrors.Trend[i].V = math.Round(o.SIPErrors.Trend[i].V)
	}
	return o
}

// unitsDown maps the functions that aren't running to the reason. An
// agent that can't say leaves the map empty: the reads then report.
func unitsDown(ctx context.Context, ag OverviewAgent) map[string]string {
	down := map[string]string{}
	names := make([]string, 0, len(overviewUnits))
	for _, u := range overviewUnits {
		names = append(names, u)
	}
	ctx, cancel := context.WithTimeout(ctx, liveBudget)
	defer cancel()
	us, err := ag.Units(ctx, names)
	if err != nil {
		return down
	}
	state := map[string]string{}
	for _, u := range us {
		state[u.Name] = u.ActiveState
	}
	for k, u := range overviewUnits {
		if a := state[u]; a != "active" {
			down[k] = overviewNames[k] + " is " + unitWord(a)
		}
	}
	return down
}

func unitWord(active string) string {
	switch active {
	case "", "inactive":
		return "stopped"
	case "activating":
		return "starting"
	case "deactivating":
		return "stopping"
	}
	return active
}

func ipsecUnavailable(s Site, down map[string]string) string {
	if !s.PCSCF.IPsec {
		return "IPsec is off at the P-CSCF"
	}
	return down["pcscf"]
}

// kamStats fetches a statistics group of a CSCF as numbers.
func kamStats(ctx context.Context, ag OverviewAgent, role, group string) (map[string]int64, error) {
	raw, err := ag.KamailioRPC(ctx, role, "stats.fetch", group)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for k, v := range m {
		switch x := v.(type) {
		case string:
			n, _ := strconv.ParseInt(x, 10, 64)
			out[k] = n
		case float64:
			out[k] = int64(x)
		}
	}
	return out, nil
}

func rtpCurrent(raw json.RawMessage) (map[string]int64, bool) {
	var r struct {
		Statistics struct {
			Current map[string]any `json:"currentstatistics"`
		} `json:"statistics"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Statistics.Current == nil {
		return nil, false
	}
	out := map[string]int64{}
	for k, v := range r.Statistics.Current {
		switch x := v.(type) {
		case float64:
			out[k] = int64(x)
		case string:
			f, _ := strconv.ParseFloat(x, 64)
			out[k] = int64(f)
		}
	}
	return out, true
}

// ipsecRequest asks the agent for the SAs on the P-CSCF's IPsec ports:
// ims_ipsec_pcscf gives each UE a client and a server port of its own,
// counting up from the configured ones (ipsec_max_connections of each).
func ipsecRequest(s Site) agentapi.IPsecRequest {
	n := max(s.PCSCF.IPsecMaxConn, 1)
	span := func(p int) agentapi.PortSpan { return agentapi.PortSpan{From: p, To: p + n - 1} }
	return agentapi.IPsecRequest{Addresses: []string{s.PCSCF.IP},
		Ports: []agentapi.PortSpan{span(s.PCSCF.IPsecClientPort), span(s.PCSCF.IPsecServerPort)}}
}

// liveCalls counts the P-CSCF's calls. withMedia asks rtpengine which
// calls still have media, to settle dialogs whose ACK went unseen.
//
// The dialog list comes back in one datagram of the P-CSCF's jsonrpcs
// socket, at most 128 KiB: some 180 dialogs. When the list is larger
// Kamailio cannot send it and the request times out; the count then comes
// from the dialog module's statistics (CallCount.FromStats). The list gets
// half the time left, so the statistics still have the rest: a P-CSCF
// answers it in milliseconds when it can.
func liveCalls(ctx context.Context, ag OverviewAgent, withMedia bool) (CallCount, error) {
	half := 1500 * time.Millisecond
	if d, ok := ctx.Deadline(); ok {
		half = time.Until(d) / 2
	}
	lctx, cancel := context.WithTimeout(ctx, half)
	raw, err := ag.KamailioRPC(lctx, "pcscf", "dlg2.list")
	cancel()
	if err != nil {
		if st, serr := kamStats(ctx, ag, "pcscf", "dialog_ng:"); serr == nil {
			return CallsFromStats(st), nil
		}
		return CallCount{}, err
	}
	var media map[string]bool
	if withMedia {
		if r, err := ag.Rtpengine(ctx, "list"); err == nil {
			var l struct {
				Calls []string `json:"calls"`
			}
			if json.Unmarshal(r, &l) == nil {
				media = map[string]bool{}
				for _, c := range l.Calls {
					media[c] = true
				}
			}
		}
	}
	return CountCalls(raw, media), nil
}

// CallCount is the P-CSCF's calls by state.
type CallCount struct {
	Active int // answered or being set up
	Setup  int // being set up: no final reply yet
	// FromStats: counted from the dialog statistics, not the dialog list.
	// They count dialogs, not Call-IDs (an on-net call is two), and a
	// dialog whose ACK went unseen stays counted until it times out.
	FromStats bool
}

// CallsFromStats counts calls from the P-CSCF's dialog_ng statistics:
// active (confirmed) and early dialogs.
func CallsFromStats(st map[string]int64) CallCount {
	active, early := st["dialog_ng.active"], st["dialog_ng.early"]
	return CallCount{Active: int(active + early), Setup: int(early), FromStats: true}
}

// CountCalls reads the P-CSCF's dlg2.list.
//
// The P-CSCF holds a dialog for every leg it proxies, so an on-net call
// (both UEs behind this P-CSCF) is two dialogs with one Call-ID: calls are
// counted by Call-ID. Dialogs being torn down ("Deleted") don't count.
// ims_dialog prints "Unknown" for a dialog answered whose ACK it never
// matched (CONFIRMED_NA): such a dialog stays until its timeout (12 h by
// default) even after the BYE, so it counts only while rtpengine still
// carries the call's media. media is nil when rtpengine couldn't be asked;
// those dialogs then count.
func CountCalls(raw json.RawMessage, media map[string]bool) CallCount {
	var r struct {
		Dialogs []struct {
			Dialog struct {
				CallID string `json:"Call-ID"`
				State  string `json:"State"`
			} `json:"Dialog"`
		} `json:"Dialogs"`
	}
	_ = json.Unmarshal(raw, &r)
	// The most advanced state of each call's legs.
	rank := map[string]int{"Unconfirmed": 1, "Early": 2, "Unknown": 3, "Confirmed": 4}
	calls := map[string]int{}
	for _, d := range r.Dialogs {
		id, st := d.Dialog.CallID, d.Dialog.State
		n, ok := rank[st]
		if id == "" || !ok {
			continue
		}
		if st == "Unknown" && media != nil && !media[id] {
			continue
		}
		calls[id] = max(calls[id], n)
	}
	var c CallCount
	for _, n := range calls {
		c.Active++
		if n <= rank["Early"] {
			c.Setup++
		}
	}
	return c
}

// ErrorPart is one family of failures in the error count.
type ErrorPart struct {
	Label string
	Expr  string
}

// sipErrorMethods are the methods Kamailio counts replies of per class.
var sipErrorMethods = []string{"invite", "reg", "message", "bye", "cancel", "prack", "update", "refer"}

// ErrorParts are the PromQL expressions of the error count over window:
//
//   - SIP: final replies 4xx–6xx to INVITE, REGISTER, MESSAGE, BYE, CANCEL,
//     PRACK, UPDATE and REFER that reached the P-CSCF, less the 401/407
//     authentication challenges and the 487s that answer a CANCEL. Replies
//     to keepalive OPTIONS don't count. A reply crosses the P-CSCF once per
//     leg, so a failed on-net call (both UEs here) counts twice.
//   - Diameter: Rx AARs the PCRF refused or didn't answer (P-CSCF), Cx
//     requests that timed out (UAR/LIR at the I-CSCF, MAR/SAR at the
//     S-CSCF) and the Cx errors pyHSS reports (unknown user, an answer it
//     failed to build).
//   - N5: policy authorizations the PCF refused or that couldn't reach it.
func ErrorParts(s Site, window time.Duration) []ErrorPart {
	w := promDuration(window)
	inc := func(metric string) string {
		return fmt.Sprintf("sum(increase(%s[%s]))", metric, w)
	}
	var sip []string
	for _, class := range []string{"4xx", "5xx", "6xx"} {
		for _, m := range sipErrorMethods {
			sip = append(sip, inc(fmt.Sprintf(`kamailio_core_rcv_replies_%s_%s{role="pcscf"}`, class, m)))
		}
	}
	var normal []string
	for _, code := range []string{"401", "407", "487"} {
		normal = append(normal, inc(fmt.Sprintf(`kamailio_core_rcv_replies_%s{role="pcscf"}`, code)))
	}
	parts := []ErrorPart{{Label: "SIP", Expr: fmt.Sprintf("clamp_min((%s) - (%s), 0)", strings.Join(sip, " + "), strings.Join(normal, " + "))}}

	diam := []string{
		inc("kamailio_ims_auth_mar_timeouts"),
		inc("kamailio_ims_registrar_scscf_sar_timeouts"),
		inc("kamailio_ims_icscf_uar_timeouts"),
		inc("kamailio_ims_icscf_lir_timeouts"),
		newCount(`prom_diam_auth_event_count_total{diameter_application_id="16777216",event!="ReAuth"}`, w),
		newCount(`prom_diam_response_count_application_id_fail_total{diameter_application_id="16777216"}`, w),
	}
	if s.Rx.Enabled {
		diam = append(diam,
			inc("kamailio_ims_qos_failed_registration_aars"), inc("kamailio_ims_qos_failed_media_aars"),
			inc("kamailio_ims_qos_registration_aar_timeouts"), inc("kamailio_ims_qos_media_aar_timeouts"),
			// Signalling paths the PCRF reported lost (patch 0020).
			inc("kamailio_ims_qos_signalling_lost"))
	}
	parts = append(parts, ErrorPart{Label: "Diameter", Expr: orZero(diam)})
	if s.N5.Enabled {
		// The P-CSCF counts failed authorizations in n5_auth_failed. A
		// P-CSCF whose configuration predates that statistic has only its
		// HTTP client's connection failures (the client serves N5 alone).
		// Signalling paths the PCF reported lost (n5_signalling_lost) count
		// too.
		parts = append(parts, ErrorPart{Label: "N5", Expr: fmt.Sprintf(`(%s or %s or vector(0)) + (%s or vector(0))`,
			inc(`kamailio_script_n5_auth_failed{role="pcscf"}`), inc(`kamailio_httpclient_connfail{role="pcscf"}`),
			inc(`kamailio_script_n5_signalling_lost{role="pcscf"}`))})
	}
	return parts
}

// ErrorsExpr is the whole error count over window, for the trend.
func ErrorsExpr(s Site, window time.Duration) string {
	var terms []string
	for _, p := range ErrorParts(s, window) {
		terms = append(terms, "("+p.Expr+")")
	}
	return strings.Join(terms, " + ")
}

// orZero sums terms, each of which may have no series.
func orZero(terms []string) string {
	out := make([]string, len(terms))
	for i, t := range terms {
		out[i] = "(" + t + " or vector(0))"
	}
	return strings.Join(out, " + ")
}

// newCount counts a counter whose labelled series appear with their first
// event (pyHSS's): increase() would miss that first one, so the count is
// the value now less the value a window ago, a new series counting from 0.
func newCount(sel, w string) string {
	return fmt.Sprintf("clamp_min(sum(%[1]s) - sum((%[1]s offset %[2]s) or (%[1]s * 0)), 0)", sel, w)
}

func promDuration(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

// overviewHistory keeps the last hour of the figures Prometheus doesn't
// have: calls counted by Call-ID and the IPsec SAs. RecordOverview fills
// it once a minute and stores each sample in overview_samples, from which
// it reloads the hour when the API starts.
type overviewHistory struct {
	mu    sync.Mutex
	calls []OverviewPoint
	ipsec []OverviewPoint
}

func (h *overviewHistory) add(list *[]OverviewPoint, t time.Time, v int64) {
	cut := t.Add(-OverviewWindow).Unix()
	l := append(*list, OverviewPoint{T: t.Unix(), V: float64(v)})
	i := 0
	for i < len(l) && l[i].T < cut {
		i++
	}
	*list = l[i:]
}

// attach gives the Calls and IPsec cards their trend: the recorded hour
// and the value just read.
func (h *overviewHistory) attach(o *IMSOverview, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, x := range []struct {
		c    *OverviewCard
		list []OverviewPoint
	}{{&o.Calls, h.calls}, {&o.IPsec, h.ipsec}} {
		if !x.c.Available {
			continue
		}
		cut := now.Add(-OverviewWindow).Unix()
		for _, pt := range x.list {
			if pt.T >= cut {
				x.c.Trend = append(x.c.Trend, pt)
			}
		}
		x.c.Trend = append(x.c.Trend, OverviewPoint{T: now.Unix(), V: float64(x.c.Value)})
		x.c.TrendStep = int(gaugeStep.Seconds())
		if len(x.c.Trend) < 2 {
			// EasyIMS samples it every minute from its start.
			x.c.TrendNote = "Trend appears within a minute"
		}
	}
}

// RecordOverview samples the calls and the IPsec SAs every minute until
// ctx ends, for the trends Prometheus can't give.
func (p *Provisioner) RecordOverview(ctx context.Context, ag OverviewAgent) {
	p.loadOverviewHistory(ctx, time.Now())
	t := time.NewTicker(gaugeStep)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			p.recordOnce(ctx, ag, now)
		}
	}
}

func (p *Provisioner) recordOnce(ctx context.Context, ag OverviewAgent, now time.Time) {
	st, err := p.Load(ctx)
	if err != nil || !st.Deployed {
		return
	}
	s := st.Site
	s.Normalize()
	down := unitsDown(ctx, ag)
	cctx, cancel := context.WithTimeout(ctx, liveBudget)
	defer cancel()
	if down["pcscf"] == "" {
		if n, err := liveCalls(cctx, ag, down["media"] == ""); err == nil {
			p.hist.mu.Lock()
			p.hist.add(&p.hist.calls, now, int64(n.Active))
			p.hist.mu.Unlock()
			p.saveOverviewSample(ctx, seriesCalls, now, int64(n.Active))
		} else if p.log != nil {
			p.log.Debug("overview: calls", slog.String("err", err.Error()))
		}
	}
	if ipsecUnavailable(s, down) == "" {
		if c, err := ag.IPsec(cctx, ipsecRequest(s)); err == nil {
			p.hist.mu.Lock()
			p.hist.add(&p.hist.ipsec, now, int64(c.UEs))
			p.hist.mu.Unlock()
			p.saveOverviewSample(ctx, seriesIPsec, now, int64(c.UEs))
		}
	}
}

// Series names in overview_samples.
const (
	seriesCalls = "calls"
	seriesIPsec = "ipsec"
)

// saveOverviewSample stores one sample and drops the series' rows that
// have left the window. A failure only costs the trend after a restart.
func (p *Provisioner) saveOverviewSample(ctx context.Context, series string, t time.Time, v int64) {
	if p.db == nil {
		return
	}
	if _, err := p.db.ExecContext(ctx,
		`INSERT INTO overview_samples (series, t, v) VALUES (?, ?, ?) ON DUPLICATE KEY UPDATE v = VALUES(v)`,
		series, t.Unix(), float64(v)); err != nil {
		if p.log != nil {
			p.log.Debug("overview: save sample", slog.String("err", err.Error()))
		}
		return
	}
	_, _ = p.db.ExecContext(ctx, `DELETE FROM overview_samples WHERE series = ? AND t < ?`,
		series, t.Add(-OverviewWindow).Unix())
}

// loadOverviewHistory fills the history with the stored samples of the
// last hour.
func (p *Provisioner) loadOverviewHistory(ctx context.Context, now time.Time) {
	if p.db == nil {
		return
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT series, t, v FROM overview_samples WHERE t >= ? ORDER BY t`,
		now.Add(-OverviewWindow).Unix())
	if err != nil {
		if p.log != nil {
			p.log.Debug("overview: load samples", slog.String("err", err.Error()))
		}
		return
	}
	defer rows.Close()
	p.hist.mu.Lock()
	defer p.hist.mu.Unlock()
	for rows.Next() {
		var series string
		var pt OverviewPoint
		if rows.Scan(&series, &pt.T, &pt.V) != nil {
			continue
		}
		switch series {
		case seriesCalls:
			p.hist.calls = append(p.hist.calls, pt)
		case seriesIPsec:
			p.hist.ipsec = append(p.hist.ipsec, pt)
		}
	}
}
