package network

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestFRRCanonical is the golden test of ADR-0023 §3: every fixture,
// rendered with stand-in secrets, must pass `vtysh -C` and, loaded into a
// real FRR, give an empty `frr-reload.py --test` delta. A non-canonical
// renderer would reset BGP sessions on every apply (lab-proven).
//
// It needs Docker and runs only when EASYIMS_FRR_IMAGES names the images,
// for example:
//
//	EASYIMS_FRR_IMAGES=quay.io/frrouting/frr:10.5.1,quay.io/frrouting/frr:10.5.5 go test ./internal/network -run TestFRRCanonical
func TestFRRCanonical(t *testing.T) {
	images := os.Getenv("EASYIMS_FRR_IMAGES")
	if images == "" {
		t.Skip("EASYIMS_FRR_IMAGES is not set")
	}
	for _, img := range strings.Split(images, ",") {
		img = strings.TrimSpace(img)
		t.Run(img, func(t *testing.T) { canonCheck(t, img) })
	}
}

func docker(args ...string) (string, error) {
	out, err := exec.Command("docker", args...).CombinedOutput()
	return string(out), err
}

func canonCheck(t *testing.T, image string) {
	dir := t.TempDir()
	on := []string{"bgpd", "ospfd", "ospf6d", "bfdd"}
	if err := os.WriteFile(filepath.Join(dir, "daemons"), []byte(RenderDaemons(on)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vtysh.conf"), []byte("service integrated-vtysh-config\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("easyims-frrcanon-%d", time.Now().UnixNano())
	if out, err := docker("run", "-d", "--name", name, "--network", "none", "--cap-add", "NET_ADMIN", "--cap-add", "NET_RAW", "--cap-add", "SYS_ADMIN",
		"-v", filepath.Join(dir, "daemons")+":/etc/frr/daemons:ro", "-v", filepath.Join(dir, "vtysh.conf")+":/etc/frr/vtysh.conf:ro", image); err != nil {
		t.Fatalf("docker run: %v: %s", err, out)
	}
	defer docker("rm", "-f", name)
	fx := routingFixtures()
	var names []string
	for n := range fx {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		t.Run(n, func(t *testing.T) {
			conf := RenderFRR(fx[n], fixtureInput()).Conf
			conf, _ = SubstituteSecrets(conf, fixtureSecrets(conf))
			f := filepath.Join(dir, n+".conf")
			if err := os.WriteFile(f, []byte(conf), 0o644); err != nil {
				t.Fatal(err)
			}
			if out, err := docker("cp", f, name+":/etc/frr/frr.conf"); err != nil {
				t.Fatalf("docker cp: %v: %s", err, out)
			}
			if out, err := docker("exec", name, "vtysh", "-C", "-f", "/etc/frr/frr.conf"); err != nil {
				t.Fatalf("vtysh -C rejected the file: %v\n%s", err, out)
			}
			if out, err := docker("restart", "-t", "2", name); err != nil {
				t.Fatalf("restart: %v: %s", err, out)
			}
			var ready bool
			for i := 0; i < 60 && !ready; i++ {
				out, err := docker("exec", name, "vtysh", "-c", "show running-config")
				ready = err == nil && strings.Contains(out, "frr defaults traditional") && strings.Contains(out, "service integrated-vtysh-config")
				if fx[n].Routing.BGP != nil {
					ready = ready && strings.Contains(out, "router bgp")
				}
				if !ready {
					time.Sleep(500 * time.Millisecond)
				}
			}
			if !ready {
				t.Fatal("FRR did not come up")
			}
			time.Sleep(time.Second)
			out, err := docker("exec", name, "/usr/lib/frr/frr-reload.py", "--test", "--stdout", "/etc/frr/frr.conf")
			if err != nil {
				t.Fatalf("frr-reload --test: %v\n%s", err, out)
			}
			d := ParseReloadOutput(out)
			if len(d.Add)+len(d.Delete) > 0 {
				run, _ := docker("exec", name, "vtysh", "-c", "show running-config")
				t.Errorf("not canonical: add %q, delete %q\n--- rendered\n%s\n--- running\n%s", d.Add, d.Delete, conf, run)
			}
		})
	}
}
