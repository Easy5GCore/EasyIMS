package ims

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// LastEPDGCheck is the last ePDG check result and when it ran, without
// running one (the health checks and the GUI do, at most once a minute);
// nil when none ran since the API started.
func (p *Provisioner) LastEPDGCheck() *EPDGProbeResult {
	c := &p.epdgProbe
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.res
}

// vowifiAccesses are the access label values, in the order the GUI shows them.
var vowifiAccesses = []string{AccessLTE, AccessNR, AccessWiFi}

// WriteVoWiFiMetrics writes the VoWiFi dashboard's gauges (easyims_vowifi_*)
// in the Prometheus text format: the registered UEs by access as the P-CSCF
// recorded them, the Wi-Fi registrations refused for the wrong APN, and the
// last ePDG check. The P-CSCF counts access changes and answered calls
// itself (kamailio_pcscf_access_changes, kamailio_pcscf_answered_calls).
func (p *Provisioner) WriteVoWiFiMetrics(ctx context.Context, ag KamRPC, w io.Writer, now time.Time) {
	a, err := p.UEAccess(ctx, ag)
	if err != nil {
		a = nil
	}
	writeVoWiFiMetrics(w, a, p.LastEPDGCheck(), now)
}

// writeVoWiFiMetrics writes the gauges of access state a (nil: unreadable)
// and ePDG check r (nil: none).
func writeVoWiFiMetrics(w io.Writer, a *AccessState, r *EPDGProbeResult, now time.Time) {
	g := func(name, help string) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n", name, help, name)
	}
	up := a != nil && a.Available
	g("easyims_vowifi_access_up", "1 when the P-CSCF answered with the UEs' access records.")
	fmt.Fprintf(w, "easyims_vowifi_access_up %d\n", b01(up))
	if up {
		ues := map[string]int{}
		impus := map[string]map[string]bool{}
		for _, u := range a.UEs {
			acc := u.Access
			if acc != AccessNR && acc != AccessWiFi {
				acc = AccessLTE // no access yet counts as LTE, as in the Overview
			}
			ues[acc]++
			if impus[acc] == nil {
				impus[acc] = map[string]bool{}
			}
			impus[acc][u.IMPU] = true
		}
		g("easyims_vowifi_registered_ues", "Registered UE addresses by access (lte, nr, wifi), from each UE's last REGISTER or packet core report.")
		for _, acc := range vowifiAccesses {
			fmt.Fprintf(w, "easyims_vowifi_registered_ues{access=%q} %d\n", acc, ues[acc])
		}
		g("easyims_vowifi_registered_impus", "Distinct public identities registered by access.")
		for _, acc := range vowifiAccesses {
			fmt.Fprintf(w, "easyims_vowifi_registered_impus{access=%q} %d\n", acc, len(impus[acc]))
		}
		g("easyims_vowifi_wrong_apn_ues", "UEs refused in the last day for registering over Wi-Fi from outside the UE pools (not the IMS APN).")
		fmt.Fprintf(w, "easyims_vowifi_wrong_apn_ues %d\n", len(a.WrongAPN))
	}

	g("easyims_vowifi_epdg_checked", "1 when an ePDG check result is there (the check is on and has run).")
	fmt.Fprintf(w, "easyims_vowifi_epdg_checked %d\n", b01(r != nil))
	if r == nil {
		return
	}
	g("easyims_vowifi_epdg_up", "1 when the last ePDG check passed: an address answered IKE_SA_INIT with an accepted proposal.")
	fmt.Fprintf(w, "easyims_vowifi_epdg_up %d\n", b01(r.Status == "ok"))
	g("easyims_vowifi_epdg_status", "1 for the last ePDG check's result: ok, warn or fail.")
	for _, st := range []string{"ok", "warn", "fail"} {
		fmt.Fprintf(w, "easyims_vowifi_epdg_status{status=%q} %d\n", st, b01(r.Status == st))
	}
	g("easyims_vowifi_epdg_check_age_seconds", "Seconds since the last ePDG check ran.")
	fmt.Fprintf(w, "easyims_vowifi_epdg_check_age_seconds %d\n", int64(now.Sub(r.CheckedAt).Seconds()))
	pings := append([]IKEPing(nil), r.IKE...)
	sort.Slice(pings, func(i, j int) bool { return pings[i].Address < pings[j].Address })
	g("easyims_vowifi_epdg_ike_ok", "1 when this ePDG address answered the last IKE_SA_INIT with an accepted proposal.")
	for _, ping := range pings {
		fmt.Fprintf(w, "easyims_vowifi_epdg_ike_ok{address=%q} %d\n", promLabel(ping.Address), b01(ping.Result == "ok"))
	}
	g("easyims_vowifi_epdg_ike_rtt_seconds", "Round-trip time of the last IKE_SA_INIT this ePDG address answered.")
	for _, ping := range pings {
		if ping.Result == "ok" || ping.RTTMs > 0 {
			fmt.Fprintf(w, "easyims_vowifi_epdg_ike_rtt_seconds{address=%q} %g\n", promLabel(ping.Address), float64(ping.RTTMs)/1000)
		}
	}
}

// VoWiFiMetricsHandler serves WriteVoWiFiMetrics (GET, loopback listener).
func (p *Provisioner) VoWiFiMetricsHandler(ag KamRPC) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		var b strings.Builder
		p.WriteVoWiFiMetrics(ctx, ag, &b, time.Now())
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(b.String()))
	})
}

func b01(v bool) int {
	if v {
		return 1
	}
	return 0
}

// promLabel keeps a label value printable with %q (no control characters).
func promLabel(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}
