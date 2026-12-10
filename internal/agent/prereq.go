package agent

import (
	"net/http"
	"os"
	"os/user"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// handlePrereqs checks fixed paths and accounts; it takes no input.
func (s *Server) handlePrereqs(w http.ResponseWriter, _ *http.Request) {
	file := func(name, path, missing string) agentapi.Prerequisite {
		p := agentapi.Prerequisite{Name: name, Detail: path}
		if st, err := os.Stat(path); err == nil && !st.IsDir() {
			p.Installed = true
		} else {
			p.Detail = missing
		}
		return p
	}
	account := func(name string) agentapi.Prerequisite {
		p := agentapi.Prerequisite{Name: "user " + name}
		if _, err := user.Lookup(name); err == nil {
			p.Installed = true
		} else {
			p.Detail = "system account " + name + " does not exist"
		}
		return p
	}
	items := []agentapi.Prerequisite{
		file("kamailio", "/usr/sbin/kamailio", "install the kamailio packages"),
		file("kamailio IMS modules", "/usr/lib/x86_64-linux-gnu/kamailio/modules/ims_registrar_pcscf.so", "install kamailio-ims-modules"),
		file("kamailio MySQL schemas", kamailioSchemaDir+"/standard-create.sql", "install kamailio-mysql-modules"),
		file("rtpengine", "/usr/bin/rtpengine", "install rtpengine-daemon"),
		file("mariadb", "/usr/bin/mariadb", "install mariadb-server"),
		file("redis", "/usr/bin/redis-server", "install redis-server"),
		file("bind", "/usr/sbin/named", "install bind9 (or choose /etc/hosts name resolution)"),
		file("pyHSS", "/opt/pyhss/services/hssService.py", "pyHSS is not installed in /opt/pyhss"),
		file("pyHSS runtime", "/opt/pyhss/.venv/bin/python", "the pyHSS virtualenv /opt/pyhss/.venv is missing"),
		account("kamailio"),
		account("pyhss"),
	}
	// The monitoring stack (packaging/observability/install-observability.sh);
	// needed only while monitoring is on.
	for _, p := range []agentapi.Prerequisite{
		file("prometheus", "/usr/bin/prometheus", "run packaging/observability/install-observability.sh"),
		file("promtool", "/usr/bin/promtool", "install promtool"),
		file("node exporter", "/usr/bin/prometheus-node-exporter", "install prometheus-node-exporter"),
		file("MariaDB exporter", "/usr/bin/prometheus-mysqld-exporter", "install prometheus-mysqld-exporter"),
		file("Redis exporter", "/usr/bin/prometheus-redis-exporter", "install prometheus-redis-exporter"),
		file("grafana", "/usr/share/grafana/bin/grafana", "run packaging/observability/install-observability.sh"),
		file("kamailio xhttp_prom", "/usr/lib/x86_64-linux-gnu/kamailio/modules/xhttp_prom.so", "install the kamailio package"),
		account("prometheus"),
		account("grafana"),
	} {
		p.Group = agentapi.PrereqMonitoring
		items = append(items, p)
	}
	writeJSON(w, map[string]any{"items": items})
}
