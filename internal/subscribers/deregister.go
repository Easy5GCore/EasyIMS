package subscribers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Network-initiated de-registration from the GUI: pyHSS sends the serving
// S-CSCF a Cx Registration-Termination-Request (TS 29.228 6.1.3), and the
// S-CSCF tells the phone in a reg-event NOTIFY (TS 24.229 5.4.1.5). The
// RTR's Deregistration-Reason picks what the phone does next:
//
//   - reregister: SERVER_CHANGE; the contact ends "deactivated" and the
//     phone starts a new registration at once (TS 24.229 5.1.1.7). Use it
//     to make a phone load a changed profile or to clear a stuck
//     registration.
//   - block: the subscriber is disabled in the HSS first, then
//     PERMANENT_TERMINATION; the contact ends "rejected", the phone ends
//     its calls and does not register again on its own, and any REGISTER
//     it still sends is refused (the HSS rejects a disabled subscriber's
//     UAR). Enable the subscriber to let it back.
//
// Only the IMS registration ends: pyHSS sends nothing to the packet core
// (scope=ims, pyHSS patch 0006).
//
// The HSS and the S-CSCF can disagree, e.g. after a database failure or
// restore: the HSS has no S-CSCF recorded while the S-CSCF still holds the
// phone, or the other way round. Both are cleared when either has the
// subscriber registered: pyHSS clears its record (and sends the RTR when
// it has an S-CSCF to send it to); when no RTR could go and the S-CSCF
// holds a registration, EasyIMS ends it there directly
// (regscscf.deactivate_impu, reg-event "deactivated").

// Deregistration modes.
const (
	DeregisterReregister = "reregister"
	DeregisterBlock      = "block"
)

// Deregistration-Reason values pyHSS takes (its ?reason=).
const (
	reasonServerChange         = "server_change"
	reasonPermanentTermination = "permanent_termination"
)

// DeregisterInput chooses what happens to the phone.
type DeregisterInput struct {
	Mode string `json:"mode" enum:"reregister,block" doc:"reregister: the phone is told to register again (reg-event deactivated). block: the subscriber is disabled in the HSS and the phone is told not to come back (reg-event rejected)"`
}

// DeregisterResult is what a de-registration did.
type DeregisterResult struct {
	Mode string `json:"mode" enum:"reregister,block"`
	// Reason is the RTR's Deregistration-Reason.
	Reason string `json:"reason" enum:"server_change,permanent_termination" doc:"The Deregistration-Reason of the Registration-Termination-Request (TS 29.228 6.1.3)"`
	// WasRegistered is whether the HSS had a serving S-CSCF recorded.
	WasRegistered bool `json:"was_registered" doc:"The HSS had an S-CSCF serving the subscriber when asked"`
	// SentTo is the S-CSCF the RTR went to; empty when none was sent.
	SentTo string `json:"sent_to" doc:"The Diameter identity of the S-CSCF the HSS sent the Registration-Termination-Request to; empty when none was sent (no S-CSCF served the subscriber, or it was not connected)"`
	// Disabled is whether the subscriber is disabled now (block).
	Disabled bool `json:"disabled" doc:"The subscriber is disabled in the HSS: its registrations are refused until it is enabled"`
	// DisabledNow is whether this request disabled it.
	DisabledNow bool `json:"disabled_now" doc:"This request disabled the subscriber (it was enabled before)"`
	// SCSCFRegistered is the S-CSCF's view before the request.
	SCSCFRegistered bool `json:"scscf_registered" doc:"The S-CSCF had phones bound to one of the subscriber's public identities when asked, before the request"`
	// SCSCFChecked is false when the S-CSCF could not be asked.
	SCSCFChecked bool `json:"scscf_checked" doc:"The S-CSCF answered when asked for the subscriber's registration; false when its view is not known"`
	// SCSCFEnded lists the identities ended at the S-CSCF directly.
	SCSCFEnded []string `json:"scscf_ended" doc:"Public identities whose registration EasyIMS ended at the S-CSCF directly (reg-event deactivated), because no Registration-Termination-Request could reach it: the HSS had no S-CSCF recorded, or it was not connected"`
	// SCSCFContacts is how many bindings those ended.
	SCSCFContacts int `json:"scscf_contacts" doc:"Bindings (phones) ended at the S-CSCF directly: the most any one identity had (the identities registered together share them)"`
	// SCSCFError says why the S-CSCF could not be asked or told.
	SCSCFError string    `json:"scscf_error,omitempty" required:"false" doc:"Why the S-CSCF could not be asked or its registration ended"`
	At         time.Time `json:"at" doc:"When the HSS was asked"`
}

// SCSCF is the S-CSCF as a de-registration uses it: its live view
// (read-only RPC) and the direct end of a registration the HSS does not
// know of (the agent's /v1/ims/scscf-deactivate).
type SCSCF interface {
	KamRPC
	SCSCFDeactivate(ctx context.Context, impu string) (*agentapi.SCSCFDeactivateResponse, error)
}

// oamDeregister is the part of pyHSS's /oam/deregister answer EasyIMS
// reads; the subscriber records it also returns are discarded unread.
type oamDeregister struct {
	RTR struct {
		SentTo *string `json:"sent_to"`
		Reason string  `json:"reason"`
	} `json:"rtr"`
	Scope string `json:"scope"`
}

// Deregister ends a subscriber's IMS registration from the network side.
// impus are the subscriber's public identities (IMPUs); sc may be nil (the
// HSS side only).
func (s *Service) Deregister(ctx context.Context, imsi string, in DeregisterInput, sc SCSCF, impus []string) (*DeregisterResult, error) {
	reason := ""
	switch in.Mode {
	case DeregisterReregister:
		reason = reasonServerChange
	case DeregisterBlock:
		reason = reasonPermanentTermination
	default:
		return nil, fmt.Errorf("%w: mode must be %s or %s", ErrInvalid, DeregisterReregister, DeregisterBlock)
	}
	db, err := s.conn(ctx)
	if err != nil {
		return nil, err
	}
	cur, err := s.load(ctx, db, imsi)
	if err != nil {
		return nil, err
	}
	res := &DeregisterResult{Mode: in.Mode, Reason: reason, WasRegistered: cur.Registered, Disabled: !cur.Enabled, SCSCFEnded: []string{}}
	// The S-CSCF's view first: after the HSS's RTR it would be gone.
	var held []string
	if sc != nil {
		held, res.SCSCFChecked, res.SCSCFError = registeredAt(ctx, sc, impus)
		res.SCSCFRegistered = len(held) > 0
	}
	// Disabled first: a REGISTER the phone sends meanwhile is refused.
	if in.Mode == DeregisterBlock && cur.Enabled {
		off := false
		if _, _, err := s.update(ctx, db, imsi, Update{Enabled: &off}); err != nil {
			return nil, fmt.Errorf("disabling the subscriber: %w", err)
		}
		res.Disabled, res.DisabledNow = true, true
	}
	res.At = time.Now().UTC()
	var out oamDeregister
	q := url.Values{"reason": {reason}, "scope": {"ims"}}
	if err := s.hss.do(ctx, http.MethodGet, "/oam/deregister/"+url.PathEscape(imsi)+"?"+q.Encode(), nil, &out); err != nil {
		if res.DisabledNow {
			return res, fmt.Errorf("the subscriber is disabled, but the HSS did not de-register it: %w", err)
		}
		return res, err
	}
	if out.Scope != "ims" {
		// A pyHSS without patch 0006 ignores scope and reason.
		return res, fmt.Errorf("the HSS ignored the IMS-only de-registration (pyHSS patch 0006 is not installed)")
	}
	if out.RTR.SentTo != nil {
		res.SentTo = *out.RTR.SentTo
	}
	// No RTR reached the S-CSCF, but it holds the phone: end it there.
	if res.SentTo == "" && len(held) > 0 {
		for _, impu := range held {
			r, err := sc.SCSCFDeactivate(ctx, impu)
			if err != nil {
				res.SCSCFError = "ending the registration at the S-CSCF: " + err.Error()
				return res, fmt.Errorf("the HSS's record is cleared, but %s", res.SCSCFError)
			}
			if r.Registered {
				res.SCSCFEnded = append(res.SCSCFEnded, impu)
				// The identities of an implicit set share their bindings.
				res.SCSCFContacts = max(res.SCSCFContacts, r.Contacts)
			}
		}
	}
	return res, nil
}

// registeredAt lists the identities the S-CSCF has phones bound to, with
// the rest of their implicit registration set as the S-CSCF holds it: each
// identity has its own reg-event subscribers (the P-CSCF subscribes to the
// one its REGISTER's 200 OK names first, sip:<MSISDN>@ in the lab), and the
// forms in impus need not match the HSS's (tel:15550009901, no '+'). ok is
// false (with why) when it could not be asked.
func registeredAt(ctx context.Context, sc KamRPC, impus []string) (held []string, ok bool, why string) {
	seen := map[string]bool{}
	add := func(u string) {
		if u != "" && !seen[u] {
			seen[u] = true
			held = append(held, u)
		}
	}
	for _, impu := range impus {
		raw, err := sc.KamailioRPC(ctx, "scscf", "ulscscf.showimpu", impu)
		if err != nil {
			return nil, false, "the S-CSCF isn't answering: " + err.Error()
		}
		if r, found := parseShowIMPU(raw); found && r.State == "registered" && len(r.Contacts) > 0 {
			add(impu)
			for _, u := range implicitSet(raw) {
				add(u)
			}
		}
	}
	return held, true, ""
}

// implicitSet lists the public identities of a ulscscf.showimpu answer's
// subscription (all its service profiles), in the S-CSCF's order.
func implicitSet(raw json.RawMessage) []string {
	t := strings.TrimSpace(string(raw))
	if strings.HasPrefix(t, "[") {
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
			return nil
		}
		raw = list[0]
	}
	var v struct {
		Subscription struct {
			Profiles map[string]struct {
				IMPUs map[string]string `json:"impus"`
			} `json:"service profiles"`
		} `json:"subscription"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []string
	for _, p := range numbered(v.Subscription.Profiles) {
		m := v.Subscription.Profiles[p].IMPUs
		for _, k := range numbered(m) {
			out = append(out, m[k])
		}
	}
	return out
}

// numbered returns a Kamailio RPC struct's keys ("1", "2", ...) in order.
func numbered[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, ea := strconv.Atoi(keys[i])
		b, eb := strconv.Atoi(keys[j])
		if ea == nil && eb == nil {
			return a < b
		}
		return keys[i] < keys[j]
	})
	return keys
}

// KamRPC is the agent's read-only Kamailio RPC.
type KamRPC interface {
	KamailioRPC(ctx context.Context, role, method string, params ...any) (json.RawMessage, error)
}

// Registration is the S-CSCF's view of a subscriber's IMS registration.
type Registration struct {
	// Available is false when the S-CSCF could not be asked.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty" required:"false" doc:"Why the S-CSCF's view is not available"`
	// IMPU is the public identity the S-CSCF knows the subscriber by;
	// empty when it holds none of them.
	IMPU string `json:"impu" doc:"The public identity found at the S-CSCF, empty when it holds none"`
	// State is the IMPU's state at the S-CSCF.
	State    string            `json:"state" enum:"registered,unregistered,not_registered" doc:"registered: phones are bound to it; unregistered: kept for terminating calls without a phone; not_registered: the S-CSCF holds none of the subscriber's identities"`
	Contacts []RegisterContact `json:"contacts"`
	At       time.Time         `json:"at" doc:"When the S-CSCF was asked"`
}

// RegisterContact is one phone bound to the IMPU.
type RegisterContact struct {
	Contact   string `json:"contact" doc:"The phone's Contact address"`
	ExpiresIn int64  `json:"expires_in" doc:"Seconds until the binding expires unless the phone re-registers; 0 or less for a binding being removed"`
	Client    string `json:"client" doc:"The phone's User-Agent"`
}

// IMPUs lists the public identities a subscriber can register with, the
// IMSI-derived one first (TS 23.003 13.4B): sip:<IMSI>@<domain>, then
// sip:+<MSISDN>@<domain> and tel:+<MSISDN> for each number. domain is the
// subscriber's home domain (ims.Site.HomeDomainOf: with additional home
// domains, that of its IMSI's PLMN).
func IMPUs(imsi, domain string, msisdns []string) []string {
	out := []string{"sip:" + imsi + "@" + domain}
	for _, m := range msisdns {
		if m = strings.TrimPrefix(strings.TrimSpace(m), "+"); m != "" {
			out = append(out, "sip:+"+m+"@"+domain, "tel:+"+m)
		}
	}
	return out
}

// ReadRegistration asks the S-CSCF (ulscscf.showimpu) for the first of
// impus it holds. Only read-only RPC is used.
func ReadRegistration(ctx context.Context, ag KamRPC, impus []string, now time.Time) *Registration {
	reg := &Registration{State: "not_registered", Contacts: []RegisterContact{}, At: now.UTC()}
	for _, impu := range impus {
		raw, err := ag.KamailioRPC(ctx, "scscf", "ulscscf.showimpu", impu)
		if err != nil {
			reg.Reason = "the S-CSCF isn't answering: " + err.Error()
			return reg
		}
		reg.Available = true
		r, ok := parseShowIMPU(raw)
		if !ok {
			continue
		}
		r.Available, r.At = true, reg.At
		return r
	}
	reg.Available = true
	return reg
}

// parseShowIMPU reads ulscscf.showimpu's answer; an IMPU the S-CSCF does
// not hold answers nothing.
func parseShowIMPU(raw json.RawMessage) (*Registration, bool) {
	t := strings.TrimSpace(string(raw))
	if t == "" || t == "null" || t == "{}" || t == "[]" {
		return nil, false
	}
	var v struct {
		IMPU     string `json:"impu"`
		State    string `json:"state"`
		Contacts map[string]struct {
			Expires int64  `json:"expires"`
			Client  string `json:"client"`
		} `json:"contacts"`
	}
	if strings.HasPrefix(t, "[") {
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
			return nil, false
		}
		raw = list[0]
	}
	if json.Unmarshal(raw, &v) != nil || v.IMPU == "" {
		return nil, false
	}
	r := &Registration{IMPU: v.IMPU, State: regState(v.State), Contacts: []RegisterContact{}}
	for c, d := range v.Contacts {
		r.Contacts = append(r.Contacts, RegisterContact{Contact: c, ExpiresIn: d.Expires, Client: d.Client})
	}
	sort.Slice(r.Contacts, func(i, j int) bool { return r.Contacts[i].Contact < r.Contacts[j].Contact })
	return r, true
}

// regState maps ims_usrloc_scscf's IMPU states (get_impu_regstate_as_string).
func regState(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "registered":
		return "registered"
	case "unregistered":
		return "unregistered"
	default:
		return "not_registered"
	}
}
