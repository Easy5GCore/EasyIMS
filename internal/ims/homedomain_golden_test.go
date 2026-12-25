package ims

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

// oneDomainSites are sites with the primary home domain only, one per
// feature set, for TestOneDomainRenderUnchanged.
func oneDomainSites() map[string]Site {
	n5 := testSite()
	n5.N5.Enabled = true
	n5.N5.SCPIP = "192.0.2.30"
	n5.N5.PCFIP = "192.0.2.31"
	n5.Normalize()
	pub := pubSite()
	pub.Rx.PeerIP = "192.0.2.20"
	easy := pub
	easy.DNS.Mode = "easydns"
	easy.DNS.Servers = []string{"192.0.2.53", "192.0.2.54"}
	easy.Normalize()
	hosts := testSite()
	hosts.DNS.Mode = "hosts"
	hosts.Normalize()
	smsc := testSite()
	smsc.SMSC.Enabled = true
	smsc.Normalize()
	return map[string]Site{
		"base": testSite(), "n5": n5, "pstn": pstnSite(), "mmtel": mmtelSite(), "conference": conferenceSite(),
		"voicemail": voicemailSite(), "ocs": ocsSite(), "chf": chfSite(), "mms": mmsSite(), "pub": pub,
		"easydns": easy, "hosts": hosts, "smsc": smsc,
	}
}

// oneDomainDigest is every output EasyIMS derives from a site, one line
// per file or document: its SHA-256 and its name.
func oneDomainDigest(t *testing.T, s Site) string {
	t.Helper()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	sum := func(b []byte) string {
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:])
	}
	var lines []string
	for _, f := range files {
		lines = append(lines, fmt.Sprintf("%s %s", sum([]byte(fmt.Sprintf("%v|%o|%s|%s|%s", f.Delete, f.Mode, f.Owner, f.Group, f.Content))), f.Path))
	}
	doc, local := Publication(s)
	pub, _ := json.Marshal(struct {
		Doc   PubDoc
		Local []LocalRecord
	}{doc, local})
	names, _ := json.Marshal(Names(s))
	lines = append(lines,
		fmt.Sprintf("%s publication", sum(pub)),
		fmt.Sprintf("%s names", sum(names)),
		fmt.Sprintf("%s hosts", sum([]byte(HostsBlock(s)))))
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

// A site with no additional home domains renders exactly what it rendered
// before they existed: every Kamailio script, pyHSS file, zone, hosts block
// and DNS publication is byte-identical, so upgrading changes nothing on an
// existing deployment. The digests were taken from the code before the
// feature; regenerate with UPDATE_GOLDEN=1 only for an intended change of
// the one-domain output.
func TestOneDomainRenderUnchanged(t *testing.T) {
	for name, s := range oneDomainSites() {
		got := oneDomainDigest(t, s)
		path := "testdata/one_domain_" + name + ".sha256"
		if os.Getenv("UPDATE_GOLDEN") != "" {
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			gl, wl := strings.Split(got, "\n"), strings.Split(string(want), "\n")
			var diff []string
			for _, l := range gl {
				if !containsLine(wl, l) {
					diff = append(diff, "changed: "+l)
				}
			}
			for _, l := range wl {
				if !containsLine(gl, l) {
					diff = append(diff, "was:     "+l)
				}
			}
			t.Errorf("site %s: one-domain output changed:\n%s", name, strings.Join(diff, "\n"))
		}
	}
}

func containsLine(lines []string, l string) bool {
	for _, x := range lines {
		if x == l {
			return true
		}
	}
	return false
}
