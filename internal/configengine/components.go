package configengine

import (
	"path"
	"slices"
	"strings"
)

// Component is a managed IMS component: a set of config files, the units
// that use them, and how changes are validated and applied.
type Component struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Group string `json:"group"` // ims | hss | media | data | host | monitoring
	// Root is a directory whose files are managed (walked recursively).
	Root string `json:"root,omitempty"`
	// Include narrows Root to the files matching one of these patterns
	// (path.Match, relative to Root); empty manages every file under Root.
	Include []string `json:"-"`
	// Files are additional managed files (absolute paths).
	Files []string `json:"files,omitempty"`
	// Units are restarted or reloaded after a change, in this order.
	Units []string `json:"units"`
	// Apply is "restart", "reload" or "none".
	Apply string `json:"apply"`
	// Disruptive explains what a restart interrupts (shown in review).
	Disruptive string `json:"disruptive,omitempty"`
	// Validator is the native validator ("kamailio", "yaml", ...), run on
	// Entry (relative to Root) with the draft overlaid.
	Validator     string   `json:"validator,omitempty"`
	Entry         string   `json:"entry,omitempty"`
	ValidatorArgs []string `json:"-"`
	// SecretKeys are keys whose values are always secrets in this
	// component's files, whatever their names (lower case; the setting's
	// own name, not its section). The settings catalog's secret settings
	// count too; any other key is judged by its name (internal/secretkey).
	SecretKeys []string `json:"-"`
	// Followers are services of other components that read one of this
	// component's files: an apply or rollback that changes the file
	// restarts them after Units, and its review says so.
	Followers []Follower `json:"-"`
}

// includes reports whether rel, a path relative to Root, is one of c's
// files: any file under Root, unless Include narrows them.
func (c Component) includes(rel string) bool {
	if len(c.Include) == 0 {
		return true
	}
	for _, p := range c.Include {
		if ok, _ := path.Match(p, rel); ok {
			return true
		}
	}
	return false
}

// Follower is a service of another component that reads one of a
// component's files.
type Follower struct {
	Path string
	Unit string
	// Why says what its restart does, for the review.
	Why string
}

// followers returns the units that follow the changed paths, each once and
// none of c's own, and why they restart.
func (c Component) followers(paths []string) (units []string, why string) {
	var whys []string
	for _, f := range c.Followers {
		if !slices.Contains(paths, f.Path) || slices.Contains(c.Units, f.Unit) {
			continue
		}
		if !slices.Contains(units, f.Unit) {
			units = append(units, f.Unit)
		}
		if f.Why != "" && !slices.Contains(whys, f.Why) {
			whys = append(whys, f.Why)
		}
	}
	return units, strings.Join(whys, " ")
}

// withFollowers is c as a change of paths applies it: the followers of the
// changed paths restart after c's own units, and Disruptive says why.
func (c Component) withFollowers(paths []string) Component {
	units, why := c.followers(paths)
	if len(units) == 0 {
		return c
	}
	c.Units = append(slices.Clone(c.Units), units...)
	if c.Apply != "restart" && c.Apply != "reload" {
		c.Apply = "restart"
	}
	c.Disruptive = strings.TrimSpace(c.Disruptive + " " + why)
	return c
}

// DefaultComponents follows the layout of the reference server (the reference server,
// ADR-0022): one Kamailio instance per role under /etc/kamailio_<role>.
func DefaultComponents() []Component {
	kam := func(role, title, disruptive string) Component {
		return Component{
			Name: role, Title: title, Group: "ims",
			Root:  "/etc/kamailio_" + role,
			Files: []string{"/etc/systemd/system/kamailio-" + role + ".service"},
			Units: []string{"kamailio-" + role + ".service"}, Apply: "restart",
			Disruptive: disruptive,
			Validator:  "kamailio", Entry: "kamailio_" + role + ".cfg",
		}
	}
	return []Component{
		kam("pcscf", "P-CSCF", "Restarting the P-CSCF drops IPsec security associations and in-memory registrations: UEs must re-register."),
		kam("icscf", "I-CSCF", "Restarting the I-CSCF briefly interrupts registration and call routing."),
		kam("scscf", "S-CSCF", "Restarting the S-CSCF loses in-memory registrations unless usrloc persists them; calls in setup may fail."),
		{
			Name: "pyhss", Title: "HSS (pyHSS)", Group: "hss",
			Root: "/etc/pyhss",
			Files: []string{"/opt/pyhss/default_ifc.xml", "/opt/pyhss/default_sh_user_data.xml",
				"/etc/systemd/system/pyhss-hss.service", "/etc/systemd/system/pyhss-diameter.service", "/etc/systemd/system/pyhss-api.service"},
			Units: []string{"pyhss-hss.service", "pyhss-diameter.service", "pyhss-api.service"}, Apply: "restart",
			Disruptive: "Restarting the HSS drops Diameter peers until they reconnect.",
			Validator:  "yaml", Entry: "config.yaml",
			// The S-CSCF keeps the profile it stored with each registration.
			// Its restart, as in an IMS deployment that changes the file,
			// tells the registered UEs their registration was deactivated
			// and drops the stored profiles (scscf-profile-reset in its
			// unit), so each UE registers again at once with the new iFC.
			Followers: []Follower{{Path: "/opt/pyhss/default_ifc.xml", Unit: "kamailio-scscf.service",
				Why: "The default iFC changes: the S-CSCF restarts after the HSS and tells each registered UE that its registration was deactivated, so the UE registers again at once and loads the new profile."}},
		},
		{
			Name: "rtpengine", Title: "RTPengine", Group: "media",
			Root:  "/etc/rtpengine",
			Files: []string{"/etc/default/rtpengine-daemon"},
			Units: []string{"rtpengine-daemon.service"}, Apply: "restart",
			Disruptive: "Restarting rtpengine drops media for calls in progress.",
		},
		{
			Name: "mariadb", Title: "MariaDB", Group: "data",
			Root:  "/etc/mysql/mariadb.conf.d",
			Units: []string{"mariadb.service"}, Apply: "restart",
			Disruptive: "Restarting MariaDB briefly interrupts every component that uses it.",
		},
		{
			Name: "redis", Title: "Redis", Group: "data",
			Files: []string{"/etc/redis/redis.conf"},
			Units: []string{"redis-server.service"}, Apply: "restart",
			SecretKeys: []string{"requirepass", "masterauth"},
		},
		{
			Name: "dns", Title: "DNS (BIND)", Group: "host",
			Root:  "/etc/bind",
			Files: []string{"/etc/systemd/resolved.conf.d/easyims-dns.conf"},
			Units: []string{"named.service"}, Apply: "reload",
			Disruptive: "BIND reloads its zones; name lookups continue.",
			Validator:  "named-checkconf", Entry: "named.conf",
			SecretKeys: []string{"secret"},
		},
		{
			Name: "hosts", Title: "Hosts file", Group: "host",
			Files: []string{"/etc/hosts"},
			Apply: "none",
		},
		// Host time: chrony.conf and the conf.d and sources.d files it
		// includes, Ubuntu's (ubuntu-nts.conf, ubuntu-ntp-pools.sources) and
		// EasyIMS's (easyims.conf and easyims.sources, which the time
		// settings page writes). The key file, the NTS certificates and the
		// READMEs are not settings.
		{
			Name: "chrony", Title: "Host time (chrony)", Group: "host",
			Root:    "/etc/chrony",
			Include: []string{"chrony.conf", "conf.d/*.conf", "sources.d/*.sources"},
			Units:   []string{"chrony.service"}, Apply: "restart",
			Disruptive: "chrony restarts and re-synchronises the clock; calls and registrations are not affected.",
			Validator:  "chrony", Entry: "chrony.conf",
		},
		// Monitoring (ADR-0019): Prometheus, its exporters' options and the
		// pyHSS metric service.
		{
			Name: "monitoring", Title: "Monitoring (Prometheus)", Group: "monitoring",
			Root: "/etc/prometheus",
			Files: []string{"/etc/default/prometheus", "/etc/default/prometheus-node-exporter",
				"/etc/default/prometheus-mysqld-exporter", "/etc/default/prometheus-redis-exporter",
				"/etc/systemd/system/pyhss-metric.service"},
			Units: []string{"pyhss-metric.service", "prometheus-node-exporter.service", "prometheus-mysqld-exporter.service",
				"prometheus-redis-exporter.service", "prometheus.service"},
			Apply:      "restart",
			Disruptive: "Metrics are not collected for a few seconds; calls and registrations are not affected.",
			Validator:  "promtool", Entry: "prometheus.yml",
		},
		{
			Name: "asterisk", Title: "PSTN gateway (Asterisk)", Group: "pstn",
			Root:       "/etc/asterisk",
			Files:      []string{"/etc/systemd/system/asterisk.service.d/easyims.conf"},
			Units:      []string{"asterisk.service"},
			Apply:      "reload",
			Disruptive: "A reload keeps calls up. After a modules.conf, rtp.conf or http.conf change, or a SIP transport change (a trunk moved to another address or port), the gateway restarts, which drops PSTN and short-code calls.",
			SecretKeys: []string{"password", "secret", "md5secret", "remotesecret", "md5_cred", "outbound_auth/password", "inbound_auth/password"},
		},
		{
			Name: "smsc", Title: "SMSC (VectorCore SMSC)", Group: "sms",
			Root:       "/etc/vectorcore-smsc",
			Files:      []string{"/etc/systemd/system/vectorcore-smsc.service"},
			Units:      []string{"vectorcore-smsc.service"},
			Apply:      "restart",
			Disruptive: "Restarting the SMSC delays SMS for a few seconds; queued messages are kept and sent after it starts.",
			Validator:  "vectorcore-smsc", Entry: "smsc.yaml",
		},
		{
			Name: "tas", Title: "MMTel TAS (Kamailio)", Group: "mmtel",
			Root:       "/etc/kamailio_tas",
			Files:      []string{"/etc/systemd/system/kamailio-tas.service"},
			Units:      []string{"kamailio-tas.service"},
			Apply:      "restart",
			Disruptive: "Calls being set up while the TAS restarts get no supplementary services (forwarding, barring); calls in progress are not affected.",
			Validator:  "kamailio", Entry: "kamailio_tas.cfg",
		},
		{
			Name: "mmtel", Title: "MMTel services and Ut (easyims-mmtel)", Group: "mmtel",
			Root:       "/etc/easyims-mmtel",
			Files:      []string{"/etc/systemd/system/easyims-mmtel.service"},
			Units:      []string{"easyims-mmtel.service"},
			Apply:      "restart",
			Disruptive: "Phones cannot read or change their supplementary services for a few seconds; calls continue without services until it is back.",
			Validator:  "easyims-mmtel", Entry: "mmtel.yaml",
			SecretKeys: []string{"password", "db_password", "ari_password", "hss_provisioning_key", "hss_key", "hook_token", "smpp_password"},
		},
		{
			Name: "chfgw", Title: "Charging gateway (easyims-chfgw)", Group: "charging",
			Root:       "/etc/easyims-chfgw",
			Files:      []string{"/etc/systemd/system/easyims-chfgw.service"},
			Units:      []string{"easyims-chfgw.service"},
			Apply:      "restart",
			Disruptive: "For a few seconds new calls and SMS meet the charging failure policy (continue uncharged, or rejected). Calls in progress keep being charged: the gateway saves each open charging session and restores it on start, so their next update continues the same CHF session.",
			Validator:  "easyims-chfgw", Entry: "chfgw.yaml",
			SecretKeys: []string{"client_secret"},
		},
		// MMS (ADR-0030): the MMSC and the MMS phone gateway (MM1).
		{
			Name: "mms", Title: "MMSC (VectorCore MMSC)", Group: "mms",
			Root:       "/etc/vectorcore-mmsc",
			Files:      []string{"/etc/systemd/system/vectorcore-mmsc.service"},
			Units:      []string{"vectorcore-mmsc.service"},
			Apply:      "restart",
			Disruptive: "Restarting the MMSC delays picture messages for a few seconds; stored messages and the queue are kept.",
			Validator:  "vectorcore-mmsc", Entry: "mmsc.yaml",
		},
		{
			Name: "mm1", Title: "MMS phone gateway (MM1)", Group: "mms",
			Root:       "/etc/easyims-mm1",
			Files:      []string{"/etc/systemd/system/easyims-mm1.service"},
			Units:      []string{"easyims-mm1.service"},
			Apply:      "restart",
			Disruptive: "Phones can't send or fetch picture messages for a few seconds; they retry.",
			Validator:  "easyims-mm1", Entry: "mm1.yaml",
			SecretKeys: []string{"password"},
		},
		{
			Name: "conference", Title: "Conference focus (Asterisk)", Group: "mmtel",
			Root:       "/etc/asterisk-conference",
			Files:      []string{"/etc/systemd/system/asterisk-conference.service"},
			Units:      []string{"asterisk-conference.service"},
			Apply:      "restart",
			Disruptive: "Conferences in progress end; ordinary calls are not affected.",
			SecretKeys: []string{"password", "secret"},
		},
		{
			Name: "voicemail", Title: "Voicemail (Asterisk)", Group: "mmtel",
			Root:       "/etc/asterisk-voicemail",
			Files:      []string{"/etc/systemd/system/asterisk-voicemail.service"},
			Units:      []string{"asterisk-voicemail.service"},
			Apply:      "restart",
			Disruptive: "Callers leaving or hearing messages are cut off; ordinary calls are not affected.",
			SecretKeys: []string{"password", "secret", "token"},
		},
		{
			Name: "grafana", Title: "Dashboards (Grafana)", Group: "monitoring",
			Root:       "/etc/grafana",
			Units:      []string{"grafana-server.service"},
			Apply:      "restart",
			Disruptive: "Dashboards are unavailable for a few seconds.",
			SecretKeys: []string{"admin_password", "secret_key", "bind_password", "client_secret", "password"},
		},
	}
}
