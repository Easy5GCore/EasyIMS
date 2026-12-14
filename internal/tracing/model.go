// Package tracing is the SIP trace ("visual sngrep"): it collects SIP
// messages mirrored by Kamailio siptrace over HEP and SIP/Diameter decoded
// from the agent's packet captures, groups them into dialogs, draws ladder
// diagrams with IMS function names, and explains failed calls and
// registrations with the journald lines of the units involved.
//
// Authentication keys and vectors never reach the database: payloads are
// masked by internal/tracing/wire before they are stored (the agent masks
// captured frames before writing them as well).
package tracing

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

// msgRow is one decoded message, as stored.
type msgRow struct {
	ID        uint64
	DialogID  uint64
	TS        time.Time
	Source    string // siptrace | capture
	Node      string // reporting CSCF role (siptrace)
	Proto     string // sip | diameter | n5
	Transport string
	Src, Dst  netip.AddrPort
	CallID    string
	SessionID string
	Method    string // SIP method (CSeq method for responses), Diameter command abbreviation or N5 operation
	Status    int    // SIP status, Diameter result code, HTTP status
	IsRequest bool
	CSeq      int
	Summary   string
	Idents    []string // user parts: numbers, IMSIs, names
	UEIP      string
	Payload   []byte

	// dialog fields
	dkey, from, to, reason string
	expires                int // REGISTER: requested/granted expiry, -1 if absent

	// SIP: the access its P-Access-Network-Info names (lte, nr, wifi or
	// empty; ims.ParsePANI) and the From and To tags, which tell the
	// dialog's two sides apart (access.go).
	access, fromTag, toTag string
	sipFacts               bool // the three above are set
	// sdpVideo: the message's SDP has a video stream that is not refused
	// (an m=video line with a port other than 0).
	sdpVideo bool
}

// userPart reduces a SIP/tel URI or NAI to the part people search for.
func userPart(v string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	if i := strings.IndexByte(v, '<'); i >= 0 {
		v = strings.TrimSuffix(v[i+1:], ">")
		if j := strings.IndexByte(v, '>'); j >= 0 {
			v = v[:j]
		}
	}
	for _, p := range []string{"sip:", "sips:"} {
		if rest, ok := strings.CutPrefix(v, p); ok {
			if !strings.Contains(rest, "@") {
				return "" // a host, not a user
			}
			v = rest
		}
	}
	v = strings.TrimPrefix(v, "tel:")
	if i := strings.IndexAny(v, "@;?"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimPrefix(v, "+")
}

func addIdent(list []string, v string) []string {
	u := userPart(v)
	if u == "" || len(u) > 64 || slices.Contains(list, u) {
		return list
	}
	return append(list, u)
}

func sipKind(method string) string {
	switch method {
	case "INVITE":
		return "call"
	case "REGISTER":
		return "registration"
	case "MESSAGE":
		return "message"
	case "SUBSCRIBE", "NOTIFY", "PUBLISH":
		return "subscription"
	}
	return "other"
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// decodeSIP turns a (masked) SIP payload into a row.
func decodeSIP(b []byte) (*msgRow, *wire.SIPMessage, error) {
	m, err := wire.ParseSIP(b)
	if err != nil {
		return nil, nil, err
	}
	r := &msgRow{Proto: "sip", IsRequest: m.Request, CallID: clip(m.CallID(), 255), expires: -1}
	n, cm := m.CSeq()
	r.CSeq = n
	if m.Request {
		r.Method = m.Method
		r.Summary = m.Method + " " + m.RequestURI
		r.Idents = addIdent(r.Idents, m.RequestURI)
	} else {
		r.Method = cm
		r.Status = m.Status
		r.reason = m.Reason
		r.Summary = strconv.Itoa(m.Status) + " " + m.Reason
	}
	from := wire.ParseNameAddr(m.Header("From"))
	to := wire.ParseNameAddr(m.Header("To"))
	r.from, r.to = clip(from.URI, 255), clip(to.URI, 255)
	r.fromTag, r.toTag = from.Params["tag"], to.Params["tag"]
	r.access, _, _ = ims.ParsePANI(m.Header("P-Access-Network-Info"))
	r.sipFacts = true
	r.sdpVideo = sdpHasVideo(m.Body)
	r.Idents = addIdent(r.Idents, from.URI)
	r.Idents = addIdent(r.Idents, to.URI)
	for _, h := range []string{"P-Asserted-Identity", "P-Preferred-Identity"} {
		for _, v := range m.HeaderValues(h) {
			for _, e := range wire.SplitList(v) {
				r.Idents = addIdent(r.Idents, wire.ParseNameAddr(e).URI)
			}
		}
	}
	if a := m.Header("Authorization"); a != "" {
		if i := strings.Index(strings.ToLower(a), "username=\""); i >= 0 {
			rest := a[i+10:]
			if j := strings.IndexByte(rest, '"'); j >= 0 {
				r.Idents = addIdent(r.Idents, rest[:j])
			}
		}
	}
	if m.Request {
		for _, c := range m.HeaderValues("Contact") {
			// Only the first contact of each header names the UE.
			if l := wire.SplitList(c); len(l) > 0 {
				if h := wire.URIHost(wire.ParseNameAddr(l[0]).URI); h != "" {
					if a, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
						r.UEIP = a.Unmap().String()
					}
				}
			}
		}
	}
	if m.Method == "REGISTER" || cm == "REGISTER" {
		if v := m.Header("Expires"); v != "" {
			r.expires, _ = strconv.Atoi(strings.TrimSpace(v))
		}
		for _, c := range m.HeaderValues("Contact") {
			for _, e := range wire.SplitList(c) {
				if v, ok := wire.ParseNameAddr(e).Params["expires"]; ok {
					r.expires, _ = strconv.Atoi(v)
				}
			}
		}
	}
	r.Summary = clip(r.Summary, 255)
	r.dkey = r.CallID
	return r, m, nil
}

// decodeDiameter turns a (masked) Diameter payload into a row. Peer
// management (CER/CEA, DWR/DWA, DPR/DPA) is not traced: ok is false.
func decodeDiameter(b []byte) (r *msgRow, m *wire.DiameterMessage, ok bool, err error) {
	m, err = wire.ParseDiameter(b)
	if err != nil {
		return nil, nil, false, err
	}
	switch m.Command {
	case 257, 280, 282:
		return nil, m, false, nil
	}
	r = &msgRow{Proto: "diameter", IsRequest: m.Request, SessionID: clip(m.SessionID, 255), Method: m.Short, expires: -1}
	if r.Method == "" {
		r.Method = "cmd-" + strconv.Itoa(int(m.Command))
	}
	r.Summary = r.Method + " " + m.AppName
	if !m.Request {
		code := m.ResultCode
		name := wire.ResultCodeName(code)
		if code == 0 || m.ExperimentalResult != 0 {
			code = m.ExperimentalResult
			name = wire.ExperimentalResultName(code)
		}
		r.Status = int(code)
		r.reason = name
		r.Summary += " " + strconv.Itoa(int(code))
		if name != "" {
			r.Summary += " " + name
		}
	}
	r.Idents = addIdent(r.Idents, m.UserName)
	for _, p := range m.PublicIdentities {
		r.Idents = addIdent(r.Idents, p)
	}
	for _, p := range m.SubscriptionIDs {
		r.Idents = addIdent(r.Idents, p)
	}
	if a, err := netip.ParseAddr(m.FramedIP); err == nil {
		r.UEIP = a.Unmap().String()
	}
	r.from = m.UserName
	if r.from == "" && len(m.PublicIdentities) > 0 {
		r.from = m.PublicIdentities[0]
	}
	r.to = m.DestHost
	if r.to == "" {
		r.to = m.DestRealm
	}
	r.from, r.to, r.Summary = clip(r.from, 255), clip(r.to, 255), clip(r.Summary, 255)
	if r.SessionID != "" {
		r.dkey = clip("diam:"+r.SessionID, 255)
	} else {
		r.dkey = "diam:hbh:" + strconv.FormatUint(uint64(m.HopByHop), 16)
	}
	return r, m, true, nil
}

// dialogRow mirrors trace_dialogs.
type dialogRow struct {
	ID          uint64
	DKey        string
	Kind        string
	Method      string
	FirstTS     time.Time
	LastTS      time.Time
	From, To    string
	SrcAddr     string
	DstAddr     string
	State       string
	FinalStatus int
	FinalReason string
	MsgCount    int
	Failed      bool
	Search      string
	// AccessMO and AccessMT are the access of the originating and the
	// terminating side, comma-separated (access_mo, access_mt; NULL, and
	// accessKnown false, for a dialog stored before they were recorded).
	AccessMO, AccessMT string
	accessKnown        bool
	// VideoMask records the video in the dialog's SDP (the video column):
	// videoOffered when a request offers a video stream, videoAnswered when
	// a response accepts one. A call that had both carried video.
	VideoMask uint8

	finalCSeq int
	acc       *dialogAccess
}

// VideoMask bits.
const (
	videoOffered  = 1
	videoAnswered = 2
)

// sdpHasVideo reports whether an SDP body has a video stream that is not
// refused (ADR-0038).
func sdpHasVideo(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	sdp := wire.ParseSDP(body)
	if sdp == nil {
		return false
	}
	for _, md := range sdp.Media {
		if md.Type == "video" && md.Port != 0 {
			return true
		}
	}
	return false
}

// apply updates the dialog with one of its messages.
func (d *dialogRow) apply(m *msgRow) {
	d.MsgCount++
	if m.sdpVideo && m.Proto == "sip" {
		if m.IsRequest {
			d.VideoMask |= videoOffered
		} else {
			d.VideoMask |= videoAnswered
		}
	}
	if d.FirstTS.IsZero() || m.TS.Before(d.FirstTS) {
		d.FirstTS = m.TS
	}
	if m.TS.After(d.LastTS) {
		d.LastTS = m.TS
	}
	if m.Proto == "n5" {
		// N5 belongs to the call or registration of its Call-ID and does not
		// change its state. A dialog with nothing else is an N5 one until
		// SIP arrives.
		if d.Method == "" || d.Method == n5DialogMethod {
			d.Kind, d.Method = "other", n5DialogMethod
			if d.From == "" {
				d.From, d.To = m.from, m.to
				d.SrcAddr, d.DstAddr = m.Src.String(), m.Dst.String()
				if !m.IsRequest {
					d.SrcAddr, d.DstAddr = d.DstAddr, d.SrcAddr
				}
			}
			switch {
			case m.IsRequest:
				if d.State == "" {
					d.State = "trying"
				}
			case n5Error(m):
				d.State, d.FinalStatus, d.FinalReason = "failed", m.Status, clip(m.reason, 255)
			default:
				d.State, d.FinalStatus, d.FinalReason = "ok", m.Status, clip(m.reason, 255)
			}
			d.Failed = d.State == "failed"
		}
		d.addSearch(m)
		return
	}
	if d.Method == n5DialogMethod {
		// The first SIP message of a dialog that began with N5 records.
		d.Method, d.Kind, d.From, d.To, d.SrcAddr, d.DstAddr = "", "", "", "", "", ""
		d.State, d.FinalStatus, d.FinalReason = "", 0, ""
	}
	if m.Proto == "diameter" {
		d.Kind = "diameter"
		if d.Method == "" || m.IsRequest {
			d.Method = m.Method
			if m.Method != "" && !m.IsRequest && strings.HasSuffix(m.Method, "A") {
				d.Method = strings.TrimSuffix(m.Method, "A") + "R"
			}
		}
		if d.From == "" {
			d.From, d.To = m.from, m.to
			d.SrcAddr, d.DstAddr = m.Src.String(), m.Dst.String()
			if !m.IsRequest {
				d.SrcAddr, d.DstAddr = d.DstAddr, d.SrcAddr
			}
		}
		if m.IsRequest {
			if d.State == "" {
				d.State = "trying"
			}
		} else {
			d.FinalStatus, d.FinalReason = m.Status, clip(m.reason, 255)
			if m.Status >= 2000 && m.Status < 3000 {
				d.State = "ok"
			} else {
				d.State = "failed"
			}
		}
	} else {
		if d.Method == "" {
			d.Method = m.Method
			d.Kind = sipKind(m.Method)
		}
		if m.IsRequest && m.Method == d.Method {
			if d.From == "" {
				d.From, d.To = m.from, m.to
				d.SrcAddr, d.DstAddr = m.Src.String(), m.Dst.String()
			}
			if d.State == "" || (m.CSeq > d.finalCSeq && d.State != "proceeding" && d.State != "ringing") {
				d.State = "trying"
			}
		}
		if d.From == "" {
			d.From, d.To = m.from, m.to
		}
		switch {
		case m.IsRequest && m.Method == "BYE" && d.Kind == "call" && d.State == "answered":
			d.State = "ended"
		case !m.IsRequest && m.Method == d.Method && m.Status < 200:
			if d.State == "" || d.State == "trying" || d.State == "proceeding" {
				d.State = "proceeding"
				if m.Status == 180 || m.Status == 183 {
					d.State = "ringing"
				}
			}
		case !m.IsRequest && m.Method == d.Method:
			d.FinalStatus, d.FinalReason, d.finalCSeq = m.Status, clip(m.reason, 255), m.CSeq
			switch {
			case m.Status < 300 && d.Kind == "call":
				d.State = "answered"
			case m.Status < 300 && d.Kind == "registration" && m.expires == 0:
				d.State = "deregistered"
			case m.Status < 300 && d.Kind == "registration":
				d.State = "registered"
			case m.Status < 300:
				d.State = "ok"
			case m.Status == 401 || m.Status == 407:
				d.State = "challenged"
			case m.Status == 487:
				d.State = "cancelled"
			default:
				d.State = "failed"
			}
		}
	}
	d.Failed = d.State == "failed"
	d.addSearch(m)
}

func (d *dialogRow) addSearch(m *msgRow) {
	words := strings.Fields(d.Search)
	add := func(v string) {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" && !slices.Contains(words, v) && len(strings.Join(words, " "))+len(v) < 4000 {
			words = append(words, v)
		}
	}
	add(m.CallID)
	add(m.SessionID)
	add(m.Method)
	if m.Status != 0 {
		add(strconv.Itoa(m.Status))
	}
	for _, i := range m.Idents {
		add(i)
	}
	add(m.Src.Addr().String())
	add(m.Dst.Addr().String())
	add(m.UEIP)
	add(strings.ReplaceAll(m.from, " ", ""))
	add(strings.ReplaceAll(m.to, " ", ""))
	d.Search = " " + strings.Join(words, " ") + " "
}
