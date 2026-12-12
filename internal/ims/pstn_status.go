package ims

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// AsteriskAgent is what reading the PSTN gateway's state needs.
type AsteriskAgent interface {
	Asterisk(ctx context.Context, command, arg string) (string, error)
}

// PSTNStatus is the gateway's live state.
type PSTNStatus struct {
	Enabled  bool            `json:"enabled"`
	Running  bool            `json:"running"`
	Version  string          `json:"version,omitempty" required:"false"`
	Uptime   int64           `json:"uptime_seconds" doc:"Seconds since the gateway started"`
	Channels int             `json:"channels"`
	Calls    int             `json:"calls"`
	Carriers []CarrierStatus `json:"carriers"`
	Error    string          `json:"error,omitempty" required:"false"`
}

// CarrierStatus is one trunk's state.
type CarrierStatus struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Auth    string `json:"auth"`
	// Registration is Registered, Unregistered, Rejected, Stopped… for
	// registration trunks, empty for IP authentication.
	Registration string `json:"registration" required:"false"`
	// Reachable is the OPTIONS keepalive result: Avail, Unavail, Unknown
	// or NonQual (keepalives off).
	Reachable string `json:"reachable" required:"false"`
	// RTT is the last keepalive round trip in milliseconds, absent when
	// keepalives are off or nothing was measured yet.
	RTT      *float64 `json:"rtt_ms,omitempty" required:"false"`
	Channels int      `json:"channels"`
	State    string   `json:"state" enum:"ok,warn,down,off" doc:"Summary for the GUI"`
	Detail   string   `json:"detail"`
}

var (
	regLineRe     = regexp.MustCompile(`^\s*carrier-([a-z0-9-]+)-reg-\d+/\S+\s+\S+\s+(\S+)`)
	contactLineRe = regexp.MustCompile(`^\s*Contact:\s+carrier-([a-z0-9-]+)/\S+\s+\S+\s+(\S+)\s*(\S*)`)
	countRe       = regexp.MustCompile(`(?m)^(\d+) active (channel|call)`)
	uptimeRe      = regexp.MustCompile(`(?m)System uptime:\s*(\d+)`)
)

// PSTNState reads the gateway through the agent's read-only commands.
func PSTNState(ctx context.Context, ag AsteriskAgent, p PSTN) PSTNStatus {
	st := PSTNStatus{Enabled: p.Enabled, Carriers: []CarrierStatus{}}
	for _, c := range p.Carriers {
		st.Carriers = append(st.Carriers, CarrierStatus{ID: c.ID, Name: c.Name, Enabled: c.Enabled, Auth: c.Auth})
	}
	if !p.Enabled {
		for i := range st.Carriers {
			st.Carriers[i].State, st.Carriers[i].Detail = "off", "the PSTN gateway is off"
		}
		return st
	}
	v, err := ag.Asterisk(ctx, "version", "")
	if err != nil {
		st.Error = agentMessage(err)
		for i := range st.Carriers {
			st.Carriers[i].State, st.Carriers[i].Detail = "down", "the PSTN gateway is not running"
		}
		return st
	}
	st.Running = true
	st.Version = strings.TrimSpace(strings.SplitN(v, " built ", 2)[0])
	if out, err := ag.Asterisk(ctx, "uptime", ""); err == nil {
		if m := uptimeRe.FindStringSubmatch(out); m != nil {
			st.Uptime, _ = strconv.ParseInt(m[1], 10, 64)
		}
	}
	if out, err := ag.Asterisk(ctx, "channels", ""); err == nil {
		for _, m := range countRe.FindAllStringSubmatch(out, -1) {
			n, _ := strconv.Atoi(m[1])
			if m[2] == "channel" {
				st.Channels = n
			} else {
				st.Calls = n
			}
		}
	}
	reg, cont, chans := map[string]string{}, map[string][2]string{}, map[string]int{}
	if out, err := ag.Asterisk(ctx, "registrations", ""); err == nil {
		for _, l := range strings.Split(out, "\n") {
			if m := regLineRe.FindStringSubmatch(l); m != nil {
				reg[m[1]] = m[2]
			}
		}
	}
	if out, err := ag.Asterisk(ctx, "contacts", ""); err == nil {
		for _, l := range strings.Split(out, "\n") {
			if m := contactLineRe.FindStringSubmatch(l); m != nil {
				// Several hosts: the best state wins.
				if cur, ok := cont[m[1]]; !ok || cur[0] != "Avail" {
					cont[m[1]] = [2]string{m[2], m[3]}
				}
			}
		}
	}
	if out, err := ag.Asterisk(ctx, "channels-list", ""); err == nil {
		for _, l := range strings.Split(out, "\n") {
			name, _, _ := strings.Cut(l, "!")
			if rest, ok := strings.CutPrefix(name, "PJSIP/carrier-"); ok {
				if i := strings.LastIndex(rest, "-"); i > 0 {
					chans[rest[:i]]++
				}
			}
		}
	}
	for i := range st.Carriers {
		c := &st.Carriers[i]
		c.Registration = reg[c.ID]
		c.Reachable, c.RTT = cont[c.ID][0], parseRTT(cont[c.ID][1])
		c.Channels = chans[c.ID]
		c.State, c.Detail = carrierState(*c, p)
	}
	return st
}

// parseRTT reads the RTT column of "pjsip show contacts". Asterisk prints
// "nan" (or "-nan") when it has no measurement, for instance with
// keepalives off; that, and anything else that is not a finite
// non-negative number, gives no value.
func parseRTT(s string) *float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return nil
	}
	return &v
}

func carrierState(c CarrierStatus, p PSTN) (string, string) {
	if !c.Enabled {
		return "off", "disabled"
	}
	var qualify int
	for _, x := range p.Carriers {
		if x.ID == c.ID {
			qualify = x.Qualify
		}
	}
	if c.Auth == "registration" {
		switch c.Registration {
		case "Registered":
		case "":
			return "down", "no registration is configured in the gateway (deploy the configuration)"
		default:
			return "down", "registration: " + c.Registration
		}
	}
	if qualify > 0 {
		switch c.Reachable {
		case "Avail":
			if c.RTT == nil {
				return "ok", "reachable"
			}
			return "ok", fmt.Sprintf("reachable (%s ms)", strconv.FormatFloat(*c.RTT, 'f', -1, 64))
		case "Unavail":
			return "down", "not answering keepalives (OPTIONS)"
		case "":
			return "warn", "no contact for this carrier in the gateway"
		default:
			return "warn", "keepalive state: " + c.Reachable
		}
	}
	if c.Auth == "registration" {
		return "ok", "registered"
	}
	return "ok", "IP authentication, keepalives off"
}
