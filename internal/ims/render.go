package ims

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"path"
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
		m = append(m, mapping{"kamailio_" + role + "/kamailio_" + role + ".cfg", dir + "/kamailio_" + role + ".cfg", role, 0o640, "root", "kamailio"})
		m = append(m, mapping{"kamailio_" + role + "/" + role + ".cfg.tmpl", dir + "/" + role + ".cfg", role, 0o640, "root", "kamailio"})
		m = append(m, mapping{"kamailio_" + role + "/" + role + ".xml.tmpl", dir + "/" + role + ".xml", role, 0o640, "root", "kamailio"})
		for _, e := range extra {
			dst := strings.TrimSuffix(e, ".tmpl")
			m = append(m, mapping{"kamailio_" + role + "/" + e, dir + "/" + dst, role, 0o640, "root", "kamailio"})
		}
		m = append(m, mapping{"systemd/kamailio-" + role + ".service", "/etc/systemd/system/kamailio-" + role + ".service", role, 0o644, "root", "root"})
	}
	kam("pcscf", "dispatcher.list.tmpl", "route/register.cfg", "route/rtp.cfg", "route/mo.cfg", "route/mt.cfg")
	kam("icscf")
	kam("scscf", "dispatcher.list.tmpl", "CxDataType_Rel7.xsd")
	m = append(m,
		mapping{"pyhss/config.yaml.tmpl", "/etc/pyhss/config.yaml", "pyhss", 0o640, "root", "pyhss"},
		mapping{"pyhss/default_ifc.xml.tmpl", "/opt/pyhss/default_ifc.xml", "pyhss", 0o644, "root", "root"},
		mapping{"pyhss/default_sh_user_data.xml.tmpl", "/opt/pyhss/default_sh_user_data.xml", "pyhss", 0o644, "root", "root"},
		mapping{"rtpengine/rtpengine.conf.tmpl", "/etc/rtpengine/rtpengine.conf", "rtpengine", 0o644, "root", "root"},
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
	}
}

// Render produces every IMS file for the site. Static files are copied
// verbatim; *.tmpl files are templates with [[ ]] delimiters (Kamailio
// and pyHSS's Jinja syntax use braces).
func Render(s Site) ([]File, error) {
	s.Normalize()
	if err := s.Validate(); err != nil {
		return nil, err
	}
	var out []File
	for _, m := range layout() {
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
			if err := t.Execute(&buf, s); err != nil {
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

// HostsBlock returns the names the IMS roles resolve to (DNS-less mode).
func HostsBlock(s Site) string {
	s.Normalize()
	var b strings.Builder
	b.WriteString(HostsBegin + "\n")
	line := func(ip, name string) {
		if ip != "" {
			fmt.Fprintf(&b, "%-15s %s\n", ip, name)
		}
	}
	line(s.PCSCF.IP, "pcscf."+s.Domain)
	line(s.PCSCF.IP, s.Domain)
	line(s.ICSCF.IP, "icscf."+s.Domain)
	line(s.SCSCF.IP, "scscf."+s.Domain)
	line(s.HSS.IP, "hss."+s.Domain)
	if s.SMSC.Enabled {
		line(s.SMSC.IP, "smsc."+s.Domain)
	}
	if s.Rx.Enabled && s.Rx.PeerIP != "" {
		line(s.Rx.PeerIP, s.Rx.PeerFQDN)
	}
	line(s.PCSCF.IP, "ocs."+s.EPCRealm)
	b.WriteString(HostsEnd + "\n")
	return b.String()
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
		return current[:start] + block + current[end:]
	}
	if current != "" && !strings.HasSuffix(current, "\n") {
		current += "\n"
	}
	return current + "\n" + block
}
