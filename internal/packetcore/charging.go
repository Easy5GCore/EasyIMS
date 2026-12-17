package packetcore

import (
	"fmt"
	"strings"

	"github.com/paulmataruso/easyims/internal/ims"
)

// chargingRequirements is the sheet's "Charging" section (ADR-0031, point
// 9): what the operator's OCS or CHF needs for EasyIMS's calls and SMS, and
// the IMS APN hazard of charging data in the packet core.
func chargingRequirements(p Profile, in Inputs, add func(Requirement)) {
	s := in.Site
	c := s.Charging
	src := s.ChargingSourceIP()
	if src == "" {
		src = "<the address EasyIMS reaches the OCS from>"
	}
	clients := "scscf." + s.Domain
	if s.ChargingSMS() {
		clients += " and smsc." + s.Domain
	}
	contexts := fmt.Sprintf("%s.%s.%s.%s.32260@3gpp.org (voice)", c.Service.ContextExt, s.MNC, s.MCC, c.Service.ContextRelease)
	if s.ChargingSMS() {
		contexts += ", " + c.Service.SMSContextID + " (SMS)"
	}
	identity := "the MSISDN as E.164 digits without + (Subscription-Id type END_USER_E164); an IMSI-based identity as END_USER_IMSI"
	if c.Identity == "sip" {
		identity = "the SIP URI the call carries (Subscription-Id type END_USER_SIP_URI)"
	}

	if c.Mode == ims.ChargingModeCHF {
		r := Requirement{Key: "chf", Title: "A CHF (Nchf_ConvergedCharging v3) that EasyIMS's charging gateway can reach", NeededFor: "Online charging (CHF mode)",
			Why: "easyims-chfgw turns the S-CSCF's and the SMSC's Ro into Nchf: Create, Update and Release for calls, a one-time event for SMS."}
		r.Notes = append(r.Notes,
			"API roots: "+orPlaceholder(strings.Join(c.CHF.APIRoots, ", "), "<CHF apiRoot>")+"; NF instance id "+s.ChargingNFInstanceID()+".",
			"Subscribers are identified as msisdn-<digits> (or imsi-<digits>); the CHF's rating must know them by that identifier.",
			"With OAuth2 or NRF discovery, register EasyIMS's gateway with the NRF and give it a client id and secret.")
		add(r)
	} else {
		r := Requirement{Key: "ocs", Title: "An OCS that accepts EasyIMS's Diameter Ro clients", NeededFor: "Online charging",
			Why: "The S-CSCF charges calls (session charging) and the SMSC charges SMS (immediate event charging) over Ro, Diameter application 4."}
		r.Notes = append(r.Notes,
			"Clients: "+clients+", realm "+s.Domain+", connecting from "+src+".",
			"Destination-Realm: "+s.ChargingRealm()+"; Service-Context-Ids: "+contexts+".",
			"Identity: "+identity+".",
			"Result codes EasyIMS acts on: 2001 granted, 4012 out of credit (announcement, then "+fmt.Sprint(c.OutOfCredit.ResponseCode)+"), 4010 service denied, 5030 unknown subscriber, 5031 rating failed (403), 4011 not credit-controlled (uncharged); no answer or 3xxx follows the failure policy.")
		peer := ims.OCSPeer{Host: "ocs." + s.ChargingRealm(), Port: 3868}
		if len(c.OCS.Peers) > 0 {
			peer = c.OCS.Peers[0]
		}
		r.Snippets = append(r.Snippets, Snippet{Title: "SigScale OCS: Diameter listener with explicit identity and MSISDN/IMSI subscribers", File: "sys.config (ocs application)", Language: "text",
			Text: fmt.Sprintf(`{diameter,
    [{acct,
        [{{0,0,0,0}, %d,
            [{'Origin-Host', "%s"},
             {'Origin-Realm', "%s"},
             {'Auth-Application-Id', [4]},
             {sub_id_type, [msisdn, imsi]}]}]},
     {auth, []}]}`, peer.Port, peer.Host, s.ChargingRealm())})
		r.Notes = append(r.Notes,
			"SigScale: add "+src+" under Clients (protocol DIAMETER); SigScale checks the CER's Host-IP-Address. Create voice and SMS offers, then per subscriber a product from the offer and a service whose id is the MSISDN, and top up its balance.",
			"Charging page → Test connection sends a CER from "+src+": a 3010 refusal means the client entry is missing.")
		add(r)
	}

	r := Requirement{Key: "gy", Title: "Data charging (Gy) leaves the ims APN alone", NeededFor: "Online charging with data charging",
		Why: "Open5GS's SMF charges every APN over Gy once smf.ctf.enabled is on, the ims APN included, and a refused CCR-Initial rejects the session: a subscriber out of data credit loses IMS, emergency calls included."}
	if p.Core == "open5gs" {
		r.Snippets = append(r.Snippets, Snippet{Title: "Gy off when only voice and SMS are charged", File: "/etc/open5gs/smf.yaml", Language: "yaml",
			Text: "smf:\n  ctf:\n    enabled: no"})
	}
	r.Notes = append(r.Notes,
		"If data is charged too: a second SMF with Gy off serving the ims APN, or an OCS that rates by APN and never refuses ims.",
		"With Gy on, the SMF needs a ConnectPeer to the OCS in its freeDiameter configuration, and the OCS a client entry for the SMF.")
	add(r)
}
