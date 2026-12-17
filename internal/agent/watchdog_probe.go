package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	sd "github.com/coreos/go-systemd/v22/dbus"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/ims"
)

// watchedUnits are the services the watchdog watches: the ones EasyIMS runs
// and nothing else.
func watchedUnits() []string { return ims.WatchedUnits() }

// kamRoleOf maps a Kamailio unit to its role.
func kamRoleOf(unit string) string {
	switch unit {
	case "kamailio-pcscf.service":
		return "pcscf"
	case "kamailio-icscf.service":
		return "icscf"
	case "kamailio-scscf.service":
		return "scscf"
	}
	return ""
}

// sipOptions builds the OPTIONS request the SIP liveness check sends to a
// CSCF's own listener. Every CSCF answers an OPTIONS addressed to itself
// before any other processing (the script's "Reply to OPTIONS").
func sipOptions(host string, port uint16, local string) []byte {
	var b [8]byte
	_, _ = rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	return []byte("OPTIONS sip:" + target + " SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP " + local + ";branch=z9hG4bK" + id + ";rport\r\n" +
		"Max-Forwards: 1\r\n" +
		"From: <sip:watchdog@easyims.invalid>;tag=" + id[:8] + "\r\n" +
		"To: <sip:" + target + ">\r\n" +
		"Call-ID: " + id + "@easyims-watchdog\r\n" +
		"CSeq: 1 OPTIONS\r\n" +
		"User-Agent: EasyIMS-watchdog\r\n" +
		"Content-Length: 0\r\n\r\n")
}

// sipAnswered reports whether b is a SIP response: any answer shows the
// process receives and handles SIP.
func sipAnswered(b []byte) bool {
	return strings.HasPrefix(string(b), "SIP/2.0 ")
}

// sipProbe sends one OPTIONS to addr:port over UDP and waits for an answer.
func sipProbe(ctx context.Context, addr string, port uint16, timeout time.Duration) error {
	host := addr
	switch addr {
	case "0.0.0.0", "":
		host = "127.0.0.1"
	case "::", "[::]":
		host = "::1"
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "udp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	if _, err := c.Write(sipOptions(host, port, c.LocalAddr().String())); err != nil {
		return err
	}
	buf := make([]byte, 2048)
	n, err := c.Read(buf)
	if err != nil {
		return fmt.Errorf("no answer to SIP OPTIONS on %s within %s", net.JoinHostPort(host, strconv.Itoa(int(port))), timeout)
	}
	if !sipAnswered(buf[:n]) {
		return fmt.Errorf("the answer on %s is not SIP", net.JoinHostPort(host, strconv.Itoa(int(port))))
	}
	return nil
}

var peerTagRe = regexp.MustCompile(`<Peer\s[^>]*>`)

// peerPorts reads the Diameter peers of a CSCF's configuration: FQDN to
// "host:port" and whether the transport is SCTP (not probed here).
func peerPorts(xml string) map[string]struct {
	Port string
	SCTP bool
} {
	out := map[string]struct {
		Port string
		SCTP bool
	}{}
	attr := func(tag, name string) string {
		m := regexp.MustCompile(`\b` + name + `="([^"]*)"`).FindStringSubmatch(tag)
		if m == nil {
			return ""
		}
		return m[1]
	}
	for _, tag := range peerTagRe.FindAllString(xml, -1) {
		fqdn := attr(tag, "FQDN")
		if fqdn == "" {
			continue
		}
		p := attr(tag, "port")
		if p == "" {
			p = "3868"
		}
		out[fqdn] = struct {
			Port string
			SCTP bool
		}{p, strings.EqualFold(attr(tag, "ip_proto"), "sctp")}
	}
	return out
}

// check is the watchdog's liveness check of a unit, as the agent can run it
// without anybody's help. Units without one are judged by systemd alone.
func (s *Server) wdCheck(ctx context.Context, unit string) checkResult {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	switch unit {
	case "kamailio-pcscf.service", "kamailio-icscf.service", "kamailio-scscf.service":
		role := kamRoleOf(unit)
		res := checkResult{Name: "SIP OPTIONS on its own listener"}
		l := firstUDPListener(unit)
		if l == nil {
			// Nothing to probe yet (still binding): not a verdict either way.
			res.Name = ""
			return res
		}
		if err := sipProbe(ctx, l.Addr, l.Port, 3*time.Second); err != nil {
			res.Detail = err.Error()
			return res
		}
		res.OK = true
		if role != "pcscf" {
			s.diameterStuck(ctx, role, &res)
		}
		return res
	case "rtpengine-daemon.service":
		res := checkResult{Name: "rtpengine control (ng) ping"}
		raw, err := s.rtpNG(ctx, agentapi.RtpengineRequest{Command: "ping"})
		if err != nil {
			res.Detail = err.Error()
			return res
		}
		_ = raw
		res.OK = true
		return res
	case "pyhss-api.service":
		res := checkResult{Name: "HTTP API on 127.0.0.1:8080"}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8080/", nil)
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			res.Detail = err.Error()
			return res
		}
		_ = resp.Body.Close()
		res.OK = true
		return res
	}
	return checkResult{}
}

func firstUDPListener(unit string) *agentapi.Listener {
	for _, l := range unitListeners(unit, readSockets()) {
		if l.Proto == "udp" {
			l := l
			return &l
		}
	}
	return nil
}

// diameterStuck sets res.Stuck when a Diameter peer of a CSCF stays closed
// although its TCP port answers: the connection won't recover by itself.
// Peers whose port does not answer are the peer's or the network's fault:
// restarting this side would not help, so nothing is claimed.
func (s *Server) diameterStuck(ctx context.Context, role string, res *checkResult) {
	raw, err := s.kamCall(ctx, role, "cdp.list_peers", nil)
	if err != nil {
		return
	}
	xml, _ := os.ReadFile("/etc/kamailio_" + role + "/" + role + ".xml")
	ports := peerPorts(string(xml))
	for _, p := range ims.ParseCDPPeers(json.RawMessage(raw), role) {
		if p.Up || p.Disabled || p.State != "Closed" {
			continue
		}
		pp, ok := ports[p.Peer]
		if !ok || pp.SCTP {
			continue
		}
		var d net.Dialer
		dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		c, err := d.DialContext(dctx, "tcp", net.JoinHostPort(p.Peer, pp.Port))
		cancel()
		if err != nil {
			continue
		}
		_ = c.Close()
		res.Stuck = fmt.Sprintf("Diameter peer %s is closed although its port %s answers", p.Peer, pp.Port)
		res.StuckKey = p.Peer
		return
	}
}

// liveEnv is the watchdog's view of this host.
func (s *Server) liveEnv() wdEnv {
	return wdEnv{
		now: time.Now,
		status: func(ctx context.Context, unit string) (agentapi.UnitStatus, string, error) {
			st, err := s.units.status(ctx, unit)
			if err != nil {
				return st, "", err
			}
			result := ""
			_ = s.units.with(ctx, func(c *sd.Conn) error {
				if sp, err := c.GetUnitTypePropertiesContext(ctx, unit, "Service"); err == nil {
					result = propString(sp, "Result")
				}
				return nil
			})
			return st, result, nil
		},
		act: func(ctx context.Context, unit, action string) error {
			ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
			defer cancel()
			ch := make(chan string, 1)
			err := s.units.with(ctx, func(c *sd.Conn) error {
				if strings.HasPrefix(action, "reset-failed") {
					if err := c.ResetFailedUnitContext(ctx, unit); err != nil {
						return err
					}
					_, err := c.StartUnitContext(ctx, unit, "replace", ch)
					return err
				}
				_, err := c.RestartUnitContext(ctx, unit, "replace", ch)
				return err
			})
			if err != nil {
				return err
			}
			select {
			case r := <-ch:
				if r != "done" {
					return fmt.Errorf("systemd job %s", r)
				}
			case <-ctx.Done():
				return fmt.Errorf("timed out")
			}
			return nil
		},
		check: s.wdCheck,
	}
}
