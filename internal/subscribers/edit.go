package subscribers

import (
	"context"
	"database/sql"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Update changes a subscriber's non-secret fields. A nil (absent) field
// is left alone. For optional text fields an empty string clears the
// value (NULL in pyHSS).
type Update struct {
	// Identity (subscriber and ims_subscriber)
	MSISDN       *string   `json:"msisdn,omitempty" doc:"Primary MSISDN, 1–14 digits"`
	ExtraMSISDNs *[]string `json:"extra_msisdns,omitempty" doc:"Additional MSISDNs"`
	Enabled      *bool     `json:"enabled,omitempty"`

	// SIM (auc)
	ICCID     *string `json:"iccid,omitempty" doc:"18–20 digits (optionally ending in F); empty clears"`
	AMF       *string `json:"amf,omitempty" doc:"4 hexadecimal digits"`
	SQN       *int64  `json:"sqn,omitempty" doc:"Sequence number, 0–2^48-1"`
	BatchName *string `json:"batch_name,omitempty" doc:"Up to 20 characters"`
	SIMVendor *string `json:"sim_vendor,omitempty" doc:"Up to 20 characters"`
	ESIM      *bool   `json:"esim,omitempty"`
	LPA       *string `json:"lpa,omitempty" doc:"Up to 128 characters"`
	Algo      *string `json:"algo,omitempty" doc:"2G algorithm number (1–99); empty means pyHSS's default (3)"`
	Misc1     *string `json:"misc1,omitempty" doc:"Up to 128 characters"`
	Misc2     *string `json:"misc2,omitempty"`
	Misc3     *string `json:"misc3,omitempty"`
	Misc4     *string `json:"misc4,omitempty"`

	// Packet core (subscriber)
	DefaultAPN            *int   `json:"default_apn,omitempty" doc:"APN id; must be in apn_list"`
	APNList               *[]int `json:"apn_list,omitempty" doc:"APN ids"`
	UEAMBRDL              *int64 `json:"ue_ambr_dl,omitempty" doc:"UE-AMBR downlink, bit/s"`
	UEAMBRUL              *int64 `json:"ue_ambr_ul,omitempty" doc:"UE-AMBR uplink, bit/s"`
	NAM                   *int   `json:"nam,omitempty" doc:"0 packet and circuit, 2 packet only"`
	RoamingEnabled        *bool  `json:"roaming_enabled,omitempty"`
	RoamingRules          *[]int `json:"roaming_rule_list,omitempty" doc:"Roaming rule ids"`
	SubscribedRAUTAUTimer *int64 `json:"subscribed_rau_tau_timer,omitempty" doc:"Seconds"`

	// IMS (ims_subscriber)
	IFCPath        *string `json:"ifc_path,omitempty" doc:"An iFC template from the options"`
	ShTemplatePath *string `json:"sh_template_path,omitempty" doc:"An Sh template from the options"`
	XCAPProfile    *string `json:"xcap_profile,omitempty" doc:"Sh user data XML; empty clears"`
	ShProfile      *string `json:"sh_profile,omitempty" doc:"Deprecated Sh profile XML; empty clears"`
}

// SIMSecrets replaces or clears the SIM's write-only values. A nil (absent)
// field is left alone, an empty string clears it. K and OPc are changed
// with SetKeys.
type SIMSecrets struct {
	PIN1 *string `json:"pin1,omitempty" doc:"4–8 digits"`
	PIN2 *string `json:"pin2,omitempty" doc:"4–8 digits"`
	PUK1 *string `json:"puk1,omitempty" doc:"8 digits"`
	PUK2 *string `json:"puk2,omitempty" doc:"8 digits"`
	ADM1 *string `json:"adm1,omitempty" doc:"8–20 hexadecimal digits"`
	KID  *string `json:"kid,omitempty" doc:"OTA key, up to 20 hexadecimal digits"`
	PSK  *string `json:"psk,omitempty" doc:"OTA key, up to 128 hexadecimal digits"`
	DES  *string `json:"des,omitempty" doc:"OTA key, up to 128 hexadecimal digits"`
}

const (
	maxSQN   = 1<<48 - 1 // SQN is 48 bits (TS 33.102)
	maxInt32 = 1<<31 - 1 // pyHSS's INT columns
)

var algoRe = regexp.MustCompile(`^[0-9]{1,2}$`)

// Fields returns the JSON names of the fields u sets (for the audit
// trail: names, never values).
func (u Update) Fields() []string {
	v := reflect.ValueOf(u)
	t := v.Type()
	out := []string{}
	for i := 0; i < t.NumField(); i++ {
		if f := v.Field(i); f.Kind() == reflect.Pointer && !f.IsNil() {
			out = append(out, strings.Split(t.Field(i).Tag.Get("json"), ",")[0])
		}
	}
	return out
}

// patchStep is one PATCH to a pyHSS record, with the PATCH that undoes it.
type patchStep struct {
	record string // auc, subscriber, ims_subscriber
	path   string
	set    map[string]any
	undo   map[string]any
}

// refs are the ids and templates an update may refer to.
type refs struct {
	apns  map[int]bool
	rules map[int]bool
	ifc   map[string]bool
	sh    map[string]bool
}

type recordDiff struct {
	set, undo map[string]any
	fields    []string
}

func newDiff() *recordDiff { return &recordDiff{set: map[string]any{}, undo: map[string]any{}} }

// change records field := next if it differs from cur. Values are nil
// (NULL), string, int64 or bool.
func (r *recordDiff) change(field string, cur, next any) {
	if reflect.DeepEqual(cur, next) {
		return
	}
	r.set[field], r.undo[field] = next, cur
	r.fields = append(r.fields, field)
}

func sv(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func iv(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func bv(p *bool) any {
	if p == nil {
		return nil
	}
	return *p
}

// optText normalizes an optional text field: trimmed, "" becomes nil
// (NULL), at most max characters, no control characters.
func optText(name, v string, max int) (any, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	if !utf8.ValidString(v) || utf8.RuneCountInString(v) > max {
		return nil, fmt.Errorf("%w: %s must be at most %d characters", ErrInvalid, name, max)
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return nil, fmt.Errorf("%w: %s can't contain control characters", ErrInvalid, name)
		}
	}
	return v, nil
}

// optXML normalizes an XML document field: "" (or only spaces) is NULL,
// anything else must be well-formed XML.
func optXML(name, v string) (any, error) {
	if strings.TrimSpace(v) == "" {
		return nil, nil
	}
	if len(v) > 65535 {
		return nil, fmt.Errorf("%w: %s is larger than 64 KiB", ErrInvalid, name)
	}
	if !utf8.ValidString(v) {
		return nil, fmt.Errorf("%w: %s isn't valid UTF-8", ErrInvalid, name)
	}
	dec := xml.NewDecoder(strings.NewReader(v))
	root := 0
	depth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %s isn't well-formed XML: %v", ErrInvalid, name, err)
		}
		switch tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				root++
			}
			depth++
		case xml.EndElement:
			depth--
		}
	}
	if root != 1 {
		return nil, fmt.Errorf("%w: %s must have exactly one root element", ErrInvalid, name)
	}
	return v, nil
}

func dedupe(ids []int) []int {
	out := []int{}
	seen := map[int]bool{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func normMSISDNs(primary string, extras []string) (string, []string, error) {
	primary = normMSISDN(primary)
	if err := checkMSISDN(primary); err != nil {
		return "", nil, err
	}
	out := []string{}
	seen := map[string]bool{primary: true}
	for _, m := range extras {
		m = normMSISDN(m)
		if m == "" || seen[m] {
			continue
		}
		if err := checkMSISDN(m); err != nil {
			return "", nil, err
		}
		seen[m] = true
		out = append(out, m)
	}
	return primary, out, nil
}

// planUpdate validates u against the subscriber's current records and
// returns the PATCHes that apply only what changed (with their undo), and
// the names of the changed fields ("record.column").
func planUpdate(cur *SubscriberDetail, u Update, r refs) ([]patchStep, []string, error) {
	auc, sub, ims := newDiff(), newDiff(), newDiff()

	// Identity.
	if u.MSISDN != nil || u.ExtraMSISDNs != nil {
		primary, extras := cur.MSISDN, cur.ExtraMSISDNs
		if u.MSISDN != nil {
			primary = *u.MSISDN
		}
		if u.ExtraMSISDNs != nil {
			extras = *u.ExtraMSISDNs
		}
		primary, extras, err := normMSISDNs(primary, extras)
		if err != nil {
			return nil, nil, err
		}
		sub.change("msisdn", sv(cur.Subscriber.MSISDN), primary)
		if cur.IMS != nil {
			ims.change("msisdn", sv(cur.IMS.MSISDN), primary)
			ims.change("msisdn_list", sv(cur.IMS.MSISDNList), strings.Join(append([]string{primary}, extras...), ","))
		} else if len(extras) > 0 {
			return nil, nil, fmt.Errorf("%w: additional MSISDNs need an IMS subscriber record, and this subscriber has none", ErrInvalid)
		}
	}
	if u.Enabled != nil {
		sub.change("enabled", bv(cur.Subscriber.Enabled), *u.Enabled)
	}

	// SIM.
	if u.ICCID != nil {
		v := strings.ToUpper(strings.TrimSpace(*u.ICCID))
		var next any
		if v != "" {
			if !iccidRe.MatchString(v) {
				return nil, nil, fmt.Errorf("%w: ICCID must be 18–20 digits", ErrInvalid)
			}
			next = v
		}
		auc.change("iccid", sv(cur.AUC.ICCID), next)
	}
	if u.AMF != nil {
		v := strings.ToUpper(strings.TrimSpace(*u.AMF))
		if !hex4.MatchString(v) {
			return nil, nil, fmt.Errorf("%w: AMF must be 4 hexadecimal digits", ErrInvalid)
		}
		auc.change("amf", cur.AUC.AMF, v)
	}
	if u.SQN != nil {
		if *u.SQN < 0 || *u.SQN > maxSQN {
			return nil, nil, fmt.Errorf("%w: SQN must be between 0 and %d", ErrInvalid, int64(maxSQN))
		}
		auc.change("sqn", iv(cur.AUC.SQN), *u.SQN)
	}
	if u.ESIM != nil {
		auc.change("esim", bv(cur.AUC.ESIM), *u.ESIM)
	}
	if u.Algo != nil {
		v := strings.TrimSpace(*u.Algo)
		var next any
		if v != "" {
			if !algoRe.MatchString(v) {
				return nil, nil, fmt.Errorf("%w: the 2G algorithm must be a number (1, 2, 3, or another number for Milenage-derived values)", ErrInvalid)
			}
			next = v
		}
		auc.change("algo", sv(cur.AUC.Algo), next)
	}
	for _, t := range []struct {
		field, label string
		in, cur      *string
		max          int
	}{
		{"batch_name", "batch name", u.BatchName, cur.AUC.BatchName, 20},
		{"sim_vendor", "SIM vendor", u.SIMVendor, cur.AUC.SIMVendor, 20},
		{"lpa", "LPA", u.LPA, cur.AUC.LPA, 128},
		{"misc1", "misc 1", u.Misc1, cur.AUC.Misc1, 128},
		{"misc2", "misc 2", u.Misc2, cur.AUC.Misc2, 128},
		{"misc3", "misc 3", u.Misc3, cur.AUC.Misc3, 128},
		{"misc4", "misc 4", u.Misc4, cur.AUC.Misc4, 128},
	} {
		if t.in == nil {
			continue
		}
		next, err := optText(t.label, *t.in, t.max)
		if err != nil {
			return nil, nil, err
		}
		auc.change(t.field, sv(t.cur), next)
	}

	// Packet core.
	if u.DefaultAPN != nil || u.APNList != nil {
		def, list := cur.Subscriber.DefaultAPN, splitIDs(cur.Subscriber.APNList)
		if u.DefaultAPN != nil {
			def = *u.DefaultAPN
		}
		if u.APNList != nil {
			list = dedupe(*u.APNList)
		}
		if len(list) == 0 {
			return nil, nil, fmt.Errorf("%w: the subscriber needs at least one APN", ErrInvalid)
		}
		inList := false
		for _, id := range list {
			if !r.apns[id] {
				return nil, nil, fmt.Errorf("%w: APN %d doesn't exist", ErrInvalid, id)
			}
			inList = inList || id == def
		}
		if !r.apns[def] {
			return nil, nil, fmt.Errorf("%w: APN %d doesn't exist", ErrInvalid, def)
		}
		if !inList {
			return nil, nil, fmt.Errorf("%w: the default APN must be one of the subscriber's APNs", ErrInvalid)
		}
		joined := joinIDs(list)
		if len(joined) > 64 {
			return nil, nil, fmt.Errorf("%w: too many APNs (pyHSS stores at most 64 characters of APN ids)", ErrInvalid)
		}
		sub.change("default_apn", int64(cur.Subscriber.DefaultAPN), int64(def))
		sub.change("apn_list", cur.Subscriber.APNList, joined)
	}
	for _, t := range []struct {
		field, label string
		in, cur      *int64
	}{
		{"ue_ambr_dl", "UE-AMBR downlink", u.UEAMBRDL, cur.Subscriber.UEAMBRDL},
		{"ue_ambr_ul", "UE-AMBR uplink", u.UEAMBRUL, cur.Subscriber.UEAMBRUL},
		{"subscribed_rau_tau_timer", "the RAU/TAU timer", u.SubscribedRAUTAUTimer, cur.Subscriber.SubscribedRAUTAUTimer},
	} {
		if t.in == nil {
			continue
		}
		if *t.in < 0 || *t.in > maxInt32 {
			return nil, nil, fmt.Errorf("%w: %s must be between 0 and %d", ErrInvalid, t.label, maxInt32)
		}
		sub.change(t.field, iv(t.cur), *t.in)
	}
	if u.NAM != nil {
		if *u.NAM != 0 && *u.NAM != 2 {
			return nil, nil, fmt.Errorf("%w: NAM must be 0 (packet and circuit) or 2 (packet only)", ErrInvalid)
		}
		sub.change("nam", iv(cur.Subscriber.NAM), int64(*u.NAM))
	}
	if u.RoamingEnabled != nil {
		sub.change("roaming_enabled", bv(cur.Subscriber.RoamingEnabled), *u.RoamingEnabled)
	}
	if u.RoamingRules != nil {
		list := dedupe(*u.RoamingRules)
		for _, id := range list {
			if !r.rules[id] {
				return nil, nil, fmt.Errorf("%w: roaming rule %d doesn't exist", ErrInvalid, id)
			}
		}
		joined := joinIDs(list)
		if len(joined) > 512 {
			return nil, nil, fmt.Errorf("%w: too many roaming rules", ErrInvalid)
		}
		curList := str(cur.Subscriber.RoamingRuleList)
		if joined != curList { // "" and NULL both mean none
			sub.change("roaming_rule_list", sv(cur.Subscriber.RoamingRuleList), joined)
		}
	}

	// IMS.
	imsFields := u.IFCPath != nil || u.ShTemplatePath != nil || u.XCAPProfile != nil || u.ShProfile != nil
	if imsFields && cur.IMS == nil {
		return nil, nil, fmt.Errorf("%w: this subscriber has no IMS subscriber record", ErrInvalid)
	}
	if u.IFCPath != nil {
		v := strings.TrimSpace(*u.IFCPath)
		if v != str(cur.IMS.IFCPath) {
			if !r.ifc[v] {
				return nil, nil, fmt.Errorf("%w: iFC template %q isn't one of the templates in %s", ErrInvalid, v, templateDir)
			}
			ims.change("ifc_path", sv(cur.IMS.IFCPath), v)
		}
	}
	if u.ShTemplatePath != nil {
		v := strings.TrimSpace(*u.ShTemplatePath)
		if v != str(cur.IMS.ShTemplatePath) {
			if !r.sh[v] {
				return nil, nil, fmt.Errorf("%w: Sh template %q isn't one of the templates in %s", ErrInvalid, v, templateDir)
			}
			ims.change("sh_template_path", sv(cur.IMS.ShTemplatePath), v)
		}
	}
	if u.XCAPProfile != nil {
		next, err := optXML("the XCAP profile", *u.XCAPProfile)
		if err != nil {
			return nil, nil, err
		}
		ims.change("xcap_profile", sv(cur.IMS.XCAPProfile), next)
	}
	if u.ShProfile != nil {
		next, err := optXML("the Sh profile", *u.ShProfile)
		if err != nil {
			return nil, nil, err
		}
		ims.change("sh_profile", sv(cur.IMS.ShProfile), next)
	}

	var steps []patchStep
	var fields []string
	add := func(record, path string, d *recordDiff) {
		if len(d.set) == 0 {
			return
		}
		steps = append(steps, patchStep{record: record, path: path, set: d.set, undo: d.undo})
		for _, f := range d.fields {
			fields = append(fields, record+"."+f)
		}
	}
	if cur.IMS != nil {
		add("ims_subscriber", "/ims_subscriber/"+strconv.Itoa(cur.IMS.IMSSubscriberID), ims)
	}
	add("subscriber", "/subscriber/"+strconv.Itoa(cur.Subscriber.SubscriberID), sub)
	add("auc", "/auc/"+strconv.Itoa(cur.AUC.AucID), auc)
	return steps, fields, nil
}

// apply runs the steps in order. If one fails, it and the steps already
// run are undone in reverse order. The failed one is undone too because
// pyHSS can report a failure after committing (its subscriber PATCH runs
// follow-up work after the commit), or its answer can be lost; undoing
// only rewrites the previous values, so it's harmless when nothing was
// applied.
func (s *Service) apply(ctx context.Context, steps []patchStep) error {
	for i, st := range steps {
		err := s.hss.patch(ctx, st.path, st.set)
		if err == nil {
			continue
		}
		var undoFailed []string
		for j := i; j >= 0; j-- {
			if uerr := s.hss.patch(context.WithoutCancel(ctx), steps[j].path, steps[j].undo); uerr != nil && j < i {
				undoFailed = append(undoFailed, steps[j].record)
			}
		}
		if len(undoFailed) > 0 {
			if s.log != nil {
				s.log.Error("subscriber update: undo failed", "imsi_records", undoFailed)
			}
			return fmt.Errorf("update %s record: %w; undoing the change to the %s record also failed, so the subscriber's records may disagree: check them",
				st.record, err, strings.Join(undoFailed, " and "))
		}
		if i > 0 {
			return fmt.Errorf("update %s record: %w (the changes already made were undone)", st.record, err)
		}
		return fmt.Errorf("update %s record: %w", st.record, err)
	}
	return nil
}

// Update changes the subscriber's non-secret fields, PATCHing only what
// differs. It returns the updated subscriber and the changed field names.
func (s *Service) Update(ctx context.Context, imsi string, u Update) (*SubscriberDetail, []string, error) {
	db, err := s.conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	return s.update(ctx, db, imsi, u)
}

func (s *Service) update(ctx context.Context, db *sql.DB, imsi string, u Update) (*SubscriberDetail, []string, error) {
	cur, err := s.load(ctx, db, imsi)
	if err != nil {
		return nil, nil, err
	}
	r := refs{apns: map[int]bool{}, rules: map[int]bool{}, ifc: map[string]bool{}, sh: map[string]bool{}}
	if u.DefaultAPN != nil || u.APNList != nil {
		apns, err := s.allAPNs(ctx, db)
		if err != nil {
			return nil, nil, err
		}
		for _, a := range apns {
			r.apns[a.APNID] = true
		}
	}
	if u.RoamingRules != nil {
		rules, err := s.allRoamingRules(ctx, db)
		if err != nil {
			return nil, nil, err
		}
		for _, x := range rules {
			r.rules[x.RoamingRuleID] = true
		}
	}
	if u.IFCPath != nil || u.ShTemplatePath != nil {
		ifc, sh := s.templates()
		for _, t := range ifc {
			r.ifc[t.Path] = true
		}
		for _, t := range sh {
			r.sh[t.Path] = true
		}
	}
	steps, fields, err := planUpdate(cur, u, r)
	if err != nil {
		return nil, nil, err
	}
	if len(steps) == 0 {
		return cur, nil, nil
	}
	if err := s.checkUnique(ctx, db, cur, steps); err != nil {
		return nil, nil, err
	}
	if err := s.apply(ctx, steps); err != nil {
		return nil, nil, err
	}
	d, err := s.load(ctx, db, imsi)
	if err != nil {
		return nil, nil, err
	}
	// pyHSS answers some failed writes with a success (its error handler
	// returns nothing for errors it doesn't classify), so check that the
	// values arrived.
	if missed := unstored(d, u, r); len(missed) > 0 {
		return nil, nil, &HSSError{Status: http.StatusBadGateway, Reason: fmt.Sprintf(
			"pyHSS accepted the change but didn't store %s; see the pyhss-api log", strings.Join(missed, ", "))}
	}
	return d, fields, nil
}

// unstored lists the fields of u that d (re-read after the update) still
// doesn't have. An SQN pyHSS has advanced past the requested value since
// (by generating vectors) counts as stored.
func unstored(d *SubscriberDetail, u Update, r refs) []string {
	_, fields, err := planUpdate(d, u, r)
	if err != nil {
		return []string{"the requested values"}
	}
	out := []string{}
	for _, f := range fields {
		if f == "auc.sqn" && u.SQN != nil && d.AUC.SQN != nil && *d.AUC.SQN >= *u.SQN {
			continue
		}
		out = append(out, f)
	}
	return out
}

// checkUnique rejects MSISDNs and ICCIDs another subscriber already uses.
func (s *Service) checkUnique(ctx context.Context, db *sql.DB, cur *SubscriberDetail, steps []patchStep) error {
	for _, st := range steps {
		switch st.record {
		case "ims_subscriber":
			list, ok := st.set["msisdn_list"].(string)
			if !ok {
				if m, ok := st.set["msisdn"].(string); ok {
					list = m
				}
			}
			for _, m := range strings.Split(list, ",") {
				if m == "" {
					continue
				}
				var n int
				if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ims_subscriber WHERE imsi <> ? AND (msisdn = ? OR FIND_IN_SET(?, msisdn_list) > 0)`,
					cur.IMSI, m, m).Scan(&n); err != nil {
					return fmt.Errorf("HSS database: %w", err)
				}
				if n > 0 {
					return fmt.Errorf("MSISDN %s %w", m, ErrExists)
				}
			}
		case "auc":
			if v, ok := st.set["iccid"].(string); ok {
				var n int
				if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM auc WHERE iccid = ? AND auc_id <> ?`, v, cur.AUC.AucID).Scan(&n); err != nil {
					return fmt.Errorf("HSS database: %w", err)
				}
				if n > 0 {
					return fmt.Errorf("ICCID %s %w", v, ErrExists)
				}
			}
		}
	}
	return nil
}

var (
	pinRe    = regexp.MustCompile(`^[0-9]{4,8}$`)
	pukRe    = regexp.MustCompile(`^[0-9]{8}$`)
	adm1Re   = regexp.MustCompile(`^[0-9A-Fa-f]{8,20}$`)
	kidRe    = regexp.MustCompile(`^[0-9A-Fa-f]{1,20}$`)
	otaKeyRe = regexp.MustCompile(`^[0-9A-Fa-f]{1,128}$`)
)

// secretsPatch validates in and returns the AuC PATCH body, the names of
// the fields set and cleared, and the values (for redacting errors).
// Error messages never include a value.
func secretsPatch(in SIMSecrets) (body map[string]any, set, cleared, values []string, err error) {
	body, set, cleared = map[string]any{}, []string{}, []string{}
	for _, f := range []struct {
		name, label string
		v           *string
		re          *regexp.Regexp
		rule        string
	}{
		{"pin1", "PIN1", in.PIN1, pinRe, "4–8 digits"},
		{"pin2", "PIN2", in.PIN2, pinRe, "4–8 digits"},
		{"puk1", "PUK1", in.PUK1, pukRe, "8 digits"},
		{"puk2", "PUK2", in.PUK2, pukRe, "8 digits"},
		{"adm1", "ADM1", in.ADM1, adm1Re, "8–20 hexadecimal digits"},
		{"kid", "KID", in.KID, kidRe, "up to 20 hexadecimal digits"},
		{"psk", "PSK", in.PSK, otaKeyRe, "up to 128 hexadecimal digits"},
		{"des", "DES", in.DES, otaKeyRe, "up to 128 hexadecimal digits"},
	} {
		if f.v == nil {
			continue
		}
		v := strings.TrimSpace(*f.v)
		if v == "" {
			body[f.name] = nil
			cleared = append(cleared, f.name)
			continue
		}
		if !f.re.MatchString(v) {
			return nil, nil, nil, nil, fmt.Errorf("%w: %s must be %s", ErrInvalid, f.label, f.rule)
		}
		v = strings.ToUpper(v)
		body[f.name] = v
		set = append(set, f.name)
		values = append(values, v)
	}
	if len(body) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("%w: nothing to change", ErrInvalid)
	}
	return body, set, cleared, values, nil
}

// SetSIMSecrets replaces or clears the SIM's PINs, PUKs, ADM1 and OTA keys
// in one AuC PATCH. It returns the names of the fields set and cleared.
func (s *Service) SetSIMSecrets(ctx context.Context, imsi string, in SIMSecrets) (set, cleared []string, err error) {
	if _, _, _, _, err := secretsPatch(in); err != nil {
		return nil, nil, err // before needing the HSS
	}
	db, err := s.conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	return s.setSIMSecrets(ctx, db, imsi, in)
}

func (s *Service) setSIMSecrets(ctx context.Context, db *sql.DB, imsi string, in SIMSecrets) (set, cleared []string, err error) {
	body, set, cleared, values, err := secretsPatch(in)
	if err != nil {
		return nil, nil, err
	}
	if err := s.patchAUC(ctx, db, imsi, body, values); err != nil {
		return nil, nil, err
	}
	// As in update: make sure pyHSS stored what it acknowledged.
	_, state, err := scanAUC(db.QueryRowContext(ctx, `SELECT `+aucCols+` FROM auc WHERE auc_id = (SELECT auc_id FROM subscriber WHERE imsi = ?)`, imsi))
	if err != nil {
		return nil, nil, fmt.Errorf("HSS database: %w", err)
	}
	if missed := secretsMissed(state, set, cleared); len(missed) > 0 {
		return nil, nil, &HSSError{Status: http.StatusBadGateway, Reason: fmt.Sprintf(
			"pyHSS accepted the change but didn't store %s; see the pyhss-api log", strings.Join(missed, ", "))}
	}
	return set, cleared, nil
}

// secretsMissed lists the fields whose presence doesn't match the change.
func secretsMissed(st SecretState, set, cleared []string) []string {
	has := map[string]bool{"pin1": st.PIN1, "pin2": st.PIN2, "puk1": st.PUK1, "puk2": st.PUK2,
		"adm1": st.ADM1, "kid": st.KID, "psk": st.PSK, "des": st.DES}
	out := []string{}
	for _, f := range set {
		if !has[f] {
			out = append(out, f)
		}
	}
	for _, f := range cleared {
		if has[f] {
			out = append(out, f)
		}
	}
	return out
}

// patchAUC PATCHes the subscriber's AuC record; secrets are the values in
// body to keep out of any error.
func (s *Service) patchAUC(ctx context.Context, db *sql.DB, imsi string, body map[string]any, secrets []string) error {
	var aucID int
	err := db.QueryRowContext(ctx, `SELECT auc_id FROM subscriber WHERE imsi = ?`, imsi).Scan(&aucID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("HSS database: %w", err)
	}
	return redact(s.hss.patch(ctx, "/auc/"+strconv.Itoa(aucID), body), secrets...)
}
