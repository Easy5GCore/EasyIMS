package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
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
	if b, err := os.ReadFile(chronySources); err == nil {
		st.EasyIMSSources = string(b)
	}
	if b, err := os.ReadFile(chronyConf); err == nil {
		st.EasyIMSConf = string(b)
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

// validateChrony checks the whole chrony configuration with the candidate
// files in a copy under /etc/chrony (chronyd's AppArmor profile doesn't let
// it read elsewhere).
func validateChrony(ctx context.Context, sources, conf string) error {
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	stage := chronyStagePref + hex.EncodeToString(rnd[:])
	defer os.RemoveAll(stage)
	for _, d := range []string{"conf.d", "sources.d"} {
		if err := os.MkdirAll(filepath.Join(stage, d), 0o755); err != nil {
			return err
		}
		ents, _ := os.ReadDir(filepath.Join(chronyDir, d))
		for _, e := range ents {
			if e.Type().IsRegular() {
				if b, err := os.ReadFile(filepath.Join(chronyDir, d, e.Name())); err == nil {
					_ = os.WriteFile(filepath.Join(stage, d, e.Name()), b, 0o644)
				}
			}
		}
	}
	_ = os.WriteFile(filepath.Join(stage, "sources.d", "easyims.sources"), []byte(sources), 0o644)
	_ = os.WriteFile(filepath.Join(stage, "conf.d", "easyims.conf"), []byte(conf), 0o644)
	main, err := os.ReadFile(filepath.Join(chronyDir, "chrony.conf"))
	if err != nil {
		return err
	}
	txt := strings.ReplaceAll(string(main), chronyDir+"/conf.d", stage+"/conf.d")
	txt = strings.ReplaceAll(txt, chronyDir+"/sources.d", stage+"/sources.d")
	if err := os.WriteFile(filepath.Join(stage, "chrony.conf"), []byte(txt), 0o644); err != nil {
		return err
	}
	if out, err := run(ctx, "chronyd", "-p", "-f", filepath.Join(stage, "chrony.conf")); err != nil {
		msg := strings.TrimSpace(strings.ReplaceAll(out, stage, chronyDir))
		return badReq{fmt.Errorf("chrony rejects the configuration: %s", msg)}
	}
	return nil
}

// validateChronyRequest is the "chrony" validator of the configuration
// editor: EasyIMS's two chrony files, as the draft (or a rollback) has them,
// checked like the time settings page checks them.
func validateChronyRequest(ctx context.Context, root string, req agentapi.ValidateRequest) (*agentapi.ValidateResponse, error) {
	if root != chronyDir {
		return nil, fmt.Errorf("the chrony validator checks %s: %w", chronyDir, errInvalid)
	}
	files := map[string]string{}
	for _, p := range []string{chronySources, chronyConf} {
		rel := strings.TrimPrefix(p, chronyDir+"/")
		if c, ok := req.Overlay[rel]; ok {
			files[rel] = c
			continue
		}
		if slices.Contains(req.Remove, rel) {
			files[rel] = ""
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		files[rel] = string(b)
	}
	src, conf := files["sources.d/easyims.sources"], files["conf.d/easyims.conf"]
	start := time.Now()
	resp := &agentapi.ValidateResponse{Command: "chronyd -p (with the EasyIMS chrony files)", OK: true}
	fail := func(file string, err error) {
		resp.OK, resp.ExitCode, resp.Output = false, 1, err.Error()
		resp.Issues = []agentapi.Issue{{File: file, Severity: "error", Message: err.Error()}}
	}
	if err := checkLines(src, sourceLineRe, "source"); err != nil {
		fail("sources.d/easyims.sources", err)
	} else if err := checkLines(conf, confLineRe, "chrony"); err != nil {
		fail("conf.d/easyims.conf", err)
	} else if err := validateChrony(ctx, src, conf); err != nil {
		fail("conf.d/easyims.conf", err)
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
	if err := validateChrony(ctx, req.Sources, req.Conf); err != nil {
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
