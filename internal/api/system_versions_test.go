package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const dpkgSample = `Package: frr
Status: install ok installed
Version: 10.2.1-0~ubuntu24.04.1

Package: bind9
Status: deinstall ok config-files
Version: 1:9.18.30-0ubuntu0.24.04.2

Package: kamailio
Status: install ok installed
Architecture: amd64
Version: 2.8.0~noble
Description: 5G Core and EPC
 continued description line
`

func TestInstalledVersions(t *testing.T) {
	got, err := installedVersions(strings.NewReader(dpkgSample))
	if err != nil {
		t.Fatal(err)
	}
	if got["frr"] != "10.2.1-0~ubuntu24.04.1" || got["kamailio"] != "2.8.0~noble" {
		t.Errorf("versions = %v", got)
	}
	if _, ok := got["bind9"]; ok {
		t.Error("a removed package (config files only) counts as installed")
	}
}

func TestReadSystemVersions(t *testing.T) {
	p := filepath.Join(t.TempDir(), "status")
	if err := os.WriteFile(p, []byte(dpkgSample), 0o644); err != nil {
		t.Fatal(err)
	}
	old := dpkgStatus
	dpkgStatus = p
	defer func() { dpkgStatus = old }()
	v := readSystemVersions()
	if v.Error != "" || len(v.Software) != len(softwareList) || v.EasyIMS == "" {
		t.Fatalf("versions = %+v", v)
	}
	for _, sw := range v.Software {
		switch sw.Key {
		case "kamailio":
			if !sw.Installed || sw.Version != "2.8.0~noble" {
				t.Errorf("kamailio = %+v", sw)
			}
		case "bind":
			if sw.Installed {
				t.Errorf("bind = %+v", sw)
			}
		}
	}
	dpkgStatus = filepath.Join(t.TempDir(), "missing")
	if v := readSystemVersions(); v.Error == "" || len(v.Software) != len(softwareList) {
		t.Errorf("missing status file: %+v", v)
	}
}
