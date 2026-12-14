package engine

import (
	"strings"

	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
)

// Voicemail (ADR-0033): unanswered calls to a subscriber whose mailbox is
// on go to the voicemail instance (sip:<mailbox>@<Host>), and the pilot
// number reaches the caller's own mailbox. The TAS sends calls to that
// host straight to the voicemail Asterisk, never back to the S-CSCF, so
// the mailbox is always the one the engine chose for the served user.

// Voicemail is the network-wide voicemail configuration.
type Voicemail struct {
	Enabled bool
	// Host is the voicemail domain (vm.<domain>): the TAS sends requests
	// for it to the voicemail instance.
	Host string
	// Pilot is the number subscribers dial to listen to their messages
	// (digits, or a star code).
	Pilot string
	// OwnNumber: calling your own number from your own phone reaches your
	// mailbox too.
	OwnNumber bool
}

// Mailbox is the served user's voicemail box.
type Mailbox struct {
	// Box is the mailbox number (the MSISDN's digits); "" when the
	// subscriber has no mailbox.
	Box     string
	Enabled bool
	// Which unanswered calls go to voicemail.
	Busy, NoAnswer, Unreach bool
}

// Voicemail modes of a retrieval decision.
const (
	VMMain  = "main"  // the caller's own mailbox, no PIN
	VMLogin = "login" // the caller enters a mailbox number and PIN
)

func (m Mailbox) on() bool { return m.Enabled && m.Box != "" }

// vmURI is the deposit URI of a mailbox.
func vmURI(cfg Config, box string) string { return "sip:" + box + "@" + cfg.Voicemail.Host }

// IsVoicemailURI says whether a URI is on the voicemail host.
func IsVoicemailURI(cfg Config, u string) bool {
	if !cfg.Voicemail.Enabled || cfg.Voicemail.Host == "" {
		return false
	}
	_, _, rest, ok := splitDialled(u)
	if !ok {
		return false
	}
	host := strings.TrimPrefix(rest, "@")
	if i := strings.IndexAny(host, ";:?>"); i >= 0 {
		host = host[:i]
	}
	return strings.EqualFold(host, cfg.Voicemail.Host)
}

// voicemailAccess answers a call to the pilot number (or, when allowed, to
// the caller's own number) on the originating leg.
func voicemailAccess(cfg Config, req Request, sub Subscriber, known bool, d Decision) (Decision, bool) {
	vc := cfg.Voicemail
	if !vc.Enabled || vc.Host == "" {
		return d, false
	}
	// A call this TAS diverted is not dialled by the caller.
	if strings.Contains(req.History, "cause=") {
		return d, false
	}
	_, user, _, ok := splitDialled(req.RURI)
	if !ok {
		return d, false
	}
	if i := strings.IndexByte(user, ';'); i >= 0 {
		user = user[:i]
	}
	own := known && sub.Mailbox.on()
	pilot := vc.Pilot != "" && strings.TrimSuffix(user, "#") == vc.Pilot
	self := vc.OwnNumber && own && sameIdentity(user, sub.MSISDN)
	if !pilot && !self {
		return d, false
	}
	d.Action, d.Service = "voicemail", "VM"
	if own {
		d.VMMode, d.VMBox = VMMain, sub.Mailbox.Box
	} else {
		d.VMMode = VMLogin
	}
	return d, true
}

// voicemailDivert sends a call to an unregistered (not reachable)
// subscriber straight to voicemail.
func voicemailDivert(cfg Config, sub Subscriber, d Decision, hist []hiEntry, served string) Decision {
	if !cfg.Voicemail.Enabled || !sub.Mailbox.on() || !sub.Mailbox.Unreach {
		return d
	}
	return voicemailNow(cfg, sub.Mailbox.Box, d, hist, served, 503)
}

// voicemailNow diverts the call to a mailbox at once, with the History-Info
// (and Diversion) cause given.
func voicemailNow(cfg Config, box string, d Decision, hist []hiEntry, served string, cause int) Decision {
	t := vmURI(cfg, box)
	d.Action, d.Service = "divert", "VM"
	d.Target = t
	d.History = historyWith(hist, served, t, cause)
	if cfg.DiversionHeader {
		d.Diversion = diversionHeader(served, cause, diversions(hist)+1)
	}
	return d
}

// voicemailEvents fills the busy, no-answer and not-reachable targets the
// subscriber's own forwarding left empty.
func voicemailEvents(cfg Config, sub Subscriber, d Decision, hist []hiEntry, served string) Decision {
	m := sub.Mailbox
	if !cfg.Voicemail.Enabled || !m.on() {
		return d
	}
	t := vmURI(cfg, m.Box)
	set := func(target, hi, div *string, on bool, cause int) bool {
		if !on || *target != "" {
			return false
		}
		*target, *hi = t, historyWith(hist, served, t, cause)
		if cfg.DiversionHeader {
			*div = diversionHeader(served, cause, diversions(hist)+1)
		}
		return true
	}
	any := set(&d.Busy, &d.BusyHI, &d.BusyDiv, m.Busy, 486)
	if set(&d.NoAnswer, &d.NoAnswerHI, &d.NoAnswerDiv, m.NoAnswer, 408) {
		any = true
		if d.Timer == 0 {
			d.Timer = noReplyTimer(cfg, sub)
		}
	}
	if set(&d.Unreach, &d.UnreachHI, &d.UnreachDiv, m.Unreach, 503) {
		any = true
	}
	if any && d.Service == "" {
		d.Service = "VM"
	}
	return d
}

// vmTarget: a forward to the voicemail number (phones set one when the
// subscriber picks "forward to voicemail") or to the voicemail host is a
// forward to the subscriber's own mailbox, never another one; with no
// mailbox it is not used. hit says the target was one of those.
func vmTarget(cfg Config, t string, sub Subscriber) (uri string, ok, hit bool) {
	vc := cfg.Voicemail
	if !vc.Enabled || vc.Host == "" {
		return "", false, false
	}
	hit = IsVoicemailURI(cfg, t)
	if !hit && vc.Pilot != "" {
		user := simservs.TargetNumber(t)
		if user == "" {
			if _, u, _, okU := splitDialled(t); okU {
				user = u
			} else {
				user = t
			}
		}
		if i := strings.IndexByte(user, ';'); i >= 0 {
			user = user[:i]
		}
		hit = strings.TrimSuffix(user, "#") == vc.Pilot
	}
	if !hit {
		return "", false, false
	}
	if !sub.Mailbox.on() {
		return "", false, true
	}
	return vmURI(cfg, sub.Mailbox.Box), true, true
}

// noReplyTimer is the subscriber's no-reply time, else the network's.
func noReplyTimer(cfg Config, sub Subscriber) int {
	t := sub.Doc.CDIV.NoReplyTimer
	if t == 0 {
		t = cfg.DefaultNoReplyTimer
	}
	if t < 5 || t > 180 {
		t = 20
	}
	return t
}
