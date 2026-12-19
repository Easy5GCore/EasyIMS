package agent

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// The agent only touches files and units on these allow-lists. They are
// compiled in deliberately: a compromised easyims-api must not be able to
// widen them.

// allowedPathPrefixes are directory prefixes (ending in "/") or exact files.
var allowedPathPrefixes = []string{
	"/etc/easyims/",
	"/etc/kamailio/",
	"/etc/kamailio_pcscf/",
	"/etc/kamailio_icscf/",
	"/etc/kamailio_scscf/",
	"/etc/kamailio_tas/",
	"/etc/easyims-mmtel/",
	// The charging gateway (ADR-0031 amendment).
	"/etc/easyims-chfgw/",
	// The MMS phone gateway (MM1) (ADR-0030).
	"/etc/easyims-mm1/",
	"/etc/kamailio_sbc/",
	"/etc/pyhss/",
	"/opt/pyhss/config.yaml",
	"/opt/pyhss/default_ifc.xml",
	"/opt/pyhss/default_sh_user_data.xml",
	"/etc/rtpengine/",
	"/etc/default/rtpengine-daemon",
	"/etc/bind/",
	"/etc/hosts",
	"/etc/redis/redis.conf",
	"/etc/mysql/mariadb.conf.d/",
	"/etc/chrony/",
	"/etc/nftables.d/easyims.nft",
	"/etc/systemd/network/",
	"/etc/systemd/resolved.conf.d/easyims-dns.conf",
	"/etc/systemd/system/",
	// Monitoring (ADR-0019).
	"/etc/prometheus/",
	"/etc/default/prometheus",
	"/etc/default/prometheus-node-exporter",
	"/etc/default/prometheus-mysqld-exporter",
	"/etc/default/prometheus-redis-exporter",
	"/etc/grafana/",
	// The PSTN gateway (research note 14).
	"/etc/asterisk/",
	// The built-in SMSC (ADR-0027).
	"/etc/vectorcore-smsc/",
	// The MMSC (ADR-0030).
	"/etc/vectorcore-mmsc/",
	// The MMTel conference focus (ADR-0029).
	"/etc/asterisk-conference/",
	"/etc/asterisk-voicemail/",
}

// allowedSystemdUnitFile restricts /etc/systemd/system to EasyIMS-related
// units and drop-in directories.
var allowedUnitPrefixes = []string{"easyims", "kamailio", "pyhss", "rtpengine", "mariadb", "redis-server", "named", "bind9", "chrony", "asterisk", "vectorcore-smsc", "vectorcore-mmsc"}

// allowedUnitPatterns are glob patterns for units the agent may query and control.
var allowedUnitPatterns = []string{
	"easyims*.service",
	"kamailio*.service",
	"pyhss*.service",
	"rtpengine*.service",
	"mariadb.service",
	"redis-server.service",
	"named.service",
	"bind9.service",
	"chrony.service",
	"nftables.service",
	"systemd-networkd.service",
	"systemd-resolved.service",
	"prometheus.service",
	"prometheus-*-exporter.service",
	"frr.service",
	"grafana-server.service",
	"asterisk.service",
	"vectorcore-smsc.service",
	"vectorcore-mmsc.service",
	"asterisk-conference.service",
	"asterisk-voicemail.service",
}

var errForbidden = errors.New("path is not on the agent allow-list")

// checkPath cleans p and verifies it (and, after resolving symlinks, its
// real location) is allowed.
func checkPath(p string) (string, error) {
	if p == "" || !filepath.IsAbs(p) {
		return "", errors.New("absolute path required")
	}
	clean := filepath.Clean(p)
	if !pathAllowed(clean) {
		return "", errForbidden
	}
	// Resolve symlinks of the existing part of the path so that a link
	// inside an allowed directory can't point outside it.
	real, err := resolveExisting(clean)
	if err != nil {
		return "", err
	}
	if !pathAllowed(real) {
		return "", errForbidden
	}
	return clean, nil
}

// checkDir is checkPath for a directory to list: the allowed directory
// roots themselves (e.g. /etc/kamailio_pcscf) are accepted too.
func checkDir(p string) (string, error) {
	if p == "" || !filepath.IsAbs(p) {
		return "", errors.New("absolute path required")
	}
	clean := filepath.Clean(p)
	ok := func(x string) bool { return dirRootAllowed(x) || pathAllowed(x) }
	if !ok(clean) {
		return "", errForbidden
	}
	real, err := resolveExisting(clean)
	if err != nil {
		return "", err
	}
	if !ok(real) {
		return "", errForbidden
	}
	return clean, nil
}

func dirRootAllowed(p string) bool {
	if p == "/etc/systemd/system" {
		return false // listed per unit, never wholesale
	}
	for _, pre := range allowedPathPrefixes {
		if strings.HasSuffix(pre, "/") && p+"/" == pre {
			return true
		}
	}
	return false
}

func resolveExisting(p string) (string, error) {
	cur := p
	var rest []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			r, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			for i := len(rest) - 1; i >= 0; i-- {
				r = filepath.Join(r, rest[i])
			}
			return r, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p, nil
		}
		rest = append(rest, filepath.Base(cur))
		cur = parent
	}
}

func pathAllowed(p string) bool {
	for _, pre := range allowedPathPrefixes {
		if strings.HasSuffix(pre, "/") {
			if !strings.HasPrefix(p+"/", pre) || p+"/" == pre {
				continue
			}
			if pre == "/etc/systemd/system/" {
				return systemdPathAllowed(strings.TrimPrefix(p, pre))
			}
			return true
		}
		if p == pre {
			return true
		}
	}
	return false
}

func systemdPathAllowed(rel string) bool {
	first := strings.SplitN(rel, "/", 2)[0]
	for _, pre := range allowedUnitPrefixes {
		if strings.HasPrefix(first, pre) {
			return true
		}
	}
	return false
}

// unitAllowed reports whether a unit name matches the allow-list.
func unitAllowed(name string) bool {
	if strings.ContainsAny(name, "/\\ ") {
		return false
	}
	for _, pat := range allowedUnitPatterns {
		if ok, _ := path.Match(pat, name); ok {
			return true
		}
	}
	return false
}

// allowedCommands are the only commands the agent runs that nothing else
// pins down (the others are fixed in their own handlers). Each entry is the
// exact program and arguments.
var allowedCommands = [][]string{
	// The operator reboot (System, Host): a transient timer, five seconds out.
	{"systemd-run", "--unit=easyims-reboot", "--description=EasyIMS operator reboot", "--on-active=5s", "/usr/bin/systemctl", "reboot"},
}

// commandAllowed reports whether name with args is exactly an allowed command.
func commandAllowed(name string, args []string) bool {
	want := append([]string{name}, args...)
	for _, c := range allowedCommands {
		if slices.Equal(c, want) {
			return true
		}
	}
	return false
}
