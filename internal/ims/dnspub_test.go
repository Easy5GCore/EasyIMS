package ims

import (
	"slices"
	"strings"
	"testing"
)

func pubSite() Site {
	s := Defaults()
	s.Domain = "ims.mnc001.mcc001.3gppnetwork.org"
	s.PCSCF.IP = "192.0.2.70"
	s.ICSCF.IP, s.SCSCF.IP, s.HSS.IP = "127.0.0.1", "127.0.0.1", "127.0.0.1"
	s.DNS.Mode = "bind"
	s.Normalize()
	return s
}

func TestPublicationAbsoluteNamesAndNoLoopback(t *testing.T) {
	s := pubSite()
	doc, local := Publication(s)
	if doc.Schema != DNSDocSchema || doc.Mode != "local" || len(doc.Zones) == 0 {
		t.Fatalf("doc %+v", doc)
	}
	var sawSRV, sawNAPTR, sawA bool
	for _, z := range doc.Zones {
		if strings.HasSuffix(z.Name, ".") {
			t.Errorf("zone %q has a trailing dot", z.Name)
		}
		for _, r := range z.Records {
			if !strings.HasSuffix(r.Name, ".") {
				t.Errorf("record name %q is not absolute", r.Name)
			}
			if r.Type == "NS" || strings.HasPrefix(r.Name, "ns.") {
				t.Errorf("name server record published: %+v", r)
			}
			if (r.Type == "A") && strings.HasPrefix(r.Rdata, "127.") {
				t.Errorf("loopback published: %+v", r)
			}
			if r.Reason == "" {
				t.Errorf("no reason: %+v", r)
			}
			switch r.Type {
			case "SRV":
				sawSRV = true
				f := strings.Fields(r.Rdata)
				if len(f) != 4 || !strings.HasSuffix(f[3], "."+z.Name+".") {
					t.Errorf("SRV target not absolute: %q", r.Rdata)
				}
			case "NAPTR":
				sawNAPTR = true
				if !strings.HasSuffix(r.Rdata, "."+z.Name+".") {
					t.Errorf("NAPTR replacement not absolute: %q", r.Rdata)
				}
			case "A":
				if r.Name == "pcscf."+z.Name+"." && r.Rdata == "192.0.2.70" {
					sawA = true
				}
			}
		}
	}
	if !sawSRV || !sawNAPTR || !sawA {
		t.Errorf("srv=%v naptr=%v a=%v", sawSRV, sawNAPTR, sawA)
	}
	found := false
	for _, l := range local {
		if l.Name == "ims-agw."+s.Domain && l.Address == "127.0.0.1" {
			found = true
		}
	}
	if !found {
		t.Errorf("ims-agw not kept local: %+v", local)
	}
}

func TestPublicationHashFollowsContent(t *testing.T) {
	a, _ := Publication(pubSite())
	b, _ := Publication(pubSite())
	if a.Hash() != b.Hash() {
		t.Fatal("hash not stable")
	}
	s := pubSite()
	s.PCSCF.IP = "192.0.2.71"
	c, _ := Publication(s)
	if a.Hash() == c.Hash() {
		t.Fatal("hash ignores a changed address")
	}
	s.DNS.Mode, s.DNS.Servers = "easydns", []string{"192.0.2.53", "192.0.2.54"}
	d, _ := Publication(s)
	if d.Mode != "easydns" || c.Hash() == d.Hash() {
		t.Fatal("mode not in the hash")
	}
}

func TestEasyDNSMode(t *testing.T) {
	s := pubSite()
	s.DNS.Mode, s.DNS.Servers = "easydns", []string{"192.0.2.53", "192.0.2.54"}
	s.DNS.ServeIPs = []string{"198.51.100.9"} // ignored: EasyDNS is the only authoritative server
	if err := s.Validate(); err != nil && strings.Contains(err.Error(), "DNS") {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range dnsFiles(s) {
		got[f.Path] = f.Content
		if IsZoneFile(f.Path) {
			t.Errorf("zone file rendered in easydns mode: %s", f.Path)
		}
	}
	opts := got[BindOptionsPath]
	for _, want := range []string{
		"listen-on port 53 { 127.0.0.1; };", "listen-on-v6 { none; };", "allow-query { localhost; };",
		"recursion yes;", "allow-recursion { localhost; };", "forward only;",
		"forwarders { 192.0.2.53; 192.0.2.54; };", "dnssec-validation no;",
	} {
		if !strings.Contains(opts, want) {
			t.Errorf("options lack %q:\n%s", want, opts)
		}
	}
	if strings.Contains(opts, "198.51.100.9") || strings.Contains(opts, "recursion no") {
		t.Errorf("options not a forward-only cache:\n%s", opts)
	}
	if loc, ok := got[BindLocalPath]; !ok || strings.Contains(loc, "zone \"") || !strings.Contains(loc, "EasyDNS") {
		t.Errorf("zone include: %q", loc)
	}
	drop := got[ResolvedDropIn]
	if !strings.Contains(drop, "DNS=127.0.0.1\n") || strings.Contains(drop, "DNS=192.0.2") ||
		!strings.Contains(drop, "~"+s.Domain) || !strings.Contains(drop, "192.0.2.53, 192.0.2.54") {
		t.Errorf("drop-in: %s", drop)
	}
	hosts := HostsBlock(s)
	if !strings.Contains(hosts, "ims-agw."+s.Domain) || strings.Contains(hosts, "pcscf."+s.Domain) {
		t.Errorf("hosts block: %s", hosts)
	}
	s.DNS.Servers = nil
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "EasyDNS name server") {
		t.Errorf("easydns without servers validated: %v", err)
	}
}

// In mode easydns BIND stays in the managed set as a forward-only cache: it
// is never stopped, and it reloads when its options change.
func TestEasyDNSKeepsBINDRunning(t *testing.T) {
	s := planSite()
	s.DNS.Mode, s.DNS.Servers = "easydns", []string{"192.0.2.53", "192.0.2.54"}
	s.Normalize()
	if !slices.Contains(startOrder(s), "named.service") {
		t.Error("named.service left the managed set")
	}
	for _, a := range planFor(t, s) {
		if a.Unit == "named.service" && a.Action == actStop {
			t.Errorf("named stopped in easydns mode: %+v", a)
		}
	}
	if a := planFor(t, s, BindOptionsPath)["named.service"]; a.Action == actNone || a.Action == actStop {
		t.Errorf("named not reloaded when its options change: %+v", a)
	}
}
