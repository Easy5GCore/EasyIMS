package agent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// ipsecCounts counts the P-CSCF's IPsec security associations with UEs.
//
// The kernel's SA table holds the encryption and integrity keys of every
// UE. They must never leave this function: it reads `ip xfrm state list
// nokeys`, which prints the table without them, keeps nothing but the
// addresses and ports of each SA's selector, and returns counts only. The
// output is never logged, not even in an error.
func ipsecCounts(ctx context.Context, req agentapi.IPsecRequest) (*agentapi.IPsecCounts, error) {
	local, ports, err := ipsecFilter(req)
	if err != nil {
		return nil, badReq{err}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ip", "xfrm", "state", "list", "nokeys")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, errors.New("ip xfrm state list failed")
	}
	c := countSAs(out.Bytes(), local, ports)
	return &c, nil
}

func ipsecFilter(req agentapi.IPsecRequest) ([]netip.Addr, []agentapi.PortSpan, error) {
	if len(req.Addresses) == 0 || len(req.Addresses) > 8 {
		return nil, nil, errors.New("give 1 to 8 P-CSCF addresses")
	}
	if len(req.Ports) == 0 || len(req.Ports) > 8 {
		return nil, nil, errors.New("give 1 to 8 P-CSCF IPsec port ranges")
	}
	var local []netip.Addr
	for _, a := range req.Addresses {
		ip, err := netip.ParseAddr(a)
		if err != nil {
			return nil, nil, fmt.Errorf("address %q is not an IP address", a)
		}
		local = append(local, ip.Unmap())
	}
	for _, p := range req.Ports {
		if p.From < 1 || p.To > 65535 || p.From > p.To {
			return nil, nil, fmt.Errorf("port range %d-%d is not valid", p.From, p.To)
		}
	}
	return local, req.Ports, nil
}

func inSpans(spans []agentapi.PortSpan, port int) bool {
	return slices.ContainsFunc(spans, func(s agentapi.PortSpan) bool { return port >= s.From && port <= s.To })
}

// countSAs reads `ip xfrm state list nokeys`. Each SA starts with an
// unindented "src A dst B" line; its selector line reads
// "sel src A/32 dst B/32 sport P dport Q". An SA is the P-CSCF's when one
// end of the selector is a P-CSCF address on one of its IPsec ports; the
// other end is the UE.
func countSAs(out []byte, local []netip.Addr, ports []agentapi.PortSpan) agentapi.IPsecCounts {
	var c agentapi.IPsecCounts
	ues := map[netip.Addr]bool{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	inSA := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "src ") {
			c.Total++
			inSA = true
			continue
		}
		f := strings.Fields(line)
		if !inSA || len(f) < 2 || f[0] != "sel" {
			continue
		}
		sel := map[string]string{}
		for i := 1; i+1 < len(f); i += 2 {
			sel[f[i]] = f[i+1]
		}
		src, sOK := selAddr(sel["src"])
		dst, dOK := selAddr(sel["dst"])
		sport, _ := strconv.Atoi(sel["sport"])
		dport, _ := strconv.Atoi(sel["dport"])
		switch {
		case sOK && dOK && slices.Contains(local, dst) && inSpans(ports, dport):
			c.Inbound++
			ues[src] = true
		case sOK && dOK && slices.Contains(local, src) && inSpans(ports, sport):
			c.Outbound++
			ues[dst] = true
		}
		inSA = false
	}
	c.SAs = c.Inbound + c.Outbound
	c.UEs = len(ues)
	return c
}

// selAddr reads a selector address, A or A/len.
func selAddr(s string) (netip.Addr, bool) {
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

func (s *Server) handleIPsec(w http.ResponseWriter, r *http.Request) {
	var req agentapi.IPsecRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	c, err := ipsecCounts(r.Context(), req)
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "bad_request", err)
			return
		}
		writeErr(w, http.StatusBadGateway, "unavailable", err)
		return
	}
	writeJSON(w, c)
}
