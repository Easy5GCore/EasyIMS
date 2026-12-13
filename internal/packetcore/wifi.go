package packetcore

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	"github.com/paulmataruso/easyims/internal/ims"
)

// Wi-Fi calling (VoWiFi, ADR-0028): the ePDG, the 3GPP AAA, SWx, S2b and
// S6b are the packet core's; EasyIMS only tells whoever runs the core what
// they must provide. Reference ePDGs (owner's pick, 2026-12-12): VectorCore
// Mobile's vectorcore-ePDG with vectorcore-aaa, and Osmocom's osmo-epdg
// (with strongswan-epdg), both with Open5GS; "generic" is the standards
// version for other cores and commercial ePDGs.

// ePDG choices.
const (
	EPDGVectorCore = "vectorcore"
	EPDGOsmo       = "osmo"
	EPDGGeneric    = "generic"
)

// WiFiManualItems are the Wi-Fi requirements only the administrator can
// confirm (listed when Wi-Fi calling is on).
var WiFiManualItems = []ManualItem{
	{ID: "wifi_dns", Title: "The Wi-Fi networks' DNS resolves the ePDG name", Detail: "Phones on Wi-Fi look the ePDG up through the Wi-Fi network's resolver (Android ignores the SIM's ePDG files). The ePDG check on the Wi-Fi Calling page can ask that resolver."},
	{ID: "wifi_handsets", Title: "Handsets have Wi-Fi calling enabled on this PLMN", Detail: "iPhone on 001-01 (not 999-xx or 315-010), Pixel through CoIMS with an ARA-M rule on the SIM, Samsung only on PLMNs it recognises."},
}

// manualFor lists the manual items of the profile.
func manualFor(p Profile) []ManualItem {
	out := append([]ManualItem{}, ManualItems...)
	if p.VoWiFi {
		out = append(out, WiFiManualItems...)
	}
	return out
}

// wifiRequirements adds the "Wi-Fi calling (ePDG)" rows.
func wifiRequirements(p Profile, in Inputs, add func(Requirement)) {
	s := in.Site
	o5 := p.Core == "open5gs"
	realm := s.EPCRealm
	aaa := "aaa." + realm
	epdgName := s.EPDGName()
	const need = "VoWiFi"
	pcscf := s.PCSCF.IP

	// The core's half.
	r := Requirement{Key: "wifi_core", Title: "Wi-Fi calling (ePDG): a core with S2b, S6b and SWx", NeededFor: need,
		Why: "The phone reaches the core through an ePDG (IKEv2/IPsec, EAP-AKA), which opens an S2b session to the PGW/SMF for the IMS APN. The AAA authenticates it with vectors from the core's HSS (SWx) and authorizes the PGW's session (S6b). EasyIMS takes no part in any of this."}
	if o5 {
		r.Notes = append(r.Notes,
			"Open5GS 2.7.7 or later: S2b, S6b and SWx exist since 2.3.1, APCO (the P-CSCF handed to the ePDG) since 2.7.1, Wi-Fi to LTE handover fixes in 2.7.5, and from 2.7.7 the PCRF accepts the P-CSCF's registration-time Rx on Wi-Fi.",
			"Open5GS has no ePDG and no AAA: run one of the reference ePDGs below with its AAA.",
			"The Open5GS HSS answers SWx for EAP-AKA only (not EAP-AKA'). EasyIMS's own HSS (pyHSS) has no SWx: Wi-Fi authentication always comes from the core's HSS, which holds the SIM keys.")
		if p.Version == "2.7" {
			r.Notes = append(r.Notes, "Check the exact release: before 2.7.7 the PCRF refuses the P-CSCF's registration-time Rx on Wi-Fi (\"Even the Default Bearer(QCI:…) cannot support IMS signalling\"); EasyIMS registers the phone anyway, without that subscription.")
		}
		r.Snippets = append(r.Snippets,
			Snippet{Title: "SWx: let the AAA in to the HSS", File: "/etc/freeDiameter/hss.conf", Language: "text",
				Text: fmt.Sprintf("ConnectPeer = \"%s\" { ConnectTo = \"<AAA address>\"; Port = 3868; No_TLS; };", aaa)},
			Snippet{Title: "S6b: the SMF/PGW-C asks the AAA", File: "/etc/freeDiameter/smf.conf", Language: "text",
				Text: fmt.Sprintf("ConnectPeer = \"%s\" { ConnectTo = \"<AAA address>\"; Port = 3868; No_TLS; };", aaa)},
			Snippet{Title: "S2b: GTP-C and GTP-U the ePDG can reach", File: "/etc/open5gs/smf.yaml", Language: "yaml",
				Text: "smf:\n  gtpc:\n    server:\n      - address: <SMF address the ePDG reaches>\n  gtpu:\n    server:\n      - address: <SMF address>\n# and the UPF's GTP-U (upf.yaml upf.gtpu.server) reachable from the ePDG for S2b-U"},
		)
	} else {
		r.Notes = append(r.Notes,
			"A PGW-C (or SMF+PGW-C) with S2b (GTPv2, RAT-Type WLAN) and S6b, an HSS with SWx (EAP-AKA or EAP-AKA'), and a PCRF that binds Rx to sessions with RAT-Type WLAN and IP-CAN-Type NON_3GPP_EPS (TS 23.402, TS 29.273, TS 29.212).")
	}
	add(r)

	// The IMS APN, its pool and policy.
	r = Requirement{Key: "wifi_apn", Title: "Wi-Fi calling (ePDG): the ePDG's sessions use the ims APN and its pool", NeededFor: need,
		Why: "The phone's tunnel names the IMS APN (IKEv2 IDr \"ims\"), so the phone gets an address from the same IMS pool as on LTE and keeps it on handover. There is no Wi-Fi APN and no Wi-Fi pool. EasyIMS refuses a REGISTER that says Wi-Fi from outside the declared UE pools and explains it under Health: the sign of an ePDG that uses another APN."}
	r.Notes = append(r.Notes,
		"The ims session of requirement 1 serves Wi-Fi too: the same QCI 5 / ARP 1 default bearer and PCC rules. Keep the ims DNN IPv4-only: over Wi-Fi a phone prefers IPv6 when the APN offers it (GSMA IR.51 5.1), and the EasyIMS P-CSCF listens on "+pcscf+" only.",
		"No NAT between the ims pool and EasyIMS (requirement 3): it holds for traffic that comes in through the ePDG as well.",
		fmt.Sprintf("QoS for UEs on Wi-Fi is %s (Wi-Fi Calling page → Call QoS). Off: EasyIMS sends no per-call Rx/N5 for them and their calls use the default bearer, the safe choice when the ePDG has no dedicated bearers (osmo-epdg). Same as cellular: the PCRF installs the QCI 1 rule and the SMF sends a Create Bearer Request over S2b, which the ePDG must accept.", wifiQoSWord(s.WiFi.QoS)))
	if o5 {
		r.Notes = append(r.Notes, "The SMF opens Gx to the PCRF for an S2b session (RAT-Type WLAN, IP-CAN-Type NON_3GPP_EPS, AN-Trusted UNTRUSTED). The P-CSCF's Rx binds to it by the phone's address, as on LTE; there is no N7/N5 for it.",
			"Open5GS's PCRF answers Rx with RAT-Type EUTRAN and IP-CAN-Type 3GPP-EPS even for a Wi-Fi session (fixed values in its Rx code): read the access from Gx or from the phone's P-Access-Network-Info, not from the Rx answer.")
	}
	add(r)

	// How EasyIMS learns each phone's access, and what the core must send.
	add(wifiAccessRequirement(o5))

	// The ePDG itself.
	r = Requirement{Key: "wifi_epdg", Title: "Wi-Fi calling (ePDG): the ePDG's APN, P-CSCF, PGW and AAA settings", NeededFor: need,
		Why: "These are the ePDG settings the IMS depends on: which APN the S2b session asks for, how the phone learns the P-CSCF (IKEv2 configuration payload, filled from the PGW's APCO), where the PGW is, and how EAP-AKA reaches the HSS."}
	switch p.EPDG {
	case EPDGOsmo:
		r.Snippets = append(r.Snippets, Snippet{Title: "osmo-epdg (sys.config) and strongswan-epdg", Language: "text", Text: strings.TrimSpace(fmt.Sprintf(`
osmo-epdg: the APN comes from the phone's IDr; the S2b peer is the
  SMF/PGW-C's GTP-C address (static). Its embedded AAA (Origin-Host
  aaa-osmo.%s) connects to the core's HSS for SWx, and
  listens on 3868 for the SMF's S6b: add it to the HSS's peers and a
  ConnectPeer to it in smf.conf. The host needs the gtp kernel module.
strongswan-epdg: answers the phone's CFG_REQUEST with the P-CSCF and DNS
  the PGW returned in APCO (%s).
Build (as run in the EasyIMS lab): herlesupreeth/osmo-epdg
  fix_vowifi_qos_provisioning (73959fc) and herlesupreeth/strongswan-epdg
  fix_dns_parse (46c8c53), or a release with the same fixes.`, realm, pcscf))})
		r.Notes = append(r.Notes,
			"osmo-epdg sends the APN the phone asks for, but keeps the first APN each IMSI attached with until it restarts (both branches; the cause behind docker_open5gs issue #665). A phone that once attached for \"internet\" keeps landing in that pool, and EasyIMS refuses its Wi-Fi registrations as a wrong APN. Restart osmo-epdg to clear it.",
			"strongswan-epdg master hands phones a fixed P-CSCF and DNS (10.74.0.31); fix_dns_parse hands out the APCO's.",
			"osmo-epdg master mishandles the PGW's Create Bearer Request, and a Delete Bearer tears the whole session down, which breaks Wi-Fi calls once the PCRF installs a voice bearer; fix_vowifi_qos_provisioning fixes both. With it the bearer requests are accepted, but voice still shares the phone's one kernel GTP tunnel: no separate voice bearer in the data path, so QoS for Wi-Fi stays off with it.",
			"Wait for its SWx and S6b Diameter links before phones attach: without S6b the attach fails (\"No S6b Diameter Peer\", cause 100).",
			"These branches start its state machines with debug tracing, which logs the SWx authentication vectors (CK/IK): remove it before production.",
			"Limits: no Wi-Fi/LTE handover (each move is a fresh attach and drops calls), no separate voice bearer, no emergency, no SQN resynchronisation upstream.",
			"Samsung phones that ask only for the legacy P-CSCF attributes (16389/16390) need strongSwan's attr plugin to serve them.")
	case EPDGGeneric:
		r.Notes = append(r.Notes,
			"The ePDG puts the APN from the phone's IDr (normally \"ims\") in the S2b Create Session Request.",
			"It asks for the P-CSCF in the APCO and returns it in CFG_REPLY as P_CSCF_IP4_ADDRESS (attribute 20, RFC 7651), the address "+pcscf+"; some Samsung phones ask only for the legacy attributes 16389/16390.",
			"It reaches the PGW-C by configuration or S-NAPTR discovery, and the AAA over SWm (EAP-AKA).",
			"It supports NAT traversal (UDP 4500) and the IKE proposals phones offer (AES-CBC/AES-GCM, SHA-1/SHA-2, MODP-1024/2048).")
	default:
		r.Snippets = append(r.Snippets,
			Snippet{Title: "vectorcore-ePDG: the IMS-facing settings", File: "epdg.yaml", Language: "yaml", Text: strings.TrimSpace(`
apn:
  default: ims            # used only when the phone names no APN in IDr
pco:
  enabled: true
  request_pcscf_v4: true  # ask the PGW for the P-CSCF ...
  request_pcscf_v6: false
  include_apco: true      # ... in APCO, handed to the phone in CFG_REPLY
  request_dns_v4: true
gtp:
  pgw_gtpc: <SMF/PGW-C GTP-C address>
pgw_discovery:
  dns_enabled: false      # true: S-NAPTR discovery of the PGW for the APN instead
swm:
  peer_addr: <vectorcore-aaa address>
  proto: tcp
  destination_realm: ` + realm + `
  # leave destination_host unset: vectorcore-aaa answers an STR that names it with 5001`)},
			Snippet{Title: "vectorcore-aaa: its Diameter peers", File: "aaa.config", Language: "text", Text: strings.TrimSpace(fmt.Sprintf(`
{origin_host, "%s"}, {origin_realm, "%s"},
{apps, [swm, s6b, swx]},
peers: the ePDG (SWm), the SMF/PGW-C (S6b) and the core's HSS (SWx)`, aaa, realm))})
		r.Notes = append(r.Notes,
			"vectorcore-ePDG takes the APN from the phone's IDr and asks the PGW for the P-CSCF in APCO, so the phone gets "+pcscf+" from the core's p-cscf list: nothing to set in EasyIMS.",
			"Its IKE certificate must carry keyUsage digitalSignature (TS 33.402 8.2.4.3) or it refuses to start; phones authenticate the ePDG with it, so it should chain to a CA the phones trust or the phones be set to accept it.",
			"vectorcore-aaa listens for its Diameter peers: the HSS (SWx) and the SMF (S6b) connect to it with the ConnectPeer lines above.",
			"It carries dedicated bearers: in the EasyIMS lab (Open5GS 2.8.0) it accepted the S2b Create Bearer Request for each call's voice bearer and the Delete Bearer at hang-up, so QoS for Wi-Fi \"same as cellular\" works with it.",
			"It is young (first commit June 2026, one maintainer) and needs root, kernel 5.15 or later and an XDP-capable interface for its GTP-U data plane.")
	}
	add(r)

	// The ePDG name on the Wi-Fi networks.
	r = Requirement{Key: "wifi_dns", Title: "Wi-Fi calling (ePDG): the Wi-Fi network's DNS resolves the ePDG name", NeededFor: need,
		Why: "With no ePDG configured, a phone builds the ePDG name from its home PLMN (TS 23.003 19.4.2.9) and asks the Wi-Fi network's resolver; Android ignores the SIM's ePDG files. EasyIMS's DNS serves only the IMS zones (ADR-0017), so the record goes on the Wi-Fi network's resolver."}
	if epdgName != "" {
		r.Snippets = append(r.Snippets,
			Snippet{Title: "The record (zone file)", Language: "text", Text: epdgName + ".  300  IN  A  <ePDG address phones reach>"},
			Snippet{Title: "dnsmasq on the Wi-Fi router", Language: "text", Text: "address=/" + epdgName + "/<ePDG address>"},
			Snippet{Title: "Unbound", Language: "text", Text: "local-data: \"" + epdgName + ". 300 IN A <ePDG address>\""})
		r.Notes = append(r.Notes, "Public DNS answers 127.0.0.1 (a sinkhole) for the ePDG names of test PLMNs such as 001-01: the Wi-Fi network's resolver must override the name.",
			"The emergency form is sos."+epdgName+"; EasyIMS doesn't support emergency calls (ADR-0020), so leave it unanswered.",
			"The ePDG check (Wi-Fi Calling page → ePDG check) can resolve the name through a chosen DNS server and send the ePDG one IKE_SA_INIT; its result shows on the Wi-Fi Calling and Health pages.")
	}
	add(r)

	// Handsets.
	add(Requirement{Key: "wifi_handsets", Title: "Wi-Fi calling (ePDG): handsets", NeededFor: need,
		Why: "Whether a phone offers Wi-Fi calling is decided by its maker's carrier settings for the PLMN, not by the network.",
		Notes: []string{
			"iPhone: works on the 001-01 test PLMN. On 999-xx and 315-010 (US CBRS) Apple treats the network as data-only: no IMS voice at all, over Wi-Fi or LTE.",
			"Pixel and other AOSP phones: Wi-Fi calling is off for unknown carriers; enable it with CoIMS through an ARA-M rule on the SIM (sysmoISIM-SJA2/SJA5), which can also set a static ePDG address.",
			"Samsung: only on PLMNs Samsung recognises as real operators, not on private PLMNs without root.",
			"Emergency calls can't complete over Wi-Fi: EasyIMS refuses them (ADR-0020). In the US, an operator offering Wi-Fi calling with PSTN service must also collect a Registered Location (47 CFR 9.11).",
		}})
}

func wifiQoSWord(q string) string {
	if q == ims.WiFiQoSCellular {
		return "the same as cellular"
	}
	return "off"
}

// wifiChecks are the Wi-Fi calling checks: the IPv6 mismatch, refused
// Wi-Fi registrations and the ePDG check.
func (s *Service) wifiChecks(ctx context.Context, p Profile, in Inputs) []Check {
	var out []Check
	site := in.Site
	v6 := []string{}
	for _, pl := range in.UEPools {
		if pr, err := netip.ParsePrefix(pl); err == nil && pr.Addr().Is6() {
			v6 = append(v6, pl)
		}
	}
	// The P-CSCF is IPv4: the site's validation refuses an IPv6 one.
	switch {
	case len(v6) > 0:
		out = append(out, Check{ID: "wifi_ipv6", Title: "The ims APN is IPv4-only (Wi-Fi calling)", Result: "warn",
			Detail: "An IPv6 UE pool is declared (" + joinComma(v6) + ") but the P-CSCF is IPv4-only (an IPv6 P-CSCF isn't supported yet). Over Wi-Fi a phone prefers IPv6 when the APN offers it (GSMA IR.51 5.1), and would look for an IPv6 P-CSCF.",
			Fix:    "Make the ims APN/DNN IPv4-only in the core."})
	case len(in.UEPools) > 0:
		out = append(out, Check{ID: "wifi_ipv6", Title: "The ims APN is IPv4-only (Wi-Fi calling)", Result: "pass",
			Detail: "The declared UE pools are IPv4. EasyIMS can't see the APN's PDN type in the core: keep it IPv4 there too."})
	}
	if s.agent != nil {
		st, err := s.ims.UEAccess(ctx, s.agent)
		if err == nil && st.Available {
			if len(st.WrongAPN) > 0 {
				var who []string
				for _, w := range st.WrongAPN {
					who = append(who, w.IMPU+" from "+w.UEIP)
				}
				out = append(out, Check{ID: "wifi_apn", Title: "Phones on Wi-Fi register from the IMS pool", Result: "fail",
					Detail: "Refused in the last day: " + strings.Join(who, "; ") + ". " + ims.WrongAPNHelp,
					Fix:    "Make the ePDG ask the PGW/SMF for the APN the phone names (ims)."})
			} else {
				out = append(out, Check{ID: "wifi_apn", Title: "Phones on Wi-Fi register from the IMS pool", Result: "pass",
					Detail: fmt.Sprintf("No Wi-Fi registration was refused in the last day; %d UE(s) on Wi-Fi now.", st.WiFi)})
			}
		}
	}
	live := site
	if st, err := s.ims.Load(ctx); err == nil {
		live = st.Live()
		live.Normalize()
	}
	if !live.WiFi.Probe.Enabled {
		out = append(out, Check{ID: "wifi_epdg", Title: "The ePDG answers phones", Result: "skip",
			Detail: "The ePDG check is off.", Fix: "Turn it on on the Wi-Fi Calling page (ePDG check) to resolve the ePDG name and send it one IKE_SA_INIT."})
	} else if r := s.ims.EPDGCheck(ctx, live); r != nil {
		res := map[string]string{"ok": "pass", "warn": "warn", "fail": "fail"}[r.Status]
		out = append(out, Check{ID: "wifi_epdg", Title: "The ePDG answers phones", Result: res, Detail: r.Target + ": " + r.Summary})
	}
	return out
}

// wifiAccessRequirement is the "how EasyIMS learns a phone's access" row:
// what the policy side must send so the access follows a phone that moves,
// and leaves with it (the ADR-0028 amendment of 2026-12-13). For Open5GS,
// what its source really sends (main and 2.8.0, read 2026-12-13) and the
// exact change it would need; EasyIMS never changes Open5GS.
func wifiAccessRequirement(o5 bool) Requirement {
	r := Requirement{Key: "wifi_access", Title: "Wi-Fi calling: how EasyIMS learns a phone's access", NeededFor: "VoWiFi",
		Why: "EasyIMS acts on each phone's access (LTE, NR or Wi-Fi): the per-call QoS policy for Wi-Fi, the badges and counts. It takes the access from the phone's own P-Access-Network-Info and from the policy side's reports, the newer one winning, and drops a phone the moment its registration at the P-CSCF ends. " +
			"For a phone that leaves Wi-Fi to drop out at once, the core must end the P-CSCF's Rx sessions when the phone's session ends (ASR) or report the change (RAR with IP-CAN_CHANGE); on 5G, end the N5 session (terminate) or notify ACCESS_TYPE_CHANGE."}
	if !o5 {
		r.Notes = append(r.Notes,
			"Rx: when the phone's access changes, the PCRF sends a RAR with Specific-Action IP-CAN_CHANGE (6) and IP-CAN-Type, RAT-Type, AN-Trusted and AN-GW-Address; the P-CSCF's registration AAR subscribes to it (TS 29.214 4.4.6.4). ACCESS_NETWORK_INFO_REPORT (12) adds 3GPP-User-Location-Info (4.4.6.7).",
			"Rx: when the session that carries the phone's signalling ends (the ePDG deleted it, or a handover replaced it), the PCRF aborts the P-CSCF's Rx sessions on it (ASR, TS 29.214 4.4.6.3); the P-CSCF then de-registers the phone and removes its access record.",
			"N5: the PCF accepts the P-CSCF's evSubsc and sends ACCESS_TYPE_CHANGE with accessType, ratType and anGwAddr (TS 29.514 4.2.5.8), and POSTs {notifUri}/terminate when the PDU session ends (4.2.5.3).",
			"Without access reports EasyIMS falls back to each phone's SIP: the Wi-Fi Calling page and Health say how many phones are known from SIP only.")
		return r
	}
	r.Notes = append(r.Notes,
		"What Open5GS sends (read in its source, main and 2.8.0): no Rx RAR and no N5 EventsNotification. Its PCRF ignores the Specific-Action subscriptions of the P-CSCF's AAR and answers every AAR with IP-CAN-Type 3GPP-EPS and RAT-Type EUTRAN, even for a Wi-Fi session; its SMF never sends a Gx CCR-U, so the PCRF never learns of a change either; its PCF has no non-3GPP 5G access (no N3IWF). EasyIMS therefore takes each phone's access from its SIP (P-Access-Network-Info).",
		"What works: when a PDN session ends, Open5GS's PCRF aborts the P-CSCF's Rx sessions on it (ASR, Abort-Cause BEARER_RELEASED; in every release since 0.4.0). The P-CSCF then de-registers the phone and removes its access record in the same step, so a phone that leaves Wi-Fi (the ePDG deletes its S2b session) drops out within a second. On 5G the PCF POSTs /terminate when the SM policy is deleted (since 2.4.0), with the same effect.",
		"Handover between LTE and Wi-Fi is two separate sessions in Open5GS (keyed by APN and RAT, since 2.3.1): the old one is deleted after the new one is up, its ASR de-registers the phone, and the phone is back when it registers on the new access. Calls with Rx QoS end on the move.",
		"A fault in that handover (worked out from the code, not tested live): the old session's CCR-T deletes the PCRF's address-to-session entry the new session had just written (pcrf-context.c: state_cleanup calls sess_set(key, NULL) unconditionally). Rx AARs for that phone then fail with 5065 IP-CAN_SESSION_NOT_AVAILABLE until its next session. Fix: delete the entry only if it still points to the session that ends.",
		"The ASR's Destination-Realm is the PCRF's own realm: fine over the direct Diameter link to the P-CSCF; through a relay, with the P-CSCF in another realm, it may be misrouted.",
		"On N5, ACCESS_TYPE_CHANGE can't occur in Open5GS (no N3IWF, the RAT is always NR): a compliance gap, not a functional one. Its PCF also doesn't store the evSubsc, yet echoes it back in the 201 as if it were accepted, and answers PUT .../events-subscription with 400.")
	r.Snippets = append(r.Snippets, Snippet{Title: "The Open5GS change that would report access changes on Rx (PCRF only; for whoever maintains the core)", Language: "text", Text: strings.TrimSpace(`
src/pcrf/pcrf-rx-path.c
  1. Keep the AAR's Specific-Action values per Rx session (a bit mask in
     struct sess_state) instead of "case OGS_DIAM_RX_AVP_CODE_SPECIFIC_ACTION:
     break;", across later AARs.
  2. Answer the AAR with the bound Gx session's IP-CAN-Type and RAT-Type
     instead of the fixed 3GPP-EPS (5) / EUTRAN (1004); add AN-Trusted and
     AN-GW-Address when IP-CAN_CHANGE was subscribed.
  3. Add pcrf_rx_send_rar(), modelled on pcrf_rx_send_asr(): Specific-Action
     IP-CAN_CHANGE (6), IP-CAN-Type (5 or 6), RAT-Type (1004 or 0),
     AN-Trusted (1 behind an ePDG), AN-GW-Address; for
     ACCESS_NETWORK_INFO_REPORT (12) also 3GPP-User-Location-Info. Send it
     only when the AF subscribed (TS 29.214 4.4.6.4, 4.4.6.7, 5.6.3).
src/pcrf/pcrf-gx-path.c
  4. In pcrf_gx_ccr_cb(), keep IP-CAN-Type, AN-Trusted, AN-GW-Address and
     3GPP-User-Location-Info of each CCR next to rat_type.
  5. On a CCR-I whose UE address already belongs to another live Gx session
     of the same IMSI and APN (a handover): move that session's Rx sessions
     and their PCC rules to the new one, re-install the rules with a Gx RAR,
     and send each Rx session the RAR with IP-CAN_CHANGE. The old session's
     CCR-T then has no Rx session to abort.
src/pcrf/pcrf-context.c
  6. state_cleanup(): delete the IP-to-session entry only if it still names
     the session that ends (compare, then delete).
lib/diameter/rx/dict.c
  7. Re-enable the RAR's Specific-Action rule (now under "#if 0").`)},
		Snippet{Title: "The Open5GS change for N5 event subscriptions (PCF; useful once it supports non-3GPP access)", Language: "text", Text: strings.TrimSpace(`
src/pcf/npcf-handler.c
  1. In pcf_npcf_policyauthorization_handle_create() and _update(), keep
     AscReqData.evSubsc (events and notifUri) on pcf_app_t; don't echo
     unsupported events back as accepted. For ACCESS_TYPE_CHANGE, return
     evsNotif in the 201 with accessType 3GPP_ACCESS and ratType NR.
src/pcf/sm-sm.c
  2. Route PUT and DELETE /app-sessions/{id}/events-subscription.
src/smf, src/pcf
  3. Real notifications need an SMF SM policy update with AC_TY_CH /
     RAT_TY_CH, a PCF /sm-policies/{id}/update handler and a POST to
     {notifUri}/notify with ACCESS_TYPE_CHANGE (TS 29.514 4.2.5.8).`)})
	return r
}
