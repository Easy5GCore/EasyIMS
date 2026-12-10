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
	writeJSON(w, map[string]any{"items": items})
}
