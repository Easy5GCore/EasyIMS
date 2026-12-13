package ims

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/diameter"
	"github.com/paulmataruso/easyims/internal/sms"
)

// ChargingCounter is one number of the Charging page's status.
type ChargingCounter struct {
	// Key names the statistic: ims_charging.<name> (the S-CSCF's module),
	// script.charging_<name> (the S-CSCF's routing script), smsc.<name>
	// or chfgw.<name>.
	Key   string `json:"key"`
	Label string `json:"label"`
	Value int64  `json:"value"`
	// Tone is warn when the number means calls or messages went
	// uncharged or were refused.
	Tone string `json:"tone,omitempty" required:"false"`
}

// ChargingPeerState is a charging peer as a Diameter client sees it.
type ChargingPeerState struct {
	// Peer is the Diameter identity (Origin-Host) EasyIMS expects.
	Peer    string `json:"peer"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	// State is the client's state for the connection: cdp's I_Open,
	// R_Open, Closed, Wait_* for the S-CSCF; open, connecting or closed
	// for the SMSC.
	State string `json:"state"`
	Up    bool   `json:"up"`
	// Apps are the Diameter applications both ends agreed on.
	Apps        []string   `json:"apps"`
	Since       *time.Time `json:"since,omitempty" required:"false"`
	LastError   string     `json:"last_error,omitempty" required:"false"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty" required:"false"`
}

// ChargingClientState is one Diameter client of the charging system: the
// S-CSCF (calls) or the SMSC (SMS).
type ChargingClientState struct {
	// Available is false when the client can't be read; Reason says why.
	Available bool                `json:"available"`
	Reason    string              `json:"reason,omitempty" required:"false"`
	Peers     []ChargingPeerState `json:"peers"`
	Counters  []ChargingCounter   `json:"counters"`
}

// ChargingCHFRoot is a CHF the gateway sends to.
type ChargingCHFRoot struct {
	URI string `json:"uri"`
	// Source is static (configured) or nrf (discovered).
	Source      string     `json:"source"`
	Up          bool       `json:"up"`
	LastOK      *time.Time `json:"last_ok,omitempty" required:"false"`
	LastError   string     `json:"last_error,omitempty" required:"false"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty" required:"false"`
	LatencyMS   float64    `json:"latency_ms"`
}

// ChargingGatewayPeer is a Diameter client connected to the gateway.
type ChargingGatewayPeer struct {
	OriginHost     string     `json:"origin_host"`
	Address        string     `json:"address"`
	ConnectedSince *time.Time `json:"connected_since,omitempty" required:"false"`
	LastWatchdog   *time.Time `json:"last_watchdog,omitempty" required:"false"`
}

// ChargingGatewayState is easyims-chfgw's state (CHF mode).
type ChargingGatewayState struct {
	Available bool                  `json:"available"`
	Reason    string                `json:"reason,omitempty" required:"false"`
	Version   string                `json:"version"`
	Started   *time.Time            `json:"started,omitempty" required:"false"`
	Listen    string                `json:"listen"`
	Peers     []ChargingGatewayPeer `json:"peers"`
	CHFs      []ChargingCHFRoot     `json:"chfs"`
	// NRF and OAuth2 are set when they are on.
	NRFEnabled      bool       `json:"nrf_enabled"`
	NRFLastSearch   *time.Time `json:"nrf_last_search,omitempty" required:"false"`
	NRFError        string     `json:"nrf_error,omitempty" required:"false"`
	OAuth2Enabled   bool       `json:"oauth2_enabled"`
	TokenValidUntil *time.Time `json:"token_valid_until,omitempty" required:"false"`
	OAuth2Error     string     `json:"oauth2_error,omitempty" required:"false"`
	Sessions        int        `json:"sessions"`
	// SessionsSaved says open sessions are saved to disk and survive a
	// restart of the gateway; Restored and Released count what its last
	// start did with them (carried on; found idle too long and released on
	// the CHF). SaveError is the last failure to save one.
	SessionsSaved    bool              `json:"sessions_saved"`
	SessionsRestored int               `json:"sessions_restored"`
	SessionsReleased int64             `json:"sessions_released"`
	SaveError        string            `json:"save_error,omitempty" required:"false"`
	Counters         []ChargingCounter `json:"counters"`
}

// ChargingStatus is the live state of online charging: the deployed
// configuration's clients, their peers and their counters.
type ChargingStatus struct {
	CheckedAt time.Time `json:"checked_at"`
	// Deployed says charging is on in the deployed configuration; the
	// rest is empty when it isn't.
	Deployed bool   `json:"deployed"`
	Mode     string `json:"mode"`
	// Calls is the S-CSCF.
	Calls ChargingClientState `json:"calls"`
	// SMS is the built-in SMSC, when it charges SMS.
	SMS *ChargingClientState `json:"sms,omitempty" required:"false"`
	// Gateway is easyims-chfgw, in CHF mode.
	Gateway *ChargingGatewayState `json:"gateway,omitempty" required:"false"`
	// Problems are what needs attention, in plain words.
	Problems []string `json:"problems"`
}

// scscfChargingCounters are the S-CSCF's charging statistics in display
// order: the module's (ims_charging) and the routing script's decisions.
var scscfChargingCounters = []struct {
	key, label string
	warn       bool
}{
	{"ims_charging.active_ro_sessions", "Charged calls now", false},
	{"ims_charging.initial_ccrs", "CCR-Initial sent", false},
	{"ims_charging.successful_initial_ccrs", "CCR-Initial granted", false},
	{"ims_charging.failed_initial_ccrs", "CCR-Initial failed", true},
	{"ims_charging.interim_ccrs", "CCR-Update sent", false},
	{"ims_charging.failed_interim_ccrs", "CCR-Update failed", true},
	{"ims_charging.final_ccrs", "CCR-Termination sent", false},
	{"ims_charging.ccr_timeouts", "CCR timeouts", true},
	{"ims_charging.ccr_avg_response_time", "Average CCA time (ms)", false},
	{"ims_charging.billed_secs", "Seconds charged", false},
	{"ims_charging.killed_calls", "Calls ended for lack of credit", false},
	{"ims_charging.ccfh_midcall_continued", "Calls continued uncharged mid-call", true},
	{"script.charging_exempt", "Exempt calls (emergency, short codes)", false},
	{"script.charging_uncharged", "Calls let through uncharged", true},
	{"script.charging_unreachable", "Charging system unreachable at setup", true},
	{"script.charging_late_offer", "Calls without an SDP offer", true},
	{"script.charging_unattributed", "Forwarded/conference legs with nobody to charge", true},
	{"script.charging_rejected", "Calls refused by the failure policy", true},
	{"script.charging_not_applicable", "Not credit-controlled (4011): uncharged", false},
	{"script.charging_refused_4012", "Refused: out of credit (4012)", false},
	{"script.charging_refused_4010", "Refused: end user service denied (4010)", false},
	{"script.charging_refused_5030", "Refused: user unknown (5030)", true},
	{"script.charging_refused_5031", "Refused: rating failed (5031)", true},
	{"script.charging_refused_other", "Refused: other result codes", true},
	{"script.charging_announced", "Out-of-credit announcements", false},
	{"script.charging_warned", "Out-of-credit warning tones", false},
}

// ChargingStatusAgent is what the charging status needs from the agent.
type ChargingStatusAgent interface {
	KamailioRPC(ctx context.Context, role, method string, params ...any) (json.RawMessage, error)
}

// ChargingState reads the live charging state of the deployed site.
func (p *Provisioner) ChargingState(ctx context.Context, ag ChargingStatusAgent) (*ChargingStatus, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return nil, err
	}
	live := st.Live()
	live.Normalize()
	if !st.Deployed {
		live.Charging.Enabled = false
	}
	return ReadChargingStatus(ctx, ag, live), nil
}

// ReadChargingStatus reads the charging state of s (the deployed site):
// the S-CSCF's charging peers and statistics, the SMSC's Ro client and,
// in CHF mode, easyims-chfgw.
func ReadChargingStatus(ctx context.Context, ag ChargingStatusAgent, s Site) *ChargingStatus {
	out := &ChargingStatus{CheckedAt: time.Now().UTC(), Deployed: s.Charging.Enabled, Mode: s.Charging.Mode, Problems: []string{},
		Calls: ChargingClientState{Peers: []ChargingPeerState{}, Counters: []ChargingCounter{}}}
	if !s.Charging.Enabled {
		out.Calls.Reason = "online charging is off in the deployed configuration"
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	problem := func(msg string) {
		mu.Lock()
		out.Problems = append(out.Problems, msg)
		mu.Unlock()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		readSCSCFCharging(ctx, ag, s, &out.Calls, problem)
	}()
	if s.ChargingSMS() {
		out.SMS = &ChargingClientState{Peers: []ChargingPeerState{}, Counters: []ChargingCounter{}}
		wg.Add(1)
		go func() {
			defer wg.Done()
			readSMSCharging(ctx, s, out.SMS, problem)
		}()
	}
	if s.CHFGateway() {
		out.Gateway = &ChargingGatewayState{Peers: []ChargingGatewayPeer{}, CHFs: []ChargingCHFRoot{}, Counters: []ChargingCounter{}}
		wg.Add(1)
		go func() {
			defer wg.Done()
			readGateway(ctx, s, out.Gateway, problem)
		}()
	}
	wg.Wait()
	sort.Strings(out.Problems)
	return out
}

func readSCSCFCharging(ctx context.Context, ag ChargingStatusAgent, s Site, c *ChargingClientState, problem func(string)) {
	byPeer := map[string]DiameterPeer{}
	raw, err := ag.KamailioRPC(ctx, "scscf", "cdp.list_peers")
	if err != nil {
		c.Reason = "the S-CSCF isn't answering: " + agentMessage(err)
		problem("Calls aren't charged: " + c.Reason)
		return
	}
	c.Available = true
	for _, pr := range ParseCDPPeers(raw, "S-CSCF") {
		byPeer[strings.ToLower(pr.Peer)] = pr
	}
	up := 0
	for _, want := range s.ChargingPeers() {
		ps := ChargingPeerState{Peer: want.Host, Address: want.IP, Port: want.Port, State: "not connected", Apps: []string{}}
		if pr, ok := byPeer[strings.ToLower(want.Host)]; ok {
			ps.State, ps.Up, ps.Apps = pr.State, pr.Up, pr.Apps
		}
		if ps.Up {
			up++
		}
		c.Peers = append(c.Peers, ps)
	}
	if up == 0 && len(c.Peers) > 0 {
		problem(chargingDownMessage(s, "the S-CSCF"))
	}
	stats := map[string]int64{}
	for _, group := range []string{"ims_charging:", "script:"} {
		if g, err := kamStatsRPC(ctx, ag, "scscf", group); err == nil {
			for k, v := range g {
				stats[k] = v
			}
		}
	}
	for _, sc := range scscfChargingCounters {
		v, ok := stats[sc.key]
		if !ok {
			continue
		}
		tone := ""
		if sc.warn && v > 0 {
			tone = "warn"
		}
		c.Counters = append(c.Counters, ChargingCounter{Key: sc.key, Label: sc.label, Value: v, Tone: tone})
	}
	if n := stats["script.charging_uncharged"]; n > 0 {
		problem(fmt.Sprintf("%s went through uncharged since the S-CSCF started (failure policy: continue, at most %s each)", count(n, "call"), count(int64(s.Charging.Failure.CapMinutes), "minute")))
	}
	if n := stats["ims_charging.ccfh_midcall_continued"]; n > 0 {
		problem(fmt.Sprintf("%s lost charging mid-call and went on uncharged", count(n, "call")))
	}
}

// chargingDownMessage says that no charging peer is connected, and what
// that does to calls or messages.
func chargingDownMessage(s Site, who string) string {
	what := "no charging peer is connected to " + who
	if s.CHFGateway() {
		what = who + " isn't connected to easyims-chfgw"
	}
	sms := who == "the SMSC"
	if s.Charging.Failure.Setup == ChargingReject {
		if sms {
			return "Charging is down: " + what + "; messages subscribers send are refused (failure policy: reject)"
		}
		return "Charging is down: " + what + "; new calls are refused (failure policy: reject)"
	}
	if sms {
		return "Charging is down: " + what + "; messages subscribers send are delivered uncharged (failure policy: continue)"
	}
	return "Charging is down: " + what + fmt.Sprintf("; new calls go through uncharged for at most %s each (failure policy: continue)", count(int64(s.Charging.Failure.CapMinutes), "minute"))
}

// count is "1 call", "2 calls".
func count(n int64, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// kamStatsRPC fetches a statistics group of a CSCF as numbers.
func kamStatsRPC(ctx context.Context, ag ChargingStatusAgent, role, group string) (map[string]int64, error) {
	raw, err := ag.KamailioRPC(ctx, role, "stats.fetch", group)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for k, v := range m {
		switch x := v.(type) {
		case string:
			n, _ := strconv.ParseInt(x, 10, 64)
			out[k] = n
		case float64:
			out[k] = int64(x)
		}
	}
	return out, nil
}

func readSMSCharging(ctx context.Context, s Site, c *ChargingClientState, problem func(string)) {
	st, err := sms.NewClient(s.SMSC.APIPort).RoStatus(ctx)
	if err != nil {
		c.Reason = err.Error()
		problem("SMS charging: " + err.Error())
		return
	}
	c.Available = true
	if !st.Enabled {
		c.Reason = "the SMSC's Ro client is off: deploy again"
		problem("SMS charging: " + c.Reason)
		return
	}
	up := 0
	for _, pr := range st.Peers {
		ps := ChargingPeerState{Peer: pr.Host, Address: pr.Address, Port: pr.Port, State: pr.State, Up: pr.State == "open",
			Apps: []string{}, Since: pr.ConnectedSince, LastError: pr.LastError, LastErrorAt: pr.LastErrorAt}
		if ps.Up {
			up++
			ps.Apps = append(ps.Apps, "Ro")
		}
		c.Peers = append(c.Peers, ps)
	}
	if up == 0 && len(c.Peers) > 0 {
		problem(chargingDownMessage(s, "the SMSC"))
	}
	warn := func(v uint64) string {
		if v > 0 {
			return "warn"
		}
		return ""
	}
	c.Counters = append(c.Counters,
		ChargingCounter{Key: "smsc.success", Label: "SMS charged", Value: int64(st.Counters.Success)},
		ChargingCounter{Key: "smsc.refused", Label: "SMS refused by the charging system", Value: int64(st.Counters.Refused)},
		ChargingCounter{Key: "smsc.failed", Label: "SMS refused: charging system unreachable", Value: int64(st.Counters.Failed), Tone: warn(st.Counters.Failed)},
		ChargingCounter{Key: "smsc.uncharged", Label: "SMS accepted uncharged", Value: int64(st.Counters.Uncharged), Tone: warn(st.Counters.Uncharged)},
	)
	if st.Counters.Uncharged > 0 {
		problem(fmt.Sprintf("%d SMS were accepted uncharged since the SMSC started (failure policy: continue)", st.Counters.Uncharged))
	}
}

// gatewayStatus is easyims-chfgw's GET /v1/status.
type gatewayStatus struct {
	Version  string     `json:"version"`
	Started  *time.Time `json:"started"`
	Diameter struct {
		Listen string `json:"listen"`
		Peers  []struct {
			OriginHost     string     `json:"origin_host"`
			Address        string     `json:"address"`
			ConnectedSince *time.Time `json:"connected_since"`
			LastWatchdog   *time.Time `json:"last_watchdog"`
		} `json:"peers"`
	} `json:"diameter"`
	CHF struct {
		APIRoots []struct {
			URI         string     `json:"uri"`
			Source      string     `json:"source"`
			Up          bool       `json:"up"`
			LastOK      *time.Time `json:"last_ok"`
			LastError   *string    `json:"last_error"`
			LastErrorAt *time.Time `json:"last_error_at"`
			LatencyMS   float64    `json:"latency_ms"`
		} `json:"api_roots"`
		NRF struct {
			Enabled       bool       `json:"enabled"`
			LastDiscovery *time.Time `json:"last_discovery"`
			LastError     *string    `json:"last_error"`
		} `json:"nrf"`
		OAuth2 struct {
			Enabled         bool       `json:"enabled"`
			TokenValidUntil *time.Time `json:"token_valid_until"`
			LastError       *string    `json:"last_error"`
		} `json:"oauth2"`
	} `json:"chf"`
	Sessions struct {
		Active          int        `json:"active"`
		Persistent      bool       `json:"persistent"`
		Restored        int        `json:"restored"`
		Released        int64      `json:"released"`
		LastSaveError   *string    `json:"last_save_error"`
		LastSaveErrorAt *time.Time `json:"last_save_error_at"`
	} `json:"sessions"`
	Counters struct {
		CCRInitial     uint64            `json:"ccr_initial"`
		CCRUpdate      uint64            `json:"ccr_update"`
		CCRTermination uint64            `json:"ccr_termination"`
		CCREvent       uint64            `json:"ccr_event"`
		Granted        uint64            `json:"granted"`
		Refused        map[string]uint64 `json:"refused"`
		Unreachable    uint64            `json:"unreachable"`
	} `json:"counters"`
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// GatewayStatusURL is easyims-chfgw's status endpoint (loopback).
func GatewayStatusURL(s Site) string {
	return fmt.Sprintf("http://127.0.0.1:%d/v1/status", s.Charging.CHF.StatusPort)
}

func readGateway(ctx context.Context, s Site, g *ChargingGatewayState, problem func(string)) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, GatewayStatusURL(s), nil)
	if err != nil {
		g.Reason = err.Error()
		return
	}
	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		g.Reason = "easyims-chfgw isn't answering"
		problem("Charging gateway: easyims-chfgw isn't answering; calls and SMS follow the failure policy")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		g.Reason = fmt.Sprintf("easyims-chfgw answered HTTP %d", resp.StatusCode)
		problem("Charging gateway: " + g.Reason)
		return
	}
	var st gatewayStatus
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&st); err != nil {
		g.Reason = "easyims-chfgw's status is unreadable: " + err.Error()
		return
	}
	g.Available, g.Version, g.Started, g.Listen, g.Sessions = true, st.Version, st.Started, st.Diameter.Listen, st.Sessions.Active
	g.SessionsSaved, g.SessionsRestored, g.SessionsReleased = st.Sessions.Persistent, st.Sessions.Restored, st.Sessions.Released
	g.SaveError = deref(st.Sessions.LastSaveError)
	if at := st.Sessions.LastSaveErrorAt; g.SaveError != "" && at != nil && time.Since(*at) < 15*time.Minute {
		problem("Charging gateway: a charging session could not be saved (a restart would lose it): " + g.SaveError)
	}
	for _, p := range st.Diameter.Peers {
		g.Peers = append(g.Peers, ChargingGatewayPeer{OriginHost: p.OriginHost, Address: p.Address, ConnectedSince: p.ConnectedSince, LastWatchdog: p.LastWatchdog})
	}
	up := 0
	for _, r := range st.CHF.APIRoots {
		g.CHFs = append(g.CHFs, ChargingCHFRoot{URI: r.URI, Source: r.Source, Up: r.Up, LastOK: r.LastOK, LastError: deref(r.LastError), LastErrorAt: r.LastErrorAt, LatencyMS: r.LatencyMS})
		if r.Up {
			up++
		}
	}
	g.NRFEnabled, g.NRFLastSearch, g.NRFError = st.CHF.NRF.Enabled, st.CHF.NRF.LastDiscovery, deref(st.CHF.NRF.LastError)
	g.OAuth2Enabled, g.TokenValidUntil, g.OAuth2Error = st.CHF.OAuth2.Enabled, st.CHF.OAuth2.TokenValidUntil, deref(st.CHF.OAuth2.LastError)
	switch {
	case len(g.CHFs) == 0 && g.NRFEnabled:
		problem("Charging gateway: the NRF has not named a CHF yet" + suffix(g.NRFError))
	case len(g.CHFs) > 0 && up == 0:
		problem("Charging gateway: no CHF is answering; calls and SMS follow the failure policy")
	}
	if g.OAuth2Error != "" {
		problem("Charging gateway: OAuth2 token: " + g.OAuth2Error)
	}
	var refused uint64
	codes := make([]string, 0, len(st.Counters.Refused))
	for k, v := range st.Counters.Refused {
		refused += v
		codes = append(codes, k)
	}
	sort.Strings(codes)
	warn := func(v uint64) string {
		if v > 0 {
			return "warn"
		}
		return ""
	}
	g.Counters = append(g.Counters,
		ChargingCounter{Key: "chfgw.ccr_initial", Label: "CCR-Initial", Value: int64(st.Counters.CCRInitial)},
		ChargingCounter{Key: "chfgw.ccr_update", Label: "CCR-Update", Value: int64(st.Counters.CCRUpdate)},
		ChargingCounter{Key: "chfgw.ccr_termination", Label: "CCR-Termination", Value: int64(st.Counters.CCRTermination)},
		ChargingCounter{Key: "chfgw.ccr_event", Label: "CCR-Event (SMS)", Value: int64(st.Counters.CCREvent)},
		ChargingCounter{Key: "chfgw.granted", Label: "Granted by the CHF", Value: int64(st.Counters.Granted)},
		ChargingCounter{Key: "chfgw.refused", Label: "Refused by the CHF", Value: int64(refused)},
		ChargingCounter{Key: "chfgw.unreachable", Label: "CHF unreachable (answered 3002/5012)", Value: int64(st.Counters.Unreachable), Tone: warn(st.Counters.Unreachable)},
	)
	for _, k := range codes {
		g.Counters = append(g.Counters, ChargingCounter{Key: "chfgw.refused." + k, Label: "Refused with " + k, Value: int64(st.Counters.Refused[k])})
	}
	peers := []string{}
	for _, p := range g.Peers {
		peers = append(peers, strings.ToLower(p.OriginHost))
	}
	if !slices.Contains(peers, "scscf."+strings.ToLower(s.Domain)) {
		problem("Charging gateway: the S-CSCF isn't connected to easyims-chfgw")
	}
}

func suffix(e string) string {
	if e == "" {
		return ""
	}
	return ": " + e
}

// ChargingProbeResult is what a charging peer answered to a test CER.
type ChargingProbeResult struct {
	Peer    string `json:"peer"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	// Source is the address the probe connected from: the one the
	// charging system must list as a client.
	Source string `json:"source"`
	// Connected: the TCP connection was made.
	Connected bool `json:"connected"`
	// ResultCode is the CEA's Result-Code (0: no CEA).
	ResultCode uint32 `json:"result_code"`
	ResultName string `json:"result_name"`
	// OriginHost, OriginRealm and Product are what the peer announced.
	OriginHost  string `json:"origin_host"`
	OriginRealm string `json:"origin_realm"`
	Product     string `json:"product"`
	// Ro: the peer announced Diameter credit control (application 4).
	Ro bool `json:"ro"`
	// OK: the peer accepted the probe and announced Ro.
	OK bool `json:"ok"`
	// Message explains the outcome and what to do.
	Message   string `json:"message"`
	LatencyMS int64  `json:"latency_ms"`
}

// probeIdentity is the Origin-Host of a probe: not the S-CSCF's, so the
// probe can't replace the S-CSCF's connection to the peer (RFC 6733
// election).
func probeIdentity(s Site) string { return "probe." + s.Domain }

// ProbeCharging sends a CER to each charging peer of s (OCS mode) from the
// address the S-CSCF and the SMSC use, and reports the CEA. It changes
// nothing: the connection closes after the CEA.
func ProbeCharging(ctx context.Context, s Site) []ChargingProbeResult {
	s.Normalize()
	var out []ChargingProbeResult
	if s.Charging.Mode != ChargingModeOCS {
		return []ChargingProbeResult{}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range s.ChargingPeers() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := probeOne(ctx, s, p)
			mu.Lock()
			out = append(out, r)
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Peer < out[j].Peer })
	return out
}

func probeOne(ctx context.Context, s Site, p ChargingPeer) ChargingProbeResult {
	r := ChargingProbeResult{Peer: p.Host, Address: p.IP, Port: p.Port}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	d := net.Dialer{}
	if src := s.ChargingSourceIP(); src != "" {
		if a, err := netip.ParseAddr(src); err == nil {
			d.LocalAddr = &net.TCPAddr{IP: a.AsSlice()}
		}
	}
	addr := p.IP
	if addr == "" {
		addr = p.Host
	}
	start := time.Now()
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(addr, strconv.Itoa(p.Port)))
	if err != nil {
		r.Message = "No TCP connection: " + err.Error() + ". Check the address and port, and that a firewall lets this host reach the charging system."
		return r
	}
	defer conn.Close()
	r.Connected = true
	if la, ok := conn.LocalAddr().(*net.TCPAddr); ok {
		r.Source = la.IP.String()
	}
	id := diameter.Identity{OriginHost: probeIdentity(s), OriginRealm: s.Domain, VendorID: 0, ProductName: "EasyIMS charging probe",
		AuthAppIDs: []uint32{diameter.AppCreditControl}}
	_, info, err := diameter.ExchangeCapabilities(ctx, conn, id, 1<<20)
	r.LatencyMS = time.Since(start).Milliseconds()
	r.OriginHost, r.OriginRealm, r.Product = info.OriginHost, info.OriginRealm, info.ProductName
	r.Ro = info.Supports(diameter.AppCreditControl)
	var ce *diameter.CapabilitiesError
	switch {
	case errors.As(err, &ce):
		r.ResultCode, r.ResultName = ce.ResultCode, diameter.ResultName(ce.ResultCode)
		r.Message = refusalAdvice(ce.ResultCode, r.Source)
		if ce.ErrorMessage != "" {
			r.Message += " (the peer said: " + ce.ErrorMessage + ")"
		}
		return r
	case err != nil:
		r.Message = "The peer took the connection but sent no CEA: " + err.Error() + ". It may be a different service on that port, or drop unknown clients silently: add " + r.Source + " to its client table."
		return r
	}
	r.ResultCode, r.ResultName = diameter.ResultSuccess, diameter.ResultName(diameter.ResultSuccess)
	switch {
	case !r.Ro:
		r.Message = "The peer accepted the connection but doesn't announce Diameter credit control (application 4): it isn't an OCS, or Ro is off in it."
	case !strings.EqualFold(r.OriginHost, p.Host):
		r.OK = true
		r.Message = "Accepted, with Ro. The peer calls itself " + r.OriginHost + ", not " + p.Host + ": set the charging peer's Diameter identity to " + r.OriginHost + ", or the S-CSCF will refuse its CEA."
	case !strings.EqualFold(r.OriginRealm, s.ChargingRealm()):
		r.OK = true
		r.Message = "Accepted, with Ro. The peer's realm is " + r.OriginRealm + ", not " + s.ChargingRealm() + ": set the OCS realm to " + r.OriginRealm + " so CCRs are routed to it."
	default:
		r.OK = true
		r.Message = "Accepted, with Ro: the S-CSCF and the SMSC can connect from " + r.Source + "."
	}
	return r
}

// refusalAdvice explains a CEA refusal.
func refusalAdvice(code uint32, src string) string {
	switch code {
	case diameter.ResultUnknownPeer:
		return "Refused: the charging system doesn't know this host. Add " + src + " to its client table (SigScale: Clients → add, protocol Diameter)."
	case diameter.ResultNoCommonApplication:
		return "Refused: no common application. The peer doesn't offer Diameter credit control (application 4)."
	}
	return "Refused with " + strconv.FormatUint(uint64(code), 10) + " (" + diameter.ResultName(code) + ")."
}
