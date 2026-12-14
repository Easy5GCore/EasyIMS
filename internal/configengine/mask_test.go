package configengine

import (
	"strings"
	"testing"
)

// fill puts found values back into masked content.
func fillBack(masked string, found map[string]string) string {
	return placeholderRe.ReplaceAllStringFunc(masked, func(m string) string {
		return found[placeholderRe.FindStringSubmatch(m)[1]]
	})
}

// TestMaskFormats checks every file syntax the engine reads: each secret
// value is replaced by a placeholder, nothing else is, and filling the
// placeholders back gives the file again.
func TestMaskFormats(t *testing.T) {
	const v = "Zq9-value-0001"
	cases := []struct {
		name, component, path, content string
		masked                         []string // values that must be gone
		kept                           []string // lines that must stay as they are
		names                          []string // placeholder names expected
	}{
		{"yaml nested and legacy keys", "mmtel", "/etc/easyims-mmtel/mmtel.yaml",
			"database:\n  password: " + v + "1\nut:\n  hss_key: " + v + "2\n  hss_provisioning_key: '" + v + "3'\nconference:\n  ari_password: \"" + v + "4\"\n  ari_port: 8089\n  keepalive: 30\n",
			[]string{v + "1", v + "2", v + "3", v + "4"}, []string{"  ari_port: 8089", "  keepalive: 30"},
			[]string{"mmtel.mmtel.password", "mmtel.mmtel.hss_key", "mmtel.mmtel.hss_provisioning_key", "mmtel.mmtel.ari_password"}},
		{"yaml lists, quoted keys, paths and metadata", "monitoring", "/etc/prometheus/prometheus.yml",
			"scrape_configs:\n  - password: " + v + "1\n    \"bearer_token\": \"" + v + "2\"\n    password_file: /etc/prometheus/pw\n    token_expiry: 3600\n    private_key: /etc/tls/key.pem\n    secret_key: " + v + "3\n    password_format: plain\n    enabled: true\n",
			[]string{v + "1", v + "2", v + "3"},
			[]string{"    password_file: /etc/prometheus/pw", "    token_expiry: 3600", "    private_key: /etc/tls/key.pem", "    password_format: plain", "    enabled: true"}, nil},
		{"ini", "mariadb", "/etc/mysql/mariadb.conf.d/50-client.cnf",
			"[client]\npassword = " + v + "1\nreport-password=" + v + "2\nmax-password-errors = 5\nconnect-expired-password\nold-passwords = 1\n",
			[]string{v + "1", v + "2"}, []string{"max-password-errors = 5", "connect-expired-password", "old-passwords = 1"}, nil},
		{"env", "rtpengine", "/etc/default/rtpengine-daemon",
			"export DB_PASS=" + v + "1\nAPI_TOKEN=\"" + v + "2\"\nPATH=/usr/bin\nKEEPALIVE=10\n",
			[]string{v + "1", v + "2"}, []string{"PATH=/usr/bin", "KEEPALIVE=10"}, nil},
		{"systemd Environment", "pyhss", "/etc/systemd/system/pyhss-api.service",
			"[Service]\nEnvironment=DB_PASSWORD=" + v + "1 LOG_LEVEL=info\nEnvironment=\"API_TOKEN=" + v + "2\"\nLoadCredential=key:/etc/x\n",
			[]string{v + "1", v + "2"}, []string{"LoadCredential=key:/etc/x"}, []string{"pyhss.pyhss-api.db_password", "pyhss.pyhss-api.api_token"}},
		{"kamailio", "pcscf", "/etc/kamailio_pcscf/pcscf.cfg",
			"#!define DB_URL \"mysql://pcscf:" + v + "1@127.0.0.1/pcscf\"\n#!define DB_PASSWORD \"" + v + "2\"\n#!substdef \"!HSS_KEY!" + v + "3!g\"\n" +
				"modparam(\"auth\", \"secret\", \"" + v + "4\")\nmodparam(\"topos\", \"mask_key\", \"" + v + "5\")\n" +
				"modparam(\"auth_db\", \"password_column\", \"ha1\")\nmodparam(\"tls\", \"private_key\", \"/etc/k.pem\")\nmodparam(\"tm\", \"fr_timer\", 30000)\n",
			[]string{v + "1", v + "2", v + "3", v + "4", v + "5"},
			[]string{"modparam(\"auth_db\", \"password_column\", \"ha1\")", "modparam(\"tls\", \"private_key\", \"/etc/k.pem\")", "modparam(\"tm\", \"fr_timer\", 30000)"}, nil},
		{"asterisk pjsip, ari, http, manager", "asterisk", "/etc/asterisk/pjsip.conf",
			"[carrier-auth]\ntype=auth\nauth_type=userpass\nusername=acct\npassword=" + v + "1\nmd5_cred=" + v + "2\n[easyims]\ntype=user\npassword_format=plain\npassword = " + v + "3\n[admin]\nsecret=" + v + "4\n[general]\ntlsprivatekey=/etc/asterisk/keys/a.pem\nenabled=yes\n",
			[]string{v + "1", v + "2", v + "3", v + "4"},
			[]string{"auth_type=userpass", "username=acct", "password_format=plain", "tlsprivatekey=/etc/asterisk/keys/a.pem", "enabled=yes"},
			[]string{"asterisk.pjsip.carrier-auth-password", "asterisk.pjsip.easyims-password", "asterisk.pjsip.admin-secret", "asterisk.pjsip.md5_cred"}},
		{"conference ari.conf keeps its file-level name", "conference", "/etc/asterisk-conference/ari.conf",
			"[general]\nenabled=yes\n[easyims]\ntype=user\npassword=" + v + "1\n",
			[]string{v + "1"}, []string{"enabled=yes"}, []string{"conference.ari.password"}},
		{"voicemail.conf: app_voicemail's minpassword and externpass are no secrets", "voicemail", "/etc/asterisk-voicemail/voicemail.conf",
			"[general]\nminpassword=4\nexternpass=/usr/bin/easyims-mmtel -vm-hook /etc/asterisk-voicemail/easyims-hook.conf pin-set\n[easyims]\npassword=" + v + "1\n",
			[]string{v + "1"}, []string{"minpassword=4", "externpass=/usr/bin/easyims-mmtel -vm-hook /etc/asterisk-voicemail/easyims-hook.conf pin-set"}, nil},
		{"redis", "redis", "/etc/redis/redis.conf",
			"requirepass " + v + "1\nmasterauth " + v + "2\ntls-key-file-pass " + v + "3\ntcp-keepalive 300\n",
			[]string{v + "1", v + "2", v + "3"}, []string{"tcp-keepalive 300"}, nil},
		{"toml and bind", "grafana", "/etc/grafana/ldap.toml",
			"bind_password = '" + v + "1'\nkey \"rndc-key\" {\n\tsecret \"" + v + "2\";\n};\n",
			[]string{v + "1", v + "2"}, []string{"key \"rndc-key\" {"}, nil},
		{"a '#' inside a value is part of it; a comment after it is not", "smsc", "/etc/vectorcore-smsc/smsc.yaml",
			"api:\n  token: ab#" + v + "1\n  password: " + v + "2 # the comment\n",
			[]string{"ab#" + v + "1", v + "2"}, nil, nil},
	}
	for _, c := range cases {
		masked, found := Mask(c.component, c.path, c.content)
		for _, s := range c.masked {
			if strings.Contains(masked, s) {
				t.Errorf("%s: a secret value is left in clear:\n%s", c.name, masked)
			}
		}
		for _, l := range c.kept {
			if !strings.Contains(masked, l+"\n") {
				t.Errorf("%s: %q changed:\n%s", c.name, l, masked)
			}
		}
		for _, n := range c.names {
			if _, ok := found[n]; !ok {
				t.Errorf("%s: no placeholder %s (found %v)", c.name, n, found)
			}
		}
		if got := fillBack(masked, found); got != c.content {
			t.Errorf("%s: filling the placeholders back gives\n%s\nwant\n%s", c.name, got, c.content)
		}
		if strings.Contains(masked, "# the comment") == false && strings.Contains(c.content, "# the comment") {
			t.Errorf("%s: the comment was masked", c.name)
		}
	}
}

// TestDeclaredSecretKeys: a component's declared keys and its catalog's
// secret settings are secrets whatever the name rules say.
func TestDeclaredSecretKeys(t *testing.T) {
	if !declaredSecretKeys("mmtel", "/etc/easyims-mmtel/mmtel.yaml")["hss_key"] {
		t.Error("mmtel: hss_key is declared")
	}
	if !declaredSecretKeys("pyhss", "/etc/pyhss/config.yaml")["provisioning_key"] {
		t.Error("pyhss: the catalog's provisioning_key is a secret")
	}
	if declaredSecretKeys("mariadb", "/etc/mysql/mariadb.conf.d/50-server.cnf")["max-password-errors"] {
		t.Error("mariadb: max-password-errors is not a secret")
	}
}
