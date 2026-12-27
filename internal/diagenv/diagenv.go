// Package diagenv tells the shared diagnostics package (EasyCore-HA diag) what EasyIMS is: its
// units, configuration files, secrets and state. The agent (root) registers the diag kinds from
// it and the API builds the Manager from the same Config.
package diagenv

import (
	"context"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/diag"

	"github.com/paulmataruso/easyims/internal/appconfig"
	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
	"github.com/paulmataruso/easyims/internal/version"
)

// Units are the units whose journal and status the diagnostics may read: the EasyIMS services
// and the IMS stack (the agent's allowed unit patterns, spelled out).
var Units = []string{
	"easyims-api.service", "easyims-agent.service", "easyims-ha.service", "easyims-firewall.service",
	"easyims-net-guard.service", "easyims-host-guard.service", "easyims-ha-render.service",
	"easyims-chfgw.service", "easyims-mm1.service", "easyims-mmtel.service",
	"kamailio-pcscf.service", "kamailio-icscf.service", "kamailio-scscf.service", "kamailio-tas.service",
	"pyhss-hss.service", "pyhss-diameter.service", "pyhss-api.service", "pyhss-metric.service",
	"rtpengine-daemon.service", "asterisk.service", "asterisk-conference.service", "asterisk-voicemail.service",
	"vectorcore-smsc.service", "vectorcore-mmsc.service",
	"mariadb.service", "redis-server.service", "chrony.service", "named.service", "bind9.service", "frr.service",
	"nftables.service", "systemd-networkd.service", "systemd-resolved.service",
	"prometheus.service", "prometheus-node-exporter.service", "prometheus-mysqld-exporter.service",
	"prometheus-redis-exporter.service", "grafana-server.service",
}

// Rules are the product's own redaction rules, added to the shared ones: Kamailio's database URLs
// and passwords in modparam lines and defines, the HSS provisioning key and the PSTN gateway's
// credentials are configuration a bundle must not leak.
var Rules = []diag.Rule{
	// modparam("module", "db_url" | "password" | "secret" ..., "value")
	{Pattern: regexp.MustCompile(`(?i)(modparam\s*\(\s*"[^"]*"\s*,\s*"[^"]*(?:db_url|url|pass(?:word|wd)?|secret|auth_pass|key)[^"]*"\s*,\s*")[^"]+(")`), Replace: "${1}" + diag.Mask + "${2}"},
	// #!define DB_URL "mysql://user:password@host/db"
	{Pattern: regexp.MustCompile(`(?i)(#!define\s+\w*(?:DB_URL|PASS\w*|SECRET\w*)\s+")[^"]+(")`), Replace: "${1}" + diag.Mask + "${2}"},
	{Pattern: regexp.MustCompile(`(?i)(\bprovisioning[-_]?key["']?\s*[:=]\s*)("[^"\n]*"|'[^'\n]*'|\S+)`), Replace: "${1}\"" + diag.Mask + "\""},
	{Pattern: regexp.MustCompile(`(?i)(\bTLS[-_]PrivateKey\s*=\s*)\S+`), Replace: "${1}" + diag.Mask},
}

// Redactor is the product's redactor.
var Redactor diag.Redactor = diag.NewRedactor("easyims", Rules...)

// Files are the configuration files of a bundle.
func Files() []diag.FileSpec {
	return []diag.FileSpec{
		{Path: "/etc/easyims/easyims.yaml"}, {Path: "/etc/easyims/node.yaml"}, {Path: "/etc/easyims/*.yaml"},
		{Path: "/etc/kamailio_pcscf/*.cfg"}, {Path: "/etc/kamailio_icscf/*.cfg"}, {Path: "/etc/kamailio_scscf/*.cfg"},
		{Path: "/etc/kamailio_tas/*.cfg"}, {Path: "/etc/kamailio_sbc/*.cfg"},
		{Path: "/etc/kamailio_*/*.list"}, {Path: "/etc/kamailio_*/*.xml"},
		{Path: "/etc/pyhss/config.yaml"}, {Path: "/etc/asterisk/*.conf"}, {Path: "/etc/asterisk-conference/*.conf"},
		{Path: "/etc/asterisk-voicemail/*.conf"}, {Path: "/etc/rtpengine/*.conf"}, {Path: "/etc/default/rtpengine-daemon"},
		{Path: "/etc/vectorcore-smsc/*.yaml"}, {Path: "/etc/vectorcore-mmsc/*.yaml"},
		{Path: "/etc/frr/frr.conf"}, {Path: "/etc/frr/daemons"}, {Path: "/etc/chrony/chrony.conf"},
		{Path: "/etc/redis/redis.conf"}, {Path: "/etc/mysql/mariadb.conf.d/*.cnf"},
		{Path: "/etc/bind/named.conf*"}, {Path: "/etc/nftables.d/easyims.nft"},
		{Path: "/etc/systemd/network/*.network"}, {Path: "/etc/systemd/network/*.netdev"},
		{Path: "/etc/sysctl.d/*easyims*.conf"}, {Path: "/run/easyims/ha/*"},
		{Path: "/etc/systemd/system/easyims*.service.d/*.conf"},
	}
}

// New is the Config for a node.
func New(cfg appconfig.Config, gid int) *diag.Config {
	state := cfg.StateDir
	if state == "" {
		state = "/var/lib/easyims"
	}
	return &diag.Config{
		Product: "easyims", JobsDir: filepath.Join(state, "hostjobs"), Dir: filepath.Join(state, "diag"), GID: gid,
		Units: Units, Packages: []string{"kamailio*", "rtpengine*", "asterisk*", "frr", "bind9", "mariadb-server", "redis-server", "chrony", "prometheus*", "grafana"},
		Versions: func(ctx context.Context) map[string]string {
			v := map[string]string{"easyims": version.Version, "commit": version.Commit}
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(ctx, "/usr/bin/easyims-agent", "-version").Output(); err == nil {
				v["agent"] = strings.TrimSpace(string(out))
			}
			return v
		},
		Files: Files(), DiskPaths: []string{state, "/var/lib/mysql", "/var/log"}, Redactor: Redactor,
	}
}
