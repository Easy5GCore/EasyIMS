package ims

import (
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
	if err := s.Validate(); err != nil && strings.Contains(err.Error(), "DNS") {
		t.Fatal(err)
	}
	var drop string
	for _, f := range dnsFiles(s) {
		if f.Path == ResolvedDropIn {
			drop = f.Content
		}
		if f.Path == BindLocalPath || IsZoneFile(f.Path) {
			t.Errorf("BIND file rendered in easydns mode: %s", f.Path)
		}
	}
	if !strings.Contains(drop, "DNS=192.0.2.53 192.0.2.54") || strings.Contains(drop, "127.0.0.1") {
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
