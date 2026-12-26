package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Time (chrony), timezone and hostname. EasyIMS adds its own chrony files
// next to Ubuntu's and can park Ubuntu's NTS pool file; it never edits
// chrony.conf itself.

const (
	chronyDir       = "/etc/chrony"
	chronySources   = "/etc/chrony/sources.d/easyims.sources"
	chronyConf      = "/etc/chrony/conf.d/easyims.conf"
	ubuntuPools     = "/etc/chrony/sources.d/ubuntu-ntp-pools.sources"
	ubuntuPoolsOff  = "/etc/chrony/sources.d/ubuntu-ntp-pools.sources.disabled-by-easyims"
	chronyStagePref = "/etc/chrony/.easyims-check-"
	// chronyCore is the link's own source file: the linked core's NTP
	// service, preferred. The pair copies it to the standby (hafiles), and
	// the agent on each node reloads chrony's sources when it changes.
	chronyCore = "/etc/chrony/sources.d/easyims-core.sources"
	// ubuntuPoolsCore is Ubuntu's NTS pool file set aside while the core's
	// NTP is in use: those pools also carry prefer, and as authenticated
	// sources they would keep chrony on them, so the core would only be
	// combined, never followed. The name marks the link as the one that set
	// it aside (the operator's own "off" is ubuntuPoolsOff), so only the
	// link puts it back.
	ubuntuPoolsCore = "/etc/chrony/sources.d/ubuntu-ntp-pools.sources.parked-for-core"
)

var (
	sourceLineRe = regexp.MustCompile(`^(server|pool) [A-Za-z0-9.:\-\[\]]{1,253}( (iburst|nts|prefer|maxsources [1-9]|minpoll -?[0-9]{1,2}|maxpoll [0-9]{1,2}))*$`)
	confLineRe   = regexp.MustCompile(`^(allow|deny) [0-9A-Fa-f.:/]{1,64}$|^(allow|deny) all$|^bindaddress [0-9A-Fa-f.:]{2,45}$|^local stratum (1[0-5]|[1-9])$`)
	hostnameRe   = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9\-]{0,61}[a-zA-Z0-9])?$`)
	tzRe         = regexp.MustCompile(`^[A-Za-z0-9_+\-]+(/[A-Za-z0-9_+\-]+)*$`)
)

func checkLines(content string, re *regexp.Regexp, what string) error {
	for i, l := range strings.Split(content, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if !re.MatchString(l) {
			return badReq{fmt.Errorf("%s line %d %q is not allowed", what, i+1, l)}
		}
	}
	return nil
}

func (s *Server) timeState(ctx context.Context) (*agentapi.TimeState, error) {
	st := &agentapi.TimeState{Sources: []agentapi.TimeSource{}}
	st.Hostname, _ = os.Hostname()
	if out, err := run(ctx, "timedatectl", "show", "-p", "Timezone", "-p", "NTPSynchronized"); err == nil {
		for _, l := range strings.Split(out, "\n") {
			k, v, _ := strings.Cut(l, "=")
			switch k {
			case "Timezone":
				st.Timezone = v
			case "NTPSynchronized":
				st.Synchronized = v == "yes"
			}
		}
	}
	_, err := os.Stat(ubuntuPools)
	st.UbuntuPools = err == nil
	_, err = os.Stat(ubuntuPoolsCore)
	st.UbuntuPoolsParkedForCore = err == nil
	if b, err := os.ReadFile(chronySources); err == nil {
		st.EasyIMSSources = string(b)
	}
	if b, err := os.ReadFile(chronyConf); err == nil {
		st.EasyIMSConf = string(b)
	}
	if b, err := os.ReadFile(chronyCore); err == nil {
		st.CoreSources = string(b)
	}
	if out, err := run(ctx, "systemctl", "is-active", "chrony.service"); err == nil || out != "" {
		st.ChronyActive = strings.TrimSpace(out) == "active"
	}
	if !st.ChronyActive {
		return st, nil
	}
	if out, err := run(ctx, "chronyc", "-c", "tracking"); err == nil {
		f := strings.Split(strings.TrimSpace(out), ",")
		if len(f) >= 14 {
			num := func(i int) float64 { v, _ := strconv.ParseFloat(f[i], 64); return v }
			st.Tracking = &agentapi.TimeTracking{RefID: f[0], Reference: f[1], Stratum: int(num(2)), Offset: num(4), RMSOffset: num(6),
				Frequency: num(7), Skew: num(9), RootDelay: num(10), RootDispersion: num(11), UpdateInterval: num(12), Leap: f[13]}
			if t := num(3); t > 0 {
				st.Tracking.RefTime = time.Unix(int64(t), 0).UTC()
			}
		}
	}
	ips, _ := run(ctx, "chronyc", "-c", "-n", "sources")
	names, _ := run(ctx, "chronyc", "-c", "-N", "sources")
	auth, _ := run(ctx, "chronyc", "-c", "-n", "authdata")
	nts := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(auth), "\n") {
		if f := strings.Split(l, ","); len(f) >= 2 {
			nts[f[0]] = f[1] == "NTS"
		}
	}
	nl := strings.Split(strings.TrimSpace(names), "\n")
	for i, l := range strings.Split(strings.TrimSpace(ips), "\n") {
		f := strings.Split(l, ",")
		if len(f) < 10 {
			continue
		}
		num := func(i int) float64 { v, _ := strconv.ParseFloat(f[i], 64); return v }
		src := agentapi.TimeSource{Mode: f[0], State: f[1], Address: f[2], Stratum: int(num(3)), Poll: int(num(4)),
			Reach: f[5], LastRx: int64(num(6)), Offset: num(7), Error: num(9), NTS: nts[f[2]]}
		if i < len(nl) {
			if g := strings.Split(nl[i], ","); len(g) >= 3 {
				src.Name = g[2]
			}
		}
		st.Sources = append(st.Sources, src)
	}
	return st, nil
}

type fileSnap struct {
	path    string
	existed bool
	content []byte
}

func snap(paths ...string) []fileSnap {
	var out []fileSnap
	for _, p := range paths {
		b, err := os.ReadFile(p)
		out = append(out, fileSnap{path: p, existed: err == nil, content: b})
	}
	return out
}

func restore(snaps []fileSnap) {
	for _, s := range snaps {
		if s.existed {
			_ = atomicWrite(s.path, s.content, 0o644)
		} else {
			_ = os.Remove(s.path)
		}
	}
}

// chronyFileRe matches, relative to /etc/chrony, the files of the chrony
// configuration component: chrony.conf and the conf.d and sources.d files
// it includes.
var chronyFileRe = regexp.MustCompile(`^(chrony\.conf|conf\.d/[^/]+\.conf|sources\.d/[^/]+\.sources)$`)

// chronyErrAtRe is where chronyd says a configuration error is: "Invalid
// directive at line 3 in file /etc/chrony/conf.d/x.conf".
var chronyErrAtRe = regexp.MustCompile(`at line (\d+) in file (\S+)`)

// stageChrony copies the chrony configuration in dir to stage, with the
// files of overlay (relative to dir) in place and those of remove left out,
// and returns the copy's chrony.conf, which includes the copy's conf.d and
// sources.d.
func stageChrony(dir, stage string, overlay map[string]string, remove []string) (string, error) {
	for _, d := range []string{"conf.d", "sources.d"} {
		if err := os.MkdirAll(filepath.Join(stage, d), 0o755); err != nil {
			return "", err
		}
		ents, _ := os.ReadDir(filepath.Join(dir, d))
		for _, e := range ents {
			rel := d + "/" + e.Name()
			if !e.Type().IsRegular() || slices.Contains(remove, rel) {
				continue
			}
			if b, err := os.ReadFile(filepath.Join(dir, rel)); err == nil {
				_ = os.WriteFile(filepath.Join(stage, rel), b, 0o644)
			}
		}
	}
	main, ok := overlay["chrony.conf"]
	if !ok {
		b, err := os.ReadFile(filepath.Join(dir, "chrony.conf"))
		if err != nil {
			return "", err
		}
		main = string(b)
	}
	for rel, content := range overlay {
		if rel == "chrony.conf" {
			continue
		}
		if err := os.WriteFile(filepath.Join(stage, rel), []byte(content), 0o644); err != nil {
			return "", err
		}
	}
	txt := strings.ReplaceAll(main, dir+"/conf.d", stage+"/conf.d")
	txt = strings.ReplaceAll(txt, dir+"/sources.d", stage+"/sources.d")
	entry := filepath.Join(stage, "chrony.conf")
	return entry, os.WriteFile(entry, []byte(txt), 0o644)
}

// validateChrony checks the whole chrony configuration with the candidate
// files (overlay and remove, relative to /etc/chrony) in a copy under
// /etc/chrony (chronyd's AppArmor profile doesn't let it read elsewhere).
func validateChrony(ctx context.Context, overlay map[string]string, remove []string) error {
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	stage := chronyStagePref + hex.EncodeToString(rnd[:])
	defer os.RemoveAll(stage)
	entry, err := stageChrony(chronyDir, stage, overlay, remove)
	if err != nil {
		return err
	}
	if out, err := run(ctx, "chronyd", "-p", "-f", entry); err != nil {
		msg := strings.TrimSpace(strings.ReplaceAll(out, stage, chronyDir))
		return badReq{fmt.Errorf("chrony rejects the configuration: %s", msg)}
	}
	return nil
}

// chronyErrAt returns the file (relative to /etc/chrony) and line chronyd's
// message names, or chrony.conf when it names none.
func chronyErrAt(msg string) (string, int) {
	m := chronyErrAtRe.FindStringSubmatch(msg)
	if m == nil {
		return "chrony.conf", 0
	}
	line, _ := strconv.Atoi(m[1])
	return strings.TrimPrefix(m[2], chronyDir+"/"), line
}

// validateChronyRequest is the "chrony" validator of the configuration
// editor: chronyd checks the whole configuration as the draft (or a
// rollback) has it. EasyIMS's own two files, when the change touches them,
// must also keep to the lines the time settings page writes and reads back.
func validateChronyRequest(ctx context.Context, root string, req agentapi.ValidateRequest) (*agentapi.ValidateResponse, error) {
	if root != chronyDir {
		return nil, fmt.Errorf("the chrony validator checks %s: %w", chronyDir, errInvalid)
	}
	overlay := map[string]string{}
	for rel, content := range req.Overlay {
		if !chronyFileRe.MatchString(rel) {
			return nil, fmt.Errorf("%s is not one of chrony's configuration files: %w", rel, errInvalid)
		}
		c, err := substituteSecrets(content, req.Secrets)
		if err != nil {
			return nil, err
		}
		overlay[rel] = c
	}
	for _, rel := range req.Remove {
		if !chronyFileRe.MatchString(rel) {
			return nil, fmt.Errorf("%s is not one of chrony's configuration files: %w", rel, errInvalid)
		}
	}
	start := time.Now()
	resp := &agentapi.ValidateResponse{Command: "chronyd -p -f " + chronyDir + "/chrony.conf", OK: true}
	fail := func(file string, line int, err error) {
		resp.OK, resp.ExitCode, resp.Output = false, 1, err.Error()
		resp.Issues = []agentapi.Issue{{File: file, Line: line, Severity: "error", Message: err.Error()}}
	}
	own := []struct {
		rel, what string
		re        *regexp.Regexp
	}{
		{"sources.d/easyims.sources", "source", sourceLineRe},
		{"conf.d/easyims.conf", "chrony", confLineRe},
	}
	for _, f := range own {
		if c, ok := overlay[f.rel]; ok && resp.OK {
			if err := checkLines(c, f.re, f.what); err != nil {
				fail(f.rel, 0, fmt.Errorf("%w: easyims.sources and easyims.conf belong to the time settings page; put other directives in a file of your own in conf.d or sources.d", err))
			}
		}
	}
	if resp.OK && slices.Contains(req.Remove, "chrony.conf") {
		fail("chrony.conf", 0, errors.New("chrony.conf can't be removed: chronyd doesn't start without it"))
	}
	if resp.OK {
		if err := validateChrony(ctx, overlay, req.Remove); err != nil {
			file, line := chronyErrAt(err.Error())
			fail(file, line, err)
		}
	}
	resp.Duration = time.Since(start)
	return resp, nil
}

func (s *Server) timeApply(ctx context.Context, req agentapi.TimeApplyRequest) (*agentapi.TimeState, error) {
	if err := checkLines(req.Sources, sourceLineRe, "source"); err != nil {
		return nil, err
	}
	if err := checkLines(req.Conf, confLineRe, "chrony"); err != nil {
		return nil, err
	}
	if err := validateChrony(ctx, map[string]string{"sources.d/easyims.sources": req.Sources, "conf.d/easyims.conf": req.Conf}, nil); err != nil {
		return nil, err
	}
	snaps := snap(chronySources, chronyConf, ubuntuPools, ubuntuPoolsOff)
	write := func() error {
		if err := atomicWrite(chronySources, []byte(req.Sources), 0o644); err != nil {
			return err
		}
		if err := atomicWrite(chronyConf, []byte(req.Conf), 0o644); err != nil {
			return err
		}
		_, onErr := os.Stat(ubuntuPools)
		_, offErr := os.Stat(ubuntuPoolsOff)
		switch {
		case req.UbuntuPools && onErr != nil && offErr == nil:
			return os.Rename(ubuntuPoolsOff, ubuntuPools)
		case !req.UbuntuPools && onErr == nil:
			return os.Rename(ubuntuPools, ubuntuPoolsOff)
		}
		return nil
	}
	if err := write(); err != nil {
		restore(snaps)
		return nil, err
	}
	if _, err := run(ctx, "systemctl", "restart", "chrony.service"); err != nil {
		restore(snaps)
		_, _ = run(ctx, "systemctl", "restart", "chrony.service")
		return nil, fmt.Errorf("chrony didn't restart with the new configuration, the previous one is back: %w", err)
	}
	s.log.Info("chrony configuration applied", "ubuntu_pools", req.UbuntuPools)
	return s.timeState(ctx)
}

// coreSourcesText is the link's source file for servers: each preferred,
// iburst; with none, a comment alone (the file stays, so the pair's copy
// on the standby empties too).
func coreSourcesText(servers []string) (string, error) {
	var b strings.Builder
	b.WriteString("# Written by EasyIMS from the link to EasyOpen5GS: the core's NTP service, preferred.\n")
	b.WriteString("# trust: the core is reached over the operator's own network; while it is in use,\n")
	b.WriteString("# Ubuntu's NTS pools are set aside (other servers stay as fallback).\n")
	b.WriteString("# Turn it off on System > Time; edits here are replaced.\n")
	if len(servers) > 4 {
		return "", badReq{errors.New("at most 4 core NTP servers")}
	}
	for _, a := range servers {
		ip, err := netip.ParseAddr(strings.TrimSpace(a))
		if err != nil || ip.Zone() != "" {
			return "", badReq{fmt.Errorf("core NTP server %q is not an IP address", a)}
		}
		fmt.Fprintf(&b, "server %s iburst prefer trust\n", ip.String())
	}
	if len(servers) == 0 {
		b.WriteString("# None: not linked, the core serves no NTP, or turned off.\n")
	}
	return b.String(), nil
}

// timeCore writes the link's source file when it differs, sets Ubuntu's
// pools aside while the core serves (back when it stops), and reloads
// chrony's sources on any change (no restart: the other sources keep
// their state).
func (s *Server) timeCore(ctx context.Context, servers []string) (*agentapi.TimeState, error) {
	text, err := coreSourcesText(servers)
	if err != nil {
		return nil, err
	}
	changed := false
	cur, rerr := os.ReadFile(chronyCore)
	if (rerr == nil && string(cur) != text) || (errors.Is(rerr, os.ErrNotExist) && len(servers) > 0) {
		if err := atomicWrite(chronyCore, []byte(text), 0o644); err != nil {
			return nil, err
		}
		changed = true
		s.log.Info("core NTP sources written", "servers", servers)
	}
	moved, err := s.parkPoolsForCore(len(servers) > 0)
	if err != nil {
		return nil, err
	}
	if changed || moved {
		s.reloadChronySources(ctx)
	}
	return s.timeState(ctx)
}

// parkPoolsForCore sets Ubuntu's pool file aside when the core serves
// (and the pools are on), or puts it back when the core no longer does,
// only if the link set it aside; whether it moved anything.
func (s *Server) parkPoolsForCore(coreServes bool) (bool, error) {
	_, onErr := os.Stat(ubuntuPools)
	_, parkErr := os.Stat(ubuntuPoolsCore)
	switch {
	case coreServes && onErr == nil:
		if err := os.Rename(ubuntuPools, ubuntuPoolsCore); err != nil {
			return false, err
		}
		s.log.Info("Ubuntu's NTS pools set aside while the core's NTP is in use")
		return true, nil
	case !coreServes && parkErr == nil && onErr != nil:
		if err := os.Rename(ubuntuPoolsCore, ubuntuPools); err != nil {
			return false, err
		}
		s.log.Info("Ubuntu's NTS pools back: the core's NTP is no longer in use")
		return true, nil
	}
	return false, nil
}

// coreFileServes reports whether the link's source file names a server.
func coreFileServes(text string) bool {
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "server ") {
			return true
		}
	}
	return false
}

// reloadChronySources asks chrony to re-read its source files.
func (s *Server) reloadChronySources(ctx context.Context) {
	if _, err := run(ctx, "chronyc", "reload", "sources"); err != nil {
		s.log.Warn("chronyc reload sources failed", "err", err)
	}
}

// WatchCoreSources follows the link's source file when it changes
// underneath (on the standby, the pair's file sync writes it): sets
// Ubuntu's pools aside or back to match, and reloads chrony's sources.
// It checks once at start too.
func (s *Server) WatchCoreSources(ctx context.Context) {
	last := "\x00unread"
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		b, err := os.ReadFile(chronyCore)
		cur := string(b)
		if err != nil {
			cur = ""
		}
		if cur != last {
			first := last == "\x00unread"
			last = cur
			moved, perr := s.parkPoolsForCore(coreFileServes(cur))
			if perr != nil {
				s.log.Warn("core NTP: Ubuntu's pools", "err", perr)
			}
			if !first || moved {
				s.reloadChronySources(ctx)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) handleTimeCore(w http.ResponseWriter, r *http.Request) {
	var req agentapi.TimeCoreRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	st, err := s.timeCore(r.Context(), req.Servers)
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", err)
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, st)
}

func (s *Server) handleTimeState(w http.ResponseWriter, r *http.Request) {
	st, err := s.timeState(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, st)
}

func (s *Server) handleTimeApply(w http.ResponseWriter, r *http.Request) {
	var req agentapi.TimeApplyRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	st, err := s.timeApply(r.Context(), req)
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", err)
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, st)
}

// syncWait is how long "sync now" lets chrony's burst of measurements run
// before it steps the clock (a burst of 4 polls 2 seconds apart).
var syncWait = 8 * time.Second

// timeSync measures every source at once (chronyc burst) and then steps
// the clock to them (chronyc makestep), instead of slewing it slowly.
func (s *Server) timeSync(ctx context.Context) (*agentapi.TimeState, error) {
	st, err := s.timeState(ctx)
	if err != nil {
		return nil, err
	}
	if !st.ChronyActive {
		return nil, badReq{errors.New("chrony isn't running: start chrony.service (Services) first")}
	}
	if len(st.Sources) == 0 {
		return nil, badReq{errors.New("chrony has no time sources: add a server first, or set the clock by hand")}
	}
	if _, err := run(ctx, "chronyc", "burst", "4/4"); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(syncWait):
	}
	if _, err := run(ctx, "chronyc", "makestep"); err != nil {
		return nil, err
	}
	s.log.Info("clock synchronised on request")
	return s.timeState(ctx)
}

// Bounds of a hand-set clock: certificates, logs and SIM authentication
// all break with a clock far off, so a typo is refused.
var (
	manualTimeMin = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	manualTimeMax = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
)

// checkTimeSet validates a hand-set time against the bounds and the
// clock's state: a clock chrony keeps in sync isn't set by hand (chrony
// would only pull it back).
func checkTimeSet(req agentapi.TimeSetRequest, synchronized bool) error {
	t := time.Unix(req.Unix, 0).UTC()
	if t.Before(manualTimeMin) || !t.Before(manualTimeMax) {
		return badReq{fmt.Errorf("%s is out of range: give a time between %s and %s", t.Format(time.RFC3339),
			manualTimeMin.Format("2006-01-02"), manualTimeMax.Format("2006-01-02"))}
	}
	if synchronized {
		return badReq{errors.New("the clock is synchronised to a time server: chrony keeps it right, and would undo a time set by hand; remove the time servers first")}
	}
	return nil
}

// timeSet steps the system clock to req.Unix and, when the host has a
// hardware clock, writes it there too.
func (s *Server) timeSet(ctx context.Context, req agentapi.TimeSetRequest) (*agentapi.TimeState, error) {
	st, err := s.timeState(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkTimeSet(req, st.Synchronized); err != nil {
		return nil, err
	}
	before := time.Now().UTC()
	if _, err := run(ctx, "date", "-u", "-s", "@"+strconv.FormatInt(req.Unix, 10)); err != nil {
		return nil, err
	}
	if _, err := os.Stat("/dev/rtc0"); err == nil {
		if _, err := run(ctx, "hwclock", "--systohc", "--utc"); err != nil {
			s.log.Warn("clock set but the hardware clock wasn't updated", "err", err)
		}
	}
	s.log.Info("clock set by hand", "from", before.Format(time.RFC3339), "to", time.Unix(req.Unix, 0).UTC().Format(time.RFC3339))
	return s.timeState(ctx)
}

func (s *Server) handleTimeSync(w http.ResponseWriter, r *http.Request) {
	st, err := s.timeSync(r.Context())
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", err)
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, st)
}

func (s *Server) handleTimeSet(w http.ResponseWriter, r *http.Request) {
	var req agentapi.TimeSetRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	st, err := s.timeSet(r.Context(), req)
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", err)
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, st)
}

func (s *Server) handleTimezones(w http.ResponseWriter, r *http.Request) {
	out, err := run(r.Context(), "timedatectl", "list-timezones", "--no-pager")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, strings.Fields(out))
}

func (s *Server) handleHostSettings(w http.ResponseWriter, r *http.Request) {
	var req agentapi.HostSettingsRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	ctx := r.Context()
	if req.Timezone != "" {
		if !tzRe.MatchString(req.Timezone) {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", errors.New("invalid timezone"))
			return
		}
		if _, err := run(ctx, "timedatectl", "set-timezone", req.Timezone); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", err)
			return
		}
	}
	if req.Hostname != "" {
		if !hostnameRe.MatchString(req.Hostname) {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", errors.New("a hostname is 1-63 letters, digits and hyphens, not starting or ending with a hyphen"))
			return
		}
		old, _ := os.Hostname()
		if _, err := run(ctx, "hostnamectl", "set-hostname", req.Hostname); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", err)
			return
		}
		if err := renameHostsEntry(old, req.Hostname); err != nil {
			s.log.Warn("hostname changed but /etc/hosts wasn't updated", "err", err)
		}
	}
	st, err := s.timeState(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, st)
}

// renameHostsEntry points Ubuntu's 127.0.1.1 line at the new hostname, so
// the host keeps resolving its own name.
func renameHostsEntry(old, name string) error {
	b, err := os.ReadFile("/etc/hosts")
	if err != nil {
		return err
	}
	lines := strings.Split(string(b), "\n")
	changed := false
	for i, l := range lines {
		f := strings.Fields(l)
		if len(f) >= 2 && f[0] == "127.0.1.1" {
			for j := 1; j < len(f); j++ {
				if f[j] == old || strings.HasPrefix(f[j], old+".") {
					f[j] = name + strings.TrimPrefix(f[j], old)
					changed = true
				}
			}
			lines[i] = strings.Join(f, "\t")
		}
	}
	if !changed {
		return nil
	}
	return atomicWrite("/etc/hosts", []byte(strings.Join(lines, "\n")), 0o644)
}
