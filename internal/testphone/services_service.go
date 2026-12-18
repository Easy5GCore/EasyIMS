package testphone

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/paulmataruso/easyims/internal/subscribers"
)

// ErrNoServicesTest means no services test in progress has the id.
var ErrNoServicesTest = errors.New("no services test in progress has this id")

func (s *Service) loadSnapshot(ctx context.Context) (*ssSnapshot, error) {
	var sn ssSnapshot
	ok, err := s.loadJSON(ctx, ssSnapshotName, &sn)
	if err != nil || !ok || sn.IMSI == "" {
		return nil, err
	}
	return &sn, nil
}

// saveSnapshot keeps the copy of the original settings, or with nil drops it.
func (s *Service) saveSnapshot(ctx context.Context, sn *ssSnapshot) error {
	if sn == nil {
		_, err := s.db.ExecContext(ctx, `DELETE FROM app_settings WHERE name = ?`, ssSnapshotName)
		return err
	}
	return s.saveJSON(ctx, ssSnapshotName, sn)
}

// ServicesTestStatus returns the test in progress or the last one, and
// whether a restore is outstanding.
func (s *Service) ServicesTestStatus(ctx context.Context) ServicesTestStatus {
	out := ServicesTestStatus{}
	s.mu.Lock()
	l := s.ss
	s.mu.Unlock()
	if l != nil {
		st := l.snapshot()
		out.Test = &st
	}
	if sn, err := s.loadSnapshot(ctx); err == nil && sn != nil {
		active := out.Test != nil && out.Test.Active
		out.PendingRestore, out.PendingIMSI = !active, sn.IMSI
	}
	return out
}

// RecoverServices puts back the settings of a services test that did not
// finish restoring them (easyims-api stopped, or the restore failed). It does
// nothing when nothing is outstanding or a test is running.
func (s *Service) RecoverServices(ctx context.Context) error {
	a := s.servicesAccess()
	if a == nil {
		return nil
	}
	s.mu.Lock()
	busy := s.running
	s.mu.Unlock()
	if busy {
		return ErrBusy
	}
	sn, err := s.loadSnapshot(ctx)
	if err != nil || sn == nil {
		return err
	}
	note, err := ssRestore(ctx, a, sn, "restore after an interrupted test")
	if err != nil {
		s.log.Warn("test phone: settings of an interrupted services test not restored", "err", err)
		return err
	}
	s.log.Info("test phone: settings of an interrupted services test restored", "note", note)
	return s.saveSnapshot(ctx, nil)
}

// DiscardPendingRestore drops the kept copy without restoring it, for the
// case a restore cannot succeed because someone changed the settings on
// purpose.
func (s *Service) DiscardPendingRestore(ctx context.Context) error {
	return s.saveSnapshot(ctx, nil)
}

// StartServicesTest checks the request and starts the test in the background;
// its progress is read with ServicesTestStatus.
func (s *Service) StartServicesTest(ctx context.Context, by string, req ServicesTestRequest) (*ServicesTestState, error) {
	a := s.servicesAccess()
	if a == nil {
		return nil, InputError{"supplementary services are not available"}
	}
	if req.RingS == 0 {
		req.RingS = ssRingDefault
	}
	if req.RingS < ssRingMin || req.RingS > ssRingMax {
		return nil, InputError{fmt.Sprintf("the ring time must be %d to %d seconds", ssRingMin, ssRingMax)}
	}
	if len(req.IMSI) != 15 {
		return nil, InputError{"the subscriber's IMSI must be 15 digits"}
	}
	if s.IsSynthetic(ctx, req.IMSI) {
		return nil, InputError{"the test lines cannot be the subscriber under test"}
	}
	if sn, err := s.loadSnapshot(ctx); err != nil {
		return nil, err
	} else if sn != nil {
		if err := s.RecoverServices(ctx); err != nil {
			return nil, InputError{"an earlier services test left a subscriber's settings changed and they could not be restored yet: " + err.Error()}
		}
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	site, err := s.site(ctx)
	if err != nil {
		return nil, err
	}
	if !site.Deployed {
		return nil, InputError{"the IMS is not deployed yet"}
	}
	env, err := a.Env(ctx)
	if err != nil {
		return nil, err
	}
	if !env.Enabled || !env.CDIV {
		return nil, InputError{"MMTel and its forwarding service are off: turn them on in MMTel settings first"}
	}
	sub, err := s.hss.Get(ctx, req.IMSI)
	if err != nil {
		return nil, err
	}
	if digitsOf(sub.MSISDN) == "" {
		return nil, InputError{"the subscriber has no phone number to call"}
	}
	if sameNumber(sub.MSISDN, set.MSISDNA) || sameNumber(sub.MSISDN, set.MSISDNB) {
		return nil, InputError{"the test lines cannot be the subscriber under test"}
	}
	proxy, err := net.ResolveUDPAddr("udp", site.ProxyAddr)
	if err != nil {
		return nil, InputError{fmt.Sprintf("the P-CSCF address %q: %v", site.ProxyAddr, err)}
	}

	s.mu.Lock()
	if s.running || s.callActiveLocked() {
		s.mu.Unlock()
		return nil, ErrBusy
	}
	id, err := randHex(8)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.running, s.startAt = true, time.Now()
	ctx2, cancel := context.WithTimeout(context.Background(), time.Duration(req.RingS)*time.Second+3*time.Minute)
	l := &liveSS{cancel: cancel, notify: s.notifyFn()}
	l.st = ServicesTestState{ID: id, Active: true, By: by, IMSI: req.IMSI, MSISDN: sub.MSISDN, StartedAt: time.Now().UTC(),
		Current: "Starting", Steps: newSSSteps().list()}
	s.ss = l
	s.mu.Unlock()
	l.update(func(*ServicesTestState) {})

	go func() {
		defer cancel()
		defer func() {
			s.mu.Lock()
			s.running = false
			s.mu.Unlock()
		}()
		s.executeServices(ctx2, l, by, req, sub, set, site, proxy, a)
	}()
	st := l.snapshot()
	return &st, nil
}

// CancelServicesTest stops the test in progress; it still restores the
// settings.
func (s *Service) CancelServicesTest(id, by string) error {
	s.mu.Lock()
	l := s.ss
	s.mu.Unlock()
	if l == nil {
		return ErrNoServicesTest
	}
	snap := l.snapshot()
	if !snap.Active || snap.ID != id {
		return ErrNoServicesTest
	}
	l.update(func(st *ServicesTestState) { st.Cancelled, st.Current = true, "Cancelling: restoring the settings" })
	l.cancel()
	s.log.Info("test phone: services test cancelled", "by", by)
	return nil
}

func (s *Service) executeServices(ctx context.Context, l *liveSS, by string, req ServicesTestRequest, sub *subscribers.Subscriber,
	set TestPhoneSettings, site SiteInfo, proxy *net.UDPAddr, a ServicesAccess) {
	var evidence *Evidence
	deps := ssDeps{
		access: a, actor: "test phone (" + by + ")", targetNumber: set.MSISDNB,
		saveSnap: s.saveSnapshot,
		progress: func(steps []TestPhoneStep, cur string) {
			l.update(func(st *ServicesTestState) { st.Steps, st.Current = steps, cur })
		},
		probe: func(ctx context.Context, d *ServicesDoc) UtProbe {
			env, err := a.Env(ctx)
			if err != nil {
				return UtProbe{}
			}
			return ProbeUt(ctx, &http.Client{Timeout: 4 * time.Second}, env, d)
		},
	}
	deps.provision = func(ctx context.Context) (func(context.Context, string, time.Duration) (*Result, *Evidence), error) {
		st, ca, cb, err := s.provision(ctx, set, site)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, subject string, ring time.Duration) (*Result, *Evidence) {
			in := ssCallInput{Domain: site.Domain, Proxy: proxy, Subject: bareNumber(subject), Ring: ring,
				A: Line{IMSI: st.A.IMSI, MSISDN: set.MSISDNA, Cred: ca, SQN: st.A.SQN, SrcIP: set.SourceA},
				B: Line{IMSI: st.B.IMSI, MSISDN: set.MSISDNB, Cred: cb, SQN: st.B.SQN, SrcIP: set.SourceB}}
			res, ev := ssSIPCall(ctx, in)
			if v, ok := res.SQN["A"]; ok && v > st.A.SQN {
				st.A.SQN = v
			}
			if v, ok := res.SQN["B"]; ok && v > st.B.SQN {
				st.B.SQN = v
			}
			if err := s.saveJSON(context.WithoutCancel(ctx), stateName, st); err != nil {
				s.log.Warn("test phone state not saved", "err", err)
			}
			return res, ev
		}, nil
	}
	out := ssOrchestrate(ctx, deps, req.IMSI, time.Duration(req.RingS)*time.Second)
	evidence = out.Evidence
	res := out.Result
	if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) && res.FailedStep == "" {
		res.FailedStep, res.Error = StepSSCall, "cancelled"
	}
	steps := res.Steps
	rr := runRecord{by: by, kind: KindServices, target: sub.MSISDN, res: res, steps: steps, trace: res.Trace}
	run, err := s.storeRun(context.WithoutCancel(ctx), rr)
	if err != nil {
		s.log.Error("test phone services test could not be recorded", "err", err)
	}
	l.update(func(st *ServicesTestState) {
		now := time.Now().UTC()
		st.Active, st.EndedAt, st.Current = false, &now, ""
		st.Steps, st.OK, st.FailedStep, st.Error, st.Restored = steps, res.OK, res.FailedStep, res.Error, out.Restored
		st.Evidence = evidence
		if run != nil {
			st.RunID = run.ID
		}
	})
	s.log.Info("test phone services test", "ok", res.OK, "failed_step", res.FailedStep, "restored", out.Restored)
}
