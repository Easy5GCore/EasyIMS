package agent

// FRR, the network transaction's third backend (ADR-0023): checks of a
// staged frr.conf, the allow-listed read-only queries, applying, re-checking
// and rolling back FRR inside a network change, and the recovery switch.
//
// frr.conf holds the BGP passwords and OSPF keys in clear (FRR needs them):
// it is 0640 root:frr, and every byte of it that leaves the agent goes
// through redactFRR first. frr-reload.py runs with --stdout and log level
// warning so it never writes the lines it applies to its own log file. For
// the same reason the agent never runs "systemctl reload frr": frrinit.sh
// calls frr-reload.py without --stdout, which logs every applied line (and
// the secrets in them) to /var/log/frr/frr-reload.log. A change to the set
// of daemons restarts FRR instead. Don't swap that restart for "systemctl
// reload frr" to spare the adjacencies either: frrinit.sh reload replaces
// watchfrr, the process systemd tracks as the unit's main PID, and on
// Ubuntu 26.04 (FRR 10.5) systemd then puts the unit in stop-sigterm and
// SIGKILLs every daemon when the stop times out two minutes later (seen
// in the lab). A restart drops OSPF and BGP for about 15 seconds.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

const (
	frrConf        = "/etc/frr/frr.conf"
	frrDaemons     = "/etc/frr/daemons"
	frrExporter    = "/etc/default/prometheus-frr-exporter"
	frrPromTargets = "/etc/prometheus/easyims-frr-targets.json"
	frrReloadPy    = "/usr/lib/frr/frr-reload.py"
	vtyshBin       = "/usr/bin/vtysh"
	frrUnit        = "frr.service"
	frrExpUnit     = "prometheus-frr-exporter.service"
)

// frrManagedPath marks FRR as managed by EasyIMS; it holds the hash of the
// frr.conf last applied (the drift baseline).
func frrManagedPath() string { return filepath.Join(netStateDir, "frr-managed") }

func confHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
func frrOrigDir() string { return filepath.Join(netStateDir, "frr-orig") }

// frrFiles are the files a routing change writes, in snapshot order.
var frrFiles = []string{frrConf, frrDaemons, frrExporter, frrPromTargets}

func frrInstalled() bool {
	_, e1 := os.Stat(vtyshBin)
	_, e2 := os.Stat(frrReloadPy)
	return e1 == nil && e2 == nil
}

// ----- redaction -----

var (
	reFRRNbrPw     = regexp.MustCompile(`^(\s*(?:no\s+)?neighbor\s+(\S+)\s+password\s+)\S+`)
	reFRRKeyChain  = regexp.MustCompile(`^\s*(?:no\s+)?key chain\s+(\S+)`)
	reFRRKeyString = regexp.MustCompile(`^(\s*(?:no\s+)?key-string\s+)\S+`)
	reFRRMD5Key    = regexp.MustCompile(`^(\s*(?:no\s+)?ip ospf message-digest-key\s+\d+\s+md5\s+)\S+`)
	reFRRAuthKey   = regexp.MustCompile(`^(\s*(?:no\s+)?ip ospf authentication-key\s+)\S+`)
	reFRRIface     = regexp.MustCompile(`^\s*interface\s+(\S+)`)
	// Anything left: a secret keyword followed by a value, anywhere (also
	// inside frr-reload.py's quoted log output).
	reFRRAnySecret = regexp.MustCompile(`(password|key-string|message-digest-key \d+ md5|authentication-key)(\s+)([^\s\\'"«]+)`)
)

// redactFRR replaces every secret in FRR configuration text with the
// placeholder the renderer uses for it, so a redacted live file compares
// equal to a render; secrets EasyIMS doesn't know become «secret:redacted».
func redactFRR(s string) string {
	lines := strings.Split(s, "\n")
	iface, chain := "", ""
	for i, l := range lines {
		if mm := reFRRIface.FindStringSubmatch(l); mm != nil {
			iface = mm[1]
		}
		if mm := reFRRKeyChain.FindStringSubmatch(l); mm != nil {
			chain = mm[1]
		}
		switch {
		case reFRRNbrPw.MatchString(l):
			mm := reFRRNbrPw.FindStringSubmatch(l)
			l = mm[1] + "«secret:" + agentapi.RoutingSecretName("bgp", mm[2]) + "»"
		case reFRRKeyString.MatchString(l):
			name := "redacted"
			if strings.HasPrefix(chain, "EASYIMS-OSPF-") {
				name = agentapi.RoutingSecretName("ospf", strings.TrimPrefix(chain, "EASYIMS-OSPF-"))
			}
			l = reFRRKeyString.FindStringSubmatch(l)[1] + "«secret:" + name + "»"
		case reFRRMD5Key.MatchString(l):
			name := "redacted"
			if iface != "" {
				name = agentapi.RoutingSecretName("ospf", iface)
			}
			l = reFRRMD5Key.FindStringSubmatch(l)[1] + "«secret:" + name + "»"
		case reFRRAuthKey.MatchString(l):
			l = reFRRAuthKey.FindStringSubmatch(l)[1] + "«secret:redacted»"
		}
		lines[i] = reFRRAnySecret.ReplaceAllString(l, "$1$2«secret:redacted»")
	}
	return strings.Join(lines, "\n")
}

// ----- state -----

func unitState(ctx context.Context, unit string) (enabled, active bool) {
	_, e1 := run(ctx, "systemctl", "is-enabled", "--quiet", unit)
	_, e2 := run(ctx, "systemctl", "is-active", "--quiet", unit)
	return e1 == nil, e2 == nil
}

func daemonsOn(content string) []string {
	out := []string{"watchfrr", "zebra", "mgmtd", "staticd"}
	for _, l := range strings.Split(content, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if ok && strings.HasSuffix(k, "d") && !strings.Contains(k, "_") && v == "yes" {
			out = append(out, k)
		}
	}
	return out
}

func frrState(ctx context.Context) agentapi.NetRoutingState {
	st := agentapi.NetRoutingState{Installed: frrInstalled(), Daemons: []string{}}
	if !st.Installed {
		return st
	}
	st.Enabled, st.Active = unitState(ctx, frrUnit)
	_, st.ExporterActive = unitState(ctx, frrExpUnit)
	_, err := os.Stat(frrManagedPath())
	st.Managed = err == nil
	if b, err := os.ReadFile(frrConf); err == nil {
		st.FRRConf = redactFRR(string(b))
		if st.Managed {
			mark, _ := os.ReadFile(frrManagedPath())
			st.FileChanged = strings.TrimSpace(string(mark)) != confHash(string(b))
		}
	}
	if b, err := os.ReadFile(frrDaemons); err == nil {
		st.DaemonsConf = string(b)
		if st.Active {
			st.Daemons = daemonsOn(string(b))
		}
	}
	if b, err := os.ReadFile(frrExporter); err == nil {
		st.Exporter = string(b)
	}
	return st
}

// ----- check -----

var vtyshLineRe = regexp.MustCompile(`line (\d+): (.*)`)

func stageFile(content string) (string, func(), error) {
	dir := filepath.Join(netStateDir, "stage")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp(dir, "frr-*.conf")
	if err != nil {
		return "", nil, err
	}
	name := f.Name()
	cleanup := func() { _ = os.Remove(name) }
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		cleanup()
		return "", nil, err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		cleanup()
		return "", nil, err
	}
	f.Close()
	return name, cleanup, nil
}

func frrCheck(ctx context.Context, conf string) (*agentapi.RoutingCheckResponse, error) {
	out := &agentapi.RoutingCheckResponse{Issues: []agentapi.RoutingIssue{}, Delta: agentapi.RoutingDelta{Add: []string{}, Delete: []string{}}}
	if !frrInstalled() {
		return out, nil
	}
	if len(conf) > 1<<20 || strings.ContainsRune(conf, 0) {
		return nil, badReq{errors.New("the FRR configuration is not acceptable")}
	}
	path, cleanup, err := stageFile(conf)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	out.Checked = true
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	text, err := run(cctx, vtyshBin, "-C", "-f", path)
	out.SyntaxOK = err == nil
	out.Output = redactFRR(strings.TrimSpace(text))
	for _, l := range strings.Split(text, "\n") {
		if mm := vtyshLineRe.FindStringSubmatch(l); mm != nil {
			n, _ := strconv.Atoi(mm[1])
			out.Issues = append(out.Issues, agentapi.RoutingIssue{Line: n, Text: redactFRR(strings.TrimSpace(mm[2]))})
		}
	}
	if !out.SyntaxOK && len(out.Issues) == 0 {
		out.Issues = append(out.Issues, agentapi.RoutingIssue{Text: redactFRR(strings.TrimSpace(text))})
	}
	if _, active := unitState(ctx, frrUnit); active && out.SyntaxOK {
		raw, err := run(cctx, frrReloadPy, "--test", "--stdout", path)
		if err == nil {
			out.Delta.Computed = true
			out.Delta.Raw = redactFRR(raw)
			out.Delta.Add, out.Delta.Delete = agentapi.ParseFRRReload(out.Delta.Raw)
		} else {
			out.Delta.Raw = redactFRR(raw)
		}
	}
	return out, nil
}

func (s *Server) handleRoutingCheck(w http.ResponseWriter, r *http.Request) {
	var req agentapi.RoutingCheckRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	out, err := frrCheck(r.Context(), req.FRRConf)
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "routing_check", err)
			return
		}
		writeErr(w, http.StatusInternalServerError, "routing_check", err)
		return
	}
	writeJSON(w, out)
}

// ----- queries -----

// routingQuery builds a vtysh command from validated arguments; nothing
// the API sends is ever passed through as text.
type routingQuery struct {
	args  []string // kinds: "addr", "addr4", "view", "dir"
	build func(a []string) []string
	text  bool // plain text (redacted), not JSON
}

func famOf(a string) string {
	if strings.Contains(a, ":") {
		return "ipv6"
	}
	return "ipv4"
}

var routingQueries = map[string]routingQuery{
	"bgp_summary":   {build: func([]string) []string { return []string{"show bgp vrf default summary json"} }},
	"bgp_neighbors": {build: func([]string) []string { return []string{"show bgp neighbors json"} }},
	"bgp_neighbor":  {args: []string{"addr"}, build: func(a []string) []string { return []string{"show bgp neighbors " + a[0] + " json"} }},
	"bgp_routes": {args: []string{"addr", "view"}, build: func(a []string) []string {
		return []string{fmt.Sprintf("show bgp %s unicast neighbors %s %s json", famOf(a[0]), a[0], a[1])}
	}},
	"bgp_prefix_counts": {args: []string{"addr"}, build: func(a []string) []string {
		return []string{fmt.Sprintf("show bgp %s unicast neighbors %s prefix-counts json", famOf(a[0]), a[0])}
	}},
	"ospf_neighbors":  {build: func([]string) []string { return []string{"show ip ospf neighbor json"} }},
	"ospf6_neighbors": {build: func([]string) []string { return []string{"show ipv6 ospf6 neighbor json"} }},
	"ospf_routes":     {build: func([]string) []string { return []string{"show ip ospf route json"} }},
	"ospf_interfaces": {build: func([]string) []string { return []string{"show ip ospf interface json"} }},
	"rib":             {build: func([]string) []string { return []string{"show ip route json"} }},
	"rib6":            {build: func([]string) []string { return []string{"show ipv6 route json"} }},
	"bfd_peers":       {build: func([]string) []string { return []string{"show bfd peers json"} }},
	"running_config":  {text: true, build: func([]string) []string { return []string{"show running-config"} }},
	"clear_soft":      {args: []string{"addr", "dir"}, text: true, build: func(a []string) []string { return []string{"clear bgp " + a[0] + " soft " + a[1]} }},
}

func validQueryArg(kind, v string) bool {
	switch kind {
	case "addr":
		a, err := netip.ParseAddr(v)
		return err == nil && a.String() == v && !a.Is4In6() && a.Zone() == ""
	case "view":
		return v == "advertised-routes" || v == "received-routes" || v == "routes"
	case "dir":
		return v == "in" || v == "out"
	}
	return false
}

func frrQuery(ctx context.Context, req agentapi.RoutingQueryRequest) (*agentapi.RoutingQueryResponse, error) {
	if !frrInstalled() {
		return nil, badReq{errors.New("FRR is not installed")}
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if req.Query == "running_delta" {
		if len(req.Args) != 0 {
			return nil, badReq{errors.New("running_delta takes no arguments")}
		}
		raw, err := run(cctx, frrReloadPy, "--test", "--stdout", frrConf)
		if err != nil {
			return nil, fmt.Errorf("frr-reload.py --test: %s", redactFRR(err.Error()))
		}
		return &agentapi.RoutingQueryResponse{Text: redactFRR(raw)}, nil
	}
	q, ok := routingQueries[req.Query]
	if !ok {
		return nil, badReq{fmt.Errorf("query %q is not allowed", req.Query)}
	}
	if len(req.Args) != len(q.args) {
		return nil, badReq{fmt.Errorf("query %s takes %d arguments", req.Query, len(q.args))}
	}
	for i, k := range q.args {
		if !validQueryArg(k, req.Args[i]) {
			return nil, badReq{fmt.Errorf("argument %q is not valid for %s", req.Args[i], req.Query)}
		}
	}
	if _, active := unitState(ctx, frrUnit); !active {
		return nil, badReq{errors.New("FRR is not running")}
	}
	var argv []string
	for _, c := range q.build(req.Args) {
		argv = append(argv, "-c", c)
	}
	out, err := run(cctx, vtyshBin, argv...)
	if err != nil {
		return nil, fmt.Errorf("vtysh: %s", redactFRR(err.Error()))
	}
	if q.text {
		return &agentapi.RoutingQueryResponse{Text: redactFRR(out)}, nil
	}
	out = strings.TrimSpace(out)
	if out == "" {
		out = "{}"
	}
	if !json.Valid([]byte(out)) {
		return nil, fmt.Errorf("vtysh returned something other than JSON for %s", req.Query)
	}
	return &agentapi.RoutingQueryResponse{JSON: json.RawMessage(out)}, nil
}

func (s *Server) handleRoutingQuery(w http.ResponseWriter, r *http.Request) {
	var req agentapi.RoutingQueryRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	out, err := frrQuery(r.Context(), req)
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "routing_query", err)
			return
		}
		writeErr(w, http.StatusBadGateway, "routing_query", err)
		return
	}
	if req.Query == "clear_soft" {
		s.log.Info("BGP soft refresh", "neighbor", req.Args[0], "direction", req.Args[1])
	}
	writeJSON(w, out)
}

// ----- apply inside a network transaction -----

// checkRouting checks a routing request before anything is touched: sizes,
// and that FRR accepts the file.
func checkRouting(ctx context.Context, r *agentapi.NetRouting) error {
	for _, c := range []string{r.FRRConf, r.Daemons, r.Exporter, r.PromTargets} {
		if len(c) > 1<<20 || strings.ContainsRune(c, 0) {
			return badReq{errors.New("the routing configuration is not acceptable")}
		}
	}
	if !r.Enabled {
		return nil
	}
	if !json.Valid([]byte(r.PromTargets)) {
		return badReq{errors.New("the Prometheus targets file is not JSON")}
	}
	if strings.Contains(r.FRRConf, "«secret:") {
		return badReq{errors.New("the FRR configuration still holds a secret placeholder")}
	}
	if !frrInstalled() {
		return badReq{errors.New("FRR is not installed (frr and frr-pythontools); the installer adds them")}
	}
	res, err := frrCheck(ctx, r.FRRConf)
	if err != nil {
		return err
	}
	if !res.SyntaxOK {
		var msgs []string
		for _, i := range res.Issues {
			msgs = append(msgs, fmt.Sprintf("line %d: %s", i.Line, i.Text))
		}
		return badReq{fmt.Errorf("FRR rejected the configuration: %s", strings.Join(msgs, "; "))}
	}
	return nil
}

// frrSnapshot is FRR's state before a change; the files' contents are in
// the transaction's before-frr directory (0600; deleted when the change is
// kept or reverted, because frr.conf carries secrets).
type frrSnapshot struct {
	Existed         map[string]bool `json:"existed"`
	Enabled         bool            `json:"enabled"`
	Active          bool            `json:"active"`
	ExporterEnabled bool            `json:"exporter_enabled"`
	ExporterActive  bool            `json:"exporter_active"`
	Managed         bool            `json:"managed"`
	ManagedMark     string          `json:"managed_mark"`
}

func frrBeforeDir(id string) string { return filepath.Join(txPath(id), "before-frr") }

func snapshotFRR(ctx context.Context, id string) (frrSnapshot, error) {
	s := frrSnapshot{Existed: map[string]bool{}}
	s.Enabled, s.Active = unitState(ctx, frrUnit)
	s.ExporterEnabled, s.ExporterActive = unitState(ctx, frrExpUnit)
	if b, err := os.ReadFile(frrManagedPath()); err == nil {
		s.Managed, s.ManagedMark = true, string(b)
	}
	dir := frrBeforeDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return s, err
	}
	for _, f := range frrFiles {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		s.Existed[f] = true
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(f)), b, 0o600); err != nil {
			return s, err
		}
	}
	return s, nil
}

// saveOriginals keeps the files that were there before EasyIMS first
// managed FRR, so turning routing off puts them back.
func saveOriginals() error {
	if _, err := os.Stat(frrManagedPath()); err == nil {
		return nil
	}
	if err := os.MkdirAll(frrOrigDir(), 0o700); err != nil {
		return err
	}
	for _, f := range []string{frrConf, frrDaemons, frrExporter} {
		dst := filepath.Join(frrOrigDir(), filepath.Base(f))
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if b, err := os.ReadFile(f); err == nil {
			if err := os.WriteFile(dst, b, 0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

func frrGroup() int {
	if g, err := user.LookupGroup("frr"); err == nil {
		if id, err := strconv.Atoi(g.Gid); err == nil {
			return id
		}
	}
	return -1
}

// writeFRRFile writes one FRR file; frr.conf and daemons are 0640 root:frr.
func writeFRRFile(path, content string) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && string(old) == content {
		return false, nil
	}
	mode := os.FileMode(0o644)
	if path == frrConf || path == frrDaemons {
		mode = 0o640
	}
	if err := atomicWrite(path, []byte(content), mode); err != nil {
		return false, err
	}
	if mode == 0o640 {
		if g := frrGroup(); g >= 0 {
			_ = os.Chown(path, 0, g)
		}
	}
	return true, nil
}

func frrReload(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// An interface whose stanza leaves frr.conf (a withdrawn service
	// address, a removed transit, or the rollback of either) would be
	// deleted with "no interface X", which FRR refuses while the interface
	// exists, failing the whole reload. Reload first with an empty stanza
	// for it, which makes frr-reload.py remove its lines one by one; an
	// empty stanza leaves nothing in the running configuration, so the
	// second reload, from frr.conf itself, has nothing left to do for it.
	if running, err := run(cctx, vtyshBin, "-c", "show running-config"); err == nil {
		if file, err := os.ReadFile(frrConf); err == nil {
			if gone := droppedInterfaces(running, string(file)); len(gone) > 0 {
				body := string(file)
				for _, n := range gone {
					body += "interface " + n + "\nexit\n!\n"
				}
				out, err := frrReloadStage(cctx, body)
				if err != nil {
					return fmt.Errorf("frr-reload.py --reload (interfaces %s line by line) failed: %s", strings.Join(gone, ", "), redactFRR(strings.TrimSpace(out)))
				}
			}
		}
	}
	out, err := run(cctx, frrReloadPy, "--reload", "--stdout", "--log-level", "warning", frrConf)
	if err != nil {
		return fmt.Errorf("frr-reload.py --reload failed: %s", redactFRR(strings.TrimSpace(out)))
	}
	return nil
}

// frrReloadStage reloads FRR from a configuration that isn't frr.conf.
// frr-reload.py runs "write" after reloading any file other than
// <confdir>/frr.conf, which would overwrite frr.conf with the running
// configuration and leave a frr.conf.sav copy; so the stage file is
// frr.conf in a private directory given as the confdir (with a copy of
// vtysh.conf, which frr-reload.py and vtysh read from there).
func frrReloadStage(ctx context.Context, body string) (string, error) {
	dir := filepath.Join(netStateDir, "frr-reload-stage")
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if v, err := os.ReadFile(filepath.Join(filepath.Dir(frrConf), "vtysh.conf")); err == nil {
		if err := os.WriteFile(filepath.Join(dir, "vtysh.conf"), v, 0o600); err != nil {
			return "", err
		}
	}
	stage := filepath.Join(dir, "frr.conf")
	if err := os.WriteFile(stage, []byte(body), 0o600); err != nil {
		return "", err
	}
	return run(ctx, frrReloadPy, "--reload", "--stdout", "--log-level", "warning", "--confdir", dir, stage)
}

// droppedInterfaces lists the interfaces the running configuration has a
// stanza for and the new frr.conf doesn't.
func droppedInterfaces(running, file string) []string {
	stanzas := func(conf string) []string {
		var out []string
		for _, l := range strings.Split(conf, "\n") {
			if f := strings.Fields(l); len(f) >= 2 && f[0] == "interface" && !strings.HasPrefix(l, " ") && !slices.Contains(out, f[1]) {
				out = append(out, f[1])
			}
		}
		return out
	}
	want := stanzas(file)
	var gone []string
	for _, n := range stanzas(running) {
		if !slices.Contains(want, n) {
			gone = append(gone, n)
		}
	}
	return gone
}

// residual runs frr-reload.py --test against frr.conf and returns the lines
// it would still change, without those from the Advanced snippet.
func residual(ctx context.Context, advanced []string) ([]string, []string, error) {
	raw, err := run(ctx, frrReloadPy, "--test", "--stdout", frrConf)
	if err != nil {
		return nil, nil, fmt.Errorf("frr-reload.py --test: %s", redactFRR(strings.TrimSpace(raw)))
	}
	add, del := agentapi.ParseFRRReload(raw)
	var own, adv []string
	for _, l := range append(add, del...) {
		parts := strings.Split(l, agentapi.FRRDeltaSep)
		leaf := strings.TrimPrefix(parts[len(parts)-1], "no ")
		if slices.Contains(advanced, leaf) || slices.Contains(advanced, parts[0]) {
			adv = append(adv, redactFRR(l))
		} else {
			own = append(own, redactFRR(l))
		}
	}
	return own, adv, nil
}

// applyRouting writes the FRR files and brings FRR to them. It returns what
// it did and any residual from the Advanced snippet.
func applyRouting(ctx context.Context, r *agentapi.NetRouting) (string, []string, error) {
	if !frrInstalled() {
		if !r.Enabled {
			return "", nil, nil
		}
		return "", nil, errors.New("FRR is not installed (frr and frr-pythontools); the installer adds them")
	}
	if !r.Enabled {
		return "stopped", nil, disableFRR(ctx)
	}
	if err := saveOriginals(); err != nil {
		return "", nil, err
	}
	confChanged, err := writeFRRFile(frrConf, r.FRRConf)
	if err != nil {
		return "", nil, err
	}
	daemonsChanged, err := writeFRRFile(frrDaemons, r.Daemons)
	if err != nil {
		return "", nil, err
	}
	expChanged, err := writeFRRFile(frrExporter, r.Exporter)
	if err != nil {
		return "", nil, err
	}
	if _, err := writeFRRFile(frrPromTargets, r.PromTargets); err != nil {
		return "", nil, err
	}
	if err := atomicWrite(frrManagedPath(), []byte(confHash(r.FRRConf)+"\n"), 0o600); err != nil {
		return "", nil, err
	}
	action := ""
	enabled, active := unitState(ctx, frrUnit)
	switch {
	case !active:
		_, _ = run(ctx, "systemctl", "reset-failed", frrUnit)
		if _, err := run(ctx, "systemctl", "enable", "--now", frrUnit); err != nil {
			return "", nil, err
		}
		action = "started"
	case daemonsChanged:
		// A protocol was turned on or off: FRR restarts with the new
		// daemons (see the note at the top on why not reload).
		if _, err := run(ctx, "systemctl", "restart", frrUnit); err != nil {
			return "", nil, err
		}
		action = "restarted"
	default:
		// Reload even when frr.conf is unchanged: FRR's running
		// configuration may have drifted from it (a vtysh change), and
		// re-applying EasyIMS's configuration must put it back. With no
		// difference, frr-reload.py changes nothing (found live, L14).
		if err := frrReload(ctx); err != nil {
			return "", nil, err
		}
		action = "reloaded"
		if !confChanged {
			action = "reloaded (frr.conf unchanged)"
		}
	}
	if !enabled && active {
		if _, err := run(ctx, "systemctl", "enable", frrUnit); err != nil {
			return "", nil, err
		}
	}
	// The exporter (loopback only).
	if _, err := os.Stat("/usr/bin/prometheus-frr-exporter"); err == nil {
		_, expActive := unitState(ctx, frrExpUnit)
		switch {
		case !expActive:
			_, _ = run(ctx, "systemctl", "enable", "--now", frrExpUnit)
		case expChanged:
			_, _ = run(ctx, "systemctl", "restart", frrExpUnit)
		}
	}
	// Re-check: FRR must now run exactly the rendered file.
	var own, adv []string
	deadline := time.Now().Add(20 * time.Second)
	for {
		own, adv, err = residual(ctx, r.Advanced)
		if err == nil && len(own) == 0 {
			break
		}
		if time.Now().After(deadline) {
			if err != nil {
				return action, nil, fmt.Errorf("FRR did not take the configuration: %w", err)
			}
			return action, nil, fmt.Errorf("FRR still differs from the rendered configuration after the apply (a renderer bug; nothing is kept): %s", strings.Join(own, "; "))
		}
		time.Sleep(time.Second)
	}
	return action, adv, nil
}

// disableFRR stops FRR and its exporter and puts the original files back.
func disableFRR(ctx context.Context) error {
	if _, err := run(ctx, "systemctl", "disable", "--now", frrUnit); err != nil {
		return err
	}
	_, _ = run(ctx, "systemctl", "disable", "--now", frrExpUnit)
	for _, f := range []string{frrConf, frrDaemons, frrExporter} {
		if b, err := os.ReadFile(filepath.Join(frrOrigDir(), filepath.Base(f))); err == nil {
			mode := os.FileMode(0o644)
			if f != frrExporter {
				mode = 0o640
			}
			if err := atomicWrite(f, b, mode); err != nil {
				return err
			}
		}
	}
	if _, err := os.Stat(filepath.Dir(frrPromTargets)); err == nil {
		if err := atomicWrite(frrPromTargets, []byte("[]\n"), 0o644); err != nil {
			return err
		}
	}
	if err := os.Remove(frrManagedPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// restoreFRRFiles puts the snapshot's FRR files back (files only: the boot
// guard runs it before frr.service starts).
func restoreFRRFiles(id string, s frrSnapshot) error {
	dir := frrBeforeDir(id)
	for _, f := range frrFiles {
		if s.Existed[f] {
			b, err := os.ReadFile(filepath.Join(dir, filepath.Base(f)))
			if err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if f == frrConf || f == frrDaemons {
				mode = 0o640
			}
			if err := atomicWrite(f, b, mode); err != nil {
				return err
			}
			if mode == 0o640 {
				if g := frrGroup(); g >= 0 {
					_ = os.Chown(f, 0, g)
				}
			}
		} else if f != frrConf && f != frrDaemons {
			if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	if s.Managed {
		_ = atomicWrite(frrManagedPath(), []byte(s.ManagedMark), 0o600)
	} else {
		_ = os.Remove(frrManagedPath())
	}
	return nil
}

// rollbackFRR restores the snapshot's FRR files and brings FRR back to them.
func rollbackFRR(ctx context.Context, id string, s frrSnapshot) error {
	cur, _ := os.ReadFile(frrDaemons)
	before, _ := os.ReadFile(filepath.Join(frrBeforeDir(id), filepath.Base(frrDaemons)))
	if err := restoreFRRFiles(id, s); err != nil {
		return err
	}
	_, active := unitState(ctx, frrUnit)
	var err error
	switch {
	case s.Active && active && string(cur) != string(before):
		_, err = run(ctx, "systemctl", "restart", frrUnit)
	case s.Active && active:
		err = frrReload(ctx)
	case s.Active:
		_, _ = run(ctx, "systemctl", "reset-failed", frrUnit)
		_, err = run(ctx, "systemctl", "start", frrUnit)
	case active:
		_, err = run(ctx, "systemctl", "stop", frrUnit)
	}
	if s.Enabled {
		_, _ = run(ctx, "systemctl", "enable", frrUnit)
	} else {
		_, _ = run(ctx, "systemctl", "disable", frrUnit)
	}
	_, expActive := unitState(ctx, frrExpUnit)
	switch {
	case s.ExporterActive:
		_, _ = run(ctx, "systemctl", "restart", frrExpUnit)
	case expActive:
		_, _ = run(ctx, "systemctl", "stop", frrExpUnit)
	}
	if s.ExporterEnabled {
		_, _ = run(ctx, "systemctl", "enable", frrExpUnit)
	} else {
		_, _ = run(ctx, "systemctl", "disable", frrExpUnit)
	}
	return err
}

// frrErrors are FRR's warnings since the change started.
func frrErrors(ctx context.Context, since time.Time) []string {
	out, err := run(ctx, "journalctl", "-u", frrUnit, "--since", "@"+fmt.Sprint(since.Unix()), "-p", "warning", "-o", "cat", "--no-pager", "-n", "30")
	if err != nil {
		return nil
	}
	return frrErrorLines(out)
}

// frrErrorLines keeps the warnings worth showing. zebra tells staticd
// (at warning level) that a static route lost to a better one: that is
// what a floating fallback is for, not an error.
func frrErrorLines(out string) []string {
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l = strings.TrimSpace(l); l == "" || l == "-- No entries --" || strings.Contains(l, "over-ridden by better route") {
			continue
		}
		lines = append(lines, "frr: "+redactFRR(l))
	}
	return lines
}

// ----- recovery -----

// stripRoutingRules removes the marked routing block from a ruleset.
func stripRoutingRules(rules string) (string, bool) {
	var out []string
	in, found := false, false
	for _, l := range strings.Split(rules, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case t == agentapi.RoutingFirewallBegin:
			in, found = true, true
			continue
		case t == agentapi.RoutingFirewallEnd:
			in = false
			continue
		case in:
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n"), found
}

func (s *Server) handleRoutingDisable(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	unlock, err := netLock()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "routing_disable", err)
		return
	}
	defer unlock()
	if id := pendingID(); id != "" {
		writeErr(w, http.StatusConflict, "routing_disable", fmt.Errorf("network change %s is waiting for confirmation; revert it first (it also reverts by itself at its deadline)", id))
		return
	}
	if frrInstalled() {
		if err := disableFRR(ctx); err != nil {
			writeErr(w, http.StatusInternalServerError, "routing_disable", err)
			return
		}
	}
	if b, err := os.ReadFile(fwPath); err == nil {
		if rules, found := stripRoutingRules(string(b)); found {
			if err := checkRuleset(ctx, rules); err != nil {
				writeErr(w, http.StatusInternalServerError, "routing_disable", err)
				return
			}
			if err := loadFirewall(ctx, rules); err != nil {
				writeErr(w, http.StatusInternalServerError, "routing_disable", err)
				return
			}
		}
	}
	s.log.Warn("dynamic routing disabled by the recovery command")
	writeJSON(w, frrState(ctx))
}
