package tracing

import (
	"context"
	"database/sql"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/ims"
)

// Which access each party of a dialog is on: LTE (VoLTE), NR (VoNR) or
// Wi-Fi (VoWiFi). The P-Access-Network-Info of its SIP says it, read by
// ims.ParsePANI as the P-CSCF reads it (route UE_ON_NR), so the trace, the
// subscriber badges and the Overview's counts agree.
//
// A UE puts the header in what it sends: its REGISTER, its call's INVITE,
// in-dialog requests and, if it wants, its answers. The core copies it
// along, so every copy says the same about the same UE; the side that
// sent a message (originating MO or terminating MT) is told by the tags:
// the originator's is the From tag of the dialog's first request. Many UEs
// send nothing in their answers, so the side a call reaches would stay
// unknown; then the UE-facing leg (a UE address talking to the P-CSCF)
// gives it: what that UE said last before, normally in its REGISTER, as
// the P-CSCF remembers it per UE address (htable ue_access). A party that
// is no UE (the PSTN gateway, the SMSC, a CSCF) adds nothing.

// Accesses are the values Dialog.Access can hold, in display order.
var Accesses = []string{ims.AccessNR, ims.AccessLTE, ims.AccessWiFi}

const (
	sideMO = 0
	sideMT = 1
)

// AccessFrom values: where a UE column's access comes from.
const (
	// AccessFromDialog: this dialog's P-Access-Network-Info.
	AccessFromDialog = "dialog"
	// AccessFromEarlier: what the UE sent before (its registration); it
	// sent no P-Access-Network-Info in this dialog.
	AccessFromEarlier = "earlier"
)

// ueLeg is a UE-facing leg of a dialog: one UE address and the P-CSCF.
type ueLeg struct {
	side int
	// own is what the UE's own messages in this dialog say.
	own []string
	// recall is what the UE said before the dialog (ueAccessMemory).
	recall string
	seen   time.Time
}

// dialogInfo is what the side of a message is judged by.
type dialogInfo struct {
	kind, method, from, to string
}

// dialogAccess is what a dialog's SIP says of its parties' access.
type dialogAccess struct {
	moTag string
	pani  [2][]string // by side, from P-Access-Network-Info
	legs  map[netip.Addr]*ueLeg
	order []netip.Addr
}

func newDialogAccess() *dialogAccess { return &dialogAccess{legs: map[netip.Addr]*ueLeg{}} }

func addAccess(l *[]string, a string) {
	if a != "" && !slices.Contains(*l, a) {
		*l = append(*l, a)
	}
}

// ensureSIPFacts reads the access and tags of a stored message.
func (m *msgRow) ensureSIPFacts() {
	if m.sipFacts || m.Proto != "sip" {
		return
	}
	m.sipFacts = true
	if r, _, err := decodeSIP(m.Payload); err == nil {
		m.access, m.fromTag, m.toTag, m.from, m.to = r.access, r.fromTag, r.toTag, r.from, r.to
	}
}

// sender is the side that sent m: a request comes from the side whose tag
// is its From tag, an answer from the other side. Everything in a
// registration is the UE's own (MO).
func (a *dialogAccess) sender(d dialogInfo, m *msgRow) int {
	if d.kind == "registration" {
		return sideMO
	}
	var byMO bool
	if a.moTag != "" && m.fromTag != "" {
		byMO = m.fromTag == a.moTag
	} else {
		// No tag to compare: the dialog's From is its originator.
		f := userPart(m.from)
		byMO = f == userPart(d.from) || f != userPart(d.to)
	}
	if byMO == m.IsRequest {
		return sideMO
	}
	return sideMT
}

// apply adds a SIP message. t names the UE-facing legs (nil: none);
// recall tells what a UE address said last at a time (nil: nothing).
func (a *dialogAccess) apply(d dialogInfo, m *msgRow, t *topology, recall func(netip.Addr, time.Time) string) {
	if m.Proto != "sip" {
		return
	}
	m.ensureSIPFacts()
	if a.moTag == "" && m.IsRequest && m.Method == d.method && m.toTag == "" {
		a.moTag = m.fromTag
	}
	from := a.sender(d, m)
	addAccess(&a.pani[from], m.access)
	if t == nil {
		return
	}
	to := 1 - from
	if d.kind == "registration" {
		to = sideMO
	}
	if t.ueEnd(m.Src, m.Dst) {
		addAccess(&a.leg(m.Src.Addr(), from, m.TS, recall).own, m.access)
	}
	if t.ueEnd(m.Dst, m.Src) {
		a.leg(m.Dst.Addr(), to, m.TS, recall)
	}
}

func (a *dialogAccess) leg(ip netip.Addr, side int, at time.Time, recall func(netip.Addr, time.Time) string) *ueLeg {
	if l, ok := a.legs[ip]; ok {
		return l
	}
	l := &ueLeg{side: side, seen: at}
	if recall != nil {
		l.recall = recall(ip, at)
	}
	a.legs[ip] = l
	a.order = append(a.order, ip)
	return l
}

// sides is each side's access: what its P-Access-Network-Info says, else
// what its UEs said before the dialog.
func (a *dialogAccess) sides() (mo, mt []string) {
	var out [2][]string
	for s := range 2 {
		if len(a.pani[s]) > 0 {
			out[s] = slices.Clone(a.pani[s])
			continue
		}
		for _, ip := range a.order {
			if l := a.legs[ip]; l.side == s {
				addAccess(&out[s], l.recall)
			}
		}
	}
	return out[sideMO], out[sideMT]
}

// legAccess is one UE's access: its own messages', else its side's, else
// what it said before.
func (a *dialogAccess) legAccess(l *ueLeg) ([]string, string) {
	switch {
	case len(l.own) > 0:
		return l.own, AccessFromDialog
	case len(a.pani[l.side]) > 0:
		return a.pani[l.side], AccessFromDialog
	case l.recall != "":
		return []string{l.recall}, AccessFromEarlier
	}
	return nil, ""
}

func (d *dialogRow) info() dialogInfo {
	return dialogInfo{kind: d.Kind, method: d.Method, from: d.From, to: d.To}
}

// applyAccess adds a message (after apply) and sets AccessMO and AccessMT.
// A side the dialog's SIP no longer tells (its UE's earlier access was
// recorded before a restart) keeps what was stored.
func (d *dialogRow) applyAccess(m *msgRow, t *topology, recall func(netip.Addr, time.Time) string) {
	if d.acc == nil {
		d.acc = newDialogAccess()
	}
	d.acc.apply(d.info(), m, t, recall)
	mo, mt := d.acc.sides()
	if len(mo) == 0 && d.accessKnown {
		mo = splitAccess(d.AccessMO)
	}
	if len(mt) == 0 && d.accessKnown {
		mt = splitAccess(d.AccessMT)
	}
	d.AccessMO, d.AccessMT, d.accessKnown = strings.Join(mo, ","), strings.Join(mt, ","), true
}

// ueEnd says whether ap is a UE: a SIP peer of the P-CSCF that is neither
// an IMS function nor a carrier (as the ladder names its UE columns).
func (t *topology) ueEnd(ap, peer netip.AddrPort) bool {
	return ap.Addr().IsValid() && t.roleProto(ap, "sip") == "" && t.carrierName(ap.Addr()) == "" &&
		t.roleProto(peer, "sip") == RolePCSCF
}

// splitAccess reads a stored access column.
func splitAccess(v string) []string {
	out := []string{}
	for _, a := range strings.Split(v, ",") {
		if a = strings.TrimSpace(a); a != "" && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// unionAccess is every access of a dialog, the originating side's first.
func unionAccess(mo, mt []string) []string {
	out := []string{}
	for _, a := range append(slices.Clone(mo), mt...) {
		addAccess(&out, a)
	}
	return out
}

// --- what each UE said last --------------------------------------------------

// accessAt is a UE address's access from a time on.
type accessAt struct {
	at     time.Time
	access string
}

// ueAccessMemory keeps, per UE address, the access its messages named and
// when that changed: what the P-CSCF keeps in htable ue_access, as the
// trace saw it, with its history, so a dialog stored later still reads
// the access in force at its time.
type ueAccessMemory struct {
	mu   sync.Mutex
	byIP map[netip.Addr][]accessAt
}

const (
	maxAccessChanges = 32
	maxAccessUEs     = 20000
)

// note records that a UE address named access at a time.
func (u *ueAccessMemory) note(ip netip.Addr, at time.Time, access string) {
	if access == "" || !ip.IsValid() {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.byIP == nil {
		u.byIP = map[netip.Addr][]accessAt{}
	}
	l := u.byIP[ip]
	i, _ := slices.BinarySearchFunc(l, at, func(e accessAt, t time.Time) int { return e.at.Compare(t) })
	switch {
	case i > 0 && l[i-1].access == access:
		return // no change
	case i < len(l) && l[i].access == access:
		l[i].at = at // the same access, known from earlier
		return
	}
	if _, ok := u.byIP[ip]; !ok && len(u.byIP) >= maxAccessUEs {
		u.forgetOldest()
	}
	l = slices.Insert(l, i, accessAt{at: at, access: access})
	if len(l) > maxAccessChanges {
		l = l[len(l)-maxAccessChanges:]
	}
	u.byIP[ip] = l
}

// forgetOldest drops the addresses heard from least recently (a tenth).
func (u *ueAccessMemory) forgetOldest() {
	type last struct {
		ip netip.Addr
		at time.Time
	}
	all := make([]last, 0, len(u.byIP))
	for ip, l := range u.byIP {
		all = append(all, last{ip, l[len(l)-1].at})
	}
	slices.SortFunc(all, func(a, b last) int { return a.at.Compare(b.at) })
	for _, x := range all[:max(1, len(all)/10)] {
		delete(u.byIP, x.ip)
	}
}

// at is the access a UE address had named by a time, if any.
func (u *ueAccessMemory) at(ip netip.Addr, t time.Time) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	l := u.byIP[ip]
	i, found := slices.BinarySearchFunc(l, t, func(e accessAt, t time.Time) int { return e.at.Compare(t) })
	if found {
		return l[i].access
	}
	if i == 0 {
		return ""
	}
	return l[i-1].access
}

func (u *ueAccessMemory) reset() {
	u.mu.Lock()
	u.byIP = nil
	u.mu.Unlock()
}

// noteUE records what a message a UE sent says of its access.
func (s *Service) noteUE(m *msgRow, t *topology) {
	if m.Proto == "sip" && m.access != "" && t != nil && t.ueEnd(m.Src, m.Dst) {
		s.ueAcc.note(m.Src.Addr(), m.TS, m.access)
	}
}

// --- loading and back-filling ---------------------------------------------------

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// replayAccess reads a stored dialog's SIP again for its access.
func (s *Service) replayAccess(ctx context.Context, q querier, id uint64, d dialogInfo, t *topology) (*dialogAccess, error) {
	rows, err := q.QueryContext(ctx, `SELECT ts, src_ip, src_port, dst_ip, dst_port, is_request, method, payload FROM trace_messages
		WHERE dialog_id = ? AND proto = 'sip' ORDER BY ts, id LIMIT `+strconv.Itoa(maxFlowMessages), id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	a := newDialogAccess()
	for rows.Next() {
		var m msgRow
		var srcIP, dstIP string
		var sp, dp int
		if err := rows.Scan(&m.TS, &srcIP, &sp, &dstIP, &dp, &m.IsRequest, &m.Method, &m.Payload); err != nil {
			return nil, err
		}
		m.Proto = "sip"
		m.Src, m.Dst = addrPort(srcIP, sp), addrPort(dstIP, dp)
		a.apply(d, &m, t, s.ueAcc.at)
	}
	return a, rows.Err()
}

func addrPort(ip string, port int) netip.AddrPort {
	a, _ := netip.ParseAddr(ip)
	return netip.AddrPortFrom(a.Unmap(), uint16(port))
}

// primeUEAccess learns what each UE said last from the REGISTERs stored
// (the newest 20,000), before the ingest and back-fill read it.
func (s *Service) primeUEAccess(ctx context.Context, t *topology) error {
	rows, err := s.db.QueryContext(ctx, `SELECT ts, src_ip, src_port, dst_ip, dst_port, payload FROM trace_messages
		WHERE proto = 'sip' AND is_request AND method = 'REGISTER' ORDER BY id DESC LIMIT 20000`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m msgRow
		var srcIP, dstIP string
		var sp, dp int
		if err := rows.Scan(&m.TS, &srcIP, &sp, &dstIP, &dp, &m.Payload); err != nil {
			return err
		}
		m.Proto = "sip"
		m.Src, m.Dst = addrPort(srcIP, sp), addrPort(dstIP, dp)
		if !t.ueEnd(m.Src, m.Dst) {
			continue
		}
		m.ensureSIPFacts()
		s.noteUE(&m, t)
	}
	return rows.Err()
}

// backfillAccess records the access of the dialogs stored before it was
// recorded (access_mo NULL), newest first, a batch at a time.
func (s *Service) backfillAccess(ctx context.Context, t *topology) (int, error) {
	done := 0
	before := uint64(1<<63 - 1)
	for {
		rows, err := s.db.QueryContext(ctx, `SELECT id, kind, method, from_uri, to_uri FROM trace_dialogs
			WHERE access_mo IS NULL AND id < ? ORDER BY id DESC LIMIT 200`, before)
		if err != nil {
			return done, err
		}
		type pending struct {
			id uint64
			d  dialogInfo
		}
		var batch []pending
		for rows.Next() {
			var p pending
			if err := rows.Scan(&p.id, &p.d.kind, &p.d.method, &p.d.from, &p.d.to); err != nil {
				rows.Close()
				return done, err
			}
			batch = append(batch, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return done, err
		}
		if len(batch) == 0 {
			return done, nil
		}
		for _, p := range batch {
			before = p.id
			a, err := s.replayAccess(ctx, s.db, p.id, p.d, t)
			if err != nil {
				return done, err
			}
			mo, mt := a.sides()
			// A dialog the ingest touched meanwhile has its own by now.
			if _, err := s.db.ExecContext(ctx, `UPDATE trace_dialogs SET access_mo = ?, access_mt = ? WHERE id = ? AND access_mo IS NULL`,
				strings.Join(mo, ","), strings.Join(mt, ","), p.id); err != nil {
				return done, err
			}
			done++
		}
		select {
		case <-ctx.Done():
			return done, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// startAccess reads what each UE said last from the stored REGISTERs,
// then back-fills old dialogs in the background. The ingest calls it
// before it stores anything.
func (s *Service) startAccess(ctx context.Context) {
	t := s.cachedTopology(ctx)
	if err := s.primeUEAccess(ctx, t); err != nil && ctx.Err() == nil {
		s.log.Warn("trace: reading the UEs' access from stored REGISTERs", "err", err)
	}
	go func() {
		n, err := s.backfillAccess(ctx, t)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("trace: recording the access of stored dialogs", "err", err, "done", n)
		} else if n > 0 {
			s.log.Info("trace: recorded the access of stored dialogs", "dialogs", n)
			s.notify(true)
		}
	}()
}

// --- the ladder -------------------------------------------------------------------

// annotateAccess sets the access of the ladder's UE columns.
func (s *Service) annotateAccess(d *Dialog, parts []Participant, msgs []*msgRow, t *topology) {
	a := newDialogAccess()
	info := dialogInfo{kind: d.Kind, method: d.Method, from: d.From, to: d.To}
	for _, m := range msgs {
		if m.dkey != "related" {
			a.apply(info, m, t, s.ueAcc.at)
		}
	}
	for i := range parts {
		if parts[i].Role != RoleUE {
			continue
		}
		for _, ad := range parts[i].Addrs {
			ap, err := netip.ParseAddrPort(ad)
			if err != nil {
				continue
			}
			if l, ok := a.legs[ap.Addr().Unmap()]; ok {
				if acc, from := a.legAccess(l); len(acc) > 0 {
					parts[i].Access, parts[i].AccessFrom = slices.Clone(acc), from
					break
				}
			}
		}
	}
}
