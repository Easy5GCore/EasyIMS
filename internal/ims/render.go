package ims

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/paulmataruso/easyims/internal/configengine"
)

//go:embed all:templates
var templates embed.FS

// File is a rendered file and where it goes.
type File struct {
	Path      string `json:"path"`
	Component string `json:"component"`
	Content   string `json:"content"`
	Mode      uint32 `json:"mode"`
	Owner     string `json:"owner"`
	Group     string `json:"group"`
	// Unit marks systemd unit files (daemon-reload needed).
	Unit bool `json:"unit,omitempty"`
	// Delete removes the file if it exists.
	Delete bool `json:"delete,omitempty"`
	// rendered is EasyIMS's own rendering when Content holds a merge with
	// the admin's edits; it becomes the next base.
	rendered string
}

type mapping struct {
	src, dst, component string
	mode                uint32
	owner, group        string
}

// layout maps template sources to destinations.
func layout() []mapping {
	var m []mapping
	kam := func(role string, extra ...string) {
		dir := "/etc/kamailio_" + role
		// The routing script is static, or a template where parts of it
		// depend on the site (the additional home domains).
		main := "kamailio_" + role + "/kamailio_" + role + ".cfg"
		if _, err := fs.Stat(templates, path.Join("templates", main+".tmpl")); err == nil {
			main += ".tmpl"
		}
		m = append(m, mapping{main, dir + "/kamailio_" + role + ".cfg", role, 0o640, "root", "kamailio"})
		m = append(m, mapping{"kamailio_" + role + "/" + role + ".cfg.tmpl", dir + "/" + role + ".cfg", role, 0o640, "root", "kamailio"})
		m = append(m, mapping{"kamailio_" + role + "/" + role + ".xml.tmpl", dir + "/" + role + ".xml", role, 0o640, "root", "kamailio"})
		for _, e := range extra {
			dst := strings.TrimSuffix(e, ".tmpl")
			m = append(m, mapping{"kamailio_" + role + "/" + e, dir + "/" + dst, role, 0o640, "root", "kamailio"})
		}
		m = append(m, mapping{"systemd/kamailio-" + role + ".service", "/etc/systemd/system/kamailio-" + role + ".service", role, 0o644, "root", "root"})
	}
	kam("pcscf", "dispatcher.list.tmpl", "route/register.cfg", "route/rtp.cfg", "route/mo.cfg.tmpl", "route/mt.cfg")
	kam("icscf")
	kam("scscf", "dispatcher.list.tmpl", "CxDataType_Rel7.xsd", "pstn.cfg.tmpl")
	m = append(m,
		mapping{"pyhss/config.yaml.tmpl", "/etc/pyhss/config.yaml", "pyhss", 0o640, "root", "pyhss"},
		mapping{"pyhss/default_ifc.xml.tmpl", "/opt/pyhss/default_ifc.xml", "pyhss", 0o644, "root", "root"},
		mapping{"pyhss/default_sh_user_data.xml.tmpl", "/opt/pyhss/default_sh_user_data.xml", "pyhss", 0o644, "root", "root"},
		mapping{"rtpengine/rtpengine.conf.tmpl", "/etc/rtpengine/rtpengine.conf", "rtpengine", 0o644, "root", "root"},
		mapping{"mariadb/90-easyims.cnf.tmpl", "/etc/mysql/mariadb.conf.d/90-easyims.cnf", "mariadb", 0o644, "root", "root"},
	)
	for _, s := range []string{"hss", "diameter", "api"} {
		m = append(m, mapping{"systemd/pyhss-" + s + ".service", "/etc/systemd/system/pyhss-" + s + ".service", "pyhss", 0o644, "root", "root"})
	}
	return m
}

func funcs() template.FuncMap {
	return template.FuncMap{
		// secret renders the placeholder the config engine would produce when
		// reading the file back, so revisions match what was written.
		"secret": func(component, path, key string) string {
			return "«secret:" + configengine.SecretName(component, path, key) + "»"
		},
		// regexQuote escapes text for a regular expression (iFC RequestURI
		// trigger points are POSIX regular expressions).
		"regexQuote": regexp.QuoteMeta,
		// sipReason is the standard reason phrase of a SIP response code.
		"sipReason": sipReason,
		// isIPv6 tells an IPv6 address from an IPv4 one (Kamailio has a
		// parameter per family, e.g. tcp_source_ipv4 and tcp_source_ipv6).
		"isIPv6": isIPv6,
		// sipHost is an address as a Kamailio listen line or SIP URI takes
		// it: an IPv6 one in brackets.
		"sipHost": func(a string) string {
			if isIPv6(a) {
				return "[" + a + "]"
			}
			return a
		},
	}
}

// isIPv6 reports whether a is an IPv6 address (an IPv4-mapped one counts
// as IPv4).
func isIPv6(a string) bool {
	ip, err := netip.ParseAddr(strings.TrimSpace(a))
	return err == nil && ip.Is6() && !ip.Is4In6()
}

// sipReason is the RFC 3261 reason phrase of the response codes EasyIMS
// sends itself.
func sipReason(code int) string {
	switch code {
	case 402:
		return "Payment Required"
	case 403:
		return "Forbidden"
	case 480:
		return "Temporarily Unavailable"
	case 486:
		return "Busy Here"
	case 500:
		return "Server Internal Error"
	case 503:
		return "Service Unavailable"
	}
	return "Rejected"
}

// Render produces every IMS file for the site. Static files are copied
// verbatim; *.tmpl files are templates with [[ ]] delimiters (Kamailio
// and pyHSS's Jinja syntax use braces).
func Render(s Site) ([]File, error) {
	s.Normalize()
	if err := s.Validate(); err != nil {
		return nil, err
	}
	out, err := renderMappings(layout(), s)
	if err != nil {
		return nil, err
	}
	mon, err := observabilityFiles(s)
	if err != nil {
		return nil, err
	}
	out = append(out, mon...)
	out = append(out, dnsFiles(s)...)
	out = append(out, asteriskFiles(s)...)
	out = append(out, smscFiles(s)...)
	mm, err := mmtelFiles(s)
	if err != nil {
		return nil, err
	}
	out = append(out, mm...)
	out = append(out, conferenceFiles(s)...)
	ms, err := mmsFiles(s)
	if err != nil {
		return nil, err
	}
	out = append(out, ms...)
	out = append(out, voicemailFiles(s)...)
	cg, err := chargingFiles(s)
	if err != nil {
		return nil, err
	}
	out = append(out, cg...)
	return out, nil
}

// renderMappings renders each mapping with data.
func renderMappings(ms []mapping, data any) ([]File, error) {
	var out []File
	for _, m := range ms {
		b, err := fs.ReadFile(templates, path.Join("templates", m.src))
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", m.src, err)
		}
		content := string(b)
		if strings.HasSuffix(m.src, ".tmpl") {
			t, err := template.New(m.src).Delims("[[", "]]").Option("missingkey=error").Funcs(funcs()).Parse(content)
			if err != nil {
				return nil, fmt.Errorf("template %s: %w", m.src, err)
			}
			var buf bytes.Buffer
			if err := t.Execute(&buf, data); err != nil {
				return nil, fmt.Errorf("render %s: %w", m.src, err)
			}
			content = buf.String()
		}
		out = append(out, File{Path: m.dst, Component: m.component, Content: content, Mode: m.mode, Owner: m.owner, Group: m.group,
			Unit: strings.HasPrefix(m.dst, "/etc/systemd/system/")})
	}
	return out, nil
}

// Hosts markers delimit the block EasyIMS manages in /etc/hosts.
const (
	HostsBegin = "# BEGIN EasyIMS managed block: edit in Configuration → IMS setup"
	HostsEnd   = "# END EasyIMS managed block"
)

// HostsBlock returns the /etc/hosts entries: every IMS name in hosts
// mode, and in BIND mode only names outside the managed zones (such as an
// Open5GS PCRF called pcrf.localdomain). An empty block removes it.
func HostsBlock(s Site) string {
	s.Normalize()
	names := hostNames(s)
	switch s.DNS.Mode {
	case "bind":
		names = outOfZone(s)
	case "easydns":
		// EasyDNS serves the zones: only names outside them and the
		// loopback names (which stay local to this host) are written.
		keep := outOfZone(s)
		for _, h := range names {
			if isLoopbackIP(h.ip) && !slices.Contains(keep, h) {
				keep = append(keep, h)
			}
		}
		names = keep
	}
	var lines []string
	for _, h := range names {
		if h.ip != "" {
			line := fmt.Sprintf("%-15s %s", h.ip, h.fqdn)
			if m := nameMark(s, h.fqdn); m != "" {
				line += " # " + m
			}
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return HostsBegin + "\n" + strings.Join(lines, "\n") + "\n" + HostsEnd + "\n"
}

// SpliceHosts replaces (or appends) the managed block in a hosts file.
func SpliceHosts(current, block string) string {
	start := strings.Index(current, HostsBegin)
	end := strings.Index(current, HostsEnd)
	if start >= 0 && end > start {
		end += len(HostsEnd)
		if end < len(current) && current[end] == '\n' {
			end++
		}
		if block == "" {
			// Drop the blank line SpliceHosts put before the block.
			head := strings.TrimSuffix(current[:start], "\n")
			if !strings.HasSuffix(head, "\n") && head != "" {
				head += "\n"
			}
			return head + current[end:]
		}
		return current[:start] + block + current[end:]
	}
	if block == "" {
		return current
	}
	if current != "" && !strings.HasSuffix(current, "\n") {
		current += "\n"
	}
	return current + "\n" + block
}
