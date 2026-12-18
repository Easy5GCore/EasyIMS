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
// (ADR-0028). The P-CSCF keeps it in two tables that the agent may read
// (htable.dump): ue_acc, one record per registered UE address, made at its
// registration's 200 OK, updated by every newer fact about its access (its
// P-Access-Network-Info, or the packet core's report: an Rx RAR or an N5
// notification) and removed with its registration; and wifi_bad_apn, the
// REGISTERs it refused because they said Wi-Fi but came from outside the
// declared UE pools.

// Access types.
const (
	AccessLTE  = "lte"
	AccessNR   = "nr"
	AccessWiFi = "wifi"
)

// Where a UE's access came from: its own P-Access-Network-Info (sip), the
// PCRF's RAR on Rx (rx), the PCF's notification on N5 (n5), or nothing yet
// (none: a UE that sent no P-Access-Network-Info, counted as LTE).
const (
	AccessSourceSIP  = "sip"
	AccessSourceRx   = "rx"
	AccessSourceN5   = "n5"
	AccessSourceNone = "none"
)

// PolicyAccess is the packet core's last report of a UE's access: an Rx RAR
// with Specific-Action IP-CAN_CHANGE or ACCESS_NETWORK_INFO_REPORT (TS
// 29.214 4.4.6.4, 4.4.6.7), or an N5 ACCESS_TYPE_CHANGE notification (TS
// 29.514 4.2.5.8).
type PolicyAccess struct {
	Source string    `json:"source" enum:"rx,n5" doc:"rx: the PCRF's RAR; n5: the PCF's ACCESS_TYPE_CHANGE notification"`
	At     time.Time `json:"at" doc:"When the P-CSCF got the report"`
	// Access is what the report says (lte, nr or wifi), empty when it named
	// no access type or RAT type.
	Access string `json:"access,omitempty" required:"false" doc:"The access the report names: lte, nr or wifi; empty when it named no access type or RAT type"`
	// AccessType is Rx's IP-CAN-Type (named, with its number) or N5's
	// accessType (3GPP_ACCESS, NON_3GPP_ACCESS).
	AccessType string `json:"access_type,omitempty" required:"false" doc:"Rx IP-CAN-Type (name and number, e.g. Non-3GPP-EPS (6)) or N5 accessType (3GPP_ACCESS, NON_3GPP_ACCESS)"`
	// RATType is Rx's RAT-Type (named, with its number) or N5's ratType.
	RATType string `json:"rat_type,omitempty" required:"false" doc:"Rx RAT-Type (name and number, e.g. WLAN (0)) or N5 ratType"`
	// AccessGateway is the access gateway's address: the ePDG on Wi-Fi
	// (Rx AN-GW-Address, N5 anGwAddr).
	AccessGateway string `json:"access_gateway,omitempty" required:"false" doc:"The access gateway's address: the ePDG on Wi-Fi (Rx AN-GW-Address, N5 anGwAddr)"`
	// UserLocation is Rx's 3GPP-User-Location-Info, hex.
	UserLocation string `json:"user_location,omitempty" required:"false" doc:"Rx 3GPP-User-Location-Info, hex"`
}

// UEAccess is one registered UE: its access as the P-CSCF last learnt it,
// and its last REGISTER.
type UEAccess struct {
	UEIP string `json:"ue_ip"`
	// Access is lte (or another 3GPP access), nr or wifi.
	Access string `json:"access" enum:"lte,nr,wifi"`
	// Source is where Access came from: sip, rx, n5, or none.
	Source string `json:"source" enum:"sip,rx,n5,none" doc:"Where the access came from: sip (the UE's P-Access-Network-Info), rx (the PCRF's RAR), n5 (the PCF's notification), none (nothing yet: counted as LTE)"`
	// ConfirmedAt is the last fact about the access (a SIP header or a
	// packet core report); ChangedAt when the access last changed.
	ConfirmedAt time.Time `json:"confirmed_at" doc:"The last fact about the access (a SIP header or a packet core report)"`
	ChangedAt   time.Time `json:"changed_at" doc:"When the access last changed"`
	// SIPAt is the UE's last P-Access-Network-Info; absent when it never
	// sent one.
	SIPAt *time.Time `json:"sip_at,omitempty" required:"false" doc:"The UE's last P-Access-Network-Info"`
	// Policy is the packet core's last report; absent when it sent none
	// (Open5GS sends none: the access then comes from SIP only).
	Policy    *PolicyAccess `json:"policy,omitempty" required:"false" doc:"The packet core's last report of the UE's access; absent when it sent none"`
	IMPU      string        `json:"impu" doc:"The public identity it registered (the REGISTER's To URI)"`
	Transport string        `json:"transport" doc:"udp, tcp or tls: how the REGISTER came"`
	UpdatedAt time.Time     `json:"updated_at" doc:"Its last REGISTER's 200 OK"`
	ExpiresAt time.Time     `json:"expires_at"`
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
	// UserAgent is the User-Agent of its last REGISTER (htable ue_dev); empty
	// when the P-CSCF did not record one.
	UserAgent string `json:"user_agent,omitempty" required:"false" doc:"The User-Agent of the UE's last REGISTER"`
	// IMEITAC is the first 8 digits of the IMEI in the REGISTER's
	// +sip.instance (htable ue_imei); empty when the phone sent none.
	IMEITAC string `json:"imei_tac,omitempty" required:"false" doc:"The IMEI's TAC (first 8 digits) from the REGISTER's +sip.instance; empty when the phone sent none"`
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
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty" required:"false"`
	LTE       int    `json:"lte"`
	NR        int    `json:"nr"`
	WiFi      int    `json:"wifi"`
	// PolicyReported counts the UEs the packet core has reported the access
	// of (Rx RAR, N5 notification); SIPOnly the rest, whose access is only
	// what their own SIP said.
	PolicyReported int        `json:"policy_reported" doc:"UEs the packet core has reported the access of (Rx RAR, N5 notification)"`
	SIPOnly        int        `json:"sip_only" doc:"UEs whose access is only what their own SIP said"`
	UEs            []UEAccess `json:"ues"`
	WrongAPN       []WrongAPN `json:"wrong_apn"`
	// WiFiQoS is the policy in force for UEs on Wi-Fi: off or cellular.
	WiFiQoS string `json:"wifi_qos" enum:"off,cellular"`
	// UEPools are the declared UE pools the P-CSCF checks Wi-Fi against.
	UEPools []string `json:"ue_pools"`
	// WrongAPNHelp explains WrongAPN entries, for the GUI.
	WrongAPNHelp string `json:"wrong_apn_help"`
}

// WrongAPNHelp is what the GUI says about refused Wi-Fi registrations.
const WrongAPNHelp = "These phones registered over Wi-Fi (P-Access-Network-Info says IEEE-802.11, 3GPP-WLAN, untrusted-non-3GPP-VIRTUAL-EPC or another non-3GPP access) " +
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

// ueAccessFields is the number of fields of a ue_acc record (layout 2).
const ueAccessFields = 19

// ParseUEAccess reads one ue_acc entry (routes UE_ACCESS_REC_JOIN and
// UE_ACCESS_RECORD): "2|<access>|<source>|<confirmed>|<changed>|
// <registered>|<expires>|<transport>|<IMPU>|<SIP at>|<policy source>|
// <policy at>|<policy access>|<IP-CAN type or accessType>|<RAT type>|
// <access gateway>|<ULI>|<CNI>|<P-ANI>", times in Unix seconds. The
// first layout, "<access>|<updated>|<expires>|<transport>|<IMPU>|<CNI>|
// <P-ANI>", is still read.
func ParseUEAccess(ip, v string) (UEAccess, bool) {
	var u UEAccess
	if strings.HasPrefix(v, "2|") {
		f := strings.SplitN(v, "|", ueAccessFields)
		if len(f) != ueAccessFields {
			return UEAccess{}, false
		}
		u = UEAccess{UEIP: ip, Access: f[1], Source: f[2], ConfirmedAt: unixTime(f[3]), ChangedAt: unixTime(f[4]),
			UpdatedAt: unixTime(f[5]), ExpiresAt: unixTime(f[6]), Transport: strings.ToLower(f[7]), IMPU: f[8],
			CellularNetworkInfo: strings.TrimSpace(f[17]), PANI: strings.TrimSpace(f[18])}
		if t := unixTime(f[9]); !t.IsZero() {
			u.SIPAt = &t
		}
		if f[10] == AccessSourceRx || f[10] == AccessSourceN5 {
			u.Policy = &PolicyAccess{Source: f[10], At: unixTime(f[11]), Access: f[12], AccessGateway: f[15], UserLocation: f[16]}
			if f[10] == AccessSourceRx {
				u.Policy.AccessType, u.Policy.RATType = RxIPCANTypeName(f[13]), RxRATTypeName(f[14])
			} else {
				u.Policy.AccessType, u.Policy.RATType = f[13], f[14]
			}
		}
		switch u.Source {
		case AccessSourceSIP, AccessSourceRx, AccessSourceN5, AccessSourceNone:
		default:
			u.Source = AccessSourceNone
		}
	} else {
		f := strings.SplitN(v, "|", 7)
		if len(f) != 7 {
			return UEAccess{}, false
		}
		u = UEAccess{UEIP: ip, Access: f[0], UpdatedAt: unixTime(f[1]), ExpiresAt: unixTime(f[2]),
			Transport: strings.ToLower(f[3]), IMPU: f[4], CellularNetworkInfo: strings.TrimSpace(f[5]), PANI: strings.TrimSpace(f[6])}
		u.Source, u.ConfirmedAt, u.ChangedAt = AccessSourceNone, u.UpdatedAt, u.UpdatedAt
		if u.PANI != "" {
			u.Source = AccessSourceSIP
			t := u.UpdatedAt
			u.SIPAt = &t
		}
	}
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

// rxIPCANTypes are the IP-CAN-Type AVP's values (TS 29.212 5.3.27).
var rxIPCANTypes = map[int]string{
	0: "3GPP-GPRS", 1: "DOCSIS", 2: "xDSL", 3: "WiMAX", 4: "3GPP2", 5: "3GPP-EPS",
	6: "Non-3GPP-EPS", 7: "FBA", 8: "3GPP-5GS", 9: "Non-3GPP-5GS",
}

// rxRATTypes are the RAT-Type AVP's values (TS 29.212 5.3.31): 0-999
// generic (non-3GPP), 1000-1999 3GPP, 2000-2999 3GPP2.
var rxRATTypes = map[int]string{
	0: "WLAN", 1: "VIRTUAL", 2: "TRUSTED-N3GA", 3: "WIRELINE", 4: "WIRELINE-CABLE", 5: "WIRELINE-BBF",
	1000: "UTRAN", 1001: "GERAN", 1002: "GAN", 1003: "HSPA_EVOLUTION", 1004: "EUTRAN", 1005: "EUTRAN-NB-IoT",
	1006: "NR", 1007: "LTE-M", 1008: "NR-U",
	1011: "EUTRAN(LEO)", 1012: "EUTRAN(MEO)", 1013: "EUTRAN(GEO)", 1014: "EUTRAN(OTHERSAT)",
	1021: "EUTRAN-NB-IoT(LEO)", 1022: "EUTRAN-NB-IoT(MEO)", 1023: "EUTRAN-NB-IoT(GEO)", 1024: "EUTRAN-NB-IoT(OTHERSAT)",
	1031: "LTE-M(LEO)", 1032: "LTE-M(MEO)", 1033: "LTE-M(GEO)", 1034: "LTE-M(OTHERSAT)",
	1035: "NR(LEO)", 1036: "NR(MEO)", 1037: "NR(GEO)", 1038: "NR(OTHERSAT)", 1039: "NR-REDCAP", 1040: "NR-EREDCAP",
	2000: "CDMA2000_1X", 2001: "HRPD", 2002: "UMB", 2003: "EHRPD",
}

func enumName(names map[int]string, v string) string {
	v = strings.TrimSpace(v)
	n, err := strconv.Atoi(v)
	if err != nil {
		return v
	}
	if name, ok := names[n]; ok {
		return name + " (" + v + ")"
	}
	return v
}

// RxIPCANTypeName names an IP-CAN-Type value ("3GPP-EPS (5)"); an unknown
// value stays a number, an empty one empty.
func RxIPCANTypeName(v string) string { return enumName(rxIPCANTypes, v) }

// RxRATTypeName names a RAT-Type value ("WLAN (0)").
func RxRATTypeName(v string) string { return enumName(rxRATTypes, v) }

// count adds a UE to the access and source counts.
func (st *AccessState) count(u UEAccess) {
	switch u.Access {
	case AccessNR:
		st.NR++
	case AccessWiFi:
		st.WiFi++
	default:
		st.LTE++
	}
	if u.Policy != nil {
		st.PolicyReported++
	} else {
		st.SIPOnly++
	}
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

// PANIWiFiPrefixes are the starts of the P-Access-Network-Info values of a
// non-3GPP access (TS 24.229 7.2A.4, RFC 7315, RFC 7913), which the IMS
// counts as Wi-Fi: the access type IEEE-802.11 and its variants (Wi-Fi
// calling through an ePDG); the access classes 3GPP-WLAN, 3GPP-GAN,
// untrusted-non-3GPP(-VIRTUAL-EPC), trusted-non-3GPP, VIRTUAL-no-PS and
// WLAN-no-PS, which a network-provided value uses; and the other
// non-3GPP access types, which reach the IMS outside the 3GPP radio as
// well: wired Ethernet (IEEE-802.3...), DSL, cable (DOCSIS), fibre
// (GPON, XGPON1), satellite broadband (DVB-RCS2) and 3GPP2 access. The
// P-CSCF's route UE_ON_NR and WIFI_POOL_CHECK match the same list
// (PANIWiFiKamailioRegex), so the trace, the subscriber badges and the
// Overview's counts agree.
var PANIWiFiPrefixes = []string{
	"IEEE-802.", "3GPP-WLAN", "3GPP-GAN", "untrusted-non-3GPP", "trusted-non-3GPP", "VIRTUAL-no-PS", "WLAN-no-PS",
	"xDSL", "ADSL", "RADSL", "SDSL", "HDSL", "G.SHDSL", "VDSL", "IDSL", "DOCSIS", "GPON", "XGPON", "DVB-RCS", "3GPP2-",
}

// PANIWiFiKamailioRegex is PANIWiFiPrefixes as the P-CSCF's script
// matches it (POSIX extended, case-insensitive with =~; [.] is a dot).
var PANIWiFiKamailioRegex = func() string {
	alts := make([]string, len(PANIWiFiPrefixes))
	for i, p := range PANIWiFiPrefixes {
		alts[i] = strings.ReplaceAll(p, ".", "[.]")
	}
	return "^[ ]*(" + strings.Join(alts, "|") + ")"
}()

var (
	paniWiFiRe = func() *regexp.Regexp {
		alts := make([]string, len(PANIWiFiPrefixes))
		for i, p := range PANIWiFiPrefixes {
			alts[i] = regexp.QuoteMeta(p)
		}
		return regexp.MustCompile(`(?i)^\s*(` + strings.Join(alts, "|") + `)`)
	}()
	paniNRRe = regexp.MustCompile(`(?i)^\s*3GPP-NR`)
	// GSTN is what an MGCF writes for a call from the telephone network
	// (network-provided only, never by a UE): no access of a UE.
	paniGSTNRe = regexp.MustCompile(`(?i)^\s*GSTN\s*(;|$)`)
	nodeIDRe   = regexp.MustCompile(`(?i);\s*i-wlan-node-id\s*=\s*"?([0-9a-f:.\-]+)"?`)
	cellRe     = regexp.MustCompile(`(?i);\s*(utran-cell-id-3gpp|nrcgi|cgi-3gpp|eutran-cell-id-3gpp)\s*=\s*"?([0-9a-z]+)"?`)
	cellAgeRe  = regexp.MustCompile(`(?i);\s*cell-info-age\s*=\s*"?([0-9]+)"?`)
)

// ParsePANI classifies a P-Access-Network-Info value (its first, UE-
// provided entry): the access, the Wi-Fi access point's MAC
// (i-wlan-node-id, formatted aa:bb:cc:dd:ee:ff when it is 12 hex digits)
// and the serving cell on a 3GPP access.
//
// The access is nr for a value starting with 3GPP-NR (NR-FDD, NR-TDD,
// NR-U, NR on satellite, RedCap...), wifi for a non-3GPP access
// (PANIWiFiPrefixes), empty for an empty value or GSTN (a call from the
// telephone network, not a UE), and lte for the rest: 3GPP-E-UTRAN-FDD
// or -TDD and the other 3GPP accesses (LTE on satellite, NB-IoT, LTE-M,
// UTRAN, GERAN, HSPA), as the P-CSCF counts them.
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
	case strings.TrimSpace(first) == "", paniGSTNRe.MatchString(first):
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
	// The devices: absent on a P-CSCF deployed before the table existed.
	dev, _ := readHTable(ctx, ag, "ue_dev")
	imei, _ := readHTable(ctx, ag, "ue_imei")
	for ip, v := range acc {
		u, ok := ParseUEAccess(ip, v)
		if !ok || (!u.ExpiresAt.IsZero() && u.ExpiresAt.Before(now)) {
			continue
		}
		if len(prefixes) > 0 {
			in := inPools(ip, prefixes)
			u.InUEPool = &in
		}
		u.UserAgent = strings.TrimSpace(dev[ip])
		if tac := strings.TrimSpace(imei[ip]); len(tac) == 8 && strings.Trim(tac, "0123456789") == "" {
			u.IMEITAC = tac
		}
		st.count(u)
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
	out.LTE, out.NR, out.WiFi, out.PolicyReported, out.SIPOnly = 0, 0, 0, 0, 0
	match := func(impu string) bool { return want[impuUser(impu)] }
	for _, u := range st.UEs {
		if match(u.IMPU) {
			out.UEs = append(out.UEs, u)
			out.count(u)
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

// IMPUUser is an IMPU's user part (the IMSI, or the MSISDN without "+").
func IMPUUser(impu string) string { return impuUser(impu) }
