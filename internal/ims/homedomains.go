package ims

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Additional home domains (IMS setup → Network identity). The packet core
// may serve SIMs of more than one PLMN; a SIM without an ISIM domain
// derives its home domain from its own IMSI (TS 23.003 13.2:
// ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org), so a 315-010 SIM registers as
// sip:<IMSI>@ims.mnc010.mcc315.3gppnetwork.org with that realm. Each
// additional home domain is served by the same P-, I- and S-CSCF, HSS and
// application servers as the primary one:
//
//   - P-CSCF: an alias (pcscf.<domain>); a REGISTER for any domain goes to
//     the I-CSCF, and the tel: identity of a Samsung phone is completed with
//     its own registered domain.
//   - I-CSCF: aliases; the UAR and LIR of an identity in the domain carry it
//     as Destination-Realm (ims_icscf cxdx_home_realms, EasyIMS patch).
//   - S-CSCF: MAR and SAR carry the identity's domain as Destination-Realm
//     (ims_auth and ims_registrar_scscf cxdx_home_realms), IMS-AKA uses the
//     realm of the REGISTER's To (as it always did), and a request for any
//     home domain or number is served, in the home domain the callee
//     registered in (route[HOME_DOMAIN]).
//   - pyHSS: the default iFC lists a subscriber's identities in the home
//     domain of its IMSI's PLMN.
//   - DNS: the domain's names and SIP/Diameter records, as the primary
//     domain has them, in their own zone (published to EasyDNS too).
//
// At most MaxExtraHomeDomains: the core takes at most 8 zones from EasyIMS,
// and each home domain has two (its own and, with Ut, its pub zone).

// MaxExtraHomeDomains is how many additional home domains a site takes.
const MaxExtraHomeDomains = 3

// ExtraDomain is one additional IMS home domain, given by the PLMN whose
// SIMs use it.
type ExtraDomain struct {
	MCC string `json:"mcc" example:"315" doc:"Mobile country code of the PLMN whose SIMs use this home domain, 3 digits"`
	MNC string `json:"mnc" example:"010" doc:"Mobile network code of that PLMN, 2 or 3 digits as on the SIM (01 and 001 differ: it decides which IMSIs belong to the PLMN)"`
	// Domain overrides ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org.
	Domain string `json:"domain,omitempty" required:"false" example:"ims.mnc010.mcc315.3gppnetwork.org" doc:"The home domain, when the SIMs' ISIM names another one; blank: ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org (TS 23.003 13.2), MNC padded to 3 digits"`
}

// HomeDomain is a home domain as the configuration uses it: the domain,
// its PLMN and the names derived from it.
type HomeDomain struct {
	// N numbers the additional domains from 1 (0: the primary one).
	N        int
	MCC, MNC string
	Domain   string
	// EPCRealm is epc.mnc<MNC>.mcc<MCC>.3gppnetwork.org (TS 23.003 19.4.2.1).
	EPCRealm string
	// PubZone is the XCAP root's zone, ims.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org.
	PubZone string
	// IMSIPrefix is MCC+MNC as the SIMs' IMSIs start.
	IMSIPrefix string
}

func pad3(mnc string) string {
	if len(mnc) == 2 {
		return "0" + mnc
	}
	return mnc
}

// plmnDomain is <label>.mnc<MNC>.mcc<MCC>.3gppnetwork.org.
func plmnDomain(label, mcc, mnc string) string {
	return fmt.Sprintf("%s.mnc%s.mcc%s.3gppnetwork.org", label, pad3(mnc), mcc)
}

func (e *ExtraDomain) normalize() {
	e.MCC = strings.TrimSpace(e.MCC)
	e.MNC = strings.TrimSpace(e.MNC)
	e.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(e.Domain), "."))
}

// home is e as a HomeDomain.
func (e ExtraDomain) home(n int) HomeDomain {
	h := HomeDomain{N: n, MCC: e.MCC, MNC: e.MNC, Domain: e.Domain, IMSIPrefix: e.MCC + e.MNC}
	if e.MCC != "" && e.MNC != "" {
		if h.Domain == "" {
			h.Domain = plmnDomain("ims", e.MCC, e.MNC)
		}
		h.EPCRealm = plmnDomain("epc", e.MCC, e.MNC)
		h.PubZone = strings.Replace(plmnDomain("ims", e.MCC, e.MNC), ".3gppnetwork.org", ".pub.3gppnetwork.org", 1)
	}
	return h
}

// ExtraHomeDomains are the additional home domains, derived.
func (s Site) ExtraHomeDomains() []HomeDomain {
	out := []HomeDomain{}
	for i, e := range s.ExtraDomains {
		out = append(out, e.home(i+1))
	}
	return out
}

// HomeDomains are every home domain: the primary one first.
func (s Site) HomeDomains() []HomeDomain {
	p := HomeDomain{MCC: s.MCC, MNC: s.MNC, Domain: s.Domain, EPCRealm: s.EPCRealm, IMSIPrefix: s.MCC + s.MNC}
	if s.MCC != "" && s.MNC != "" {
		p.PubZone = strings.Replace(plmnDomain("ims", s.MCC, s.MNC), ".3gppnetwork.org", ".pub.3gppnetwork.org", 1)
	}
	return append([]HomeDomain{p}, s.ExtraHomeDomains()...)
}

// HomeDomainOf is the home domain of the subscriber with imsi: the domain
// of the PLMN its IMSI starts with (the longest match), else the primary.
func (s Site) HomeDomainOf(imsi string) string {
	return homeDomainOf(s.Domain, s.ExtraHomeDomains(), imsi)
}

// homeDomainOf is the domain of the extra home domain whose PLMN imsi
// starts with (the longest match), else primary.
func homeDomainOf(primary string, extra []HomeDomain, imsi string) string {
	best, n := primary, 0
	for _, h := range extra {
		if h.IMSIPrefix != "" && strings.HasPrefix(imsi, h.IMSIPrefix) && len(h.IMSIPrefix) > n {
			best, n = h.Domain, len(h.IMSIPrefix)
		}
	}
	return best
}

// IsHomeDomain reports whether d is one of the site's home domains.
func (s Site) IsHomeDomain(d string) bool {
	d = strings.ToLower(strings.TrimSuffix(d, "."))
	return slices.ContainsFunc(s.HomeDomains(), func(h HomeDomain) bool { return h.Domain == d })
}

// ExtraDomainN is the n-th additional home domain (from 1), "" when there
// is none (the S-CSCF's EXTRA_DOMAIN_<n>).
func (s Site) ExtraDomainN(n int) string {
	if hs := s.ExtraHomeDomains(); n >= 1 && n <= len(hs) {
		return hs[n-1].Domain
	}
	return ""
}

// ExtraHomeRealms is the Cx module parameter cxdx_home_realms: the
// additional home domains, space separated.
func (s Site) ExtraHomeRealms() string {
	var out []string
	for _, h := range s.ExtraHomeDomains() {
		out = append(out, h.Domain)
	}
	return strings.Join(out, " ")
}

// ExtraHomeDomainsRe matches the additional home domains, whole (the
// S-CSCF's HOME_DOMAINS_RE, a POSIX extended regular expression; Kamailio
// keeps a backslash before a dot in a string as it is).
func (s Site) ExtraHomeDomainsRe() string {
	var alts []string
	for _, h := range s.ExtraHomeDomains() {
		alts = append(alts, regexp.QuoteMeta(h.Domain))
	}
	return "^(" + strings.Join(alts, "|") + ")$"
}

// IFCDomain is the domain of a subscriber's identities in pyHSS's default
// iFC and Sh data: the IMS domain, or with additional home domains the
// Jinja variable IFCJinjaDomains sets for each subscriber.
func (s Site) IFCDomain() string {
	if len(s.ExtraDomains) == 0 {
		return s.Domain
	}
	return "{{ home_domain }}"
}

// IFCJinjaDomains is the Jinja that sets home_domain in pyHSS's default
// iFC: the home domain of the subscriber's IMSI (longest PLMN first).
func (s Site) IFCJinjaDomains() string {
	hs := s.HomeDomains()
	slices.SortStableFunc(hs, func(a, b HomeDomain) int { return len(b.IMSIPrefix) - len(a.IMSIPrefix) })
	var b strings.Builder
	b.WriteString("{%- set imsi_s = iFC_vars.imsi | string %}\n")
	first := true
	for _, h := range hs {
		if h.N == 0 {
			continue
		}
		kw := "elif"
		if first {
			kw, first = "if", false
		}
		fmt.Fprintf(&b, "{%%- %s imsi_s.startswith('%s') %%}{%%- set home_domain = '%s' %%}\n", kw, h.IMSIPrefix, h.Domain)
	}
	fmt.Fprintf(&b, "{%%- else %%}{%%- set home_domain = '%s' %%}\n{%%- endif %%}", s.Domain)
	return b.String()
}

// extraHomeHostNames are the additional home domains' names: as the
// primary domain has them for the CSCFs, the HSS, the TAS, the SMSC and the
// PSTN gateway (the functions are the same ones). Their XCAP roots are in
// XCAPNames (mmtelHostNames). The conference focus, the voicemail host and
// the MMSC keep their primary names only: they are the network's, not a
// home domain's.
func extraHomeHostNames(s Site) []hostName {
	var n []hostName
	for _, h := range s.ExtraHomeDomains() {
		if h.Domain == "" {
			continue
		}
		d := h.Domain
		n = append(n,
			hostName{d, s.PCSCF.IP},
			hostName{"pcscf." + d, s.PCSCF.IP},
			hostName{"icscf." + d, s.ICSCF.IP},
			hostName{"scscf." + d, s.SCSCF.IP},
			hostName{"hss." + d, s.HSS.IP},
			hostName{"tas." + d, tasIP(s)})
		if s.SMSC.Enabled {
			n = append(n, hostName{"smsc." + d, s.SMSC.IP})
		}
		if s.PSTN.Enabled {
			n = append(n, hostName{"ibcf." + d, s.PSTN.IP})
		}
	}
	return n
}

// extraHomeZones are the zones of the additional home domains: each
// domain and, with Ut on, its pub zone.
func extraHomeZones(s Site) []string {
	var z []string
	ut := s.MMTel.Enabled && s.MMTel.Ut.Enabled
	for _, h := range s.ExtraHomeDomains() {
		if h.Domain == "" {
			continue
		}
		z = append(z, h.Domain)
		if ut && h.PubZone != "" {
			z = append(z, h.PubZone)
		}
	}
	return z
}

// isExtraHomeDomain reports whether zone is one of the additional home
// domains.
func isExtraHomeDomain(s Site, zone string) bool {
	for _, h := range s.ExtraHomeDomains() {
		if h.Domain == zone {
			return true
		}
	}
	return false
}

func (s *Site) normalizeExtraDomains() {
	for i := range s.ExtraDomains {
		s.ExtraDomains[i].normalize()
	}
}

// validateExtraDomains checks the additional home domains against each
// other and the site's own domains.
func (s Site) validateExtraDomains() []error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if len(s.ExtraDomains) > MaxExtraHomeDomains {
		bad("at most %d additional home domains (the core takes 8 IMS zones: two per home domain)", MaxExtraHomeDomains)
	}
	own := map[string]string{s.Domain: "the IMS domain", s.EPCRealm: "the EPC realm", s.Domain5GC: "the 5GC domain"}
	plmns := map[string]string{s.MCC + "-" + s.MNC: "the primary PLMN"}
	all := s.HomeDomains()
	for _, h := range s.ExtraHomeDomains() {
		name := fmt.Sprintf("additional home domain %d", h.N)
		if len(h.MCC) != 3 || !digitsRe.MatchString(h.MCC) {
			bad("%s: the MCC must be 3 digits", name)
			continue
		}
		if (len(h.MNC) != 2 && len(h.MNC) != 3) || !digitsRe.MatchString(h.MNC) {
			bad("%s: the MNC must be 2 or 3 digits", name)
			continue
		}
		id := h.MCC + "-" + h.MNC
		if what, ok := plmns[id]; ok {
			bad("%s: PLMN %s is already %s", name, id, what)
			continue
		}
		plmns[id] = name
		if !fqdnRe.MatchString(h.Domain) {
			bad("%s: %q is not a valid domain name", name, h.Domain)
			continue
		}
		if what, ok := own[h.Domain]; ok {
			bad("%s: %s is already %s", name, h.Domain, what)
			continue
		}
		own[h.Domain] = name
		for _, o := range all {
			if o.N == h.N || o.Domain == "" {
				continue
			}
			if strings.HasSuffix(h.Domain, "."+o.Domain) || strings.HasSuffix(o.Domain, "."+h.Domain) {
				bad("%s: %s and %s are inside one another; home domains must be separate zones", name, h.Domain, o.Domain)
			}
			if o.N < h.N || o.N == 0 {
				if o.IMSIPrefix != "" && (strings.HasPrefix(h.IMSIPrefix, o.IMSIPrefix) || strings.HasPrefix(o.IMSIPrefix, h.IMSIPrefix)) {
					bad("%s: PLMN %s and PLMN %s-%s overlap (an IMSI starting %s could belong to either), so the IMSI can't tell a subscriber's home domain", name, id, o.MCC, o.MNC, longer(h.IMSIPrefix, o.IMSIPrefix))
				}
			}
		}
	}
	return errs
}

func longer(a, b string) string {
	if len(a) >= len(b) {
		return a
	}
	return b
}
