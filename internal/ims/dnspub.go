package ims

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// DNSDocSchema is the schema of the document EasyIMS publishes its IMS zone
// records in (PUT /link/ims/dns on the core).
const DNSDocSchema = "easyims.dns/v1"

// PubRecord is one record of a published zone. Names are absolute (with the
// trailing dot), and so are the names inside Rdata.
type PubRecord struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	TTL    int    `json:"ttl"`
	Rdata  string `json:"rdata"`
	Reason string `json:"reason,omitempty"`
}

// PubZone is one published zone (no trailing dot).
type PubZone struct {
	Name    string      `json:"name"`
	TTL     int         `json:"ttl"`
	Records []PubRecord `json:"records"`
}

// PubDoc is the body of the publication.
type PubDoc struct {
	Schema string    `json:"schema"`
	Mode   string    `json:"mode"`
	Zones  []PubZone `json:"zones"`
}

// LocalRecord is a name that stays on this host (a loopback address): it
// is not published, and goes to /etc/hosts once EasyDNS serves the zones.
type LocalRecord struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// The DNS modes the core is told.
const (
	DNSModeLocal = "local"
	DNSModeEasy  = "easydns"
)

// DNSMode is EasyIMS's own DNS state as the core knows it: local (its BIND
// serves, or /etc/hosts) or easydns (handed over).
func DNSMode(s Site) string {
	if s.DNS.Mode == "easydns" {
		return "easydns"
	}
	return "local"
}

// abs makes name (relative to zone, or "@") an absolute name with the
// trailing dot.
func abs(name, zone string) string {
	switch {
	case name == "@":
		return zone + "."
	case strings.HasSuffix(name, "."):
		return name
	}
	return name + "." + zone + "."
}

// pubRdata makes the names inside a record's data absolute.
func pubRdata(typ, data, zone string) string {
	f := strings.Fields(data)
	switch typ {
	case "SRV": // priority weight port target
		if len(f) == 4 {
			f[3] = abs(f[3], zone)
		}
	case "NAPTR": // order pref "flags" "service" "regexp" replacement
		if len(f) >= 6 {
			f[len(f)-1] = abs(f[len(f)-1], zone)
		}
	case "CNAME", "NS":
		if len(f) == 1 {
			f[0] = abs(f[0], zone)
		}
	default:
		return data
	}
	return strings.Join(f, " ")
}

// pubReason says where a record comes from.
func pubReason(s Site, rec ZoneRecord, fqdn string) string {
	d := s.Domain
	switch rec.Type {
	case "NAPTR":
		return "SIP routing for the home domain (RFC 3263): SIP requests go to the I-CSCF"
	case "SRV":
		switch {
		case strings.HasPrefix(rec.Owner, "_diameter."):
			return "Diameter peer discovery (RFC 6733)"
		case strings.HasPrefix(rec.Owner, "_http."):
			return "The SCP's service port (N5 to the PCF)"
		case rec.Owner == "_sip._udp" || rec.Owner == "_sip._tcp":
			return "SIP routing for the home domain (RFC 3263): the I-CSCF's port"
		}
		return "The service port of " + strings.TrimSuffix(strings.SplitN(rec.Owner, ".", 3)[len(strings.SplitN(rec.Owner, ".", 3))-1], ".")
	}
	for _, x := range []struct{ prefix, why string }{
		{"pcscf.", "P-CSCF (pcscf.ip)"}, {"icscf.", "I-CSCF (icscf.ip)"}, {"scscf.", "S-CSCF (scscf.ip)"},
		{"hss.", "HSS (hss.ip)"}, {"tas.", "TAS (MMTel)"}, {"smsc.", "SMSC (SMS over IMS)"},
		{"ibcf.", "PSTN gateway (IBCF and TrGW)"}, {"mms.", "MMSC (MMS)"}, {"conf.", "Conference focus"},
		{"scp.", "SCP (N5)"}, {"pcf.", "PCF (N5)"}, {"ocs.", "Online charging system"},
	} {
		if strings.HasPrefix(fqdn, x.prefix) {
			return x.why
		}
	}
	if strings.TrimSuffix(fqdn, ".") == d {
		return "The home domain: resolves to the P-CSCF, the UE entry point"
	}
	return "An IMS name"
}

// Publication builds what EasyIMS publishes to the core: the records of the
// zones it serves (HandedZones), names absolute. Left out: the SOA and NS
// records and the name server's own address (EasyDNS has its own), and
// loopback addresses (they stay on this host: Local lists them).
func Publication(s Site) (PubDoc, []LocalRecord) {
	s.Normalize()
	doc := PubDoc{Schema: DNSDocSchema, Mode: DNSMode(s), Zones: []PubZone{}}
	local := []LocalRecord{}
	ttl := s.DNS.TTL
	if ttl <= 0 {
		ttl = 300
	}
	for _, z := range HandedZones(s) {
		pz := PubZone{Name: z, TTL: ttl, Records: []PubRecord{}}
		for _, r := range ZoneRecords(s, z) {
			if r.Type == "NS" || (r.Owner == "ns" && (r.Type == "A" || r.Type == "AAAA")) {
				continue
			}
			name := abs(r.Owner, z)
			if (r.Type == "A" || r.Type == "AAAA") && isLoopbackIP(r.Data) {
				local = append(local, LocalRecord{Name: strings.TrimSuffix(name, "."), Address: r.Data})
				continue
			}
			pz.Records = append(pz.Records, PubRecord{Name: name, Type: r.Type, TTL: ttl,
				Rdata: pubRdata(r.Type, r.Data, z), Reason: pubReason(s, r, name)})
		}
		doc.Zones = append(doc.Zones, pz)
	}
	return doc, local
}

// Hash is the content hash of a publication.
func (d PubDoc) Hash() string {
	b, _ := json.Marshal(d)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Count is the number of records in the publication.
func (d PubDoc) Count() int {
	n := 0
	for _, z := range d.Zones {
		n += len(z.Records)
	}
	return n
}
