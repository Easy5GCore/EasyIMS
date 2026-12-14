package tracing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/sms"
	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

// ErrNotFound is returned for unknown dialogs and messages.
var ErrNotFound = errors.New("not found")

// Interface is a host interface that can be captured on.
type Interface struct {
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
	Loopback  bool     `json:"loopback"`
	Suggested bool     `json:"suggested" doc:"Carries an IMS address from the site"`
}

// Status is everything the trace page header shows.
type Status struct {
	Session    Session                 `json:"session"`
	Roles      []RoleStatus            `json:"roles"`
	Collector  CollectorStatus         `json:"collector"`
	Captures   []agentapi.CaptureInfo  `json:"captures" doc:"Packet captures held by the agent, newest first"`
	Messages   int64                   `json:"messages"`
	Dialogs    int64                   `json:"dialogs"`
	Oldest     *time.Time              `json:"oldest,omitempty" required:"false"`
	Settings   Settings                `json:"settings"`
	Interfaces []Interface             `json:"interfaces"`
	Ports      []agentapi.CapturePorts `json:"ports" doc:"SIP and Diameter ports of the site (what a capture records)"`
	AgentError string                  `json:"agent_error,omitempty" required:"false"`
}

// Status reports the session, sources and store.
func (s *Service) Status(ctx context.Context) (*Status, error) {
	st := &Status{Session: s.session(), Roles: []RoleStatus{}, Captures: []agentapi.CaptureInfo{}, Interfaces: []Interface{}}
	if st.Session.Sources == nil {
		st.Session.Sources = []string{}
	}
	if st.Session.Roles == nil {
		st.Session.Roles = []string{}
	}
	if st.Session.Interfaces == nil {
		st.Session.Interfaces = []string{}
	}
	pstnOn := false
	if t := s.cachedTopology(ctx); t != nil {
		pstnOn = t.pstn
	}
	s.mu.Lock()
	for _, r := range allRoles {
		if r == rolePSTN && !pstnOn {
			continue // no gateway to trace
		}
		rs, ok := s.roles[r]
		if !ok {
			rs = RoleStatus{Role: r, Label: nodeRoles[r]}
		}
		st.Roles = append(st.Roles, rs)
	}
	st.Collector = CollectorStatus{Address: CollectorAddr.String(), Listening: s.listening, Error: s.listenErr}
	s.mu.Unlock()
	st.Collector.Received, st.Collector.Invalid, st.Collector.Ignored = s.received.Load(), s.invalid.Load(), s.ignored.Load()
	st.Collector.Duplicates, st.Collector.Dropped, st.Collector.Stored = s.duplicates.Load(), s.dropped.Load(), s.stored.Load()

	var oldest sql.NullTime
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), MIN(ts) FROM trace_messages`).Scan(&st.Messages, &oldest); err != nil {
		return nil, err
	}
	if oldest.Valid {
		st.Oldest = &oldest.Time
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM trace_dialogs`).Scan(&st.Dialogs); err != nil {
		return nil, err
	}
	var err error
	if st.Settings, err = s.Settings(ctx); err != nil {
		return nil, err
	}
	t := s.cachedTopology(ctx)
	st.Ports = t.ports()
	if caps, err := s.agent.Captures(ctx); err == nil {
		st.Captures = caps
	} else {
		st.AgentError = err.Error()
	}
	if h, err := s.agent.Host(ctx); err == nil {
		siteIPs := map[netip.Addr]bool{}
		for ap := range t.byAddr {
			siteIPs[ap.Addr()] = true
		}
		for _, i := range h.Interfaces {
			in := Interface{Name: i.Name, Addresses: i.Addresses, Loopback: i.Loopback}
			if in.Addresses == nil {
				in.Addresses = []string{}
			}
			for _, a := range i.Addresses {
				if p, err := netip.ParsePrefix(a); err == nil {
					if siteIPs[p.Addr().Unmap()] {
						in.Suggested = true
					}
					if i.Loopback {
						for ip := range siteIPs {
							if ip.IsLoopback() {
								in.Suggested = true
							}
						}
					}
				}
			}
			st.Interfaces = append(st.Interfaces, in)
		}
	} else if st.AgentError == "" {
		st.AgentError = err.Error()
	}
	return st, nil
}

// --- dialogs -------------------------------------------------------------------

// Dialog is one row of the call list.
type Dialog struct {
	ID          uint64    `json:"id"`
	Key         string    `json:"key" doc:"Call-ID, or the Diameter Session-Id"`
	Kind        string    `json:"kind" enum:"call,registration,message,subscription,other,diameter"`
	Method      string    `json:"method"`
	FirstTS     time.Time `json:"first_ts"`
	LastTS      time.Time `json:"last_ts"`
	From        string    `json:"from"`
	To          string    `json:"to"`
	Src         string    `json:"src"`
	Dst         string    `json:"dst"`
	State       string    `json:"state"`
	FinalStatus int       `json:"final_status"`
	FinalReason string    `json:"final_reason"`
	Messages    int       `json:"messages"`
	Failed      bool      `json:"failed"`
	DurationMS  int64     `json:"duration_ms"`
	// Access is every access the dialog's parties are on, the originating
	// side's first; AccessMO and AccessMT split it by side (access.go).
	Access   []string `json:"access" enum:"lte,nr,wifi" doc:"Every access the dialog's UEs are on (lte VoLTE, nr VoNR, wifi VoWiFi: Wi-Fi or another non-3GPP access), the originating side's first, from their P-Access-Network-Info; empty when no UE in it said"`
	AccessMO []string `json:"access_mo" enum:"lte,nr,wifi" doc:"The originating (MO) side's access: the caller, the sender of the SMS, the registering or subscribing UE"`
	AccessMT []string `json:"access_mt" enum:"lte,nr,wifi" doc:"The terminating (MT) side's access: from its own P-Access-Network-Info, else from what its UE sent before (its REGISTER)"`
	// Video: a video stream was offered and accepted (an m=video line with
	// a port other than 0 in a request and in a response).
	Video bool `json:"video" doc:"The call carried video: a video stream was offered and accepted in the SDP. A video stream that was refused (port 0) leaves it false"`
}

// ListQuery filters the call list.
type ListQuery struct {
	Q        string
	Method   string
	Kind     string
	Status   string   // failed | incomplete | ok | a status code
	Access   []string // lte | nr | wifi: dialogs with any of them, on either side
	Since    time.Time
	BeforeID uint64
	Limit    int
}

const dialogCols = `id, dkey, kind, method, first_ts, last_ts, from_uri, to_uri, src_addr, dst_addr, state, final_status, final_reason, msg_count, failed,
	access_mo, access_mt, video`

func scanDialog(sc interface{ Scan(...any) error }) (*Dialog, error) {
	var d Dialog
	var mo, mt sql.NullString
	var video uint8
	if err := sc.Scan(&d.ID, &d.Key, &d.Kind, &d.Method, &d.FirstTS, &d.LastTS, &d.From, &d.To, &d.Src, &d.Dst,
		&d.State, &d.FinalStatus, &d.FinalReason, &d.Messages, &d.Failed, &mo, &mt, &video); err != nil {
		return nil, err
	}
	d.Video = video&videoOffered != 0 && video&videoAnswered != 0
	d.Key = strings.TrimPrefix(d.Key, "diam:")
	d.DurationMS = d.LastTS.Sub(d.FirstTS).Milliseconds()
	d.AccessMO, d.AccessMT = splitAccess(mo.String), splitAccess(mt.String)
	d.Access = unionAccess(d.AccessMO, d.AccessMT)
	return &d, nil
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// Dialogs lists dialogs, newest first.
func (s *Service) Dialogs(ctx context.Context, q ListQuery) ([]Dialog, error) {
	where := []string{"1=1"}
	var args []any
	for _, w := range strings.Fields(strings.ToLower(q.Q)) {
		where = append(where, "search LIKE ?")
		args = append(args, "%"+likeEscape(strings.TrimPrefix(w, "+"))+"%")
	}
	if m, ok := strings.CutPrefix(q.Method, "!"); ok && m != "" {
		where = append(where, "method <> ?")
		args = append(args, m)
	} else if q.Method != "" {
		where = append(where, "method = ?")
		args = append(args, q.Method)
	}
	if q.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, q.Kind)
	}
	switch q.Status {
	case "":
	case "failed":
		where = append(where, "failed")
	case "incomplete":
		where = append(where, "state IN ('trying','proceeding','ringing','challenged') AND last_ts < ?")
		args = append(args, time.Now().UTC().Add(-32*time.Second))
	case "ok":
		where = append(where, "state IN ('answered','registered','deregistered','ok','ended')")
	default:
		n, err := strconv.Atoi(q.Status)
		if err != nil {
			return nil, bad("unknown status filter %q", q.Status)
		}
		where = append(where, "final_status = ?")
		args = append(args, n)
	}
	if len(q.Access) > 0 {
		// Any of them, on either side: a call from Wi-Fi to NR is both.
		var alts []string
		var seen []string
		for _, v := range q.Access {
			for _, a := range strings.Split(v, ",") {
				a = strings.ToLower(strings.TrimSpace(a))
				if a == "" || slices.Contains(seen, a) {
					continue
				}
				if !slices.Contains(Accesses, a) {
					return nil, bad("unknown access %q: lte, nr or wifi", a)
				}
				seen = append(seen, a)
				alts = append(alts, "FIND_IN_SET(?, access_mo) > 0 OR FIND_IN_SET(?, access_mt) > 0")
				args = append(args, a, a)
			}
		}
		if len(alts) > 0 {
			where = append(where, "("+strings.Join(alts, " OR ")+")")
		}
	}
	if !q.Since.IsZero() {
		where = append(where, "last_ts >= ?")
		args = append(args, q.Since.UTC())
	}
	if q.BeforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, q.BeforeID)
	}
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+dialogCols+` FROM trace_dialogs WHERE `+strings.Join(where, " AND ")+
		` ORDER BY id DESC LIMIT `+strconv.Itoa(q.Limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Dialog{}
	for rows.Next() {
		d, err := scanDialog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// Dialog returns one dialog.
func (s *Service) Dialog(ctx context.Context, id uint64) (*Dialog, error) {
	d, err := scanDialog(s.db.QueryRowContext(ctx, `SELECT `+dialogCols+` FROM trace_dialogs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

// --- messages and the ladder ---------------------------------------------------

const msgCols = `id, dialog_id, ts, source, node, proto, transport, src_ip, src_port, dst_ip, dst_port, call_id, session_id,
	method, status, is_request, cseq, summary, identities, ue_ip`

func scanMsg(sc interface{ Scan(...any) error }, withPayload bool) (*msgRow, error) {
	var m msgRow
	var srcIP, dstIP, idents string
	var sp, dp int
	dest := []any{&m.ID, &m.DialogID, &m.TS, &m.Source, &m.Node, &m.Proto, &m.Transport, &srcIP, &sp, &dstIP, &dp,
		&m.CallID, &m.SessionID, &m.Method, &m.Status, &m.IsRequest, &m.CSeq, &m.Summary, &idents, &m.UEIP}
	if withPayload {
		dest = append(dest, &m.Payload)
	}
	if err := sc.Scan(dest...); err != nil {
		return nil, err
	}
	sa, _ := netip.ParseAddr(srcIP)
	da, _ := netip.ParseAddr(dstIP)
	m.Src, m.Dst = netip.AddrPortFrom(sa, uint16(sp)), netip.AddrPortFrom(da, uint16(dp))
	m.Idents = strings.Fields(idents)
	return &m, nil
}

func (s *Service) messages(ctx context.Context, q string, args ...any) ([]*msgRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+msgCols+`, payload FROM trace_messages WHERE `+q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*msgRow
	for rows.Next() {
		m, err := scanMsg(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

const maxFlowMessages = 2000

// related finds the Diameter messages that belong with a SIP dialog: same
// user identities or UE address (Rx Framed-IP), around the same time.
func (s *Service) related(ctx context.Context, d *Dialog, msgs []*msgRow) ([]*msgRow, error) {
	if d.Kind == "diameter" || len(msgs) == 0 {
		return nil, nil
	}
	var ids, ips []string
	for _, m := range msgs {
		for _, i := range m.Idents {
			if len(i) >= 3 && !slices.Contains(ids, i) && len(ids) < 10 {
				ids = append(ids, i)
			}
		}
		if m.UEIP != "" && !slices.Contains(ips, m.UEIP) && len(ips) < 5 {
			ips = append(ips, m.UEIP)
		}
	}
	if len(ids) == 0 && len(ips) == 0 {
		return nil, nil
	}
	from, to := d.FirstTS.Add(-3*time.Second), d.LastTS.Add(3*time.Second)
	var cond []string
	args := []any{from, to}
	for _, i := range ids {
		cond = append(cond, "identities LIKE ?")
		args = append(args, "% "+likeEscape(i)+" %")
	}
	for _, ip := range ips {
		cond = append(cond, "ue_ip = ?")
		args = append(args, ip)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT session_id FROM trace_messages
		WHERE proto = 'diameter' AND ts BETWEEN ? AND ? AND session_id <> '' AND (`+strings.Join(cond, " OR ")+`) LIMIT 50`, args...)
	if err != nil {
		return nil, err
	}
	var sessions []any
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			rows.Close()
			return nil, err
		}
		sessions = append(sessions, sid)
	}
	rows.Close()
	if len(sessions) == 0 {
		return nil, nil
	}
	q := `proto = 'diameter' AND ts BETWEEN ? AND ? AND session_id IN (?` + strings.Repeat(",?", len(sessions)-1) + `) ORDER BY ts, id LIMIT 500`
	return s.messages(ctx, q, append([]any{from.Add(-5 * time.Second), to.Add(5 * time.Second)}, sessions...)...)
}

// Participant is a ladder column.
type Participant struct {
	Key   string   `json:"key"`
	Label string   `json:"label"`
	Role  string   `json:"role" doc:"IMS function, empty if unknown"`
	Addrs []string `json:"addrs"`
	// Direction is MO for the party that originated the call or SMS and MT
	// for one it reached: a UE, the PSTN gateway or a carrier.
	Direction string `json:"direction,omitempty" required:"false" doc:"MO (originating) or MT (terminating) party of the call or SMS"`
	// Subscriber is who a UE is.
	Subscriber *SubscriberRef `json:"subscriber,omitempty" required:"false"`
	// Access is a UE's access in this dialog; AccessFrom says how it is
	// known.
	Access     []string `json:"access,omitempty" required:"false" enum:"lte,nr,wifi" doc:"A UE's access: lte (VoLTE), nr (VoNR) or wifi (VoWiFi), from P-Access-Network-Info"`
	AccessFrom string   `json:"access_from,omitempty" required:"false" enum:"dialog,earlier" doc:"dialog: this dialog's P-Access-Network-Info says it; earlier: the UE sent none here, so it is what the UE sent before (its REGISTER), as the P-CSCF remembers it"`
}

// FlowMessage is an arrow on the ladder.
type FlowMessage struct {
	ID        uint64    `json:"id"`
	TS        time.Time `json:"ts"`
	From      int       `json:"from" doc:"Index in participants"`
	To        int       `json:"to"`
	Label     string    `json:"label"`
	Proto     string    `json:"proto" enum:"sip,diameter,n5" doc:"n5: a request or answer between the P-CSCF and the PCF (the P-CSCF's through the SCP, the PCF's notifications directly), reported by the P-CSCF"`
	Method    string    `json:"method"`
	Status    int       `json:"status"`
	IsRequest bool      `json:"is_request"`
	Error     bool      `json:"error" doc:"A failure response or Diameter error"`
	Related   bool      `json:"related" doc:"Diameter related by identity, UE address and time"`
	Source    string    `json:"source"`
	Node      string    `json:"node"`
	Transport string    `json:"transport"`
	Src       string    `json:"src"`
	Dst       string    `json:"dst"`
}

// Flow is a dialog's ladder diagram.
type Flow struct {
	Dialog       Dialog        `json:"dialog"`
	Participants []Participant `json:"participants"`
	Messages     []FlowMessage `json:"messages"`
	Truncated    bool          `json:"truncated"`
}

// labeller resolves message endpoints to ladder columns.
type labeller struct {
	t       *topology
	learned map[netip.AddrPort]string
	parts   []Participant
	index   map[string]int
	firstUE string
}

func newLabeller(t *topology) *labeller {
	return &labeller{t: t, learned: map[netip.AddrPort]string{}, index: map[string]int{}}
}

func (l *labeller) roleOf(ap netip.AddrPort, proto string) string {
	// A Diameter client connects from an ephemeral port on an address it
	// may share (the S-CSCF's CCRs leave from the host address, the
	// P-CSCF's): its Origin-Host says which node it is.
	if proto == "diameter" && !l.t.exact(ap) {
		if r := l.learned[ap]; r != "" {
			return r
		}
	}
	if r := l.t.roleProto(ap, proto); r != "" {
		return r
	}
	return l.learned[ap]
}

// learn records what the messages themselves say about their endpoints:
// the reporting CSCF of a siptrace copy, and Diameter Origin-Host.
func (l *labeller) learn(msgs []*msgRow) {
	for _, m := range msgs {
		if m.Proto == "n5" {
			continue
		}
		if m.Proto == "diameter" {
			if dm, err := wire.ParseDiameter(m.Payload); err == nil {
				if r := l.t.hostRoleOf(dm.OriginHost); r != "" && !l.t.exact(m.Src) {
					l.learned[m.Src] = r
				}
				if r := l.t.hostRoleOf(dm.DestHost); r != "" && m.IsRequest && !l.t.exact(m.Dst) {
					l.learned[m.Dst] = r
				}
			}
			continue
		}
		nr := nodeRoles[m.Node]
		if nr == "" {
			continue
		}
		sr, dr := l.roleOf(m.Src, m.Proto), l.roleOf(m.Dst, m.Proto)
		switch {
		case sr == "" && dr != nr:
			l.learned[m.Src] = nr
		case dr == "" && sr != nr:
			l.learned[m.Dst] = nr
		}
	}
}

// column returns the participant index for an endpoint; peer is the role
// at the other end (an unknown SIP peer of the P-CSCF is a UE).
func (l *labeller) column(ap netip.AddrPort, peer, proto string) int {
	role := l.roleOf(ap, proto)
	key, label := role, role
	if role == "" {
		ip := ap.Addr().String()
		if n := l.t.carrierName(ap.Addr()); proto == "sip" && n != "" {
			role, key, label = RoleCarrier, "Carrier "+n, "Carrier "+n
		} else if proto == "sip" && peer == RolePSTN {
			// The far side of a SIP trunk.
			role, key, label = RoleCarrier, "Carrier "+ip, "Carrier "+ip
		} else if proto == "sip" && (peer == RolePCSCF || peer == "") {
			role, key, label = RoleUE, "UE "+ip, "UE "+ip
		} else {
			key, label = ip, ip
		}
	}
	i, ok := l.index[key]
	if !ok {
		i = len(l.parts)
		l.index[key] = i
		l.parts = append(l.parts, Participant{Key: key, Label: label, Role: role, Addrs: []string{}})
		if role == RoleUE && l.firstUE == "" {
			l.firstUE = key
		}
	}
	if a := ap.String(); !slices.Contains(l.parts[i].Addrs, a) && len(l.parts[i].Addrs) < 8 {
		l.parts[i].Addrs = append(l.parts[i].Addrs, a)
	}
	return i
}

// order sorts the columns: the first UE, then the IMS functions in a fixed
// order, other addresses, and other UEs (the far end of a call) last.
func (l *labeller) order() []int {
	rank := func(p Participant) int {
		switch {
		case p.Role == RoleUE && p.Key == l.firstUE:
			return 0
		case p.Role == RoleUE:
			return 100
		case p.Role == "":
			return 50
		}
		return 1 + slices.Index(columnOrder, p.Role)
	}
	idx := make([]int, len(l.parts))
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(a, b int) int { return rank(l.parts[a]) - rank(l.parts[b]) })
	return idx
}

func isError(m *msgRow) bool {
	if m.IsRequest {
		return false
	}
	if m.Proto == "diameter" {
		return m.Status != 0 && (m.Status < 2000 || m.Status >= 3000)
	}
	if m.Proto == "n5" {
		return n5Error(m)
	}
	return m.Status >= 300 && m.Status != 401 && m.Status != 407
}

func flowLabel(m *msgRow) string {
	if m.Proto == "n5" {
		return n5Label(m)
	}
	if m.Proto == "diameter" {
		if m.IsRequest {
			return m.Method
		}
		return m.Method + " " + strconv.Itoa(m.Status)
	}
	if m.IsRequest {
		return m.Method
	}
	return strings.TrimSpace(m.Summary)
}

// flowData loads a dialog with its messages and related Diameter.
func (s *Service) flowData(ctx context.Context, id uint64) (*Dialog, []*msgRow, bool, error) {
	d, err := s.Dialog(ctx, id)
	if err != nil {
		return nil, nil, false, err
	}
	msgs, err := s.messages(ctx, `dialog_id = ? ORDER BY ts, id LIMIT `+strconv.Itoa(maxFlowMessages+1), id)
	if err != nil {
		return nil, nil, false, err
	}
	truncated := len(msgs) > maxFlowMessages
	if truncated {
		msgs = msgs[:maxFlowMessages]
	}
	rel, err := s.related(ctx, d, msgs)
	if err != nil {
		return nil, nil, false, err
	}
	for _, m := range rel {
		m.dkey = "related"
	}
	all := append(msgs, rel...)
	slices.SortStableFunc(all, func(a, b *msgRow) int { return a.TS.Compare(b.TS) })
	return d, all, truncated, nil
}

// Flow returns a dialog's ladder.
func (s *Service) Flow(ctx context.Context, id uint64) (*Flow, error) {
	d, msgs, truncated, err := s.flowData(ctx, id)
	if err != nil {
		return nil, err
	}
	l := newLabeller(s.cachedTopology(ctx))
	l.learn(msgs)
	type arrow struct{ from, to int }
	arrows := make([]arrow, len(msgs))
	for i, m := range msgs {
		sr, dr := l.roleOf(m.Src, m.Proto), l.roleOf(m.Dst, m.Proto)
		arrows[i] = arrow{l.column(m.Src, dr, m.Proto), l.column(m.Dst, sr, m.Proto)}
	}
	order := l.order()
	pos := make([]int, len(order))
	f := &Flow{Dialog: *d, Participants: []Participant{}, Messages: []FlowMessage{}, Truncated: truncated}
	for newIdx, old := range order {
		pos[old] = newIdx
		f.Participants = append(f.Participants, l.parts[old])
	}
	s.annotate(ctx, f.Participants, msgs, func(i int) (int, int) { return pos[arrows[i].from], pos[arrows[i].to] })
	s.annotateAccess(d, f.Participants, msgs, l.t)
	for i, m := range msgs {
		f.Messages = append(f.Messages, FlowMessage{ID: m.ID, TS: m.TS, From: pos[arrows[i].from], To: pos[arrows[i].to],
			Label: flowLabel(m), Proto: m.Proto, Method: m.Method, Status: m.Status, IsRequest: m.IsRequest, Error: isError(m),
			Related: m.dkey == "related", Source: m.Source, Node: m.Node, Transport: m.Transport, Src: m.Src.String(), Dst: m.Dst.String()})
	}
	return f, nil
}

// Field is a decoded header or AVP shown next to the raw message.
type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// AVPRow is one AVP of the decoded Diameter tree (depth-first).
type AVPRow struct {
	Depth  int    `json:"depth"`
	Name   string `json:"name"`
	Code   uint32 `json:"code"`
	Vendor uint32 `json:"vendor"`
	Value  string `json:"value"`
	Masked bool   `json:"masked" doc:"Authentication material: never shown"`
}

// MessageDetail is a message's raw text and decoded fields.
type MessageDetail struct {
	ID        uint64    `json:"id"`
	DialogID  uint64    `json:"dialog_id"`
	TS        time.Time `json:"ts"`
	Source    string    `json:"source"`
	Node      string    `json:"node"`
	Proto     string    `json:"proto"`
	Transport string    `json:"transport"`
	Src       string    `json:"src"`
	Dst       string    `json:"dst"`
	SrcRole   string    `json:"src_role"`
	DstRole   string    `json:"dst_role"`
	Summary   string    `json:"summary"`
	Raw       string    `json:"raw" doc:"SIP text, the Diameter AVPs as text, or the N5 request or answer (HTTP/2 shown as text). Keys and vectors are masked"`
	Fields    []Field   `json:"fields"`
	AVPs      []AVPRow  `json:"avps"`
	Masked    bool      `json:"masked" doc:"Some authentication material was hidden"`
	// SMS is the decoded body of an SMS over IMS MESSAGE (RP and TP).
	// Traces never hold the message text: it is masked before storage.
	SMS *sms.SMSDecoded `json:"sms,omitempty" required:"false"`
}

// isSMSBody says whether a Content-Type is SMS over IP (TS 24.341).
func isSMSBody(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	return ct == "application/vnd.3gpp.sms" || strings.HasPrefix(ct, "application/vnd.3gpp.sms;")
}

// Message returns one message decoded.
func (s *Service) Message(ctx context.Context, id uint64) (*MessageDetail, error) {
	msgs, err := s.messages(ctx, `id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, ErrNotFound
	}
	m := msgs[0]
	l := newLabeller(s.cachedTopology(ctx))
	// Endpoints are named from what the whole dialog says about them (an
	// answer's destination is known from its request's Origin-Host).
	if dlg, err := s.messages(ctx, "dialog_id = ? ORDER BY ts, id LIMIT 200", m.DialogID); err == nil {
		l.learn(dlg)
	}
	l.learn(msgs)
	md := &MessageDetail{ID: m.ID, DialogID: m.DialogID, TS: m.TS, Source: m.Source, Node: m.Node, Proto: m.Proto,
		Transport: m.Transport, Src: m.Src.String(), Dst: m.Dst.String(), SrcRole: l.roleOf(m.Src, m.Proto), DstRole: l.roleOf(m.Dst, m.Proto),
		Summary: m.Summary, Fields: []Field{}, AVPs: []AVPRow{}}
	add := func(n, v string) {
		if strings.TrimSpace(v) != "" {
			md.Fields = append(md.Fields, Field{Name: n, Value: v})
		}
	}
	if m.Proto == "n5" {
		n5Detail(md, m.Payload)
		l.t.notePCFAddress(md)
		return md, nil
	}
	if m.Proto == "sip" {
		md.Raw = string(m.Payload)
		md.Masked = strings.Contains(md.Raw, `="****`) || strings.Contains(md.Raw, "=****")
		sm, err := wire.ParseSIP(m.Payload)
		if err != nil {
			return md, nil
		}
		if sm.Request {
			add("Method", sm.Method)
			add("Request-URI", sm.RequestURI)
		} else {
			add("Status", strconv.Itoa(sm.Status)+" "+sm.Reason)
		}
		add("Call-ID", sm.CallID())
		add("CSeq", sm.Header("CSeq"))
		add("From", sm.Header("From"))
		add("To", sm.Header("To"))
		for _, h := range []string{"P-Asserted-Identity", "P-Preferred-Identity", "Contact", "Route", "Record-Route", "Path",
			"Service-Route", "P-Visited-Network-ID", "P-Access-Network-Info", "Expires", "Security-Client", "Security-Verify",
			"Require", "Supported", "Reason", "Warning", "User-Agent", "Server"} {
			for _, v := range sm.HeaderValues(h) {
				add(h, v)
			}
		}
		for i, v := range sm.HeaderValues("Via") {
			add(fmt.Sprintf("Via %d", i+1), v)
		}
		for _, h := range []string{"Content-Type", "In-Reply-To", "Accept-Contact", "Request-Disposition"} {
			for _, v := range sm.HeaderValues(h) {
				add(h, v)
			}
		}
		if isSMSBody(sm.Header("Content-Type")) && len(sm.Body) > 0 {
			md.SMS = sms.Decode(sm.Body, false)
			// The body is binary: the raw view shows a note instead.
			if i := strings.Index(md.Raw, "\r\n\r\n"); i >= 0 {
				md.Raw = md.Raw[:i+4] + fmt.Sprintf("(binary SMS body, %d bytes: RP and TP decoded below; the message text is not stored in traces)\r\n", len(sm.Body))
			}
		}
		if sdp := wire.ParseSDP(sm.Body); sdp != nil {
			add("SDP connection", sdp.ConnIP)
			for _, md2 := range sdp.Media {
				v := fmt.Sprintf("%s %d %s %s %s", md2.Type, md2.Port, md2.Proto, strings.Join(md2.Codecs, ", "), md2.Direction)
				if len(md2.Preconditions) > 0 {
					v += " (preconditions: " + strings.Join(md2.Preconditions, "; ") + ")"
				}
				add("SDP media", v)
			}
		}
		return md, nil
	}
	dm, err := wire.ParseDiameter(m.Payload)
	if err != nil {
		md.Raw = "(undecodable Diameter message)"
		return md, nil
	}
	kind := "Answer"
	if dm.Request {
		kind = "Request"
	}
	add("Command", fmt.Sprintf("%s %s (%d)", dm.LongName, kind, dm.Command))
	add("Application", fmt.Sprintf("%s (%d)", dm.AppName, dm.App))
	add("Session-Id", dm.SessionID)
	add("Origin-Host", dm.OriginHost)
	add("Origin-Realm", dm.OriginRealm)
	add("Destination-Host", dm.DestHost)
	add("Destination-Realm", dm.DestRealm)
	if dm.ResultCode != 0 {
		add("Result-Code", fmt.Sprintf("%d %s", dm.ResultCode, wire.ResultCodeName(dm.ResultCode)))
	}
	if dm.ExperimentalResult != 0 {
		add("Experimental-Result", fmt.Sprintf("%d %s", dm.ExperimentalResult, wire.ExperimentalResultName(dm.ExperimentalResult)))
	}
	add("User-Name", dm.UserName)
	for _, p := range dm.PublicIdentities {
		add("Public-Identity", p)
	}
	add("Server-Name", dm.ServerName)
	add("Server-Assignment-Type", dm.ServerAssignment)
	add("Framed-IP-Address", dm.FramedIP)
	for _, p := range dm.SubscriptionIDs {
		add("Subscription-Id", p)
	}
	add("SIP-Authentication-Scheme", dm.AuthScheme)
	add("Hop-by-Hop / End-to-End", fmt.Sprintf("0x%08x / 0x%08x", dm.HopByHop, dm.EndToEnd))
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s (%s, app %d)\n", dm.LongName, kind, dm.Short, dm.App)
	var walk func([]wire.DiameterAVP, int)
	walk = func(avps []wire.DiameterAVP, depth int) {
		for _, a := range avps {
			md.AVPs = append(md.AVPs, AVPRow{Depth: depth, Name: a.Name, Code: a.Code, Vendor: a.Vendor, Value: a.Value, Masked: a.Masked})
			md.Masked = md.Masked || a.Masked
			fmt.Fprintf(&b, "%s%s: %s\n", strings.Repeat("  ", depth+1), a.Name, a.Value)
			walk(a.Children, depth+1)
		}
	}
	walk(dm.AVPs, 0)
	md.Raw = b.String()
	return md, nil
}

// --- pcap export -----------------------------------------------------------------

// DialogPcap writes a dialog (with related Diameter) as a pcap file built
// from the stored, masked messages: SIP as UDP (or TCP), Diameter as TCP.
// N5 records are left out: they are the P-CSCF's account of HTTP/2
// exchanges, not packets.
func (s *Service) DialogPcap(ctx context.Context, id uint64, w io.Writer) error {
	_, msgs, _, err := s.flowData(ctx, id)
	if err != nil {
		return err
	}
	pw, err := wire.NewPcapWriter(w, wire.LinkRaw)
	if err != nil {
		return err
	}
	seq := map[[2]netip.AddrPort]uint32{}
	for _, m := range msgs {
		if m.Proto == "n5" || len(m.Payload) > 65000 || !m.Src.Addr().IsValid() || !m.Dst.Addr().IsValid() || m.Src.Addr().Is4() != m.Dst.Addr().Is4() {
			continue
		}
		proto := uint8(wire.ProtoUDP)
		if m.Proto == "diameter" || m.Transport == "tcp" {
			proto = wire.ProtoTCP
		}
		k := [2]netip.AddrPort{m.Src, m.Dst}
		pkt := wire.BuildPacket(m.Src, m.Dst, proto, seq[k]+1, m.Payload)
		seq[k] += uint32(len(m.Payload))
		if err := pw.Write(wire.Frame{TS: m.TS, Link: wire.LinkRaw, Data: pkt}); err != nil {
			return err
		}
	}
	return nil
}
