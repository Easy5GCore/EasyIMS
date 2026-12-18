package agent

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"os"
	"os/user"
	"strings"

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
		pcscfModules(),
		rtpengineCodecs(),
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
	// The PSTN gateway; needed only while it is on.
	for _, p := range []agentapi.Prerequisite{
		file("asterisk", "/usr/sbin/asterisk", "install asterisk"),
		file("asterisk PJSIP", "/usr/lib/x86_64-linux-gnu/asterisk/modules/chan_pjsip.so", "install asterisk-modules"),
		file("asterisk AMR codec", "/usr/lib/x86_64-linux-gnu/asterisk/modules/codec_amr.so", "install asterisk-modules"),
		file("asterisk prompts", "/usr/share/asterisk/sounds/en/demo-echotest.wav", "install asterisk-core-sounds-en-wav"),
		account("asterisk"),
	} {
		p.Group = agentapi.PrereqPSTN
		items = append(items, p)
	}
	// The built-in SMSC (packaging/vectorcore-smsc); needed only while it runs.
	for _, p := range []agentapi.Prerequisite{
		file("SMSC", smscBinary, "the EasyIMS installer installs the SMSC (packaging/vectorcore-smsc)"),
		account("vectorcore-smsc"),
	} {
		p.Group = agentapi.PrereqSMSC
		items = append(items, p)
	}
	// The MMTel application server (kamailio-tas and easyims-mmtel); needed
	// only while it is on.
	for _, p := range []agentapi.Prerequisite{
		file("easyims-mmtel", "/usr/bin/easyims-mmtel", "reinstall EasyIMS (install.sh installs easyims-mmtel)"),
		file("kamailio http_client", "/usr/lib/x86_64-linux-gnu/kamailio/modules/http_client.so", "install kamailio-utils-modules"),
		file("kamailio jansson", "/usr/lib/x86_64-linux-gnu/kamailio/modules/jansson.so", "install kamailio-extra-modules"),
		file("kamailio uac", "/usr/lib/x86_64-linux-gnu/kamailio/modules/uac.so", "install the kamailio package"),
		// The conference focus (a second Asterisk instance).
		file("asterisk ARI", "/usr/lib/x86_64-linux-gnu/asterisk/modules/res_ari_channels.so", "install asterisk-modules"),
		file("asterisk conference mixing", "/usr/lib/x86_64-linux-gnu/asterisk/modules/bridge_softmix.so", "install asterisk-modules"),
		file("asterisk REFER", "/usr/lib/x86_64-linux-gnu/asterisk/modules/res_pjsip_refer.so", "install asterisk-modules"),
	} {
		p.Group = agentapi.PrereqMMTel
		items = append(items, p)
	}
	// MMS (packaging/vectorcore-mmsc and easyims-mm1); needed only while it is on.
	for _, p := range []agentapi.Prerequisite{
		file("MMSC", mmscBinary, "the EasyIMS installer installs the MMSC (packaging/vectorcore-mmsc)"),
		account("vectorcore-mmsc"),
		file("easyims-mm1", "/usr/bin/easyims-mm1", "reinstall EasyIMS (install.sh installs easyims-mm1)"),
	} {
		p.Group = agentapi.PrereqMMS
		items = append(items, p)
	}
	writeJSON(w, map[string]any{"items": items})
}

// pcscfBuildInfo describes EasyIMS's build of the P-CSCF modules
// (packaging/kamailio), first in the P-CSCF's mpath when installed.
const pcscfBuildInfo = "/usr/lib/easyims/kamailio/BUILD_INFO"

// pcscfModules reports which P-CSCF IMS modules load. Ubuntu's work, so it
// never blocks a deployment; the detail says which ones are in use.
func pcscfModules() agentapi.Prerequisite {
	p := agentapi.Prerequisite{Name: "P-CSCF IMS modules", Installed: true,
		Detail: "Ubuntu's (they leak IPsec SAs and SPIs; the EasyIMS installer builds fixed ones)"}
	b, err := os.ReadFile(pcscfBuildInfo)
	if err != nil {
		return p
	}
	kv := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			kv[k] = v
		}
	}
	pin := kv["upstream_pin"]
	if len(pin) > 10 {
		pin = pin[:10]
	}
	p.Detail = "EasyIMS build of Kamailio master " + pin + " for kamailio " + kv["kamailio_deb"]
	return p
}

// rtpengineCodecs reports whether rtpengine can encode AMR and AMR-WB (it
// needs libavcodec-extra). It never blocks a deployment: without it calls
// work, only the network's ringback and tones cannot be played into AMR calls.
func rtpengineCodecs() agentapi.Prerequisite {
	p := agentapi.Prerequisite{Name: "rtpengine AMR encoding", Installed: true, Detail: "AMR and AMR-WB can be encoded (ringback and tones play into AMR calls)"}
	if no := rtpengineNoEncoder(context.Background()); len(no) > 0 {
		p.Detail = "rtpengine cannot encode " + strings.Join(no, ", ") + ": the network's ringback and tones cannot be played into such calls (install libavcodec-extra, then restart rtpengine)"
	}
	return p
}
