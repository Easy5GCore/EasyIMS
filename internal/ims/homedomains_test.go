package ims

import (
	"slices"
	"strings"
	"testing"

	mmadmin "github.com/paulmataruso/easyims/internal/mmtel/admin"
)

const (
	d1 = "ims.mnc001.mcc001.3gppnetwork.org"
	d2 = "ims.mnc010.mcc315.3gppnetwork.org"
)

// twoDomainSite is a site with every feature that names the home domain
// on, and the 315-010 home domain added.
func twoDomainSite() Site {
	s := voicemailSite()
	s.MMTel.Conference.Enabled = true
	s.SMSC.Enabled = true
	s.Rx.PeerIP = "192.0.2.20"
	s.ExtraDomains = []ExtraDomain{{MCC: "315", MNC: "010"}}
	s.Normalize()
	return s
}

func TestExtraDomainsDerived(t *testing.T) {
	s := testSite()
	s.ExtraDomains = []ExtraDomain{{MCC: " 315", MNC: "010 "}, {MCC: "310", MNC: "26", Domain: " IMS.Example.NET. "}}
	s.Normalize()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	hs := s.ExtraHomeDomains()
	want := []HomeDomain{
		{N: 1, MCC: "315", MNC: "010", Domain: d2, EPCRealm: "epc.mnc010.mcc315.3gppnetwork.org", PubZone: "ims.mnc010.mcc315.pub.3gppnetwork.org", IMSIPrefix: "315010"},
		{N: 2, MCC: "310", MNC: "26", Domain: "ims.example.net", EPCRealm: "epc.mnc026.mcc310.3gppnetwork.org", PubZone: "ims.mnc026.mcc310.pub.3gppnetwork.org", IMSIPrefix: "31026"},
	}
	if !slices.Equal(hs, want) {
		t.Fatalf("home domains:\n got %+v\nwant %+v", hs, want)
	}
	// The override stays as given (normalised); blank stays blank, so the
	// UI shows which domains are derived.
	if s.ExtraDomains[0].Domain != "" || s.ExtraDomains[1].Domain != "ims.example.net" {
		t.Errorf("normalised inputs: %+v", s.ExtraDomains)
	}
	if got := s.HomeDomains()[0]; got.Domain != d1 || got.N != 0 || got.IMSIPrefix != "00101" {
		t.Errorf("primary: %+v", got)
	}
	for imsi, want := range map[string]string{
		"315010123456789": d2,
		"310260000000001": "ims.example.net",
		"001010000000001": d1,
		"999990000000001": d1,
		"":                d1,
	} {
		if got := s.HomeDomainOf(imsi); got != want {
			t.Errorf("HomeDomainOf(%q) = %q, want %q", imsi, got, want)
		}
	}
	if !s.IsHomeDomain("IMS.mnc010.mcc315.3gppnetwork.org.") || s.IsHomeDomain("ims.mnc011.mcc315.3gppnetwork.org") {
		t.Error("IsHomeDomain")
	}
	if got := s.ExtraHomeRealms(); got != d2+" ims.example.net" {
		t.Errorf("ExtraHomeRealms = %q", got)
	}
	if got := s.ExtraHomeDomainsRe(); got != `^(ims\.mnc010\.mcc315\.3gppnetwork\.org|ims\.example\.net)$` {
		t.Errorf("ExtraHomeDomainsRe = %q", got)
	}
	if s.ExtraDomainN(0) != "" || s.ExtraDomainN(1) != d2 || s.ExtraDomainN(2) != "ims.example.net" || s.ExtraDomainN(3) != "" {
		t.Error("ExtraDomainN")
	}
}

func TestExtraDomainsValidate(t *testing.T) {
	for _, c := range []struct {
		name  string
		extra []ExtraDomain
		want  string // "" valid
	}{
		{"none", nil, ""},
		{"one", []ExtraDomain{{MCC: "315", MNC: "010"}}, ""},
		{"three", []ExtraDomain{{MCC: "315", MNC: "010"}, {MCC: "310", MNC: "260"}, {MCC: "234", MNC: "15"}}, ""},
		{"four", []ExtraDomain{{MCC: "315", MNC: "010"}, {MCC: "310", MNC: "260"}, {MCC: "234", MNC: "15"}, {MCC: "208", MNC: "01"}}, "at most 3 additional home domains"},
		{"mcc", []ExtraDomain{{MCC: "31", MNC: "010"}}, "additional home domain 1: the MCC must be 3 digits"},
		{"mcc letters", []ExtraDomain{{MCC: "3a5", MNC: "010"}}, "the MCC must be 3 digits"},
		{"mnc", []ExtraDomain{{MCC: "315", MNC: "0100"}}, "the MNC must be 2 or 3 digits"},
		{"mnc empty", []ExtraDomain{{MCC: "315"}}, "the MNC must be 2 or 3 digits"},
		{"primary plmn", []ExtraDomain{{MCC: "001", MNC: "01"}}, "PLMN 001-01 is already the primary PLMN"},
		{"same plmn twice", []ExtraDomain{{MCC: "315", MNC: "010"}, {MCC: "315", MNC: "010"}}, "additional home domain 2: PLMN 315-010 is already additional home domain 1"},
		{"overlap with primary", []ExtraDomain{{MCC: "001", MNC: "010"}}, "PLMN 001-010 and PLMN 001-01 overlap (an IMSI starting 001010 could belong to either)"},
		{"overlap", []ExtraDomain{{MCC: "315", MNC: "01"}, {MCC: "315", MNC: "010"}}, "additional home domain 2: PLMN 315-010 and PLMN 315-01 overlap"},
		{"bad domain", []ExtraDomain{{MCC: "315", MNC: "010", Domain: "not a domain"}}, `"not a domain" is not a valid domain name`},
		{"primary domain", []ExtraDomain{{MCC: "315", MNC: "010", Domain: d1}}, "is already the IMS domain"},
		{"epc realm", []ExtraDomain{{MCC: "315", MNC: "010", Domain: "epc.mnc001.mcc001.3gppnetwork.org"}}, "is already the EPC realm"},
		{"inside primary", []ExtraDomain{{MCC: "315", MNC: "010", Domain: "x." + d1}}, "are inside one another"},
		{"same domain twice", []ExtraDomain{{MCC: "315", MNC: "010"}, {MCC: "310", MNC: "260", Domain: d2}}, "is already additional home domain 1"},
	} {
		s := testSite()
		s.ExtraDomains = c.extra
		s.Normalize()
		err := s.Validate()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: error %v, want %q", c.name, err, c.want)
		}
	}
}

// The Kamailio scripts of a two-domain site: every CSCF serves the second
// domain, the Cx modules route its identities to its realm, IMS-AKA keeps
// the REGISTER's own realm, and the S-CSCF finds a callee in whichever home
// domain it registered.
func TestTwoDomainKamailio(t *testing.T) {
	s := twoDomainSite()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	m := renderMap(t, s)
	get := func(p string) string {
		t.Helper()
		f, ok := m[p]
		if !ok {
			t.Fatalf("%s not rendered", p)
		}
		if strings.Contains(f.Content, "[[") && !strings.Contains(p, "register.cfg") {
			t.Errorf("%s: unrendered template action", p)
		}
		return f.Content
	}

	pcscf := get("/etc/kamailio_pcscf/pcscf.cfg")
	mustContain(t, "pcscf.cfg", pcscf, "alias=pcscf."+d1+"\n", "alias=pcscf."+d2+"\n")
	mo := get("/etc/kamailio_pcscf/route/mo.cfg")
	mustContain(t, "P-CSCF route MO", mo,
		"$var(home_domain) = $(pcscf_asserted_identity{uri.host});",
		`$var(home_domain) = "NETWORKNAME";`,
		`$var(new_hdr) = $(fu{tobody.uri}) + "@" + $var(home_domain);`)
	mustNotContain(t, "P-CSCF route MO", mo, `$var(new_hdr) = $(fu{tobody.uri}) + "@NETWORKNAME";`)
	// A REGISTER for any domain goes to the I-CSCF; Path and the P-CSCF's
	// own network stay as they were.
	reg := get("/etc/kamailio_pcscf/route/register.cfg")
	mustContain(t, "P-CSCF route REGISTER", reg, "$du = ICSCF_URI;", `$ru = "sip:"+$rd;`, "Path: <sip:term@HOSTNAME;lr>")

	icscf := get("/etc/kamailio_icscf/icscf.cfg")
	mustContain(t, "icscf.cfg", icscf, "alias="+d1+"\n", "alias="+d2+"\n", "alias=icscf."+d2+"\n",
		`#!define NETWORKNAME "`+d1+`"`, `#!define EXTRA_HOME_REALMS "`+d2+`"`)
	icscfMain := get("/etc/kamailio_icscf/kamailio_icscf.cfg")
	mustContain(t, "kamailio_icscf.cfg", icscfMain,
		`modparam("ims_icscf","cxdx_dest_realm", NETWORKNAME)`,
		`modparam("ims_icscf", "cxdx_home_realms", EXTRA_HOME_REALMS)`)
	// One HSS peer and default route answer for every realm.
	mustContain(t, "icscf.xml", get("/etc/kamailio_icscf/icscf.xml"), `<DefaultRoute FQDN="hss.`+d1+`" metric="10"/>`)
	mustContain(t, "scscf.xml", get("/etc/kamailio_scscf/scscf.xml"), `<DefaultRoute FQDN="hss.`+d1+`" metric="10"/>`)

	scscf := get("/etc/kamailio_scscf/scscf.cfg")
	mustContain(t, "scscf.cfg", scscf,
		`#!define EXTRA_HOME_REALMS "`+d2+`"`,
		`#!define HOME_DOMAINS_RE "^(ims\.mnc010\.mcc315\.3gppnetwork\.org)$"`,
		`#!define EXTRA_DOMAIN_1 "`+d2+`"`)
	mustNotContain(t, "scscf.cfg", scscf, "EXTRA_DOMAIN_2")
	main := get("/etc/kamailio_scscf/kamailio_scscf.cfg")
	ifBalance(t, "kamailio_scscf.cfg", main)
	mustContain(t, "kamailio_scscf.cfg", main,
		`modparam("ims_auth", "cxdx_home_realms", EXTRA_HOME_REALMS)`,
		`modparam("ims_registrar_scscf", "cxdx_home_realms", EXTRA_HOME_REALMS)`,
		// IMS-AKA: the challenge, authentication and resync realm is the
		// REGISTER's To domain, the domain the phone registers in.
		`ims_www_challenge("REG_MAR_REPLY", "$td", "$avp(alg)")`,
		`ims_www_authenticate("$td")`,
		// Terminating requests for the second domain are served.
		`if (uri == myself || $rd == NETWORKNAME || $rd =~ HOME_DOMAINS_RE || uri =~ "tel:.*") {`+"\n\t\t\troute(HOME_DOMAIN);",
		"if ($rd != NETWORKNAME && !($rd =~ HOME_DOMAINS_RE)) {\n\t\t$rd = NETWORKNAME;\n\t}\n\troute(HOME_DOMAIN);",
		"if ($rd != NETWORKNAME && !($rd =~ HOME_DOMAINS_RE)) {\n\t\t\t$rd = NETWORKNAME;\n\t\t}\n\t\troute(HOME_DOMAIN);\n\t\troute(FINAL_TERM);",
		"\nroute[HOME_DOMAIN]\n{\n",
		"\t$rd = EXTRA_DOMAIN_1;\n\tif (term_impu_registered(\"location\")) {")
	mustNotContain(t, "kamailio_scscf.cfg", main, "if ($rd != NETWORKNAME) {\n\t\t$rd = NETWORKNAME;\n\t}\n\n\tset_dlg_profile")
	// The originating side needs no move: a callee not registered under
	// the dialled domain goes to the I-CSCF, whose LIR finds it by number,
	// and the terminating side moves the Request-URI.
	if n := strings.Count(main, "route(HOME_DOMAIN);"); n != 3 {
		t.Errorf("route(HOME_DOMAIN) called %d times, want 3 (main, term, RO_TERM_REPLY)", n)
	}
	// route[HOME_DOMAIN]: own domain first, then the primary, then each
	// additional one; the domain goes back when none has the callee.
	hd := main[strings.Index(main, "\nroute[HOME_DOMAIN]"):]
	hd = hd[:strings.Index(hd, "\n}\n")]
	steps := []string{
		"if ($rd != NETWORKNAME && !($rd =~ HOME_DOMAINS_RE)) {\n\t\treturn;",
		"if (term_impu_registered(\"location\")) {\n\t\treturn;",
		"$var(hd_rd) = $rd;",
		"$rd = NETWORKNAME;",
		"$rd = EXTRA_DOMAIN_1;",
		"$rd = $var(hd_rd);",
	}
	at := 0
	for _, st := range steps {
		i := strings.Index(hd[at:], st)
		if i < 0 {
			t.Fatalf("route[HOME_DOMAIN]: %q missing or out of order:\n%s", st, hd)
		}
		at += i + len(st)
	}
	if strings.Count(hd, "{") != strings.Count(hd, "}")+1 {
		t.Errorf("route[HOME_DOMAIN]: unbalanced braces:\n%s", hd)
	}

	// The TAS, conference focus and voicemail keep the primary domain's
	// names: they are the network's.
	tas := get("/etc/kamailio_tas/tas.cfg")
	mustContain(t, "tas.cfg", tas, `#!define CONF_DOMAIN "conf.`+d1+`"`, `#!define VM_DOMAIN "vm.`+d1+`"`)
}

func TestThreeDomainKamailio(t *testing.T) {
	s := testSite()
	s.ExtraDomains = []ExtraDomain{{MCC: "315", MNC: "010"}, {MCC: "310", MNC: "260"}, {MCC: "234", MNC: "15", Domain: "ims.example.net"}}
	s.Normalize()
	m := renderMap(t, s)
	scscf := m["/etc/kamailio_scscf/scscf.cfg"].Content
	mustContain(t, "scscf.cfg", scscf,
		`#!define EXTRA_HOME_REALMS "`+d2+` ims.mnc260.mcc310.3gppnetwork.org ims.example.net"`,
		`#!define HOME_DOMAINS_RE "^(ims\.mnc010\.mcc315\.3gppnetwork\.org|ims\.mnc260\.mcc310\.3gppnetwork\.org|ims\.example\.net)$"`,
		`#!define EXTRA_DOMAIN_1 "`+d2+`"`,
		`#!define EXTRA_DOMAIN_2 "ims.mnc260.mcc310.3gppnetwork.org"`,
		`#!define EXTRA_DOMAIN_3 "ims.example.net"`)
	main := m["/etc/kamailio_scscf/kamailio_scscf.cfg"].Content
	for _, n := range []string{"1", "2", "3"} {
		mustContain(t, "route[HOME_DOMAIN]", main, "$rd = EXTRA_DOMAIN_"+n+";")
	}
	mustContain(t, "pcscf.cfg", m["/etc/kamailio_pcscf/pcscf.cfg"].Content, "alias=pcscf.ims.example.net\n", "alias=pcscf.ims.mnc260.mcc310.3gppnetwork.org\n")
}

// pyHSS gives each subscriber its identities in the home domain of its
// IMSI's PLMN: the default iFC and Sh templates choose it in Jinja.
func TestTwoDomainPyHSS(t *testing.T) {
	m := renderMap(t, twoDomainSite())
	ifc := m["/etc/pyhss/default_ifc.xml"].Content
	if ifc == "" {
		for p := range m {
			if strings.Contains(p, "default_ifc") {
				ifc = m[p].Content
			}
		}
	}
	jinja := "{%- set imsi_s = iFC_vars.imsi | string %}\n" +
		"{%- if imsi_s.startswith('315010') %}{%- set home_domain = '" + d2 + "' %}\n" +
		"{%- else %}{%- set home_domain = '" + d1 + "' %}\n" +
		"{%- endif %}"
	mustContain(t, "default_ifc.xml", ifc, jinja,
		"<PrivateID>{{ iFC_vars.imsi }}@{{ home_domain }}</PrivateID>",
		"<Identity>sip:{{ iFC_vars.imsi }}@{{ home_domain }}</Identity>",
		"<Identity>sip:+{{ iFC_vars.msisdn }}@{{ home_domain }}</Identity>",
		"<Identity>sip:{{ extra }}@{{ home_domain }}</Identity>",
		// The application servers and the conference focus are the
		// network's: primary names.
		"<ServerName>sip:tas."+d1)
	if strings.Index(ifc, jinja) > strings.Index(ifc, "<PrivateID>") {
		t.Error("home_domain is set after its first use")
	}
	for p, f := range m {
		if strings.HasSuffix(p, "default_sh_user_data.xml") {
			mustContain(t, p, f.Content, jinja, "<IMSPublicIdentity>sip:{{ iFC_vars.imsi }}@{{ home_domain }}</IMSPublicIdentity>")
		}
	}
	// pyHSS itself (Origin-Realm, the S-CSCF pool) stays the primary's:
	// it answers Cx for every realm.
	for p, f := range m {
		if strings.HasSuffix(p, "/pyhss/config.yaml") {
			mustContain(t, p, f.Content, `OriginRealm: "`+d1+`"`, "scscf."+d1)
		}
	}
}

func TestTwoDomainDNS(t *testing.T) {
	s := twoDomainSite()
	if got := zones(s); !slices.Contains(got, d2) || !slices.Contains(got, "ims.mnc010.mcc315.pub.3gppnetwork.org") {
		t.Errorf("zones = %v", got)
	}
	handed := HandedZones(s)
	if want := []string{d1, "ims.mnc001.mcc001.pub.3gppnetwork.org", d2, "ims.mnc010.mcc315.pub.3gppnetwork.org"}; !slices.Equal(handed, want) {
		t.Errorf("HandedZones = %v, want %v", handed, want)
	}
	z := renderZone(s, d2)
	mustContain(t, "zone "+d2, z,
		"$ORIGIN "+d2+".",
		`@                        IN NAPTR 10 50 "s" "SIP+D2U" "" _sip._udp`,
		"_sip._udp                IN SRV   0 0 4060 icscf",
		"_sip._udp.pcscf          IN SRV   0 0 5060 pcscf",
		"_sip._udp.scscf          IN SRV   0 0 6060 scscf",
		"_diameter._tcp           IN SRV   0 0 3868 hss",
		"@                        IN A     192.0.2.10",
		"pcscf                    IN A     192.0.2.10",
		"icscf                    IN A     127.0.1.1",
		"scscf                    IN A     127.0.1.2",
		"hss                      IN A     127.0.1.3",
		"smsc                     IN A",
		"xcap                     IN A")
	// The conference focus and the voicemail host are the primary's.
	mustNotContain(t, "zone "+d2, z, "conf", "vm ", "mms")
	mustContain(t, "pub zone", renderZone(s, "ims.mnc010.mcc315.pub.3gppnetwork.org"), "xcap                     IN A")
	// The same records go to EasyDNS through the core link.
	doc, _ := Publication(s)
	var names []string
	for _, pz := range doc.Zones {
		names = append(names, pz.Name)
	}
	if !slices.Contains(names, d2) || !slices.Contains(names, "ims.mnc010.mcc315.pub.3gppnetwork.org") {
		t.Errorf("published zones = %v", names)
	}
	for _, pz := range doc.Zones {
		if pz.Name != d2 {
			continue
		}
		var got []string
		for _, r := range pz.Records {
			got = append(got, r.Type+" "+r.Name)
		}
		for _, want := range []string{"NAPTR " + d2 + ".", "SRV _sip._udp." + d2 + ".", "SRV _sip._udp.icscf." + d2 + ".", "SRV _diameter._tcp." + d2 + ".", "A pcscf." + d2 + ".", "A " + d2 + "."} {
			if !slices.Contains(got, want) {
				t.Errorf("published %s lacks %s: %v", d2, want, got)
			}
		}
	}
	// BIND serves the zone and the resolver sends its queries there.
	m := renderMap(t, s)
	mustContain(t, "named.conf.local", m[BindLocalPath].Content, `zone "`+d2+`"`)
	mustContain(t, "resolved drop-in", m[ResolvedDropIn].Content, "~"+d2)
	if _, ok := m[zonePath(d2)]; !ok {
		t.Errorf("no zone file for %s", d2)
	}
	// /etc/hosts mode lists the names too.
	h := s
	h.DNS.Mode = "hosts"
	mustContain(t, "hosts block", HostsBlock(h), "pcscf."+d2, "icscf."+d2, "scscf."+d2)
}

// Ut and conferencing for a phone of the second PLMN: its XCAP root and
// conference factory are its own domain's; its Ut Digest usernames name its
// own private identity, in the one Ut realm.
func TestTwoDomainMMTel(t *testing.T) {
	s := twoDomainSite()
	x := XCAPNames(s)
	for _, want := range []string{"xcap.ims.mnc001.mcc001.pub.3gppnetwork.org", "xcap." + d1, "xcap.ims.mnc010.mcc315.pub.3gppnetwork.org", "xcap." + d2} {
		if !slices.Contains(x, want) {
			t.Errorf("XCAPNames %v lacks %s", x, want)
		}
	}
	if f := FactoryURIs(s); !slices.Contains(f, "sip:mmtel@conf-factory."+d2) || f[0] != "sip:mmtel@conf-factory."+d1 {
		t.Errorf("FactoryURIs = %v", f)
	}
	set := MMTelSettings(s)
	if set.Domain != d1 || set.UserDomain == nil || set.UserDomain("315010123456789") != d2 || set.UserDomain("001010000000001") != d1 {
		t.Errorf("MMTelSettings domains: %q", set.Domain)
	}
	if u := mmadmin.UtUsernames("315010123456789", "15550001111", set.UserDomain("315010123456789")); !slices.Contains(u, "315010123456789@"+d2) || !slices.Contains(u, "sip:+15550001111@"+d2) {
		t.Errorf("UtUsernames = %v", u)
	}
	if e := MMTelEnvOf(s); e.HomeDomainOf("315010123456789") != d2 || e.HomeDomainOf("001010000000001") != d1 {
		t.Error("MMTelEnv.HomeDomainOf")
	}
}

// Online charging takes an IMSI of an additional home domain's PLMN as an
// IMSI (END_USER_IMSI), as one of the primary PLMN.
func TestTwoDomainChargingIMSI(t *testing.T) {
	s := twoDomainSite()
	if got := s.ChargingIMSIRe(); got != "^(00101[0-9]{10}|315010[0-9]{9})$" {
		t.Errorf("ChargingIMSIRe = %q", got)
	}
	s.ExtraDomains = nil
	if got := s.ChargingIMSIRe(); got != "^00101[0-9]{10}$" {
		t.Errorf("one domain: ChargingIMSIRe = %q", got)
	}
}

// With no additional home domain, nothing the feature adds appears.
func TestOneDomainHasNoExtras(t *testing.T) {
	for name, s := range oneDomainSites() {
		for p, f := range renderMap(t, s) {
			for _, w := range []string{"EXTRA_HOME_REALMS", "HOME_DOMAINS_RE", "HOME_DOMAIN", "cxdx_home_realms", "home_domain", "mnc010"} {
				if strings.Contains(f.Content, w) {
					t.Errorf("%s: %s has %q", name, p, w)
				}
			}
		}
		if s.IFCDomain() != s.Domain || len(s.ExtraHomeDomains()) != 0 || s.HomeDomainOf("315010123456789") != s.Domain {
			t.Errorf("%s: one-domain helpers", name)
		}
	}
}
