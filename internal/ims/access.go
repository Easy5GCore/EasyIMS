package ims

import (
	"context"
	"encoding/json"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// What the P-CSCF knows of each registered UE's access: LTE, NR or Wi-Fi
// (ADR-0028). The P-CSCF keeps it in two in-memory tables that the agent
// may read (htable.dump): ue_acc, written at each registration's 200 OK,
// and wifi_bad_apn, the REGISTERs it refused because they said Wi-Fi but
// came from outside the declared UE pools.

// Access types.
const (
	AccessLTE  = "lte"
	AccessNR   = "nr"
	AccessWiFi = "wifi"
)

// UEAccess is one registered UE as the P-CSCF saw its last REGISTER.
type UEAccess struct {
	UEIP string `json:"ue_ip"`
	// Access is lte (or another 3GPP access), nr or wifi.
	Access    string    `json:"access" enum:"lte,nr,wifi"`
	IMPU      string    `json:"impu" doc:"The public identity it registered (the REGISTER's To URI)"`
	Transport string    `json:"transport" doc:"udp, tcp or tls: how the REGISTER came"`
	UpdatedAt time.Time `json:"updated_at" doc:"Its last REGISTER's 200 OK"`
	ExpiresAt time.Time `json:"expires_at"`
	// PANI is its P-Access-Network-Info as sent.
	PANI string `json:"pani"`
	// APMAC is the Wi-Fi access point (P-Access-Network-Info i-wlan-node-id).
	APMAC string `json:"ap_mac,omitempty" required:"false"`
	// Cell is the serving cell on LTE or NR (utran-cell-id-3gpp, nrcgi).
	Cell string `json:"cell,omitempty" required:"false"`
	// CellularNetworkInfo is the header a UE on Wi-Fi sends with the last
	// cell it saw (TS 24.229 7.2.15).
	CellularNetworkInfo string `json:"cellular_network_info,omitempty" required:"false"`
	// LastCell, LastCellAccess and LastCellAgeSeconds are read from it.
	LastCell           string `json:"last_cell,omitempty" required:"false"`
	LastCellAccess     string `json:"last_cell_access,omitempty" required:"false"`
	LastCellAgeSeconds int    `json:"last_cell_age_seconds,omitempty" required:"false" doc:"cell-info-age: how long ago the UE saw that cell; 0 when not given"`
	// InUEPool is false for a UE outside every declared UE pool (only set
	// when pools are declared).
	InUEPool *bool `json:"in_ue_pool,omitempty" required:"false"`
}

// WrongAPN is a REGISTER the P-CSCF refused: it said Wi-Fi but came from
// outside the declared UE pools, so the ePDG did not use the IMS APN.
type WrongAPN struct {
	UEIP  string    `json:"ue_ip"`
	IMPU  string    `json:"impu"`
	PANI  string    `json:"pani"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
	Count int       `json:"count"`
}

// AccessState is every registered UE's access, counted by type.
type AccessState struct {
	// Available is false when the P-CSCF could not be read; Reason says why.
	Available bool       `json:"available"`
	Reason    string     `json:"reason,omitempty" required:"false"`
	LTE       int        `json:"lte"`
	NR        int        `json:"nr"`
	WiFi      int        `json:"wifi"`
	UEs       []UEAccess `json:"ues"`
	WrongAPN  []WrongAPN `json:"wrong_apn"`
	// WiFiQoS is the policy in force for UEs on Wi-Fi: off or cellular.
	WiFiQoS string `json:"wifi_qos" enum:"off,cellular"`
	// UEPools are the declared UE pools the P-CSCF checks Wi-Fi against.
	UEPools []string `json:"ue_pools"`
	// WrongAPNHelp explains WrongAPN entries, for the GUI.
	WrongAPNHelp string `json:"wrong_apn_help"`
}

// WrongAPNHelp is what the GUI says about refused Wi-Fi registrations.
const WrongAPNHelp = "These phones registered over Wi-Fi (P-Access-Network-Info says IEEE-802.11, 3GPP-WLAN or untrusted-non-3GPP-VIRTUAL-EPC) " +
	"from an address outside every declared UE pool, so the P-CSCF refused them (403). The ePDG is not using the IMS APN: a phone's " +
	"Wi-Fi calling tunnel names the IMS APN (\"ims\"), and the ePDG's S2b session must ask the PGW/SMF for that APN, so the phone gets an " +
	"address from the same IMS pool as on LTE. osmo-epdg, for one, keeps the first APN each IMSI attached with until it restarts, " +
	"so a phone that first came up on \"internet\" stays there. Fix the ePDG's APN " +
	"handling; if that can't be done, declare the pool it really uses in Network → Routes → UE pool routing."

// KamRPC is the read-only Kamailio RPC the access view needs.
type KamRPC interface {
	KamailioRPC(ctx context.Context, role, method string, params ...any) (json.RawMessage, error)
}

// htableItem is one entry of htable.dump.
type htableItem struct {
	Name  string          `json:"name"`
	Value json.RawMessage `json:"value"`
	Type  string          `json:"type"`
}

// parseHTableDump reads htable.dump's result: a list of slots, each with
// its items (one object when the table has a single slot in use).
func parseHTableDump(raw json.RawMessage) (map[string]string, error) {
	out := map[string]string{}
	t := strings.TrimSpace(string(raw))
	if t == "" || t == "null" {
		return out, nil
	}
	type slot struct {
		Slot []htableItem `json:"slot"`
	}
	var slots []slot
	if strings.HasPrefix(t, "{") {
		var one slot
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, err
		}
		slots = []slot{one}
	} else if err := json.Unmarshal(raw, &slots); err != nil {
		return nil, err
	}
	for _, s := range slots {
		for _, it := range s.Slot {
			var v any
			if err := json.Unmarshal(it.Value, &v); err != nil {
				continue
			}
			switch x := v.(type) {
			case string:
				out[it.Name] = x
			case float64:
				out[it.Name] = strconv.FormatInt(int64(x), 10)
			}
		}
	}
	return out, nil
}

// readHTable dumps one of the P-CSCF's htables the agent allows.
func readHTable(ctx context.Context, ag KamRPC, table string) (map[string]string, error) {
	raw, err := ag.KamailioRPC(ctx, "pcscf", "htable.dump", table)
	if err != nil {
		return nil, err
	}
	return parseHTableDump(raw)
}

func unixTime(s string) time.Time {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}

// ParseUEAccess reads one ue_acc entry (route UE_ACCESS_RECORD):
// "<access>|<updated>|<expires>|<transport>|<IMPU>|<CNI>|<P-ANI>".
func ParseUEAccess(ip, v string) (UEAccess, bool) {
	f := strings.SplitN(v, "|", 7)
	if len(f) != 7 {
		return UEAccess{}, false
	}
	u := UEAccess{UEIP: ip, Access: f[0], UpdatedAt: unixTime(f[1]), ExpiresAt: unixTime(f[2]),
		Transport: strings.ToLower(f[3]), IMPU: f[4], CellularNetworkInfo: strings.TrimSpace(f[5]), PANI: strings.TrimSpace(f[6])}
	switch u.Access {
	case AccessLTE, AccessNR, AccessWiFi:
	default:
		return UEAccess{}, false
	}
	_, u.APMAC, u.Cell = ParsePANI(u.PANI)
	if u.CellularNetworkInfo != "" {
		u.LastCellAccess, u.LastCell, u.LastCellAgeSeconds = ParseCellularNetworkInfo(u.CellularNetworkInfo)
	}
	return u, true
}

// ParseWrongAPN reads one wifi_bad_apn entry (route WIFI_POOL_CHECK):
// "<first>|<last>|<count>|<IMPU>|<P-ANI>".
func ParseWrongAPN(ip, v string) (WrongAPN, bool) {
	f := strings.SplitN(v, "|", 5)
	if len(f) != 5 {
		return WrongAPN{}, false
	}
	n, _ := strconv.Atoi(f[2])
	return WrongAPN{UEIP: ip, First: unixTime(f[0]), Last: unixTime(f[1]), Count: n, IMPU: f[3], PANI: strings.TrimSpace(f[4])}, true
}

var (
	paniWiFiRe = regexp.MustCompile(`(?i)^\s*(IEEE-802\.11|3GPP-WLAN|untrusted-non-3GPP-VIRTUAL-EPC)`)
	paniNRRe   = regexp.MustCompile(`(?i)^\s*3GPP-NR`)
	nodeIDRe   = regexp.MustCompile(`(?i);\s*i-wlan-node-id\s*=\s*"?([0-9a-f:.\-]+)"?`)
	cellRe     = regexp.MustCompile(`(?i);\s*(utran-cell-id-3gpp|nrcgi|cgi-3gpp|eutran-cell-id-3gpp)\s*=\s*"?([0-9a-z]+)"?`)
	cellAgeRe  = regexp.MustCompile(`(?i);\s*cell-info-age\s*=\s*"?([0-9]+)"?`)
)

// ParsePANI classifies a P-Access-Network-Info value (its first, UE-
// provided entry): the access, the Wi-Fi access point's MAC
// (i-wlan-node-id, formatted aa:bb:cc:dd:ee:ff when it is 12 hex digits)
// and the serving cell on a 3GPP access.
func ParsePANI(v string) (access, apMAC, cell string) {
	first := v
	if i := strings.Index(first, ","); i >= 0 {
		first = first[:i]
	}
	switch {
	case paniWiFiRe.MatchString(first):
		access = AccessWiFi
	case paniNRRe.MatchString(first):
		access = AccessNR
	case strings.TrimSpace(first) == "":
		access = ""
	default:
		access = AccessLTE
	}
	if m := nodeIDRe.FindStringSubmatch(first); m != nil {
		apMAC = formatMAC(m[1])
	}
	if m := cellRe.FindStringSubmatch(first); m != nil {
		cell = m[2]
	}
	return
}

// ParseCellularNetworkInfo reads Cellular-Network-Info (TS 24.229
// 7.2.15): the cell's access type, its id and how many seconds ago the UE
// saw it.
func ParseCellularNetworkInfo(v string) (access, cell string, age int) {
	parts := strings.SplitN(v, ";", 2)
	access = strings.TrimSpace(parts[0])
	if m := cellRe.FindStringSubmatch(v); m != nil {
		cell = m[2]
	}
	if m := cellAgeRe.FindStringSubmatch(v); m != nil {
		age, _ = strconv.Atoi(m[1])
	}
	return
}

func formatMAC(s string) string {
	h := strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(s))
	if len(h) != 12 {
		return s
	}
	for _, c := range h {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return s
		}
	}
	var b strings.Builder
	for i := 0; i < 12; i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(h[i : i+2])
	}
	return b.String()
}

func inPools(ip string, pools []netip.Prefix) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, p := range pools {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ReadAccess reads what the P-CSCF knows of every registered UE's access
// and the refused Wi-Fi registrations. Expired entries are left out.
func ReadAccess(ctx context.Context, ag KamRPC, s Site, pools []string, now time.Time) *AccessState {
	st := &AccessState{UEs: []UEAccess{}, WrongAPN: []WrongAPN{}, WiFiQoS: s.WiFi.QoS, UEPools: append([]string{}, pools...), WrongAPNHelp: WrongAPNHelp}
	if st.WiFiQoS == "" {
		st.WiFiQoS = WiFiQoSOff
	}
	var prefixes []netip.Prefix
	for _, p := range pools {
		if pr, err := netip.ParsePrefix(p); err == nil {
			prefixes = append(prefixes, pr)
		}
	}
	acc, err := readHTable(ctx, ag, "ue_acc")
	if err != nil {
		st.Reason = "the P-CSCF isn't answering: " + agentMessage(err)
		return st
	}
	st.Available = true
	for ip, v := range acc {
		u, ok := ParseUEAccess(ip, v)
		if !ok || (!u.ExpiresAt.IsZero() && u.ExpiresAt.Before(now)) {
			continue
		}
		if len(prefixes) > 0 {
			in := inPools(ip, prefixes)
			u.InUEPool = &in
		}
		switch u.Access {
		case AccessNR:
			st.NR++
		case AccessWiFi:
			st.WiFi++
		default:
			st.LTE++
		}
		st.UEs = append(st.UEs, u)
	}
	sort.Slice(st.UEs, func(i, j int) bool {
		return st.UEs[i].IMPU < st.UEs[j].IMPU || st.UEs[i].IMPU == st.UEs[j].IMPU && st.UEs[i].UEIP < st.UEs[j].UEIP
	})
	// The refused registrations: the table exists only on a P-CSCF that
	// checks (pools declared), and is empty most of the time.
	if bad, err := readHTable(ctx, ag, "wifi_bad_apn"); err == nil {
		for ip, v := range bad {
			if w, ok := ParseWrongAPN(ip, v); ok {
				st.WrongAPN = append(st.WrongAPN, w)
			}
		}
		sort.Slice(st.WrongAPN, func(i, j int) bool { return st.WrongAPN[i].Last.After(st.WrongAPN[j].Last) })
	}
	return st
}

// ForIdentities keeps the UEs registered with one of the identities (an
// IMSI or MSISDN: the user part of the IMPU, without a leading "+").
func (st *AccessState) ForIdentities(ids []string) *AccessState {
	want := map[string]bool{}
	for _, id := range ids {
		id = impuUser(id)
		if id != "" {
			want[id] = true
		}
	}
	out := *st
	out.UEs, out.WrongAPN = []UEAccess{}, []WrongAPN{}
	out.LTE, out.NR, out.WiFi = 0, 0, 0
	match := func(impu string) bool { return want[impuUser(impu)] }
	for _, u := range st.UEs {
		if match(u.IMPU) {
			out.UEs = append(out.UEs, u)
			switch u.Access {
			case AccessNR:
				out.NR++
			case AccessWiFi:
				out.WiFi++
			default:
				out.LTE++
			}
		}
	}
	for _, w := range st.WrongAPN {
		if match(w.IMPU) {
			out.WrongAPN = append(out.WrongAPN, w)
		}
	}
	return &out
}

// impuUser is an IMPU's user part (sip:001010000009901@ims... → the IMSI;
// tel:+15550009901 → 15550009901).
func impuUser(impu string) string {
	u := strings.TrimSpace(impu)
	if i := strings.IndexByte(u, ':'); i >= 0 {
		u = u[i+1:]
	}
	if i := strings.IndexAny(u, "@;"); i >= 0 {
		u = u[:i]
	}
	return strings.TrimPrefix(u, "+")
}

// UEAccess reads the access of every registered UE of the deployed site.
func (p *Provisioner) UEAccess(ctx context.Context, ag KamRPC) (*AccessState, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return nil, err
	}
	s := st.Live()
	s.Normalize()
	var pools []string
	if p.uePools != nil {
		if pl, err := p.uePools(ctx); err == nil {
			pools = pl
		}
	}
	if !st.Deployed {
		return &AccessState{Reason: "IMS isn't deployed yet", UEs: []UEAccess{}, WrongAPN: []WrongAPN{}, WiFiQoS: s.WiFi.QoS, UEPools: append([]string{}, pools...), WrongAPNHelp: WrongAPNHelp}, nil
	}
	return ReadAccess(ctx, ag, s, pools, time.Now()), nil
}
