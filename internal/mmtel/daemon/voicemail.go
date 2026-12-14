package daemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/store"
	"github.com/paulmataruso/easyims/internal/mmtel/vm"
	"github.com/paulmataruso/easyims/internal/sms"
)

// TokenHeader carries the voicemail hook token.
const TokenHeader = "X-EasyIMS-Token"

// SMPPName is the SMSC account name of the SMS indications.
const SMPPName = "EasyIMS voicemail indications"

// Voicemail builds the voicemail side (ADR-0033); Run starts its notifier.
func (s *Server) Voicemail(be vm.Backend) (*vm.Service, error) {
	v := s.cfg.Voicemail
	var n *vm.Notifier
	if v.MWI.SIP {
		var err error
		n, err = vm.NewNotifier(v.MWI.Listen, be, s.resolveSubscriber, s.log)
		if err != nil {
			return nil, fmt.Errorf("MWI listener %s: %w", v.MWI.Listen, err)
		}
		n.Account = v.MWI.Account
		n.Count = s.m.inc
	}
	var send vm.SMSSender
	if v.MWI.SMS {
		c := sms.NewClient(v.MWI.SMSCAPIPort)
		send = func(ctx context.Context, to string, count int) error {
			_, err := c.SendMWIEnsured(ctx, v.MWI.SMPP, SMPPName, v.MWI.SMPPSystemID, v.MWI.SMPPPassword,
				sms.MWI{From: v.Pilot, To: to, Count: count})
			return err
		}
	}
	svc := vm.NewService(vm.Config{Context: v.Context, Pilot: v.Pilot, SIP: v.MWI.SIP, SMS: v.MWI.SMS,
		SMSOnlyUnsubscribed: v.MWI.SMSOnlyUnsubscribed, PINMin: v.PINMin, PINMax: v.PINMax, LockAfter: v.LockAfter,
		LockFor: time.Duration(v.LockMinutes) * time.Minute}, be, n, send, s.log, s.m.inc)
	s.vm, s.vmb = svc, be
	return svc, nil
}

// resolveSubscriber finds the IMSI and MSISDN of an identity: the services
// document, the mailbox, then the HSS.
func (s *Server) resolveSubscriber(ctx context.Context, identity string) (string, string, bool, error) {
	if rec, err := s.be.Find(ctx, identity); err == nil {
		return rec.IMSI, rec.MSISDN, true, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return "", "", false, err
	}
	if s.vmb != nil {
		if mb, err := s.vmb.FindMailbox(ctx, identity); err == nil {
			return mb.IMSI, mb.MSISDN, true, nil
		}
	}
	if s.dir == nil {
		return "", "", false, nil
	}
	return s.dir.Lookup(ctx, store.Key(identity))
}

// mailboxOf is the engine's view of a subscriber's mailbox.
func (s *Server) mailboxOf(ctx context.Context, imsi string) (engineMailbox, bool) {
	if s.vmb == nil || !s.cfg.Voicemail.Enabled {
		return engineMailbox{}, false
	}
	mb, err := s.vmb.Mailbox(ctx, imsi)
	if err != nil {
		return engineMailbox{}, false
	}
	return engineMailbox{Box: mb.MSISDN, Enabled: mb.Enabled, Busy: mb.OnBusy, NoAnswer: mb.OnNoAnswer, Unreach: mb.OnUnreachable}, true
}

func (s *Server) tokenOK(r *http.Request) bool {
	want := s.cfg.Voicemail.HookToken
	got := r.Header.Get(TokenHeader)
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// HookRequest is what the hook and easyims-api send.
type HookRequest struct {
	Op      string `json:"op"`
	Context string `json:"context,omitempty"`
	Mailbox string `json:"mailbox,omitempty"`
	IMSI    string `json:"imsi,omitempty"`
	PIN     string `json:"pin,omitempty"`
	New     int    `json:"new,omitempty"`
	Old     int    `json:"old,omitempty"`
	Urgent  int    `json:"urgent,omitempty"`
	Force   bool   `json:"force,omitempty"`
	Source  string `json:"source,omitempty"`
}

// HookResult is the answer.
type HookResult struct {
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	Notified int    `json:"notified,omitempty"`
	SMS      bool   `json:"sms,omitempty"`
}

func (s *Server) registerVoicemail(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/vm/rt/{op}", s.serveRealtime)
	mux.HandleFunc("POST /v1/vm/hook", s.serveHook)
	mux.HandleFunc("GET /v1/vm/subscriptions", s.serveVMSubscriptions)
}

// serveRealtime answers res_config_curl (app_voicemail's mailbox lookups).
func (s *Server) serveRealtime(w http.ResponseWriter, r *http.Request) {
	if s.vm == nil {
		http.Error(w, "voicemail is off", http.StatusNotFound)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	out, err := s.vm.Realtime(r.Context(), r.PathValue("op"), r.PostForm)
	if err != nil {
		s.log.Error("voicemail: realtime lookup", "op", r.PathValue("op"), "err", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	s.m.inc("easyims_mmtel_vm_lookups_total", "op", r.PathValue("op"))
	w.Header().Set("Content-Type", "text/plain")
	_, _ = io.WriteString(w, out)
}

func (s *Server) serveVMSubscriptions(w http.ResponseWriter, r *http.Request) {
	if !s.tokenOK(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if s.vmb == nil {
		http.Error(w, "voicemail is off", http.StatusNotFound)
		return
	}
	subs, err := s.vmb.MWISubs(r.Context(), r.URL.Query().Get("imsi"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(subs)
}

func (s *Server) serveHook(w http.ResponseWriter, r *http.Request) {
	answer := func(code int, res HookResult) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(res)
	}
	if !s.tokenOK(r) {
		s.m.inc("easyims_mmtel_vm_hooks_total", "op", "-", "result", "forbidden")
		answer(http.StatusForbidden, HookResult{Error: "bad token"})
		return
	}
	if s.vm == nil {
		answer(http.StatusNotFound, HookResult{Error: "voicemail is off"})
		return
	}
	var req HookRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		answer(http.StatusBadRequest, HookResult{Error: "bad request"})
		return
	}
	ctx := r.Context()
	result := "ok"
	defer func() { s.m.inc("easyims_mmtel_vm_hooks_total", "op", req.Op, "result", result) }()
	box := req.Mailbox
	if box == "" && req.IMSI != "" {
		box = req.IMSI
	}
	switch req.Op {
	case "notify", "counts":
		src := req.Source
		if req.Op == "notify" {
			src = "asterisk"
		}
		if src == "" {
			src = "easyims"
		}
		if err := s.vm.Counts(ctx, box, req.New, req.Old, req.Urgent, src); err != nil {
			result = "error"
			code := http.StatusServiceUnavailable
			if errors.Is(err, store.ErrNotFound) {
				code = http.StatusNotFound
			}
			answer(code, HookResult{Error: err.Error()})
			return
		}
		answer(http.StatusOK, HookResult{OK: true})
	case "indicate":
		mb, err := s.vmb.FindMailbox(ctx, box)
		if err != nil {
			result = "error"
			answer(http.StatusNotFound, HookResult{Error: err.Error()})
			return
		}
		n, sent := s.vm.Indicate(ctx, mb.IMSI, req.Force)
		answer(http.StatusOK, HookResult{OK: true, Notified: n, SMS: sent})
	case "pin-check":
		err := s.vm.CheckPIN(ctx, box, req.PIN)
		switch {
		case err == nil:
			answer(http.StatusOK, HookResult{OK: true})
		case errors.Is(err, vm.ErrLocked):
			result = "locked"
			answer(http.StatusLocked, HookResult{Error: err.Error()})
		case errors.Is(err, vm.ErrNoMailbox):
			result = "refused"
			answer(http.StatusForbidden, HookResult{Error: "wrong mailbox or PIN"})
		default:
			result = "error"
			s.log.Error("voicemail: PIN check", "mailbox", box, "err", err)
			answer(http.StatusServiceUnavailable, HookResult{Error: "unavailable"})
		}
	case "pin-valid":
		if why := s.vm.ValidPIN(req.PIN); why != "" {
			result = "refused"
			answer(http.StatusUnprocessableEntity, HookResult{Error: why})
			return
		}
		answer(http.StatusOK, HookResult{OK: true})
	case "pin-set":
		if err := s.vm.SetPIN(ctx, box, req.PIN, "phone"); err != nil {
			result = "refused"
			answer(http.StatusUnprocessableEntity, HookResult{Error: err.Error()})
			return
		}
		s.log.Info("voicemail: PIN changed from the phone", "mailbox", box)
		answer(http.StatusOK, HookResult{OK: true})
	default:
		result = "unknown"
		answer(http.StatusBadRequest, HookResult{Error: "unknown op"})
	}
}

// ---- the hook: run by the voicemail Asterisk as its own user ----

// HookConfig is the voicemail instance's easyims-hook.conf: url= (the
// control port) and token= (the hook token), one per line.
type HookConfig struct{ URL, Token string }

// LoadHookConfig reads it.
func LoadHookConfig(path string) (HookConfig, error) {
	f, err := os.Open(path)
	if err != nil {
		return HookConfig{}, err
	}
	defer f.Close()
	var c HookConfig
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "url":
			c.URL = strings.TrimSpace(v)
		case "token":
			c.Token = strings.TrimSpace(v)
		}
	}
	if c.URL == "" || c.Token == "" {
		return c, errors.New("url and token are required")
	}
	return c, sc.Err()
}

// Hook runs one hook operation for the voicemail Asterisk and returns the
// exit status:
//
//	notify <context> <mailbox> <new> <old> <urgent>   app_voicemail externnotify
//	pin-check <mailbox> <pin>                         the dialplan's login (SHELL; prints ok, wrong, locked or error)
//	pin-valid <mailbox> <context> [old] <new>         externpasscheck (prints VALID or INVALID)
//	pin-set <context> <mailbox> <new>                 externpass
//
// 0 is success; 1 a refusal; 2 a locked mailbox; 3 an error.
func Hook(cfgPath string, args []string, out io.Writer) int {
	c, err := LoadHookConfig(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "easyims-mmtel -vm-hook:", err)
		return 3
	}
	if len(args) == 0 {
		return 3
	}
	req := HookRequest{Op: args[0]}
	a := args[1:]
	atoi := func(v string) int { n, _ := strconv.Atoi(v); return n }
	switch req.Op {
	case "notify":
		if len(a) < 5 {
			return 3
		}
		req.Context, req.Mailbox, req.New, req.Old, req.Urgent = strings.Trim(a[0], `"`), a[1], atoi(a[2]), atoi(a[3]), atoi(a[4])
	case "pin-check":
		if len(a) != 2 {
			fmt.Fprint(out, "wrong")
			return 1
		}
		req.Mailbox, req.PIN = a[0], a[1]
	case "pin-valid":
		// app_voicemail passes mailbox, context, the old and the new
		// password; the old one is empty here, so the new PIN is last.
		if len(a) < 2 {
			fmt.Fprintln(out, "INVALID")
			return 1
		}
		req.Mailbox, req.PIN = a[0], a[len(a)-1]
	case "pin-set":
		if len(a) != 3 {
			return 3
		}
		req.Context, req.Mailbox, req.PIN = a[0], a[1], a[2]
	default:
		return 3
	}
	res, code, err := postHook(c, req)
	if req.Op == "pin-check" {
		word, status := "error", 3
		switch {
		case err != nil:
		case code == http.StatusOK && res.OK:
			word, status = "ok", 0
		case code == http.StatusLocked:
			word, status = "locked", 2
		case code == http.StatusForbidden:
			word, status = "wrong", 1
		}
		fmt.Fprint(out, word)
		return status
	}
	if req.Op == "pin-valid" {
		if err == nil && code == http.StatusOK && res.OK {
			fmt.Fprintln(out, "VALID")
			return 0
		}
		fmt.Fprintln(out, "INVALID")
		return 1
	}
	switch {
	case err != nil:
		fmt.Fprintln(os.Stderr, "easyims-mmtel -vm-hook:", err)
		return 3
	case code == http.StatusOK && res.OK:
		return 0
	case code == http.StatusLocked:
		return 2
	case code == http.StatusForbidden || code == http.StatusUnprocessableEntity || code == http.StatusNotFound:
		return 1
	}
	return 3
}

func postHook(c HookConfig, req HookRequest) (HookResult, int, error) {
	b, _ := json.Marshal(req)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	u, err := url.JoinPath(c.URL, "/v1/vm/hook")
	if err != nil {
		return HookResult{}, 0, err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return HookResult{}, 0, err
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set(TokenHeader, c.Token)
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		return HookResult{}, 0, err
	}
	defer resp.Body.Close()
	var res HookResult
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&res)
	return res, resp.StatusCode, nil
}
