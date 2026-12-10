// Package hostcfg manages host settings EasyIMS owns besides the network:
// time (chrony), hostname and timezone.
package hostcfg

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// TimeSettings is EasyIMS's chrony configuration.
type TimeSettings struct {
	// UbuntuPools keeps Ubuntu's NTS pools as sources.
	UbuntuPools bool         `json:"ubuntu_pools"`
	Servers     []TimeServer `json:"servers"`
	// Allow lists networks that may use this host as their time server
	// (for example eNodeBs/gNodeBs). Empty: the host serves no one.
	Allow []string `json:"allow"`
	// LocalStratum keeps serving time while no source is reachable (0: off).
	LocalStratum int `json:"local_stratum" minimum:"0" maximum:"15"`
}

// TimeServer is one NTP source.
type TimeServer struct {
	Host   string `json:"host"`
	Pool   bool   `json:"pool" doc:"A DNS name for several servers"`
	NTS    bool   `json:"nts" doc:"Authenticate with Network Time Security"`
	Prefer bool   `json:"prefer"`
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9\-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9\-]{0,61}[A-Za-z0-9])?)*$`)

// Validate checks the settings.
func (t TimeSettings) Validate() error {
	if !t.UbuntuPools && len(t.Servers) == 0 {
		return errors.New("add at least one time server, or keep Ubuntu's pools")
	}
	seen := map[string]bool{}
	for _, s := range t.Servers {
		h := strings.TrimSpace(s.Host)
		if _, err := netip.ParseAddr(h); err != nil && !hostRe.MatchString(h) {
			return fmt.Errorf("%q is not a hostname or IP address", s.Host)
		}
		if seen[h] {
			return fmt.Errorf("%s is listed twice", h)
		}
		seen[h] = true
	}
	for _, a := range t.Allow {
		if _, err := netip.ParsePrefix(a); err != nil {
			if _, err := netip.ParseAddr(a); err != nil {
				return fmt.Errorf("%q is not a network (CIDR) or address", a)
			}
		}
	}
	if t.LocalStratum < 0 || t.LocalStratum > 15 {
		return errors.New("local stratum is 1-15, or 0 for off")
	}
	return nil
}

const header = "# Managed by EasyIMS (System → Time). Changes made here are shown in the GUI.\n"

// Render returns chrony's sources.d and conf.d files.
func (t TimeSettings) Render() (sources, conf string) {
	var b strings.Builder
	b.WriteString(header)
	for _, s := range t.Servers {
		kind := "server"
		opts := " iburst"
		if s.Pool {
			kind = "pool"
			opts += " maxsources 4"
		}
		if s.NTS {
			opts += " nts"
		}
		if s.Prefer {
			opts += " prefer"
		}
		fmt.Fprintf(&b, "%s %s%s\n", kind, strings.TrimSpace(s.Host), opts)
	}
	sources = b.String()
	b.Reset()
	b.WriteString(header)
	for _, a := range t.Allow {
		fmt.Fprintf(&b, "allow %s\n", a)
	}
	if t.LocalStratum > 0 {
		fmt.Fprintf(&b, "local stratum %d\n", t.LocalStratum)
	}
	conf = b.String()
	return sources, conf
}

// ParseTime reads the settings back from EasyIMS's files.
func ParseTime(sources, conf string, ubuntuPools bool) TimeSettings {
	t := TimeSettings{UbuntuPools: ubuntuPools, Servers: []TimeServer{}, Allow: []string{}}
	for _, l := range strings.Split(sources, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || (f[0] != "server" && f[0] != "pool") {
			continue
		}
		s := TimeServer{Host: f[1], Pool: f[0] == "pool"}
		for _, o := range f[2:] {
			switch o {
			case "nts":
				s.NTS = true
			case "prefer":
				s.Prefer = true
			}
		}
		t.Servers = append(t.Servers, s)
	}
	for _, l := range strings.Split(conf, "\n") {
		f := strings.Fields(l)
		switch {
		case len(f) == 2 && f[0] == "allow":
			t.Allow = append(t.Allow, f[1])
		case len(f) == 3 && f[0] == "local" && f[1] == "stratum":
			t.LocalStratum, _ = strconv.Atoi(f[2])
		}
	}
	return t
}
