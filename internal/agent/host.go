package agent

import (
	"bufio"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/version"
)

func (s *Server) handleHost(w http.ResponseWriter, _ *http.Request) {
	h := agentapi.HostInfo{CPUs: runtime.NumCPU(), AgentVersion: version.Version}
	h.Hostname, _ = os.Hostname()
	var u unix.Utsname
	if unix.Uname(&u) == nil {
		h.Kernel = unix.ByteSliceToString(u.Release[:])
	}
	h.OS = osPrettyName()
	h.Interfaces = hostInterfaces()
	h.Disks = hostDisks()
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			h.UptimeSeconds, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(b)); len(f) >= 3 {
			h.Load1, _ = strconv.ParseFloat(f[0], 64)
			h.Load5, _ = strconv.ParseFloat(f[1], 64)
			h.Load15, _ = strconv.ParseFloat(f[2], 64)
		}
	}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) < 2 {
				continue
			}
			v, _ := strconv.ParseUint(fs[1], 10, 64)
			switch fs[0] {
			case "MemTotal:":
				h.MemTotal = v * 1024
			case "MemAvailable:":
				h.MemAvailable = v * 1024
			}
		}
		_ = f.Close()
	}
	writeJSON(w, h)
}

func osPrettyName() string {
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// hostDisks sizes the file systems holding /, /var/lib and /var/log, each
// once (by file system id).
func hostDisks() []agentapi.HostDisk {
	out := []agentapi.HostDisk{}
	seen := map[unix.Fsid]bool{}
	for _, m := range []string{"/", "/var/lib", "/var/log"} {
		var st unix.Statfs_t
		if unix.Statfs(m, &st) != nil || seen[st.Fsid] {
			continue
		}
		seen[st.Fsid] = true
		bs := uint64(st.Bsize)
		out = append(out, agentapi.HostDisk{Mount: m, Total: st.Blocks * bs, Free: st.Bavail * bs})
	}
	return out
}

func hostInterfaces() []agentapi.HostInterface {
	out := []agentapi.HostInterface{}
	ifs, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, i := range ifs {
		hi := agentapi.HostInterface{Name: i.Name, Up: i.Flags&net.FlagUp != 0, Loopback: i.Flags&net.FlagLoopback != 0,
			MAC: i.HardwareAddr.String(), MTU: i.MTU, Addresses: []string{}}
		if addrs, err := i.Addrs(); err == nil {
			for _, a := range addrs {
				hi.Addresses = append(hi.Addresses, a.String())
			}
		}
		out = append(out, hi)
	}
	return out
}
