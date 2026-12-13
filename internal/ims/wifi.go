package ims

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// WiFi is how the IMS treats UEs that use Wi-Fi calling (VoWiFi): the
// phone reaches the packet core's ePDG over an IKEv2/IPsec tunnel that
// carries the IMS APN, so it registers from the same IMS UE pool as on
// LTE, through the same P-CSCF (ADR-0028). EasyIMS never installs or
// configures the ePDG, the 3GPP AAA or the core's S2b/SWx (ADR-0008).
type WiFi struct {
	// QoS is the per-call QoS for UEs on Wi-Fi. "off" (the default): no
	// per-call Rx or N5 for them, so their calls use the default bearer
	// (osmo-epdg has no separate voice bearer, and a failed one can end the
	// call; vectorcore-ePDG accepts them). "cellular": the same as LTE, Rx then N5. Registration-time Rx
	// is kept either way: Open5GS 2.7.7 and later accept it on Wi-Fi.
	QoS string `json:"qos" enum:"off,cellular" doc:"Per-call QoS for UEs on Wi-Fi: off (default bearer, no per-call Rx/N5) or cellular (Rx, then N5, as on LTE)"`
	// Probe is the optional read-only ePDG check on the Wi-Fi Calling and
	// Health pages.
	Probe EPDGProbe `json:"epdg_probe"`
}

// EPDGProbe checks, read-only, that phones on a Wi-Fi network can find
// and reach the ePDG: the ePDG name resolves, and the ePDG answers an
// IKEv2 IKE_SA_INIT (which is then abandoned: no tunnel is set up).
type EPDGProbe struct {
	Enabled bool `json:"enabled" doc:"Run the read-only ePDG check shown on the Wi-Fi Calling and Health pages (off by default)"`
	// Address is the ePDG to check, an IP address or a host name. Blank
	// checks the name phones build from the PLMN (TS 23.003 19.4.2.9):
	// epdg.epc.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org.
	Address string `json:"address" required:"false" doc:"ePDG address or host name; blank uses epdg.epc.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org"`
	// Resolver is the DNS server to resolve the ePDG name with, ideally
	// the one the Wi-Fi network hands to phones; blank uses this host's.
	Resolver string `json:"resolver" required:"false" doc:"DNS server (IP address) to resolve the ePDG name with, such as the Wi-Fi network's; blank uses this host's resolver"`
}

// Wi-Fi QoS policies.
const (
	WiFiQoSOff      = "off"
	WiFiQoSCellular = "cellular"
)

// DefaultWiFi is QoS off and no probe.
func DefaultWiFi() WiFi {
	return WiFi{QoS: WiFiQoSOff}
}

func (w *WiFi) normalize() {
	w.QoS = strings.ToLower(strings.TrimSpace(w.QoS))
	if w.QoS == "" {
		w.QoS = WiFiQoSOff
	}
	w.Probe.Address = strings.ToLower(strings.TrimSpace(w.Probe.Address))
	w.Probe.Resolver = strings.TrimSpace(w.Probe.Resolver)
}

// WiFiProblem prefixes the Wi-Fi calling section's validation problems, so
// the Wi-Fi Calling page can pick them out of Site.Problems.
const WiFiProblem = "Wi-Fi calling: "

func (w WiFi) validate() []error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(WiFiProblem+f, a...)) }
	switch w.QoS {
	case WiFiQoSOff, WiFiQoSCellular:
	default:
		bad("QoS %q is not supported: use off or cellular", w.QoS)
	}
	if a := w.Probe.Address; a != "" {
		if ip, err := netip.ParseAddr(a); err == nil {
			if ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() {
				bad("the ePDG address %q must be a real unicast address", a)
			}
		} else if !fqdnRe.MatchString(a) {
			bad("the ePDG address %q is neither an IP address nor a host name", a)
		}
	}
	if r := w.Probe.Resolver; r != "" {
		ip, err := netip.ParseAddr(r)
		if err != nil || ip.IsUnspecified() || ip.IsMulticast() {
			bad("the ePDG check's DNS server %q must be an IP address", r)
		}
	}
	return errs
}

// EPDGName is the ePDG name phones build from the home PLMN, the
// operator-identifier FQDN of TS 23.003 19.4.2.9 (three-digit MNC).
func (s Site) EPDGName() string {
	if s.MCC == "" || s.MNC == "" {
		return ""
	}
	mnc := s.MNC
	if len(mnc) == 2 {
		mnc = "0" + mnc
	}
	return fmt.Sprintf("epdg.epc.mnc%s.mcc%s.pub.3gppnetwork.org", mnc, s.MCC)
}

// WithUEPools returns s with the UE address pools declared under Network
// (UE pool routing and the firewall's UE pools). They are not part of
// the IMS site: the P-CSCF only uses them to refuse a REGISTER that says
// Wi-Fi but comes from elsewhere, the sign of an ePDG that does not use
// the IMS APN.
func (s Site) WithUEPools(pools []string) Site {
	s.uePools = append([]string(nil), pools...)
	return s
}

// UEPools are the pools set with WithUEPools.
func (s Site) UEPools() []string { return append([]string(nil), s.uePools...) }

// UEPoolList is the pools as Kamailio's is_in_subnet() takes them: one
// comma-separated list ("" when none are declared).
func (s Site) UEPoolList() string { return strings.Join(s.uePools, ",") }

// WiFiQoS reports whether UEs on Wi-Fi get per-call QoS (the template's
// WITH_WIFI_QOS).
func (s Site) WiFiQoS() bool { return s.WiFi.QoS == WiFiQoSCellular }

func validatePools(pools []string) error {
	var errs []error
	for _, p := range pools {
		pr, err := netip.ParsePrefix(p)
		if err != nil || pr.Masked() != pr {
			errs = append(errs, fmt.Errorf("UE pool %q is not a network prefix", p))
		}
	}
	return errors.Join(errs...)
}
