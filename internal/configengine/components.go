package configengine

// Component is a managed IMS component: a set of config files, the units
// that use them, and how changes are validated and applied.
type Component struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Group string `json:"group"` // ims | hss | media | data | host | monitoring
	// Root is a directory whose files are managed (walked recursively).
	Root string `json:"root,omitempty"`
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
	// ValidateRoot is the directory the validator stages, for a component
	// that lists single files rather than a Root of its own.
	ValidateRoot string `json:"-"`
	// SecretKeys are keys whose values are always secrets in this
	// component's files, whatever their names (lower case; the setting's
	// own name, not its section). The settings catalog's secret settings
	// count too; any other key is judged by its name (internal/secretkey).
	SecretKeys []string `json:"-"`
}

// DefaultComponents follows the layout of the reference server (VM 103,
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
		// Host time: EasyIMS's own chrony files, written by the time
		// settings page; Ubuntu's chrony.conf and pool file are not edited.
		{
			Name: "chrony", Title: "Host time (chrony)", Group: "host",
			Files: []string{"/etc/chrony/sources.d/easyims.sources", "/etc/chrony/conf.d/easyims.conf"},
			Units: []string{"chrony.service"}, Apply: "restart",
			Disruptive: "chrony restarts and re-synchronises the clock; calls and registrations are not affected.",
			Validator:  "chrony", Entry: "chrony.conf", ValidateRoot: "/etc/chrony",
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
			Disruptive: "A reload keeps calls up. After a modules.conf or rtp.conf change the gateway restarts, which drops PSTN and short-code calls.",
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
			SecretKeys: []string{"password", "db_password", "ari_password", "hss_provisioning_key", "hss_key"},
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
			Name: "grafana", Title: "Dashboards (Grafana)", Group: "monitoring",
			Root:       "/etc/grafana",
			Units:      []string{"grafana-server.service"},
			Apply:      "restart",
			Disruptive: "Dashboards are unavailable for a few seconds.",
			SecretKeys: []string{"admin_password", "secret_key", "bind_password", "client_secret", "password"},
		},
	}
}
