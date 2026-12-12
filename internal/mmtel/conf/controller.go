package conf

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Config is the focus's behaviour.
type Config struct {
	// Domain is the IMS home domain; FocusHost the conference URIs' host
	// (conf.<domain>).
	Domain, FocusHost string
	// Endpoint is the focus's PJSIP endpoint towards the TAS.
	Endpoint        string
	MaxParticipants int
	// KeepWithoutCreator keeps a conference after its creator leaves while
	// two others remain; otherwise it ends for everyone.
	KeepWithoutCreator bool
	JoinTones          bool
	// DialTimeout is how long a participant's phone may ring, seconds.
	DialTimeout int
}

// Participant states (RFC 4575 endpoint status).
const (
	StateDialing   = "dialing-out"
	StateAlerting  = "alerting"
	StateConnected = "connected"
	StateOnHold    = "on-hold"
)

// Leg is one participant's call with the focus.
type Leg struct {
	Channel string
	URI     string
	Name    string
	State   string
	Creator bool
	Joined  time.Time
	// member: answered and in the bridge; dialled: the focus called it.
	member, dialled bool
	// A dial-out: who asked (a channel, for ARI transfer progress) and
	// what to tell an out-of-dialog REFER's subscription when it settles.
	referrer string
	done     func(code int)
	seq      int
}

// Room is one conference.
type Room struct {
	ID      string
	URI     string
	Created time.Time
	Version int
	legs    map[string]*Leg
	creator string
	ended   bool
	seq     int
}

// Info is a conference's state for the event package.
type Info struct {
	URI     string
	Max     int
	Active  bool
	Version int
	Users   []Leg
}

// Stats are the focus's numbers for metrics and status.
type Stats struct {
	Up           bool
	Conferences  int
	Participants int
}

// Controller runs the conferences: ARI events in, bridge and call
// commands out.
type Controller struct {
	cfg   Config
	ari   *ARI
	calls *Calls
	log   *slog.Logger
	// Count is called for counters: name plus label pairs.
	Count func(name string, labels ...string)
	// Changed is called (outside the lock) after a conference's
	// participants change or it ends.
	Changed func(room string)

	mu     sync.Mutex
	rooms  map[string]*Room
	legs   map[string]*Leg // by channel
	roomOf map[string]string
	up     atomic.Bool
}

// NewController builds a controller.
func NewController(cfg Config, ari *ARI, calls *Calls, log *slog.Logger) *Controller {
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 60
	}
	if cfg.MaxParticipants <= 0 {
		cfg.MaxParticipants = 6
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Controller{cfg: cfg, ari: ari, calls: calls, log: log,
		rooms: map[string]*Room{}, legs: map[string]*Leg{}, roomOf: map[string]string{}}
}

func (c *Controller) count(name string, labels ...string) {
	if c.Count != nil {
		c.Count(name, labels...)
	}
}

func (c *Controller) changed(room string) {
	if c.Changed != nil && room != "" {
		c.Changed(room)
	}
}

// Run keeps the ARI event connection up until ctx ends.
func (c *Controller) Run(ctx context.Context) {
	backoff := time.Second
	logged := false
	for ctx.Err() == nil {
		err := c.ari.Events(ctx, func() {
			c.up.Store(true)
			backoff, logged = time.Second, false
			c.log.Info("conference focus connected (ARI)")
			c.resync(ctx)
		}, func(ev Event) {
			if c.log.Enabled(ctx, slog.LevelDebug) {
				ch := ""
				if ev.Channel != nil {
					ch = ev.Channel.ID
				}
				c.log.Debug("conference: ARI event", "type", ev.Type, "channel", ch, "args", ev.Args)
			}
			c.Handle(ctx, ev)
		})
		if ctx.Err() != nil {
			c.up.Store(false)
			return
		}
		if c.up.Swap(false) {
			c.log.Warn("conference focus disconnected (ARI)", "err", err)
		} else if !logged {
			// Once per outage: the focus may still be starting.
			c.log.Warn("conference focus unreachable (ARI); retrying", "err", err)
			logged = true
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 10*time.Second {
			backoff *= 2
		}
	}
}

// Up says whether ARI is connected.
func (c *Controller) Up() bool { return c.up.Load() }

// resync rebuilds the conferences from the focus's bridges after a
// (re)connect: easyims-mmtel may have restarted while calls went on.
func (c *Controller) resync(ctx context.Context) {
	bridges, err := c.ari.Bridges(ctx)
	if err != nil {
		c.log.Warn("conference: listing the focus's bridges", "err", err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, b := range bridges {
		if !strings.HasPrefix(b.ID, "conf-") || c.rooms[b.ID] != nil {
			continue
		}
		r := c.newRoom(b.ID)
		for i, ch := range b.Channels {
			l := &Leg{Channel: ch, State: StateConnected, member: true, Joined: time.Now(), Creator: i == 0}
			if info, err := c.ari.Channel(ctx, ch); err == nil {
				l.URI, l.Name = c.identity(info.Caller)
			}
			c.addLeg(r, l)
			if l.Creator {
				r.creator = ch
			}
		}
	}
}

func (c *Controller) newRoom(id string) *Room {
	r := &Room{ID: id, URI: "sip:" + id + "@" + c.cfg.FocusHost, Created: time.Now(), legs: map[string]*Leg{}}
	c.rooms[id] = r
	return r
}

func (c *Controller) addLeg(r *Room, l *Leg) {
	r.seq++
	l.seq = r.seq
	r.legs[l.Channel] = l
	c.legs[l.Channel] = l
	c.roomOf[l.Channel] = r.ID
	r.Version++
}

// identity makes a participant URI from a channel's caller ID (the
// P-Asserted-Identity the TAS passed on).
func (c *Controller) identity(cid CallerID) (string, string) {
	n := strings.TrimSpace(cid.Number)
	if n == "" {
		return "", cid.Name
	}
	if Number(n) != "" {
		return "sip:" + n + "@" + c.cfg.Domain + ";user=phone", cid.Name
	}
	if strings.Contains(n, "@") {
		return "sip:" + strings.TrimPrefix(n, "sip:"), cid.Name
	}
	return "sip:" + n + "@" + c.cfg.Domain, cid.Name
}

// members counts the legs answered or being dialled.
func (r *Room) size() int { return len(r.legs) }

func (r *Room) answered() int {
	n := 0
	for _, l := range r.legs {
		if l.member {
			n++
		}
	}
	return n
}

// Handle applies one ARI event.
func (c *Controller) Handle(ctx context.Context, ev Event) {
	switch ev.Type {
	case "StasisStart":
		c.onStart(ctx, ev)
	case "ChannelStateChange":
		if ev.Channel != nil && ev.Channel.State == "Ringing" {
			c.setState(ev.Channel.ID, StateAlerting, false)
		}
	case "ChannelHold":
		if ev.Channel != nil {
			c.setState(ev.Channel.ID, StateOnHold, true)
		}
	case "ChannelUnhold":
		if ev.Channel != nil {
			c.setState(ev.Channel.ID, StateConnected, true)
		}
	case "ChannelTransfer":
		c.onTransfer(ctx, ev)
	case "StasisEnd", "ChannelDestroyed":
		if ev.Channel != nil {
			c.onGone(ctx, ev.Channel.ID, ev.Cause)
		}
	}
}

func (c *Controller) setState(ch, st string, memberOnly bool) {
	c.mu.Lock()
	l := c.legs[ch]
	if l == nil || (memberOnly && !l.member) || l.State == st {
		c.mu.Unlock()
		return
	}
	l.State = st
	room := c.roomOf[ch]
	if r := c.rooms[room]; r != nil {
		r.Version++
	}
	c.mu.Unlock()
	c.changed(room)
}

// onStart: a call entered the application. Args: the conference, then
// "create" (from the TAS's factory route), "participant" (a dial-out) or
// nothing (someone dialling a conference URI).
func (c *Controller) onStart(ctx context.Context, ev Event) {
	ch := ev.Channel
	if ch == nil || len(ev.Args) == 0 {
		return
	}
	room := ev.Args[0]
	kind := ""
	if len(ev.Args) > 1 {
		kind = ev.Args[1]
	}
	if !strings.HasPrefix(room, "conf-") {
		_ = c.ari.Hangup(ctx, ch.ID, "unallocated")
		return
	}
	if kind == "participant" {
		c.answered(ctx, room, ch.ID)
		return
	}
	uri, name := c.identity(ch.Caller)
	c.mu.Lock()
	r := c.rooms[room]
	create := false
	switch {
	case r == nil && kind == "create":
		r = c.newRoom(room)
		create = true
	case r == nil:
		c.mu.Unlock()
		c.log.Info("conference: call to a conference that does not exist", "conference", room, "from", uri)
		c.count("easyims_mmtel_conference_joins_total", "result", "unknown")
		_ = c.ari.Hangup(ctx, ch.ID, "unallocated")
		return
	case r.ended || r.size() >= c.cfg.MaxParticipants:
		c.mu.Unlock()
		c.count("easyims_mmtel_conference_joins_total", "result", "full")
		_ = c.ari.Hangup(ctx, ch.ID, "busy")
		return
	}
	l := &Leg{Channel: ch.ID, URI: uri, Name: name, State: StateConnected, Creator: create, Joined: time.Now(), member: true}
	c.addLeg(r, l)
	if create {
		r.creator = ch.ID
	}
	c.mu.Unlock()

	if create {
		if err := c.ari.CreateBridge(ctx, room); err != nil {
			c.log.Error("conference: creating the bridge", "conference", room, "err", err)
			c.drop(ctx, room, ch.ID)
			_ = c.ari.Hangup(ctx, ch.ID, "congestion")
			return
		}
		c.count("easyims_mmtel_conferences_created_total")
		c.log.Info("conference created", "conference", room, "creator", uri)
	} else {
		c.count("easyims_mmtel_conference_joins_total", "result", "joined")
		c.log.Info("conference: joined", "conference", room, "who", uri)
	}
	if err := c.ari.Answer(ctx, ch.ID); err != nil {
		c.log.Warn("conference: answering", "conference", room, "err", err)
	}
	if err := c.ari.AddChannel(ctx, room, ch.ID); err != nil {
		c.log.Error("conference: adding to the bridge", "conference", room, "err", err)
	}
	if !create {
		c.tone(ctx, room)
	}
	c.changed(room)
}

// answered: a participant the focus dialled answered.
func (c *Controller) answered(ctx context.Context, room, ch string) {
	c.mu.Lock()
	l := c.legs[ch]
	r := c.rooms[room]
	if l == nil || r == nil || r.ended {
		c.mu.Unlock()
		_ = c.ari.Hangup(ctx, ch, "normal")
		return
	}
	l.member, l.State, l.Joined = true, StateConnected, time.Now()
	r.Version++
	referrer, done := l.referrer, l.done
	l.done = nil
	c.mu.Unlock()
	if err := c.ari.AddChannel(ctx, room, ch); err != nil {
		c.log.Error("conference: adding a participant to the bridge", "conference", room, "err", err)
	}
	c.count("easyims_mmtel_conference_invites_total", "result", "answered")
	c.log.Info("conference: participant joined", "conference", room, "who", l.URI)
	if referrer != "" {
		if err := c.ari.TransferProgress(ctx, referrer, "channel_answered"); err != nil && !IsNotFound(err) {
			c.log.Debug("conference: transfer progress", "err", err)
		}
	}
	if done != nil {
		done(200)
	}
	c.tone(ctx, room)
	c.changed(room)
}

func (c *Controller) tone(ctx context.Context, room string) {
	if c.cfg.JoinTones {
		_ = c.ari.Play(ctx, room, "sound:beep")
	}
}

// onGone: a call left (hung up, or the dial-out failed).
func (c *Controller) onGone(ctx context.Context, ch string, cause int) {
	c.mu.Lock()
	l := c.legs[ch]
	room := c.roomOf[ch]
	r := c.rooms[room]
	if l == nil || r == nil {
		c.mu.Unlock()
		return
	}
	delete(c.legs, ch)
	delete(c.roomOf, ch)
	delete(r.legs, ch)
	r.Version++
	wasMember := l.member
	referrer, done := l.referrer, l.done
	end := false
	if !r.ended {
		creatorIn := r.legs[r.creator] != nil
		switch {
		case len(r.legs) == 0:
			end = true
		case l.Creator && !c.cfg.KeepWithoutCreator:
			end = true
		case !creatorIn && r.answered() < 2 && r.answered() == len(r.legs):
			// Without its creator a conference needs two people.
			end = true
		}
	}
	c.mu.Unlock()

	if !wasMember {
		// A dial-out that never answered.
		state, code, result := "channel_unavailable", 480, "unavailable"
		switch cause {
		case 17:
			state, code, result = "channel_declined", 486, "busy"
		case 21:
			state, code, result = "channel_declined", 603, "declined"
		case 18, 19:
			state, code, result = "channel_unavailable", 408, "no_answer"
		}
		c.count("easyims_mmtel_conference_invites_total", "result", result)
		c.log.Info("conference: participant did not join", "conference", room, "who", l.URI, "cause", cause)
		if referrer != "" {
			c.progress(ctx, referrer, state)
		}
		if done != nil {
			done(code)
		}
	} else {
		c.log.Info("conference: left", "conference", room, "who", l.URI)
		if !end {
			c.tone(ctx, room)
		}
	}
	if end {
		c.end(ctx, room)
		return
	}
	c.changed(room)
}

// end closes a conference: everyone still in it is hung up.
func (c *Controller) end(ctx context.Context, room string) {
	c.mu.Lock()
	r := c.rooms[room]
	if r == nil || r.ended {
		c.mu.Unlock()
		return
	}
	r.ended = true
	var chans []string
	for ch := range r.legs {
		chans = append(chans, ch)
	}
	delete(c.rooms, room)
	for _, ch := range chans {
		delete(c.legs, ch)
		delete(c.roomOf, ch)
	}
	c.mu.Unlock()
	for _, ch := range chans {
		_ = c.ari.Hangup(ctx, ch, "normal")
	}
	if err := c.ari.DestroyBridge(ctx, room); err != nil {
		c.log.Warn("conference: removing the bridge", "conference", room, "err", err)
	}
	c.log.Info("conference ended", "conference", room)
	c.changed(room)
}

// drop forgets one leg without touching the call.
func (c *Controller) drop(ctx context.Context, room, ch string) {
	c.mu.Lock()
	if r := c.rooms[room]; r != nil {
		delete(r.legs, ch)
		if len(r.legs) == 0 {
			delete(c.rooms, room)
		}
	}
	delete(c.legs, ch)
	delete(c.roomOf, ch)
	c.mu.Unlock()
}

// onTransfer: a phone in a conference sent REFER on its conference call
// (TS 24.147 §5.3.1.5.3): invite the Refer-To party, taking over the call
// Replaces names, or remove a participant.
func (c *Controller) onTransfer(ctx context.Context, ev Event) {
	// Asterisk repeats the event, with a state, for every progress report
	// this controller makes; only the first (no state) is the REFER.
	if ev.State != "" {
		return
	}
	if ev.ReferredBy == nil || ev.ReferredBy.SourceChannel == nil || ev.ReferTo == nil {
		c.log.Warn("conference: transfer event without a transferer or target")
		return
	}
	src := ev.ReferredBy.SourceChannel.ID
	d := ev.ReferTo.RequestedDestination
	c.mu.Lock()
	l := c.legs[src]
	room := c.roomOf[src]
	me := ""
	if l != nil {
		me = l.URI
	}
	c.mu.Unlock()
	if l == nil || room == "" {
		c.log.Info("conference: REFER from a channel in no conference; declined", "channel", src)
		c.progress(ctx, src, "channel_declined")
		return
	}
	replaces := ""
	if d.ProtocolID != "" {
		var to, from string
		for _, p := range d.Params {
			switch strings.ToLower(p.Name) {
			case "to", "to-tag":
				to = p.Value
			case "from", "from-tag":
				from = p.Value
			}
		}
		replaces = d.ProtocolID
		if to != "" {
			replaces += ";to-tag=" + to
		}
		if from != "" {
			replaces += ";from-tag=" + from
		}
	}
	target := c.calls.Peer(d.ProtocolID, me)
	if target == "" {
		target = d.Destination
	}
	// No Replaces and the target is in the conference already: the phone
	// is removing them (Refer-To with method=BYE carries no Replaces; ARI
	// does not pass the method on).
	if replaces == "" && c.Remove(ctx, room, target) {
		c.progress(ctx, src, "channel_answered")
		return
	}
	if err := c.Invite(ctx, room, src, me, target, replaces, nil); err != nil {
		c.log.Info("conference: invitation refused", "conference", room, "target", target, "err", err)
		c.progress(ctx, src, "channel_declined")
	}
}

// progress reports a transfer's outcome to the transferer (a NOTIFY with
// a sipfrag Asterisk sends).
func (c *Controller) progress(ctx context.Context, ch, state string) {
	if err := c.ari.TransferProgress(ctx, ch, state); err != nil && !IsNotFound(err) {
		c.log.Warn("conference: reporting transfer progress", "channel", ch, "state", state, "err", err)
	}
}

// ErrFull and the others are invitation refusals.
var (
	ErrNoConference = fmt.Errorf("no such conference")
	ErrFull         = fmt.Errorf("the conference is full")
	ErrBadTarget    = fmt.Errorf("the target is not a SIP or tel URI or number")
)

// Invite dials target into the conference. referrer is the channel that
// asked (for ARI transfer progress), referredBy its identity, replaces the
// Replaces header value; done, when set, gets the final status (200 when
// the participant answered).
func (c *Controller) Invite(ctx context.Context, room, referrer, referredBy, target, replaces string, done func(int)) error {
	uri := c.dialURI(target)
	if uri == "" {
		c.count("easyims_mmtel_conference_invites_total", "result", "bad_target")
		return ErrBadTarget
	}
	id := newID("conf-leg-")
	c.mu.Lock()
	r := c.rooms[room]
	switch {
	case r == nil || r.ended:
		c.mu.Unlock()
		return ErrNoConference
	case r.size() >= c.cfg.MaxParticipants:
		c.mu.Unlock()
		c.count("easyims_mmtel_conference_invites_total", "result", "full")
		return ErrFull
	}
	l := &Leg{Channel: id, URI: uri, State: StateDialing, referrer: referrer, done: done, dialled: true}
	c.addLeg(r, l)
	c.mu.Unlock()
	c.changed(room)

	vars := map[string]string{"PJSIP_TRANSFER_HANDLING()": "ari-only"}
	if replaces != "" {
		vars["PJSIP_HEADER(add,Replaces)"] = replaces
	}
	if referredBy != "" {
		vars["PJSIP_HEADER(add,Referred-By)"] = "<" + referredBy + ">"
	}
	o := Originate{ID: id, Endpoint: "PJSIP/" + c.cfg.Endpoint + "/" + uri, CallerID: `"Conference" <` + room + `>`,
		Timeout: c.cfg.DialTimeout, AppArgs: room + ",participant", Variables: vars}
	c.log.Info("conference: inviting", "conference", room, "target", uri, "replaces", replaces != "")
	if err := c.ari.Originate(ctx, o); err != nil {
		c.drop(ctx, room, id)
		c.changed(room)
		c.count("easyims_mmtel_conference_invites_total", "result", "error")
		return err
	}
	return nil
}

// Remove hangs up the participant with identity target; false when no
// participant has it.
func (c *Controller) Remove(ctx context.Context, room, target string) bool {
	if target == "" {
		return false
	}
	c.mu.Lock()
	var ch string
	if r := c.rooms[room]; r != nil {
		for id, l := range r.legs {
			if !l.Creator && l.URI != "" && SameParty(l.URI, target) {
				ch = id
				break
			}
		}
	}
	c.mu.Unlock()
	if ch == "" {
		return false
	}
	c.log.Info("conference: removing a participant", "conference", room, "who", target)
	c.count("easyims_mmtel_conference_removals_total")
	_ = c.ari.Hangup(ctx, ch, "normal")
	return true
}

// dialURI turns a Refer-To target or remembered identity into the
// Request-URI the focus dials: numbers become sip:<n>@<domain>;user=phone
// (the S-CSCF normalises them and routes on-net or to the PSTN); SIP URIs
// lose their headers and URI parameters other than user=phone.
func (c *Controller) dialURI(t string) string {
	t = strings.TrimSpace(firstURI(t))
	if t == "" {
		return ""
	}
	if n := Number(t); n != "" {
		return "sip:" + n + "@" + c.cfg.Domain + ";user=phone"
	}
	low := strings.ToLower(t)
	if !strings.HasPrefix(low, "sip:") && !strings.HasPrefix(low, "sips:") {
		if strings.ContainsAny(t, ":@<>;?, ") {
			return ""
		}
		return "sip:" + t + "@" + c.cfg.Domain
	}
	rest := t[strings.IndexByte(t, ':')+1:]
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		rest = rest[:i]
	}
	host, params, _ := strings.Cut(rest, ";")
	if !strings.Contains(host, "@") || strings.ContainsAny(host, "<>, ") {
		return ""
	}
	if u, err := url.PathUnescape(host); err == nil && !strings.ContainsAny(u, "<>, ") {
		host = u
	}
	if strings.Count(host, "@") != 1 {
		return ""
	}
	out := "sip:" + host
	for _, p := range strings.Split(params, ";") {
		if strings.EqualFold(p, "user=phone") {
			out += ";user=phone"
		}
	}
	return out
}

// Info is a conference's state for its NOTIFYs; false when it does not
// exist (it ended).
func (c *Controller) Info(room string) (Info, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.rooms[room]
	if r == nil || r.ended {
		return Info{URI: "sip:" + room + "@" + c.cfg.FocusHost, Max: c.cfg.MaxParticipants}, false
	}
	out := Info{URI: r.URI, Max: c.cfg.MaxParticipants, Active: true, Version: r.Version}
	legs := make([]*Leg, 0, len(r.legs))
	for _, l := range r.legs {
		legs = append(legs, l)
	}
	sort.Slice(legs, func(i, j int) bool { return legs[i].seq < legs[j].seq })
	for _, l := range legs {
		out.Users = append(out.Users, *l)
	}
	return out, true
}

// Exists says whether a conference is running.
func (c *Controller) Exists(room string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.rooms[room]
	return r != nil && !r.ended
}

// Stats counts conferences and participants.
func (c *Controller) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := Stats{Up: c.up.Load(), Conferences: len(c.rooms)}
	for _, r := range c.rooms {
		st.Participants += r.answered()
	}
	return st
}

func newID(prefix string) string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}
