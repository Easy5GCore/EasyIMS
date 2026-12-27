package diagenv

import (
	"strings"
	"testing"
)

func TestRedactorMasksKamailioAndHSSSecrets(t *testing.T) {
	in := `#!define DB_URL "mysql://pcscf:s3cretpw@127.0.0.1/pcscf"
modparam("htable", "db_url", "mysql://u:hunter2x@127.0.0.1/db")
modparam("auth_db", "password_column", "ha1")
  provisioning_key: "abcd1234key"
listen=udp:10.1.2.3:5060
`
	out := string(Redactor.Redact("/etc/kamailio_pcscf/pcscf.cfg", []byte(in)))
	for _, leak := range []string{"s3cretpw", "hunter2x", "abcd1234key"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q leaked:\n%s", leak, out)
		}
	}
	if !strings.Contains(out, "listen=udp:10.1.2.3:5060") {
		t.Errorf("a plain line was changed:\n%s", out)
	}
}
