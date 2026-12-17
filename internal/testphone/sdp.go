package testphone

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// The SDP of a call to a phone. A VoLTE, VoNR or VoWiFi phone speaks AMR-WB
// and AMR (TS 26.114 5.2.1); the offer lists them first, in both RTP packings
// (RFC 4867: bandwidth-efficient, as phones offer it, and octet-aligned), then
// G.711 for Wi-Fi and SIP clients. EVS is not offered: EasyIMS has no EVS
// frames to send, and a phone that does EVS also does AMR-WB.

// offerCodec is a payload type the line offers.
type offerCodec struct {
	pt         int
	name       string // AMR-WB, AMR, PCMA, PCMU, telephone-event
	clock      int
	fmtp       string
	octetAlign bool
}

var callOffer = []offerCodec{
	{pt: 104, name: "AMR-WB", clock: 16000, fmtp: "mode-change-capability=2;max-red=0"},
	{pt: 102, name: "AMR-WB", clock: 16000, fmtp: "octet-align=1;mode-change-capability=2;max-red=0", octetAlign: true},
	{pt: 99, name: "AMR", clock: 8000, fmtp: "mode-change-capability=2;max-red=0"},
	{pt: 97, name: "AMR", clock: 8000, fmtp: "octet-align=1;mode-change-capability=2;max-red=0", octetAlign: true},
	{pt: 8, name: "PCMA", clock: 8000},
	{pt: 0, name: "PCMU", clock: 8000},
	{pt: 105, name: "telephone-event", clock: 16000, fmtp: "0-15"},
	{pt: 101, name: "telephone-event", clock: 8000, fmtp: "0-15"},
}

// sdpSession is the o= line's state: the version goes up with each new
// offer or answer in the dialog (RFC 3264 8).
type sdpSession struct {
	id      int64
	version int
}

func newSDPSession() *sdpSession { return &sdpSession{id: time.Now().Unix()} }

func (s *sdpSession) origin(ip string) string {
	v := s.version
	s.version++
	return fmt.Sprintf("o=- %d %d IN IP4 %s\r\n", s.id, v, ip)
}

// callOfferSDP is the line's offer: audio on port, RTCP on port+1.
func callOfferSDP(sess *sdpSession, ip string, port int) []byte {
	var b strings.Builder
	b.WriteString("v=0\r\n")
	b.WriteString(sess.origin(ip))
	b.WriteString("s=-\r\n")
	fmt.Fprintf(&b, "c=IN IP4 %s\r\nt=0 0\r\n", ip)
	pts := make([]string, len(callOffer))
	for i, c := range callOffer {
		pts[i] = strconv.Itoa(c.pt)
	}
	fmt.Fprintf(&b, "m=audio %d RTP/AVP %s\r\n", port, strings.Join(pts, " "))
	for _, c := range callOffer {
		fmt.Fprintf(&b, "a=rtpmap:%d %s/%d\r\n", c.pt, c.name, c.clock)
		if c.fmtp != "" {
			fmt.Fprintf(&b, "a=fmtp:%d %s\r\n", c.pt, c.fmtp)
		}
	}
	b.WriteString("a=ptime:20\r\na=maxptime:240\r\na=sendrecv\r\n")
	return []byte(b.String())
}

// sdpMedia is the audio of an SDP body as the test phone reads it.
type sdpMedia struct {
	Addr      *net.UDPAddr // where RTP goes
	RTCP      *net.UDPAddr // where RTCP goes (port+1 unless a=rtcp says otherwise)
	RTCPMux   bool
	PTs       []int
	RTPMap    map[int]string // "AMR-WB/16000/1"
	Fmtp      map[int]string
	Direction string // sendrecv, sendonly, recvonly, inactive
}

// parseSDPAudio reads the first audio stream of an SDP body.
func parseSDPAudio(body []byte) (*sdpMedia, error) {
	m := &sdpMedia{RTPMap: map[int]string{}, Fmtp: map[int]string{}, Direction: "sendrecv"}
	var sessIP, mediaIP, rtcpIP string
	port, rtcpPort := 0, 0
	inAudio, seenAudio := false, false
	for _, l := range strings.Split(string(body), "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "m="):
			if seenAudio {
				inAudio = false
				continue
			}
			f := strings.Fields(l[2:])
			if len(f) >= 3 && f[0] == "audio" {
				inAudio, seenAudio = true, true
				port, _ = strconv.Atoi(f[1])
				for _, p := range f[3:] {
					if n, err := strconv.Atoi(p); err == nil {
						m.PTs = append(m.PTs, n)
					}
				}
			} else {
				inAudio = false
			}
		case strings.HasPrefix(l, "c="):
			f := strings.Fields(l[2:])
			if len(f) < 3 || f[1] != "IP4" {
				continue
			}
			if inAudio {
				mediaIP = f[2]
			} else if !seenAudio {
				sessIP = f[2]
			}
		case !inAudio:
		case strings.HasPrefix(l, "a=rtpmap:"):
			pt, v, _ := strings.Cut(l[len("a=rtpmap:"):], " ")
			if n, err := strconv.Atoi(pt); err == nil {
				m.RTPMap[n] = strings.TrimSpace(v)
			}
		case strings.HasPrefix(l, "a=fmtp:"):
			pt, v, _ := strings.Cut(l[len("a=fmtp:"):], " ")
			if n, err := strconv.Atoi(pt); err == nil {
				m.Fmtp[n] = strings.TrimSpace(v)
			}
		case strings.HasPrefix(l, "a=rtcp:"):
			f := strings.Fields(l[len("a=rtcp:"):])
			if len(f) > 0 {
				rtcpPort, _ = strconv.Atoi(f[0])
			}
			if len(f) >= 4 && f[2] == "IP4" {
				rtcpIP = f[3]
			}
		case l == "a=rtcp-mux":
			m.RTCPMux = true
		case l == "a=sendrecv" || l == "a=sendonly" || l == "a=recvonly" || l == "a=inactive":
			m.Direction = l[2:]
		}
	}
	ip := mediaIP
	if ip == "" {
		ip = sessIP
	}
	if !seenAudio {
		return nil, errors.New("the SDP has no audio stream")
	}
	if port == 0 {
		return m, errors.New("the phone declined the audio stream (port 0)")
	}
	a := net.ParseIP(ip)
	if a == nil || a.To4() == nil {
		return nil, fmt.Errorf("the SDP's audio address %q is not an IPv4 address", ip)
	}
	m.Addr = &net.UDPAddr{IP: a, Port: port}
	switch {
	case m.RTCPMux:
		m.RTCP = m.Addr
	case rtcpPort > 0:
		r := a
		if x := net.ParseIP(rtcpIP); x != nil {
			r = x
		}
		m.RTCP = &net.UDPAddr{IP: r, Port: rtcpPort}
	default:
		m.RTCP = &net.UDPAddr{IP: a, Port: port + 1}
	}
	return m, nil
}

// fmtpParam reads one parameter of an fmtp value ("octet-align=1;mode-set=0,1,2").
func fmtpParam(fmtp, name string) (string, bool) {
	for _, p := range strings.Split(fmtp, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(strings.TrimSpace(k), name) {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

// CallCodec is the audio codec a call uses, as the answer chose it.
type CallCodec struct {
	Name       string `json:"name" doc:"AMR-WB, AMR, PCMA or PCMU"`
	PT         int    `json:"payload_type" doc:"RTP payload type the phone's answer gave it"`
	ClockRate  int    `json:"clock_rate" doc:"RTP clock rate, Hz"`
	OctetAlign bool   `json:"octet_align" doc:"AMR packing: octet-aligned (true) or bandwidth-efficient (RFC 4867)"`
	ModeSet    []int  `json:"mode_set,omitempty" required:"false" doc:"AMR modes the phone accepts (empty: all)"`
	Mode       int    `json:"mode" doc:"AMR mode the test line sends in (AMR only)"`
	Bitrate    string `json:"bitrate" doc:"What the test line sends, in words (12.65 kbit/s)"`
	Fmtp       string `json:"fmtp,omitempty" required:"false" doc:"The answer's format parameters"`

	// modeChangeFree: the answer puts no limit on mode changes, so a codec
	// mode request (CMR) from the phone can be followed.
	modeChangeFree bool
}

func (c CallCodec) wb() bool    { return c.Name == "AMR-WB" }
func (c CallCodec) isAMR() bool { return c.Name == "AMR" || c.Name == "AMR-WB" }

// chooseCodec picks the first payload type of the answer the line can send,
// AMR or AMR-WB in the answer's packing and mode set, or G.711.
func chooseCodec(m *sdpMedia) (CallCodec, error) {
	var names []string
	for _, pt := range m.PTs {
		rm, ok := m.RTPMap[pt]
		switch {
		case !ok && pt == 8:
			rm = "PCMA/8000"
		case !ok && pt == 0:
			rm = "PCMU/8000"
		case !ok:
			continue
		}
		f := strings.Split(rm, "/")
		name := strings.ToUpper(f[0])
		clock := 8000
		if len(f) > 1 {
			if n, err := strconv.Atoi(f[1]); err == nil {
				clock = n
			}
		}
		names = append(names, f[0])
		fmtp := m.Fmtp[pt]
		switch name {
		case "AMR-WB", "AMR":
			c := CallCodec{Name: name, PT: pt, ClockRate: clock, Fmtp: fmtp}
			if v, ok := fmtpParam(fmtp, "octet-align"); ok && v == "1" {
				c.OctetAlign = true
			}
			if v, ok := fmtpParam(fmtp, "interleaving"); ok && v != "" {
				continue // never offered, not supported
			}
			if v, ok := fmtpParam(fmtp, "crc"); ok && v == "1" {
				continue
			}
			if v, ok := fmtpParam(fmtp, "robust-sorting"); ok && v == "1" {
				continue
			}
			if v, ok := fmtpParam(fmtp, "mode-set"); ok {
				for _, s := range strings.Split(v, ",") {
					if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n >= 0 && n < amrModes(c.wb()) {
						c.ModeSet = append(c.ModeSet, n)
					}
				}
			}
			np, _ := fmtpParam(fmtp, "mode-change-period")
			nn, _ := fmtpParam(fmtp, "mode-change-neighbor")
			c.modeChangeFree = np != "2" && nn != "1"
			c.Mode = pickAMRMode(c.wb(), c.ModeSet)
			c.Bitrate = amrBitrate(c.wb(), c.Mode)
			return c, nil
		case "PCMA", "PCMU":
			return CallCodec{Name: name, PT: pt, ClockRate: 8000, Bitrate: "64 kbit/s", Fmtp: fmtp}, nil
		}
	}
	if len(names) == 0 {
		return CallCodec{}, errors.New("the answer lists no codec")
	}
	return CallCodec{}, fmt.Errorf("the answer has no codec the test line can send (it lists %s; the test line sends AMR-WB, AMR, PCMA and PCMU)", strings.Join(names, ", "))
}

func amrBitrate(wb bool, mode int) string {
	if wb {
		return amrWBRates[mode] + " kbit/s"
	}
	return amrNBRates[mode] + " kbit/s"
}

// answerSDP answers an offer the phone makes in a call (an UPDATE or a
// re-INVITE): the first codec of the offer the line can send, with the
// telephone-event of the same clock, the direction mirrored.
func answerSDP(sess *sdpSession, ip string, port int, offer *sdpMedia) ([]byte, CallCodec, error) {
	c, err := chooseCodec(offer)
	if err != nil {
		return nil, c, err
	}
	pts := []string{strconv.Itoa(c.PT)}
	var b strings.Builder
	b.WriteString("v=0\r\n")
	b.WriteString(sess.origin(ip))
	b.WriteString("s=-\r\n")
	fmt.Fprintf(&b, "c=IN IP4 %s\r\nt=0 0\r\n", ip)
	te := -1
	for _, pt := range offer.PTs {
		if rm := strings.ToLower(offer.RTPMap[pt]); strings.HasPrefix(rm, "telephone-event/"+strconv.Itoa(c.ClockRate)) {
			te = pt
			pts = append(pts, strconv.Itoa(pt))
			break
		}
	}
	fmt.Fprintf(&b, "m=audio %d RTP/AVP %s\r\n", port, strings.Join(pts, " "))
	fmt.Fprintf(&b, "a=rtpmap:%d %s/%d\r\n", c.PT, c.Name, c.ClockRate)
	if c.isAMR() {
		f := "mode-change-capability=2;max-red=0"
		if c.OctetAlign {
			f = "octet-align=1;" + f
		}
		fmt.Fprintf(&b, "a=fmtp:%d %s\r\n", c.PT, f)
	}
	if te >= 0 {
		fmt.Fprintf(&b, "a=rtpmap:%d telephone-event/%d\r\na=fmtp:%d 0-15\r\n", te, c.ClockRate, te)
	}
	dir := map[string]string{"sendrecv": "sendrecv", "sendonly": "recvonly", "recvonly": "sendonly", "inactive": "inactive"}[offer.Direction]
	if dir == "" {
		dir = "sendrecv"
	}
	fmt.Fprintf(&b, "a=ptime:20\r\na=%s\r\n", dir)
	return []byte(b.String()), c, nil
}
