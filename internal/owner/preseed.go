package owner

import (
	"context"
	"net/netip"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
	"github.com/paulmataruso/easyims/internal/audit"
)

// Claim at birth (preseed): the node EasyManager creates carries a preseed
// (the verifier of a secret only EasyManager holds) in
// /etc/easyims/owner-preseed.json. The API turns it into the owner offer
// on its first start and shreds it, so nobody has to read a code to anyone.

// preseedSpec is the product's ownerclaim spec.
var preseedSpec = ownerclaim.EasyIMS

// ErrCaller is a claim from an address the preseed does not allow. It is not
// a wrong proof, so it does not count toward burning the offer.
var ErrCaller = &ownerclaim.Error{Code: "owner.caller_not_allowed", Status: 403,
	Msg: "this claim came from an address the owner preseed does not allow"}

// TakePreseed is the first-start step. It reads the preseed at path (the
// product's /etc file when empty), makes the offer for the node's address
// and certificate and stores it, and shreds the preseed and extra (glob
// patterns: cloud-init's copies) whatever happens. taken is false when there
// was no preseed. An owned node ignores (and still shreds) a preseed.
func (s *Service) TakePreseed(ctx context.Context, path string, extra []string, addr netip.AddrPort, fingerprint string) (taken bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := preseedSpec.TakePreseed(path, extra, addr, fingerprint, s.now())
	if err != nil || o == nil {
		return false, err
	}
	rec, err := s.Current(ctx)
	if err != nil {
		return false, err
	}
	if rec != nil {
		return false, nil
	}
	if err := s.putOffer(ctx, o, "preseed"); err != nil {
		return false, err
	}
	s.audit(ctx, audit.Entry{Actor: audit.Actor{Type: "system", Name: "preseed"}, Action: "owner.preseed", TargetType: "owner_code", TargetID: o.ID,
		Details: map[string]any{"address": o.Address, "fingerprint": o.Fingerprint, "expires_at": o.Expires,
			"manager": o.Preseed.Manager.Name, "caller_addresses": o.Preseed.CallerAddresses}})
	return true, nil
}

// callerOK refuses a claim step from an address a preseed offer does not
// allow (audited; it does not burn the offer).
func (s *Service) callerOK(ctx context.Context, ip, step string, o *ownerclaim.Offer) error {
	if o.CallerAllowed(ip) {
		return nil
	}
	s.audit(ctx, audit.Entry{Actor: audit.Actor{Type: "anonymous", IP: ip}, Action: "owner.claim", TargetType: "owner_code", TargetID: o.ID,
		Result: audit.ResultDenied, Error: ErrCaller.Code, Details: map[string]any{"step": step}})
	return preseedSpec.Err(ErrCaller)
}
