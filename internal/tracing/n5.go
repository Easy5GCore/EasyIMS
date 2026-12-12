package tracing

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

// RolePCF is the PCF, which the P-CSCF reaches over N5 through the SCP:
// its column carries the SCP's address, which is also where a PCF behind
// the SCP's host (NATed) sends its notifications from. Every N5 endpoint
// that is not the P-CSCF is the PCF (topology.roleProto).
const RolePCF = "PCF"

// n5DialogMethod is the method of a dialog that has only N5 messages so
// far (its SIP was not traced); the first SIP message takes it over.
const n5DialogMethod = "N5"

// n5Body is what the trace reads from an N5 JSON body.
type n5Body struct {
	AscReqData *struct {
		UEIPv4 string `json:"ueIpv4"`
		UEIPv6 string `json:"ueIpv6"`
		GPSI   string `json:"gpsi"`
		SUPI   string `json:"supi"`
	} `json:"ascReqData"`
	// ProblemDetails (TS 29.571), on an error.
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Cause  string `json:"cause"`
	// The PCF's notifications: TerminationInfo and EventsNotification
	// (TS 29.514 5.6.2.5, 5.6.2.10).
	ResURI    string `json:"resUri"`
	TermCause string `json:"termCause"`
	EvSubsURI string `json:"evSubsUri"`
	EvNotifs  []struct {
		Event string `json:"event"`
	} `json:"evNotifs"`
	RatType    string `json:"ratType"`
	AccessType string `json:"accessType"`
}

func parseN5Body(b []byte) n5Body {
	var v n5Body
	if len(bytes.TrimSpace(b)) > 0 {
		_ = json.Unmarshal(b, &v)
	}
	return v
}

// decodeN5 turns a (masked) N5 record into a row of the dialog of the SIP
// Call-ID it was reported with.
func decodeN5(b []byte, callID string) (*msgRow, *wire.N5Message, error) {
	m, err := wire.ParseN5(b)
	if err != nil {
		return nil, nil, err
	}
	if callID == "" {
		return nil, nil, errors.New("n5: no correlation id")
	}
	r := &msgRow{Proto: "n5", IsRequest: m.Request, CallID: clip(callID, 255), expires: -1,
		Method: wire.N5Operation(m.Method, m.Path)}
	if m.Request {
		r.Summary = m.Method + " " + m.Path
	} else {
		r.Status = m.Status
		r.reason = wire.N5StatusText(m.Status)
		r.Summary = strings.TrimSpace(strconv.Itoa(m.Status) + " " + r.reason)
		if m.Status < 100 {
			r.Summary = r.reason + " (curl " + strconv.Itoa(m.Status) + ")"
		}
	}
	body := parseN5Body(m.Body)
	if a := body.AscReqData; a != nil {
		for _, ip := range []string{a.UEIPv4, a.UEIPv6} {
			if addr, err := netip.ParseAddr(ip); err == nil {
				r.UEIP = addr.Unmap().String()
				break
			}
		}
		for _, id := range []string{a.GPSI, a.SUPI} {
			if _, v, ok := strings.Cut(id, "-"); ok {
				r.Idents = addIdent(r.Idents, v)
			}
		}
	}
	r.from, r.to = r.UEIP, RolePCF
	if m.From != "" {
		r.from, r.to = RolePCF, r.UEIP
	}
	r.Summary = clip(r.Summary, 255)
	r.dkey = r.CallID
	return r, m, nil
}

// n5Label is an N5 arrow's text: "POST app-sessions", "201 Created".
func n5Label(m *msgRow) string {
	if !m.IsRequest {
		return m.Summary
	}
	verb, path, _ := strings.Cut(m.Summary, " ")
	return verb + " " + wire.N5ShortPath(path)
}

// n5Error tells whether an N5 answer is a failure. A delete that finds the
// session already gone (the PDU session ended first) is not.
func n5Error(m *msgRow) bool {
	if m.IsRequest || (m.Status >= 200 && m.Status < 300) {
		return false
	}
	return !(m.Method == "Delete" && m.Status == 404)
}

// n5Problem is the cause and title of an N5 error answer, for the analysis.
func n5Problem(payload []byte) string {
	m, err := wire.ParseN5(payload)
	if err != nil {
		return ""
	}
	b := parseN5Body(m.Body)
	var parts []string
	for _, v := range []string{b.Cause, b.Title, b.Detail} {
		if v = strings.TrimSpace(v); v != "" && !containsFold(parts, v) {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, ": ")
}

func containsFold(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

// n5Peer is the far end of the P-CSCF's N5 requests: the SCP from the site,
// else the address in the URL, else an unspecified address with its port.
func (t *topology) n5Peer(host string) netip.AddrPort {
	if t != nil && t.n5.IsValid() {
		return t.n5
	}
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		h, p = host, "80"
	}
	port, _ := strconv.Atoi(p)
	if a, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
		return netip.AddrPortFrom(a.Unmap(), uint16(port))
	}
	return netip.AddrPortFrom(netip.IPv4Unspecified(), uint16(port))
}

// notePCFAddress marks a notification's sender when it is the SCP's
// address: a PCF behind the SCP's host (NATed, as Open5GS in containers
// is) notifies from there. That address is the PCF, its ladder column,
// not the SCP the P-CSCF's own requests go to.
func (t *topology) notePCFAddress(md *MessageDetail) {
	if t == nil || !t.n5.IsValid() {
		return
	}
	for i, f := range md.Fields {
		if f.Name == "PCF address" && f.Value == t.n5.Addr().String() {
			md.Fields[i].Value += " (the PCF, notifying from the SCP's address)"
		}
	}
}

// n5Detail fills a message detail from an N5 record: the decoded fields,
// and the text with the JSON body indented.
func n5Detail(md *MessageDetail, payload []byte) {
	add := func(n, v string) {
		if strings.TrimSpace(v) != "" {
			md.Fields = append(md.Fields, Field{Name: n, Value: v})
		}
	}
	m, err := wire.ParseN5(payload)
	if err != nil {
		md.Raw = "(undecodable N5 record)"
		return
	}
	op := wire.N5Operation(m.Method, m.Path)
	if m.Request {
		add("Request", m.Method+" "+m.Path)
	} else {
		if m.Status < 100 {
			add("Status", wire.N5StatusText(m.Status)+" (curl error "+strconv.Itoa(m.Status)+")")
		} else {
			add("Status", strings.TrimSpace(strconv.Itoa(m.Status)+" "+wire.N5StatusText(m.Status)))
		}
		add("Request", m.Method+" "+m.Path)
	}
	if op == "Terminate" || op == "Notify" {
		add("Operation", "Npcf_PolicyAuthorization_Notify ("+strings.ToLower(op)+")")
		add("PCF address", m.From)
	} else {
		add("Operation", "Npcf_PolicyAuthorization_"+op)
		add("SCP", m.Host)
	}
	add("For", m.Use)
	add("Location", m.Header("location"))
	add("Content-Type", m.Header("content-type"))
	b := parseN5Body(m.Body)
	if a := b.AscReqData; a != nil {
		add("UE address", a.UEIPv4+a.UEIPv6)
		add("GPSI", a.GPSI)
	}
	add("Cause", b.Cause)
	add("Title", b.Title)
	add("Detail", b.Detail)
	add("Session", b.ResURI+b.EvSubsURI)
	add("Termination cause", b.TermCause)
	var evs []string
	for _, e := range b.EvNotifs {
		evs = append(evs, e.Event)
	}
	add("Events", strings.Join(evs, ", "))
	add("RAT type", b.RatType)
	add("Access type", b.AccessType)
	head, body, _ := bytes.Cut(payload, []byte("\r\n\r\n"))
	var out bytes.Buffer
	out.Write(head)
	out.WriteString("\r\n\r\n")
	if len(bytes.TrimSpace(body)) > 0 && json.Indent(&out, bytes.TrimSpace(body), "", "  ") == nil {
		md.Raw = out.String()
		return
	}
	md.Raw = string(payload)
}
