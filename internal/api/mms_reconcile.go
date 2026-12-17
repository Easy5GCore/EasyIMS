package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/mms"
	mmsstore "github.com/paulmataruso/easyims/internal/mms/store"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/sms"
)

// The MMS reconciler keeps what lives outside the configuration files in
// step, every minute and after each deployment:
//   - the MMSC's SMPP account on the SMSC and the MMSC's upstream to it
//     (both are records in those daemons' databases, set through their
//     loopback APIs; a new database starts without them);
//   - the MMS phone gateway's list of subscribers (the senders and recipients
//     it accepts), from the HSS.

// kickMMS asks the reconciler to run now.
func (s *Server) kickMMS() {
	select {
	case s.mms.kick <- struct{}{}:
	default:
	}
}

// RunMMS runs the MMS reconciler until ctx ends.
func (s *Server) RunMMS(ctx context.Context) {
	if s.d.IMS == nil || s.d.Secrets == nil || s.d.Log == nil {
		return
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	bound := false
	for {
		rctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		var err error
		bound, err = s.reconcileMMS(rctx, bound)
		cancel()
		if err != nil && !errors.Is(err, errMMSNotDeployed) {
			s.d.Log.Warn("mms: reconcile", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.mms.kick:
		}
	}
}

// reconcileMMS runs one pass. wasBound says the MMSC was bound to the SMSC
// at the last pass: the account is then left alone.
func (s *Server) reconcileMMS(ctx context.Context, wasBound bool) (bool, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return false, err
	}
	live := st.Live()
	live.Normalize()
	if !st.Deployed || !live.MMS.Enabled || !live.SMSC.Builtin() {
		return false, errMMSNotDeployed
	}
	now := time.Now().UTC()
	rec := MMSReconcile{At: &now}
	defer func() {
		s.mms.mu.Lock()
		s.mms.last = rec
		s.mms.mu.Unlock()
	}()
	fail := func(err error) (bool, error) {
		rec.Error = err.Error()
		return false, err
	}

	// The subscribers the front knows.
	phones, err := s.mmsStore(ctx)
	if err != nil {
		return fail(err)
	}
	subs, err := s.mmsSubscribers(ctx)
	if err != nil {
		return fail(fmt.Errorf("read the subscribers: %w", err))
	}
	have, err := phones.List(ctx)
	if err != nil {
		return fail(err)
	}
	if len(subs) == 0 && len(have) > 0 {
		// An empty HSS answer would remove every phone's link: keep them.
		rec.Phones = len(have)
		rec.Error = "the HSS listed no subscribers: the MMS phone list was kept"
	} else {
		added, removed, err := phones.Sync(ctx, subs)
		if err != nil {
			return fail(err)
		}
		if added+removed > 0 {
			s.d.Log.Info("mms: subscribers synchronised", "added", added, "removed", removed)
		}
		rec.Phones = len(have) + added - removed
	}

	// The SMPP account and the upstream.
	pw, err := s.mmsSMPPPassword(ctx)
	if err != nil {
		return fail(err)
	}
	mc := mms.NewClient(live.MMS.APIPort)
	up := mms.SMPPUpstream{Name: ims.MMSCUpstream, Host: ims.SMSCAPIAddr, Port: live.SMSC.SMPPPort, SystemID: ims.MMSCSystemID, Password: pw,
		SystemType: "", BindMode: "transceiver", EnquireLink: 30, ReconnectWait: 5, RegisteredDelivery: 1, Active: true}
	changed, err := mc.EnsureUpstream(ctx, up)
	if err != nil {
		return fail(fmt.Errorf("the MMSC's SMPP upstream: %w", err))
	}
	if changed {
		s.d.Log.Info("mms: the MMSC's SMPP upstream to the SMSC was set")
	}
	bound := false
	if us, err := mc.Upstreams(ctx); err == nil {
		for _, u := range us {
			bound = bound || (u.Name == ims.MMSCUpstream && u.State == "bound")
		}
	}
	if !bound && (!wasBound || changed) {
		sc := sms.NewClient(live.SMSC.APIPort)
		if err := sc.EnsureSMPPAccount(ctx, sms.Account{Name: "MMSC notifications (WAP Push)", SystemID: ims.MMSCSystemID, Password: pw,
			BindType: "transceiver", Throughput: 50}); err != nil {
			return fail(fmt.Errorf("the MMSC's SMPP account on the SMSC: %w", err))
		}
	}
	return bound, nil
}

// mmsSubscribers lists the subscribers with an MSISDN.
func (s *Server) mmsSubscribers(ctx context.Context) ([]mmsstore.Subscriber, error) {
	if s.d.Subscribers == nil {
		return nil, errors.New("no subscriber service")
	}
	var out []mmsstore.Subscriber
	for off := 0; ; off += 1000 {
		page, err := s.d.Subscribers.List(ctx, "", 1000, off)
		if err != nil {
			return nil, err
		}
		for _, x := range page.Items {
			if x.MSISDN != "" {
				out = append(out, mmsstore.Subscriber{MSISDN: x.MSISDN, IMSI: x.IMSI})
			}
		}
		if len(page.Items) < 1000 || off+1000 >= page.Total {
			return out, nil
		}
	}
}

// mmsSMPPPassword is the MMSC's SMPP password, made on first use.
func (s *Server) mmsSMPPPassword(ctx context.Context) (string, error) {
	pw, err := s.d.Secrets.Get(ctx, mmsSMPPSecret)
	if err == nil && pw != "" {
		return pw, nil
	}
	if err != nil && !errors.Is(err, secretstore.ErrNotFound) {
		return "", err
	}
	if pw, err = newSMPPPassword(); err != nil {
		return "", err
	}
	if _, err := s.d.Secrets.Put(ctx, mmsSMPPSecret, pw, "The MMSC's SMPP password on the built-in SMSC (MMS notifications)"); err != nil {
		return "", fmt.Errorf("store the MMSC's SMPP password: %w", err)
	}
	return pw, nil
}
