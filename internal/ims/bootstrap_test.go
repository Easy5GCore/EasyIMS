package ims

import (
	"os"
	"path/filepath"
	"testing"
)

// bootstrapDir holds the files packaging/observability/install-observability.sh
// writes before the first IMS deployment.
const bootstrapDir = "../../packaging/observability/bootstrap"

// bootstrapFiles are written by the installer exactly as EasyIMS renders
// them for the default settings, so a deployment changes nothing unless
// the site does.
var bootstrapFiles = []string{
	"/etc/default/prometheus",
	"/etc/default/prometheus-node-exporter",
	"/etc/default/prometheus-mysqld-exporter",
	"/etc/default/prometheus-redis-exporter",
	"/etc/prometheus/mysqld-exporter.cnf",
	"/etc/grafana/grafana.ini",
}

// TestObservabilityBootstrap keeps the installer's files in step with the
// rendering. EASYIMS_UPDATE_BOOTSTRAP=1 rewrites them.
func TestObservabilityBootstrap(t *testing.T) {
	fs := renderedByPath(t, testSite())
	update := os.Getenv("EASYIMS_UPDATE_BOOTSTRAP") != ""
	for _, p := range bootstrapFiles {
		f, ok := fs[p]
		if !ok {
			t.Fatalf("%s is not rendered", p)
		}
		path := filepath.Join(bootstrapDir, p)
		if update {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(f.Content), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != f.Content {
			t.Errorf("%s differs from the default rendering; run EASYIMS_UPDATE_BOOTSTRAP=1 go test ./internal/ims -run TestObservabilityBootstrap", path)
		}
	}
}
