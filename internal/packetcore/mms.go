package packetcore

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/ims"
)

// MMS (ADR-0030): phones send and fetch picture messages over HTTP on
// their data APN/DNN, to the MMS phone gateway (MM1) on the IMS host; the notification
// is an SMS over IMS. The core only has to carry that traffic unchanged.

// mmsRequirements adds the "MMS" rows.
func mmsRequirements(p Profile, in Inputs, add func(Requirement)) {
	s := in.Site
	o5 := p.Core == "open5gs"
	const need = "MMS"
	m := s.MMS
	mm1 := ims.MM1Address(s)
	dnn := m.DNN
	pools := in.UEPools
	pool := "<the " + dnn + " pool, e.g. 10.45.0.0/16>"
	if len(pools) > 0 {
		pool = pools[0]
	}

	r := Requirement{Key: "mms_route", Title: fmt.Sprintf("MMS: the %s APN/DNN's pool reaches MM1 (%s:%d) without address translation", dnn, mm1, m.Port), NeededFor: need,
		Why: "Phones post and fetch MMS over HTTP on their data session, not on the IMS one. The MMS phone gateway (MM1) knows the sender by its personal URL (token), its fixed address (static_ip) or a proxy's header, and EasyIMS's firewall opens MM1 to the declared UE pools only: so packets must arrive from the phone's own pool address."}
	if o5 {
		r.Snippets = append(r.Snippets,
			Snippet{Title: "On the UPF/PGW-U host: a route to MM1 (if its default route doesn't reach the IMS host)", Language: "text",
				Text: fmt.Sprintf("ip route add %s/32 via <next hop toward the IMS host>", mm1)},
			Snippet{Title: "On the UPF/PGW-U host: no SNAT toward MM1 (before the pool's MASQUERADE rule)", Language: "text",
				Text: fmt.Sprintf("iptables -t nat -I POSTROUTING -s %s -d %s/32 -j ACCEPT", pool, mm1)})
		r.Notes = append(r.Notes,
			"Open5GS's install guide masquerades the UE pools toward the internet (iptables MASQUERADE on the UPF host). Traffic to MM1 must keep the phone's address: insert the exception before that rule, for each pool that carries MMS.",
			fmt.Sprintf("The %s DNN is the subscribers' normal data APN in Open5GS (subscriber profile, APN %s); MMS needs nothing else in the subscriber's profile.", dnn, dnn))
	} else {
		r.Snippets = append(r.Snippets, Snippet{Title: "What the core must do", Language: "text",
			Text: fmt.Sprintf("Route %s → %s/32 (TCP %d) without NAT, from the APN/DNN %s.", pool, mm1, m.Port, dnn)})
	}
	r.Notes = append(r.Notes,
		"EasyIMS side: declare the pool under Network → Routes → UE pool routing. That opens MM1 to it in EasyIMS's firewall and routes the replies back through the core.",
		"MMS notifications are SMS over IMS (WAP Push): the recipient needs IMS registration and SMS over IMS working.")
	if len(in.UEPools) == 0 {
		r.Notes = append(r.Notes, "No UE pool is declared yet: MM1 is closed to every phone until one is.")
	}
	add(r)

	r = Requirement{Key: "mms_phones", Title: "MMS: each phone's APN entry carries MMS", NeededFor: need,
		Why: "No carrier bundle or carrier configuration brings MMS settings for a private PLMN: each phone needs them by hand or by profile. The MMS page shows each subscriber's settings, with an iPhone profile and a QR code."}
	r.Snippets = append(r.Snippets, Snippet{Title: "Android: the " + dnn + " APN entry", Language: "text", Text: strings.TrimSpace(fmt.Sprintf(`
APN:          %s
APN type:     default,supl,mms
MMSC:         %s/<the subscriber's token>   (MMS page → Phones)
MMS proxy:    (blank)
MMS port:     (blank)
MCC / MNC:    %s / %s`, dnn, ims.MMSBaseURL(s), s.MCC, s.MNC))},
		Snippet{Title: "iPhone: Settings → Cellular → Cellular Data Network (or the profile from the MMS page)", Language: "text", Text: strings.TrimSpace(fmt.Sprintf(`
MMS APN:                %s
MMSC:                   %s/<the subscriber's token>
MMS Proxy:              (blank)
MMS Max Message Size:   %s`, dnn, ims.MMSBaseURL(s), strconv.Itoa(m.MaxMessageKB*1024)))})
	if m.Identity != ims.MMSIdentityToken {
		r.Snippets[0].Text = strings.ReplaceAll(r.Snippets[0].Text, "/<the subscriber's token>   (MMS page → Phones)", "")
		r.Snippets[1].Text = strings.ReplaceAll(r.Snippets[1].Text, "/<the subscriber's token>", "")
	}
	r.Notes = append(r.Notes, "iPhones show the MMS fields only where the carrier allows editing; the profile's MMS keys are not in Apple's published schema, so check that the settings took.")
	if m.URLHost == "fqdn" {
		r.Notes = append(r.Notes, fmt.Sprintf("The MMSC URL names mms.%s: the %s DNN's DNS server must resolve it (it is in EasyIMS's DNS zone).", s.Domain, dnn))
	}
	add(r)
}
