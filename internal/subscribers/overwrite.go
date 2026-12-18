package subscribers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// OverwriteInput is what the core owns about a subscriber: the SIM keys and
// the phone numbers. Overwrite replaces exactly these and leaves the rest of
// the subscriber (enabled, ICCID, SIM secrets, iFC/Sh and XCAP data, SQN)
// as it is.
type OverwriteInput struct {
	IMSI         string
	MSISDN       string
	ExtraMSISDNs []string
	Keys
}

// ConflictError means a phone number belongs to a different subscriber.
type ConflictError struct {
	MSISDN string
	Holder string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("MSISDN %s belongs to subscriber %s", e.MSISDN, e.Holder)
}

// Is makes a ConflictError an ErrExists (HTTP 409).
func (e *ConflictError) Is(target error) bool { return target == ErrExists }

// planOverwrite returns the Update that brings cur to in: the numbers and
// AMF, the ims APN in the APN list and the default iFC and Sh templates
// where the subscriber has none. Nothing else is touched.
func planOverwrite(cur *SubscriberDetail, imsAPN int, in OverwriteInput) Update {
	u := Update{MSISDN: &in.MSISDN, ExtraMSISDNs: &in.ExtraMSISDNs, AMF: &in.AMF}
	apns := parseIDs(cur.Subscriber.APNList)
	has := false
	for _, a := range apns {
		has = has || a == imsAPN
	}
	if !has {
		l := append(append([]int{}, apns...), imsAPN)
		u.APNList = &l
		if cur.Subscriber.DefaultAPN == 0 {
			u.DefaultAPN = &imsAPN
		}
	}
	if cur.IMS != nil {
		if cur.IMS.IFCPath == nil || strings.TrimSpace(*cur.IMS.IFCPath) == "" {
			v := defaultIFC
			u.IFCPath = &v
		}
		if cur.IMS.ShTemplatePath == nil || strings.TrimSpace(*cur.IMS.ShTemplatePath) == "" {
			v := defaultShTemplate
			u.ShTemplatePath = &v
		}
	}
	return u
}

func parseIDs(list string) []int {
	var out []int
	for _, f := range strings.Split(list, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// Overwrite replaces an existing subscriber's SIM keys and phone numbers
// with in's (see OverwriteInput), makes sure it has the ims APN and an IMS
// subscription with the default templates, and returns the subscriber and
// the names of the fields that changed. A number held by another subscriber
// fails with a *ConflictError.
func (s *Service) Overwrite(ctx context.Context, in OverwriteInput) (*Subscriber, []string, error) {
	in.IMSI = strings.TrimSpace(in.IMSI)
	if !imsiRe.MatchString(in.IMSI) {
		return nil, nil, fmt.Errorf("%w: IMSI must be 15 digits", ErrInvalid)
	}
	primary, extras, err := normMSISDNs(in.MSISDN, in.ExtraMSISDNs)
	if err != nil {
		return nil, nil, err
	}
	in.MSISDN, in.ExtraMSISDNs = primary, extras
	if err := validateKeys(&in.Keys, true); err != nil {
		return nil, nil, err
	}
	db, err := s.conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	cur, err := s.load(ctx, db, in.IMSI)
	if err != nil {
		return nil, nil, err
	}
	for _, m := range append([]string{in.MSISDN}, in.ExtraMSISDNs...) {
		var holder string
		err := db.QueryRowContext(ctx, `SELECT imsi FROM ims_subscriber WHERE imsi <> ? AND (msisdn = ? OR FIND_IN_SET(?, msisdn_list) > 0) LIMIT 1`,
			in.IMSI, m, m).Scan(&holder)
		if err == nil {
			return nil, nil, &ConflictError{MSISDN: m, Holder: holder}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, fmt.Errorf("HSS database: %w", err)
		}
	}
	apnID, err := s.imsAPN(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	var fields []string
	if cur.IMS == nil {
		if _, err := s.hss.put(ctx, "/ims_subscriber/", map[string]any{"imsi": in.IMSI, "msisdn": in.MSISDN,
			"msisdn_list": strings.Join(append([]string{in.MSISDN}, in.ExtraMSISDNs...), ","),
			"ifc_path":    defaultIFC, "sh_template_path": defaultShTemplate}); err != nil {
			return nil, nil, fmt.Errorf("create IMS subscriber record: %w", err)
		}
		fields = append(fields, "ims_subscriber")
		if cur, err = s.load(ctx, db, in.IMSI); err != nil {
			return nil, nil, err
		}
	}
	_, changed, err := s.update(ctx, db, in.IMSI, planOverwrite(cur, apnID, in))
	if err != nil {
		return nil, nil, err
	}
	fields = append(fields, changed...)
	// The SQN stays as it is: each AuC keeps its own, and a resync covers a new SIM.
	k := in.Keys
	k.SQN = nil
	err = s.SetKeys(ctx, in.IMSI, k)
	in.Ki, in.OPc, in.OP, k.Ki, k.OPc, k.OP = "", "", "", "", "", ""
	if err != nil {
		return nil, fields, err
	}
	fields = append(fields, "keys")
	sub, err := s.Get(ctx, in.IMSI)
	return sub, fields, err
}
