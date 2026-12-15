package agent

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// handleListeners answers POST /v1/listeners: the TCP sockets in LISTEN
// state and the bound UDP sockets of each named unit's processes. A unit's
// processes are the members of its cgroup; their sockets are matched by
// inode against /proc/net/{tcp,tcp6,udp,udp6}. Read-only.
func (s *Server) handleListeners(w http.ResponseWriter, r *http.Request) {
	var req agentapi.UnitsRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	if len(req.Units) > 64 {
		writeErr(w, http.StatusBadRequest, "invalid", fmt.Errorf("at most 64 units"))
		return
	}
	socks := readSockets()
	out := agentapi.ListenersResponse{Units: []agentapi.UnitListeners{}}
	for _, u := range req.Units {
		if !unitAllowed(u) {
			writeErr(w, http.StatusForbidden, "forbidden", fmt.Errorf("unit %q is not allowed", u))
			return
		}
		out.Units = append(out.Units, agentapi.UnitListeners{Unit: u, Listeners: unitListeners(u, socks)})
	}
	writeJSON(w, out)
}

// sockInfo is a listening socket found in /proc/net.
type sockInfo struct {
	proto string
	addr  string
	port  uint16
}

// unitListeners lists the sockets owned by the processes of a unit, sorted
// and without duplicates.
func unitListeners(unit string, socks map[uint64]sockInfo) []agentapi.Listener {
	out := []agentapi.Listener{}
	base := "/sys/fs/cgroup/system.slice/" + unit
	procs, _ := filepath.Glob(base + "/cgroup.procs")
	sub, _ := filepath.Glob(base + "/*/cgroup.procs")
	seenPID := map[string]bool{}
	seen := map[agentapi.Listener]bool{}
	for _, f := range append(procs, sub...) {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, pid := range strings.Fields(string(b)) {
			if seenPID[pid] {
				continue
			}
			seenPID[pid] = true
			fds, err := os.ReadDir("/proc/" + pid + "/fd")
			if err != nil {
				continue
			}
			for _, fd := range fds {
				l, err := os.Readlink("/proc/" + pid + "/fd/" + fd.Name())
				if err != nil || !strings.HasPrefix(l, "socket:[") {
					continue
				}
				ino, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(l, "socket:["), "]"), 10, 64)
				if err != nil {
					continue
				}
				if si, ok := socks[ino]; ok {
					li := agentapi.Listener{Proto: si.proto, Addr: si.addr, Port: si.port}
					if !seen[li] {
						seen[li] = true
						out = append(out, li)
					}
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Proto != out[j].Proto {
			return out[i].Proto < out[j].Proto
		}
		if out[i].Port != out[j].Port {
			return out[i].Port < out[j].Port
		}
		return out[i].Addr < out[j].Addr
	})
	return out
}

// readSockets reads the listening TCP and bound UDP sockets, by inode.
func readSockets() map[uint64]sockInfo {
	m := map[uint64]sockInfo{}
	for _, f := range []struct{ file, proto string }{
		{"/proc/net/tcp", "tcp"}, {"/proc/net/tcp6", "tcp"}, {"/proc/net/udp", "udp"}, {"/proc/net/udp6", "udp"},
	} {
		b, err := os.ReadFile(f.file)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n")[1:] {
			if ino, si, ok := parseSockLine(line, f.proto); ok {
				m[ino] = si
			}
		}
	}
	return m
}

// parseSockLine parses one line of /proc/net/{tcp,udp}[6]: TCP lines only
// when LISTEN (0A); UDP lines when bound (07, the unconnected state).
func parseSockLine(line, proto string) (uint64, sockInfo, bool) {
	f := strings.Fields(line)
	if len(f) < 10 {
		return 0, sockInfo{}, false
	}
	state := f[3]
	if (proto == "tcp" && state != "0A") || (proto == "udp" && state != "07") {
		return 0, sockInfo{}, false
	}
	host, portHex, ok := strings.Cut(f[1], ":")
	if !ok {
		return 0, sockInfo{}, false
	}
	port, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil {
		return 0, sockInfo{}, false
	}
	ino, err := strconv.ParseUint(f[9], 10, 64)
	if err != nil || ino == 0 {
		return 0, sockInfo{}, false
	}
	addr := procAddr(host)
	if addr == "" {
		return 0, sockInfo{}, false
	}
	return ino, sockInfo{proto: proto, addr: addr, port: uint16(port)}, true
}

// procAddr decodes a /proc/net address: 8 hex digits (IPv4, host byte
// order) or 32 (IPv6, four host-order words).
func procAddr(h string) string {
	b := make([]byte, len(h)/2)
	for i := range b {
		v, err := strconv.ParseUint(h[2*i:2*i+2], 16, 8)
		if err != nil {
			return ""
		}
		b[i] = byte(v)
	}
	switch len(b) {
	case 4:
		return net.IPv4(b[3], b[2], b[1], b[0]).String()
	case 16:
		ip := make(net.IP, 16)
		for w := 0; w < 4; w++ {
			for k := 0; k < 4; k++ {
				ip[4*w+k] = b[4*w+3-k]
			}
		}
		return ip.String()
	}
	return ""
}
