package configengine

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/cfgformat"
)

const plain = "S3cr3t-Pl41n-v4lue"

// noLeak fails when the plaintext appears in s.
func noLeak(t *testing.T, what, s string) {
	t.Helper()
	if strings.Contains(s, plain) {
		t.Errorf("plaintext in %s: %s", what, s)
	}
}

func TestSettingsEditSecretChange(t *testing.T) {
	path := "/etc/pyhss/config.yaml"
	live := "database:\n  db_type: mysql\n  password: «secret:pyhss.config.password»\nhss:\n  MCC: \"001\"\n"
	f := formatFor("pyhss", path)

	// Change a set secret: a new placeholder, the value only in the
	// returned map.
	out, secrets, err := settingsEdit("pyhss", path, f, live, live, []cfgformat.Change{
		{Key: "yaml:database.password", Value: plain, Enabled: true, Secret: true}})
	if err != nil {
		t.Fatal(err)
	}
	noLeak(t, "draft", out)
	if !strings.Contains(out, "  password: \"«secret:pyhss.config.database.password»\"\n") {
		t.Errorf("draft:\n%s", out)
	}
	if len(secrets) != 1 || secrets["pyhss.config.database.password"] != plain {
		t.Errorf("secrets = %v", keys(secrets))
	}

	// Add an unset secret from the catalog.
	out, secrets, err = settingsEdit("pyhss", path, f, live, live, []cfgformat.Change{
		{Key: "yaml:hss.provisioning_key", Value: plain, Enabled: true, Create: true, Secret: true}})
	if err != nil {
		t.Fatal(err)
	}
	noLeak(t, "draft", out)
	if !strings.Contains(out, "provisioning_key: \"«secret:pyhss.config.hss.provisioning_key»\"") || secrets["pyhss.config.hss.provisioning_key"] != plain {
		t.Errorf("create:\n%s", out)
	}

	// Without Secret, a catalog secret can't be added as a plain value.
	_, _, err = settingsEdit("pyhss", path, f, live, live, []cfgformat.Change{
		{Key: "yaml:hss.provisioning_key", Value: plain, Enabled: true, Create: true}})
	if err == nil {
		t.Error("secret added as a plain value")
	} else {
		noLeak(t, "error", err.Error())
	}

	// Typing a placeholder is refused; sending the unchanged one (to switch
	// the setting off) is fine.
	if _, _, err = settingsEdit("pyhss", path, f, live, live, []cfgformat.Change{
		{Key: "yaml:hss.MCC", Value: "«secret:open5gs.db»", Enabled: true}}); err == nil {
		t.Error("typed placeholder accepted")
	}
	out, secrets, err = settingsEdit("pyhss", path, f, live, live, []cfgformat.Change{
		{Key: "yaml:database.password", Value: "«secret:pyhss.config.password»", Enabled: false}})
	if err != nil || len(secrets) != 0 || !strings.Contains(out, "  # password: «secret:pyhss.config.password»\n") {
		t.Errorf("toggle: %v\n%s", err, out)
	}
}

func TestSettingsEditSecretNames(t *testing.T) {
	path := "/etc/redis/redis.conf"
	f := formatFor("redis", path)
	// The live file already uses the name: the new value gets ".new" so a
	// read of the live file can't overwrite it before it is applied.
	live := "requirepass «secret:redis.redis.requirepass»\nport 6379\n"
	out, secrets, err := settingsEdit("redis", path, f, live, live, []cfgformat.Change{
		{Key: "redis:requirepass", Value: plain, Enabled: true, Secret: true}})
	if err != nil {
		t.Fatal(err)
	}
	noLeak(t, "draft", out)
	if out != "requirepass «secret:redis.redis.requirepass.new»\nport 6379\n" || secrets["redis.redis.requirepass.new"] != plain {
		t.Errorf("draft:\n%s", out)
	}
	// Unset in the file (commented-out example) and set from the form.
	live = "# requirepass foobared\nport 6379\n"
	out, secrets, err = settingsEdit("redis", path, f, live, live, []cfgformat.Change{
		{Key: "redis:masterauth", Value: plain, Enabled: true, Create: true, Secret: true}})
	if err != nil {
		t.Fatal(err)
	}
	noLeak(t, "draft", out)
	if !strings.Contains(out, "\nmasterauth «secret:redis.redis.masterauth»\n") || secrets["redis.redis.masterauth"] != plain {
		t.Errorf("masterauth:\n%s", out)
	}
}

func TestSettingsEditSecretValues(t *testing.T) {
	path := "/etc/redis/redis.conf"
	f := formatFor("redis", path)
	live := "port 6379\n"
	for _, bad := range []string{"", plain + " x", plain + "\"", plain + "\n", "a«secret:b»"} {
		_, _, err := settingsEdit("redis", path, f, live, live, []cfgformat.Change{
			{Key: "redis:requirepass", Value: bad, Enabled: true, Create: true, Secret: true}})
		if err == nil {
			t.Errorf("value %q accepted", bad)
			continue
		}
		if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("error repeats the value: %v", err)
		}
	}
	// Per format: spaces are fine in YAML, not in INI; $ not in env files.
	if err := secretValueProblem("yaml", "a b"); err != nil {
		t.Error(err)
	}
	for format, v := range map[string]string{"ini": "a#b", "redis": "a\tb", "env": "a$b", "kamailio": `a\b`} {
		if secretValueProblem(format, v) == nil {
			t.Errorf("%s accepted %q", format, v)
		}
	}
}

func TestSettingsEditMasksTypedSecrets(t *testing.T) {
	// A password typed into an ordinary field of a file without a catalog
	// becomes a secret too; the name avoids the ones the live file uses.
	path := "/etc/grafana/grafana.ini"
	f := formatFor("grafana", path)
	live := "[security]\nadmin_user = admin\nadmin_password = «secret:grafana.grafana.admin_password»\n"
	out, secrets, err := settingsEdit("grafana", path, f, live, live, []cfgformat.Change{
		{Key: "ini:security.admin_password", Value: plain, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	noLeak(t, "draft", out)
	if !strings.Contains(out, "admin_password = «secret:grafana.grafana.admin_password.2»") || secrets["grafana.grafana.admin_password.2"] != plain {
		t.Errorf("draft:\n%s", out)
	}
	out, secrets, err = settingsEdit("grafana", path, f, live, live, []cfgformat.Change{
		{Key: "ini:database.password", Create: true, Kind: "ini", Section: "database", Name: "password", Value: plain, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	noLeak(t, "draft", out)
	if len(secrets) != 1 {
		t.Errorf("secrets = %v", keys(secrets))
	}
}

func TestMaskAdditions(t *testing.T) {
	in := strings.Join([]string{
		"masterauth " + plain,
		"tls-key-file-pass " + plain + "2",
		"mysql-pass = " + plain + "3",
		`modparam("auth", "secret", "` + plain + `4")`,
		`modparam("auth_db", "password_column", "password")`,
		"export API_TOKEN=" + plain + "5",
		"bypass = notasecret",
		"",
	}, "\n")
	out, found := Mask("x", "/etc/x/x.conf", in)
	noLeak(t, "masked", out)
	if len(found) != 5 {
		t.Errorf("found %v", keys(found))
	}
	if !strings.Contains(out, `modparam("auth_db", "password_column", "password")`) || !strings.Contains(out, "bypass = notasecret") {
		t.Errorf("masked too much:\n%s", out)
	}
	// The same key with two values: two names.
	out, found = Mask("pyhss", "/etc/pyhss/config.yaml", "database:\n  password: a1\ninfluxdb:\n  password: b2\nredis:\n  password: a1\n")
	if len(found) != 2 || found["pyhss.config.password"] != "a1" || found["pyhss.config.password.2"] != "b2" {
		t.Errorf("found %v", found)
	}
	if strings.Count(out, "«secret:pyhss.config.password»") != 2 || strings.Count(out, "«secret:pyhss.config.password.2»") != 1 {
		t.Errorf("masked:\n%s", out)
	}
}

func TestSettingsEditMariaDBSection(t *testing.T) {
	f := formatFor("mariadb", "/etc/mysql/conf.d/x.cnf")
	// No [mysqld], but a [mariadbd]: the server option goes there.
	live := "[mariadbd]\nport = 3307\n"
	out, _, err := settingsEdit("mariadb", "/etc/mysql/conf.d/x.cnf", f, live, live, []cfgformat.Change{
		{Key: "ini:mysqld.max-connections", Value: "300", Enabled: true, Create: true}})
	if err != nil || out != "[mariadbd]\nport = 3307\nmax-connections = 300\n" {
		t.Errorf("%v\n%s", err, out)
	}
	// With a [mysqld] section the catalog's section is used.
	live = "[mariadb]\nport = 3307\n\n[mysqld]\nuser = mysql\n"
	out, _, err = settingsEdit("mariadb", "/etc/mysql/conf.d/x.cnf", f, live, live, []cfgformat.Change{
		{Key: "ini:mysqld.max-connections", Value: "300", Enabled: true, Create: true}})
	if err != nil || out != live+"max-connections = 300\n" {
		t.Errorf("%v\n%s", err, out)
	}
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
