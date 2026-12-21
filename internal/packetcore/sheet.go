// Package packetcore connects EasyIMS to a packet core (Open5GS first):
// the requirements the core must meet, rendered as snippets for whoever
// runs it, and checks of what can be verified from the IMS side. EasyIMS
// never writes to the core.
package packetcore

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/paulmataruso/easyims/internal/ims"
)

// Profile is the packet core EasyIMS is connected to.
type Profile struct {
	Core    string `json:"core" enum:"open5gs,generic"`
	Version string `json:"version" enum:"2.7,2.8" doc:"Open5GS release line"`
	VoLTE   bool   `json:"volte"`
	VoNR    bool   `json:"vonr"`
	// VoWiFi adds the Wi-Fi calling (ePDG) requirements; EPDG picks the
	// ePDG they are written for.
	VoWiFi bool   `json:"vowifi" doc:"Wi-Fi calling through an ePDG in the packet core"`
	EPDG   string `json:"epdg" enum:"vectorcore,osmo,generic" doc:"The ePDG the Wi-Fi calling requirements are written for: vectorcore-ePDG with vectorcore-aaa, osmo-epdg, or a generic standards ePDG"`
	// Acks are the requirements that can't be checked from the IMS side,
	// confirmed by an administrator.
	Acks map[string]Ack `json:"acks"`
	// Metrics are where the core functions' Prometheus metrics are read,
	// read-only, for the status card.
	Metrics []MetricsTarget `json:"metrics" doc:"Where each core function's Prometheus metrics are read (read-only), for the status card"`
}

// Ack records who confirmed a manual requirement.
type Ack struct {
	By string `json:"by"`
	At string `json:"at"`
}

// DefaultProfile is Open5GS 2.8 with VoLTE.
func DefaultProfile() Profile {
	return Profile{Core: "open5gs", Version: "2.8", VoLTE: true, EPDG: EPDGVectorCore, Acks: map[string]Ack{}, Metrics: []MetricsTarget{}}
}

// ManualItems are the requirements only the administrator can confirm.
var ManualItems = []ManualItem{
	{ID: "ims_voice", Title: "The MME/AMF advertise IMS voice over PS", Detail: "Without it UEs don't try IMS voice."},
	{ID: "ran_qci1", Title: "The RAN supports a QCI 1 / 5QI 1 voice bearer", Detail: "The eNB/gNB needs a QCI 1 DRB profile and shouldn't treat the PLMN as roaming."},
	{ID: "sim_keys", Title: "Each subscriber's K, OPc/OP and AMF are the same in the core and in EasyIMS", Detail: "Without an ISIM the UE uses its USIM for IMS-AKA. Importing subscribers from Open5GS copies them."},
	{ID: "ue_config", Title: "UEs have VoLTE/VoNR enabled with the ims APN after internet", Detail: "Carrier configuration or an ISIM, and an APN list of internet then ims."},
}

// ManualItem is a requirement the administrator confirms.
type ManualItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

// Requirement is one row of the core requirements sheet.
type Requirement struct {
	ID int `json:"id"`
	// Key names the rows other pages show on their own (the Wi-Fi Calling
	// page's setup checklist); IDs are positions and change with the profile.
	Key       string    `json:"key,omitempty" required:"false" doc:"A stable name for the row, where another page refers to it (and what picks its diagram): ims_apn, pcscf, routing, ims_voice, ran_qci1, video, rx, freediameter, n5, sim_keys, wifi_core, wifi_apn, wifi_access, wifi_epdg, wifi_dns, wifi_handsets, chf, ocs, gy, mms_route or mms_phones"`
	Title     string    `json:"title"`
	NeededFor string    `json:"needed_for"`
	Why       string    `json:"why"`
	Snippets  []Snippet `json:"snippets"`
	Notes     []string  `json:"notes"`
}

// Snippet is configuration for the core's administrator to apply.
type Snippet struct {
	Title    string `json:"title"`
	File     string `json:"file,omitempty" required:"false"`
	Language string `json:"language"`
	Text     string `json:"text"`
}

// Inputs are the values the sheet is filled in with.
type Inputs struct {
	Site    ims.Site
	UEPools []string
	// Routing is how the pools are reached now (static routes or BGP).
	Routing UERouting
	// HostAddrs are this host's interface addresses (CIDR), used to name
	// EasyIMS's side of the BGP session in the core's snippet.
	HostAddrs []string
}

func first(pool string) string {
	p, err := netip.ParsePrefix(pool)
	if err != nil {
		return "<gateway>"
	}
	return p.Masked().Addr().Next().String()
}

// Sheet renders the requirements for the profile.
func Sheet(p Profile, in Inputs) []Requirement {
	s := in.Site
	s.Normalize()
	o5 := p.Core == "open5gs"
	pcscf := s.PCSCF.IP
	identity := "pcscf." + s.Domain
	pools := in.UEPools
	poolText := strings.Join(pools, ", ")
	if len(pools) == 0 {
		pools = []string{"<UE IMS pool, e.g. 10.46.0.0/16>"}
		poolText = "the UE IMS pool (not declared yet: Network → Routes → UE pool routing)"
	}
	access := []string{}
	if p.VoWiFi && p.EPDG == "" {
		p.EPDG = EPDGVectorCore
	}
	if p.VoLTE {
		access = append(access, "VoLTE")
	}
	if p.VoNR {
		access = append(access, "VoNR")
	}
	both := strings.Join(access, " / ")

	var out []Requirement
	add := func(r Requirement) {
		r.ID = len(out) + 1
		if r.Snippets == nil {
			r.Snippets = []Snippet{}
		}
		if r.Notes == nil {
			r.Notes = []string{}
		}
		out = append(out, r)
	}

	r := Requirement{Key: "ims_apn", Title: "An ims APN/DNN with a QCI/5QI 5 default bearer in every voice subscriber's profile", NeededFor: both,
		Why: "IMS signalling runs on it."}
	if o5 {
		r.Snippets = append(r.Snippets, Snippet{Title: "Subscriber profile (Open5GS WebUI)", Language: "text", Text: strings.TrimSpace(`
Slice 1: SST 1, default S-NSSAI
  Session 1: internet (unchanged)
  Session 2: ims
    Type IPv4, QCI 5, ARP priority 1, capability Disabled, vulnerability Disabled
    AMBR downlink 3850 Kbps, uplink 1530 Kbps
    PCC rule 1 (voice): QCI 1, ARP priority 2, capability Enabled, vulnerability Enabled,
      MBR = GBR = 128 Kbps downlink and uplink, no flows
    PCC rule 2 (video): QCI 2, ARP priority 4, capability Enabled, vulnerability Enabled,
      MBR = GBR = 128 Kbps downlink and uplink, no flows`)})
		r.Notes = append(r.Notes,
			"ims must be in the first slice and must not be its first session: the HSS takes the APN list from slice 1, and the first session becomes the default APN.",
			"PCC rules must not have flows: a rule with flows is installed at attach as an always-on dedicated bearer. Without the QCI 1 rule the PCRF/PCF rejects the call's QoS request (\"No PCC Rule in DB\").",
			"Open5GS 2.8.0 and earlier abort the HSS/PCRF/PCF when a subscriber has more than 4 sessions per slice or 8 PCC rules.")
	}
	add(r)

	r = Requirement{Key: "pcscf", Title: "The PGW/SMF hands out the EasyIMS P-CSCF address", NeededFor: both,
		Why: "That's how the UE finds the P-CSCF: in the PCO/ePCO of the ims session. No DNS needed."}
	if o5 {
		var b strings.Builder
		b.WriteString("smf:\n  p-cscf:\n    - " + pcscf + "\n  session:\n")
		for _, pl := range pools {
			fmt.Fprintf(&b, "    - subnet: %s\n      gateway: %s\n      dnn: ims\n", pl, first(pl))
		}
		r.Snippets = append(r.Snippets, Snippet{Title: "P-CSCF address and the ims pool", File: "/etc/open5gs/smf.yaml", Language: "yaml", Text: strings.TrimSpace(b.String())})
		b.Reset()
		b.WriteString("upf:\n  session:\n")
		for _, pl := range pools {
			fmt.Fprintf(&b, "    - subnet: %s\n      gateway: %s\n      dnn: ims\n      dev: ogstun2\n", pl, first(pl))
		}
		r.Snippets = append(r.Snippets, Snippet{Title: "The ims pool on the UPF", File: "/etc/open5gs/upf.yaml", Language: "yaml", Text: strings.TrimSpace(b.String())})
		r.Notes = append(r.Notes,
			"Merge these into the existing smf: and upf: sections. The p-cscf list is global (all DNNs) and handed out round-robin.",
			"With per-DNN pools, keep a catch-all pool too: the SMF/UPF crash on a session for an unknown DNN.")
	}
	add(r)

	r = Requirement{Key: "routing", Title: "IP routing between the UE IMS pool and EasyIMS, without NAT", NeededFor: both,
		Why: "IPsec, the Rx Framed-IP-Address and media all break under NAT. Routing must work both ways: EasyIMS needs a route to the pool, and the core (or the routers between) needs a route back to the P-CSCF and media addresses. EasyIMS reaches the pool either by a static route via the UPF, or because the core announces the pool to EasyIMS over BGP."}
	r.Notes = append(r.Notes,
		fmt.Sprintf("Static: add a route to %s via the UPF's N6/SGi address on EasyIMS (Network → Routes → UE pool routing), and a route back to %s (P-CSCF) and %s (media) on the UPF host or the router between, unless they share a subnet.", poolText, pcscf, s.Media.IP),
		fmt.Sprintf("BGP: the core announces %s to EasyIMS over a BGP session (FRR on the core host; EasyIMS's side is Network → Dynamic routing → BGP, with the neighbor's own import policy set to the UE pools). Announce EasyIMS's service addresses back over the same session or OSPF. A UE pool route can be learned with a static fallback, so the static route takes over while the session is down.", poolText),
		"BGP with a high-availability core (an active/standby pair): only the active node announces the pools, and each node's session comes from its own address. Add a BGP neighbor for each node, and point each pool's fallback at the UPF's floating address with 'resolve the gateway through routing' (Network → Routes), so it follows the active node; a fallback through one node's own address reaches the phones only while that node is active. With a core link, Packet core → Core UE pool routes proposes both.",
		fmt.Sprintf("The UPF host must forward the pool and must not masquerade traffic from it to %s (P-CSCF) and %s (media).", pcscf, s.Media.IP))
	r.Notes = append(r.Notes, routingNotes(in.Routing)...)
	if o5 {
		var b strings.Builder
		b.WriteString("# On the UPF host: forward the ims pool, and exempt it from NAT towards EasyIMS\nsysctl -w net.ipv4.ip_forward=1\n")
		for _, pl := range pools {
			for _, dst := range uniq(pcscf, s.Media.IP) {
				fmt.Fprintf(&b, "iptables -t nat -I POSTROUTING -s %s -d %s -j ACCEPT\n", pl, dst)
			}
		}
		r.Snippets = append(r.Snippets, Snippet{Title: "No NAT for IMS traffic (UPF host)", Language: "shell", Text: strings.TrimSpace(b.String())})
		r.Snippets = append(r.Snippets, Snippet{Title: "Only with BGP: announce the UE pools to EasyIMS (FRR on the core host)", File: "/etc/frr/frr.conf", Language: "text", Text: bgpSnippet(in, pools)})
	}
	add(r)

	r = Requirement{Key: "ims_voice", Title: "The MME/AMF advertise \"IMS voice over PS supported\"", NeededFor: both, Why: "Without it UEs don't attempt IMS voice."}
	if o5 {
		if p.Version == "2.8" {
			r.Notes = append(r.Notes, "Open5GS 2.8 advertises it unless global.parameter.no_ims is true in mme.yaml: make sure it isn't set.")
		} else {
			r.Notes = append(r.Notes, "Open5GS 2.7 always advertises it.")
		}
	}
	add(r)

	add(Requirement{Key: "ran_qci1", Title: "The RAN supports a QCI 1 / 5QI 1 voice bearer", NeededFor: both + " QoS", Why: "Voice runs on a dedicated QCI 1 bearer."})

	if !s.Video.Block {
		r = Requirement{Key: "video", Title: "A QCI 2 / 5QI 2 PCC rule in every video subscriber's ims session, and RAN support for a QCI 2 / 5QI 2 bearer", NeededFor: both + " video calls",
			Why: "A video call's video stream (ViLTE/ViNR) runs on a dedicated QCI 2 / 5QI 2 bearer, requested like the QCI 1 voice bearer. Without the rule the PCRF/PCF rejects the video flow's QoS request: the call is set up all the same, with its video on the default bearer or refused, depending on the core. Skip this when Video calls is set to block video."}
		if o5 {
			r.Snippets = append(r.Snippets, Snippet{Title: "PCC rule 2 of the ims session (Open5GS WebUI)", Language: "text", Text: strings.TrimSpace(`
Session: ims
  PCC rule 2 (video): QCI 2, ARP priority 4, capability Enabled, vulnerability Enabled,
    MBR = GBR = the video bitrate you allow (for example 384 Kbps) downlink and uplink, no flows`)})
			r.Notes = append(r.Notes,
				"As for the voice rule, a rule with flows would be installed at attach as an always-on bearer: leave the flows empty.",
				"Open5GS matches the PCC rule by media type (AUDIO is 5QI 1, VIDEO is 5QI 2). If you set N5 QoS references in EasyIMS, they must exist in the PCF's qos_profiles or it answers 403.")
		}
		if s.Video.MaxKbps > 0 {
			r.Notes = append(r.Notes, fmt.Sprintf("EasyIMS asks for at most %d Kbps per video stream on N5 (Video calls → Bandwidth cap): make the rule's GBR/MBR at least that.", s.Video.MaxKbps))
		}
		add(r)
	}

	if p.VoLTE {
		r = Requirement{Key: "rx", Title: "A PCRF with Rx that accepts the EasyIMS P-CSCF as a Diameter peer", NeededFor: "VoLTE QoS (recommended)",
			Why: "Without it calls connect on QCI 5 only, and some handsets drop calls after about 8 seconds."}
		if !s.Rx.Enabled {
			r.Notes = append(r.Notes, "Rx is turned off in IMS setup: calls run without a voice bearer (QoS degraded).")
		}
		if o5 {
			r.Snippets = append(r.Snippets, Snippet{Title: "Let the P-CSCF in, and listen where EasyIMS can reach", File: "/etc/freeDiameter/pcrf.conf", Language: "text",
				Text: fmt.Sprintf("Identity = \"%s\";\nRealm = \"%s\";\nListenOn = \"%s\";\nConnectPeer = \"%s\" { ConnectTo = \"%s\"; Port = %d; No_TLS; };",
					s.Rx.PeerFQDN, rxRealm(s), orPlaceholder(s.Rx.PeerIP, "<PCRF address>"), identity, pcscf, s.PCSCF.DiameterPort)})
			r.Notes = append(r.Notes,
				fmt.Sprintf("Identity and Realm must be what EasyIMS expects (IMS setup → Packet core): %s in realm %s. Open5GS's defaults are pcrf.localdomain and localdomain; change one side to match the other.", s.Rx.PeerFQDN, rxRealm(s)),
				"The default pcrf.conf listens on 127.0.0.9 only, and freeDiameter rejects peers it has no ConnectPeer for (DIAMETER_UNKNOWN_PEER).",
				"A policy: section in pcrf.yaml whose supi_range matches a subscriber overrides the database, and its PCC rules are ignored.")
		}
		add(r)
	}

	// Open5GS's packaged freeDiameter configs load dbg_msg_dumps.fdx, which
	// can deadlock a Diameter function when a peer (the P-CSCF's Rx, an ePDG's
	// AAA) drops: seen on the PCRF and the HSS in the lab.
	if o5 && (p.VoLTE || p.VoWiFi) {
		r = Requirement{Key: "freediameter", Title: "Open5GS: turn off freeDiameter's message-dump extension (dbg_msg_dumps)", NeededFor: "Reliability (recommended)",
			Why: "The extension holds a lock while it writes each Diameter message to the log, with no cleanup if the thread is cancelled. freeDiameter cancels a connection's threads when a peer drops, so an EasyIMS restart (Rx) or an ePDG AAA restart (SWx, S6b) can leave the lock held: the PCRF or HSS then stops answering all Diameter until it's restarted."}
		r.Snippets = append(r.Snippets, Snippet{Title: "Comment out this line in hss.conf, mme.conf, pcrf.conf and smf.conf, then restart those functions", File: "/etc/freeDiameter/*.conf", Language: "text",
			Text: `# LoadExtension = "dbg_msg_dumps.fdx" : "0x8888";`})
		r.Notes = append(r.Notes,
			"Open5GS's packages load it by default (the path is the full library path on your system). freeDiameter's built-in logging, which has no such problem, takes over: connections, failures and a one-line summary of each message are still logged.",
			"Symptom: the PCRF or HSS process runs, but new Diameter connections hang (its listening socket's accept queue is full) and existing peers never reach the open state.")
		add(r)
	}

	if p.VoNR {
		r = Requirement{Key: "n5", Title: "A PCF with N5 (Npcf_PolicyAuthorization) reachable from EasyIMS", NeededFor: "VoNR QoS (recommended)",
			Why: "The same reason as Rx, for a 5QI 1 flow."}
		if !s.N5.Enabled {
			r.Notes = append(r.Notes, "N5 is turned off in IMS setup: VoNR calls run without a voice flow (QoS degraded).")
		}
		if o5 {
			r.Snippets = append(r.Snippets, Snippet{Title: "Make the SCP reachable from EasyIMS", File: "/etc/open5gs/scp.yaml", Language: "yaml",
				Text: fmt.Sprintf("scp:\n  sbi:\n    server:\n      - address: %s\n        port: %d", orPlaceholder(s.N5.SCPIP, "<SCP address>"), s.N5.SCPPort)})
			r.Notes = append(r.Notes,
				"The Open5GS PCF has N5 only, no Rx. EasyIMS reaches it through the SCP, which discovers it in the NRF; the PCF registers its bindings in the BSF.",
				"Open5GS has no N26, so there is no EPS fallback: a VoNR UE that can't get a 5QI 1 flow stays on 5QI 5.")
			if p.Version == "2.8" {
				r.Notes = append(r.Notes, "pcf.qos_profiles (2.8) maps an AF qosReference to a 5QI; EasyIMS doesn't send one, so the PCC rules from requirement 1 apply.")
			}
		}
		add(r)
	}

	add(Requirement{Key: "sim_keys", Title: "The same SIM credentials in the core and in EasyIMS", NeededFor: both,
		Why:   "Without an ISIM the UE runs IMS-AKA with its USIM, so the IMS HSS needs the same K, OPc/OP and AMF. Each side keeps its own SQN.",
		Notes: []string{"Subscribers → Import from Open5GS copies them; EasyIMS only reads from Open5GS."}})
	if p.VoWiFi {
		wifiRequirements(p, in, add)
	}
	if s.Charging.Enabled {
		chargingRequirements(p, in, add)
	}
	if s.MMS.Enabled {
		mmsRequirements(p, in, add)
	}
	return out
}

func rxRealm(s ims.Site) string {
	if s.Rx.Realm != "" {
		return s.Rx.Realm
	}
	return s.EPCRealm
}

func orPlaceholder(v, ph string) string {
	if v == "" {
		return ph
	}
	return v
}

func uniq(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if x != "" && !containsStr(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func containsStr(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// Markdown renders the sheet for whoever runs the core.
func Markdown(p Profile, in Inputs, reqs []Requirement) string {
	var b strings.Builder
	core := "a generic EPC/5GC"
	if p.Core == "open5gs" {
		core = "Open5GS " + p.Version + ".x"
	}
	fmt.Fprintf(&b, "# Core requirements for EasyIMS (%s)\n\n", in.Site.Domain)
	fmt.Fprintf(&b, "Rendered for %s. EasyIMS P-CSCF: %s, media: %s, P-CSCF Diameter identity: pcscf.%s.\n\n", core, in.Site.PCSCF.IP, in.Site.Media.IP, in.Site.Domain)
	for _, r := range reqs {
		fmt.Fprintf(&b, "## %d. %s\n\n*Needed for:* %s. %s\n\n", r.ID, r.Title, r.NeededFor, r.Why)
		for _, sn := range r.Snippets {
			title := sn.Title
			if sn.File != "" {
				title += " (`" + sn.File + "`)"
			}
			lang := sn.Language
			if lang == "text" {
				lang = ""
			}
			fmt.Fprintf(&b, "%s:\n\n```%s\n%s\n```\n\n", title, lang, sn.Text)
		}
		for _, n := range r.Notes {
			fmt.Fprintf(&b, "- %s\n", n)
		}
		if len(r.Notes) > 0 {
			b.WriteString("\n")
		}
	}
	return b.String()
}
