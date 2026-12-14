package subscribers

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Subscriber backups (internal/subbackup) are the one place EasyIMS reads
// key material back out of pyHSS: K, OPc and the SIM's other write-only
// values go into the backup archive, which is encrypted before it leaves
// memory. Nothing here logs, audits or returns a key outside a
// BackupRecord, and a BackupRecord is never serialized except into an
// encrypted backup.

// BackupRecord is one subscriber as a subscriber backup holds it.
type BackupRecord struct {
	IMSI         string   `json:"imsi"`
	MSISDN       string   `json:"msisdn"`
	ExtraMSISDNs []string `json:"extra_msisdns"`
	Enabled      bool     `json:"enabled"`

	// Authentication (auc).
	Ki  string `json:"ki"`
	OPc string `json:"opc"`
	AMF string `json:"amf"`
	SQN int64  `json:"sqn"`

	// The SIM's other write-only values; empty when not set.
	PIN1 string `json:"pin1,omitempty"`
	PIN2 string `json:"pin2,omitempty"`
	PUK1 string `json:"puk1,omitempty"`
	PUK2 string `json:"puk2,omitempty"`
	ADM1 string `json:"adm1,omitempty"`
	KID  string `json:"kid,omitempty"`
	PSK  string `json:"psk,omitempty"`
	DES  string `json:"des,omitempty"`

	// SIM (auc).
	ICCID     string `json:"iccid,omitempty"`
	BatchName string `json:"batch_name,omitempty"`
	SIMVendor string `json:"sim_vendor,omitempty"`
	ESIM      bool   `json:"esim,omitempty"`
	LPA       string `json:"lpa,omitempty"`
	Algo      string `json:"algo,omitempty"`
	Misc1     string `json:"misc1,omitempty"`
	Misc2     string `json:"misc2,omitempty"`
	Misc3     string `json:"misc3,omitempty"`
	Misc4     string `json:"misc4,omitempty"`

	// Packet core (subscriber). APNs are by name, the default first: ids
	// differ between hosts.
	APNs                  []string         `json:"apns"`
	UEAMBRDL              *int64           `json:"ue_ambr_dl,omitempty"`
	UEAMBRUL              *int64           `json:"ue_ambr_ul,omitempty"`
	NAM                   *int64           `json:"nam,omitempty"`
	RoamingEnabled        *bool            `json:"roaming_enabled,omitempty"`
	RoamingRules          []RoamingRuleRef `json:"roaming_rules,omitempty"`
	SubscribedRAUTAUTimer *int64           `json:"subscribed_rau_tau_timer,omitempty"`

	// IMS (ims_subscriber); IMS is false when pyHSS has no IMS record.
	IMS            bool   `json:"ims"`
	IFCPath        string `json:"ifc_path,omitempty"`
	ShTemplatePath string `json:"sh_template_path,omitempty"`
	XCAPProfile    string `json:"xcap_profile,omitempty"`
	ShProfile      string `json:"sh_profile,omitempty"`
}

// RoamingRuleRef names a roaming rule by its network, since rule ids
// differ between hosts.
type RoamingRuleRef struct {
	Network string `json:"network"`
	MCC     string `json:"mcc"`
	MNC     string `json:"mnc"`
	Allow   bool   `json:"allow"`
}

func ns(p sql.NullString) string { return strings.TrimSpace(p.String) }

func ni(p sql.NullInt64) *int64 {
	if !p.Valid {
		return nil
	}
	v := p.Int64
	return &v
}

func nb(p sql.NullBool) *bool {
	if !p.Valid {
		return nil
	}
	v := p.Bool
	return &v
}

// ExportAll reads every subscriber with its key material, ordered by IMSI.
func (s *Service) ExportAll(ctx context.Context) ([]BackupRecord, error) {
	db, err := s.conn(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.export(ctx, db, "")
	if err != nil {
		return nil, err
	}
	// The built-in test phone's lines are made again by its first run.
	if syn := s.syntheticIMSIs(ctx); len(syn) > 0 {
		keep := all[:0]
		for _, r := range all {
			if !slices.Contains(syn, r.IMSI) {
				keep = append(keep, r)
			}
		}
		all = keep
	}
	return all, nil
}

// export reads one subscriber (imsi) or all of them ("").
func (s *Service) export(ctx context.Context, db *sql.DB, imsi string) ([]BackupRecord, error) {
	apns, err := s.allAPNs(ctx, db)
	if err != nil {
		return nil, err
	}
	apnName := map[int]string{}
	for _, a := range apns {
		apnName[a.APNID] = a.APN
	}
	rules, err := s.allRoamingRules(ctx, db)
	if err != nil {
		return nil, err
	}
	ruleRef := map[int]RoamingRuleRef{}
	for _, r := range rules {
		ruleRef[r.RoamingRuleID] = refOf(r)
	}
	rows, err := db.QueryContext(ctx, `SELECT s.imsi, s.enabled, s.default_apn, s.apn_list, s.msisdn, s.ue_ambr_dl, s.ue_ambr_ul, s.nam,
		s.roaming_enabled, s.roaming_rule_list, s.subscribed_rau_tau_timer,
		a.ki, a.opc, a.amf, a.sqn, a.iccid, a.batch_name, a.sim_vendor, a.esim, a.lpa, a.algo, a.misc1, a.misc2, a.misc3, a.misc4,
		a.pin1, a.pin2, a.puk1, a.puk2, a.adm1, a.kid, a.psk, a.des,
		i.ims_subscriber_id, i.msisdn, i.msisdn_list, i.ifc_path, i.sh_template_path, i.xcap_profile, i.sh_profile
		FROM subscriber s JOIN auc a ON a.auc_id = s.auc_id LEFT JOIN ims_subscriber i ON i.imsi = s.imsi
		WHERE ? = '' OR s.imsi = ? ORDER BY s.imsi, i.ims_subscriber_id`, imsi, imsi)
	if err != nil {
		return nil, fmt.Errorf("HSS database: %w", err)
	}
	defer rows.Close()
	out := []BackupRecord{}
	for rows.Next() {
		var (
			subIMSI, apnList                              string
			enabled, roaming, esim                        sql.NullBool
			defAPN                                        int
			msisdn, ruleList, ki, opc, amf, iccid, batch  sql.NullString
			vendor, lpa, algo, m1, m2, m3, m4             sql.NullString
			pin1, pin2, puk1, puk2, adm1, kid, psk, des   sql.NullString
			ambrDL, ambrUL, nam, rau, sqn, imsID          sql.NullInt64
			imsMSISDN, imsList, ifc, shTmpl, xcap, shProf sql.NullString
		)
		if err := rows.Scan(&subIMSI, &enabled, &defAPN, &apnList, &msisdn, &ambrDL, &ambrUL, &nam, &roaming, &ruleList, &rau,
			&ki, &opc, &amf, &sqn, &iccid, &batch, &vendor, &esim, &lpa, &algo, &m1, &m2, &m3, &m4,
			&pin1, &pin2, &puk1, &puk2, &adm1, &kid, &psk, &des,
			&imsID, &imsMSISDN, &imsList, &ifc, &shTmpl, &xcap, &shProf); err != nil {
			return nil, fmt.Errorf("HSS database: %w", err)
		}
		if n := len(out); n > 0 && out[n-1].IMSI == subIMSI {
			continue // a second IMS record: pyHSS uses the first
		}
		r := BackupRecord{IMSI: subIMSI, Enabled: !enabled.Valid || enabled.Bool, Ki: strings.ToUpper(ns(ki)), OPc: strings.ToUpper(ns(opc)),
			AMF: strings.ToUpper(ns(amf)), SQN: sqn.Int64,
			PIN1: ns(pin1), PIN2: ns(pin2), PUK1: ns(puk1), PUK2: ns(puk2), ADM1: ns(adm1), KID: ns(kid), PSK: ns(psk), DES: ns(des),
			ICCID: ns(iccid), BatchName: ns(batch), SIMVendor: ns(vendor), ESIM: esim.Valid && esim.Bool, LPA: ns(lpa), Algo: ns(algo),
			Misc1: ns(m1), Misc2: ns(m2), Misc3: ns(m3), Misc4: ns(m4),
			UEAMBRDL: ni(ambrDL), UEAMBRUL: ni(ambrUL), NAM: ni(nam), RoamingEnabled: nb(roaming), SubscribedRAUTAUTimer: ni(rau),
			APNs: []string{}, ExtraMSISDNs: []string{}}
		seen := map[int]bool{}
		for _, id := range append([]int{defAPN}, splitIDs(apnList)...) {
			if name, ok := apnName[id]; ok && !seen[id] {
				seen[id] = true
				r.APNs = append(r.APNs, name)
			}
		}
		for _, id := range splitIDs(ruleList.String) {
			if ref, ok := ruleRef[id]; ok {
				r.RoamingRules = append(r.RoamingRules, ref)
			}
		}
		r.MSISDN = ns(msisdn)
		if imsID.Valid {
			r.IMS = true
			if m := ns(imsMSISDN); m != "" {
				r.MSISDN = m
			}
			for _, m := range strings.Split(imsList.String, ",") {
				if m = strings.TrimSpace(m); m != "" && m != r.MSISDN && !slices.Contains(r.ExtraMSISDNs, m) {
					r.ExtraMSISDNs = append(r.ExtraMSISDNs, m)
				}
			}
			r.IFCPath, r.ShTemplatePath, r.XCAPProfile, r.ShProfile = ns(ifc), ns(shTmpl), xcap.String, shProf.String
			if strings.TrimSpace(r.XCAPProfile) == "" {
				r.XCAPProfile = ""
			}
			if strings.TrimSpace(r.ShProfile) == "" {
				r.ShProfile = ""
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func refOf(r RoamingRuleInfo) RoamingRuleRef {
	return RoamingRuleRef{Network: str(r.NetworkName), MCC: str(r.MCC), MNC: str(r.MNC), Allow: r.Allow != nil && *r.Allow}
}

// Differences lists the fields in which b (from a backup) and cur (on this
// host) differ, by name; key material shows as "keys" and "SIM secrets",
// never as values. The SQN is not compared: it advances with every
// authentication, and a restore never moves it back.
func Differences(b, cur BackupRecord) []string {
	var out []string
	add := func(name string, differ bool) {
		if differ {
			out = append(out, name)
		}
	}
	add("msisdn", b.MSISDN != cur.MSISDN)
	add("extra_msisdns", !sameSet(b.ExtraMSISDNs, cur.ExtraMSISDNs))
	add("enabled", b.Enabled != cur.Enabled)
	add("keys", !strings.EqualFold(b.Ki, cur.Ki) || !strings.EqualFold(b.OPc, cur.OPc))
	add("amf", !strings.EqualFold(b.AMF, cur.AMF))
	add("sim_secrets", !strings.EqualFold(b.PIN1, cur.PIN1) || !strings.EqualFold(b.PIN2, cur.PIN2) || !strings.EqualFold(b.PUK1, cur.PUK1) ||
		!strings.EqualFold(b.PUK2, cur.PUK2) || !strings.EqualFold(b.ADM1, cur.ADM1) || !strings.EqualFold(b.KID, cur.KID) ||
		!strings.EqualFold(b.PSK, cur.PSK) || !strings.EqualFold(b.DES, cur.DES))
	add("iccid", !strings.EqualFold(b.ICCID, cur.ICCID))
	add("batch_name", b.BatchName != cur.BatchName)
	add("sim_vendor", b.SIMVendor != cur.SIMVendor)
	add("esim", b.ESIM != cur.ESIM)
	add("lpa", b.LPA != cur.LPA)
	add("algo", b.Algo != cur.Algo)
	add("misc", b.Misc1 != cur.Misc1 || b.Misc2 != cur.Misc2 || b.Misc3 != cur.Misc3 || b.Misc4 != cur.Misc4)
	add("apns", !slices.Equal(b.APNs, cur.APNs))
	add("ue_ambr", !eqInt(b.UEAMBRDL, cur.UEAMBRDL) || !eqInt(b.UEAMBRUL, cur.UEAMBRUL))
	add("nam", !eqInt(b.NAM, cur.NAM))
	add("roaming", !eqBool(b.RoamingEnabled, cur.RoamingEnabled) || !slices.Equal(b.RoamingRules, cur.RoamingRules))
	add("subscribed_rau_tau_timer", !eqInt(b.SubscribedRAUTAUTimer, cur.SubscribedRAUTAUTimer))
	add("ims_record", b.IMS != cur.IMS)
	add("ifc_path", b.IMS && cur.IMS && b.IFCPath != cur.IFCPath)
	add("sh_template_path", b.IMS && cur.IMS && b.ShTemplatePath != cur.ShTemplatePath)
	add("xcap_profile", b.IMS && cur.IMS && b.XCAPProfile != cur.XCAPProfile)
	add("sh_profile", b.IMS && cur.IMS && b.ShProfile != cur.ShProfile)
	return out
}

func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	sort.Strings(x)
	sort.Strings(y)
	return slices.Equal(x, y)
}

func eqInt(a, b *int64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func eqBool(a, b *bool) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func ptr[T any](v T) *T { return &v }

// RestoreRecord makes this host's subscriber match b: it creates the
// subscriber when cur is nil, or changes what differs from cur. Every
// write goes through pyHSS's API, as edits from the GUI do. References
// this host doesn't have (an APN, a roaming rule, an iFC or Sh template)
// are left as they are and reported in warnings. The SQN is never moved
// back. The error never contains key material.
func (s *Service) RestoreRecord(ctx context.Context, b BackupRecord, cur *BackupRecord) (warnings []string, err error) {
	db, err := s.conn(ctx)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		sqn := b.SQN
		enabled := b.Enabled
		in := Input{IMSI: b.IMSI, MSISDN: b.MSISDN, ExtraMSISDNs: b.ExtraMSISDNs, ICCID: b.ICCID,
			Keys: Keys{Ki: b.Ki, OPc: b.OPc, AMF: b.AMF, SQN: &sqn}, Enabled: &enabled}
		if _, err := s.Create(ctx, in); err != nil {
			return nil, redact(err, b.Ki, b.OPc)
		}
		in.Ki, in.OPc = "", ""
		fresh, err := s.export(ctx, db, b.IMSI)
		if err != nil {
			return nil, err
		}
		if len(fresh) != 1 {
			return nil, fmt.Errorf("subscriber %s: %w after creating it", b.IMSI, ErrNotFound)
		}
		cur = &fresh[0]
	}
	u, warn, err := s.updateFor(ctx, db, b, *cur)
	warnings = append(warnings, warn...)
	if err != nil {
		return warnings, err
	}
	if len(u.Fields()) > 0 {
		if _, _, err := s.update(ctx, db, b.IMSI, u); err != nil {
			return warnings, err
		}
	}
	if !strings.EqualFold(b.Ki, cur.Ki) || !strings.EqualFold(b.OPc, cur.OPc) || !strings.EqualFold(b.AMF, cur.AMF) {
		sqn := max(b.SQN, cur.SQN)
		if err := s.SetKeys(ctx, b.IMSI, Keys{Ki: b.Ki, OPc: b.OPc, AMF: b.AMF, SQN: &sqn}); err != nil {
			return warnings, fmt.Errorf("set keys: %w", redact(err, b.Ki, b.OPc))
		}
	}
	if sec, n := simSecretsFor(b, *cur); n > 0 {
		if _, _, err := s.setSIMSecrets(ctx, db, b.IMSI, sec); err != nil {
			return warnings, fmt.Errorf("set SIM secrets: %w", err)
		}
	}
	return warnings, nil
}

// simSecretsFor is the SetSIMSecrets change that makes cur's SIM secrets
// those of b, and how many it changes.
func simSecretsFor(b, cur BackupRecord) (SIMSecrets, int) {
	var out SIMSecrets
	n := 0
	for _, f := range []struct {
		want, have string
		dst        **string
	}{
		{b.PIN1, cur.PIN1, &out.PIN1}, {b.PIN2, cur.PIN2, &out.PIN2}, {b.PUK1, cur.PUK1, &out.PUK1}, {b.PUK2, cur.PUK2, &out.PUK2},
		{b.ADM1, cur.ADM1, &out.ADM1}, {b.KID, cur.KID, &out.KID}, {b.PSK, cur.PSK, &out.PSK}, {b.DES, cur.DES, &out.DES},
	} {
		if !strings.EqualFold(f.want, f.have) {
			*f.dst = ptr(f.want)
			n++
		}
	}
	return out, n
}

// updateFor is the Update that makes cur's non-secret fields those of b,
// with b's APNs, roaming rules and templates mapped onto this host's.
func (s *Service) updateFor(ctx context.Context, db *sql.DB, b, cur BackupRecord) (Update, []string, error) {
	var u Update
	var warn []string
	if b.MSISDN != cur.MSISDN {
		u.MSISDN = ptr(b.MSISDN)
	}
	if !sameSet(b.ExtraMSISDNs, cur.ExtraMSISDNs) {
		u.ExtraMSISDNs = ptr(slices.Clone(b.ExtraMSISDNs))
	}
	if b.Enabled != cur.Enabled {
		u.Enabled = ptr(b.Enabled)
	}
	str := func(dst **string, want, have string) {
		if want != have {
			*dst = ptr(want)
		}
	}
	str(&u.ICCID, b.ICCID, cur.ICCID)
	str(&u.BatchName, b.BatchName, cur.BatchName)
	str(&u.SIMVendor, b.SIMVendor, cur.SIMVendor)
	str(&u.LPA, b.LPA, cur.LPA)
	str(&u.Algo, b.Algo, cur.Algo)
	str(&u.Misc1, b.Misc1, cur.Misc1)
	str(&u.Misc2, b.Misc2, cur.Misc2)
	str(&u.Misc3, b.Misc3, cur.Misc3)
	str(&u.Misc4, b.Misc4, cur.Misc4)
	if b.ESIM != cur.ESIM {
		u.ESIM = ptr(b.ESIM)
	}
	if b.UEAMBRDL != nil && !eqInt(b.UEAMBRDL, cur.UEAMBRDL) {
		u.UEAMBRDL = ptr(*b.UEAMBRDL)
	}
	if b.UEAMBRUL != nil && !eqInt(b.UEAMBRUL, cur.UEAMBRUL) {
		u.UEAMBRUL = ptr(*b.UEAMBRUL)
	}
	if b.NAM != nil && !eqInt(b.NAM, cur.NAM) {
		u.NAM = ptr(int(*b.NAM))
	}
	if b.RoamingEnabled != nil && !eqBool(b.RoamingEnabled, cur.RoamingEnabled) {
		u.RoamingEnabled = ptr(*b.RoamingEnabled)
	}
	if b.SubscribedRAUTAUTimer != nil && !eqInt(b.SubscribedRAUTAUTimer, cur.SubscribedRAUTAUTimer) {
		u.SubscribedRAUTAUTimer = ptr(*b.SubscribedRAUTAUTimer)
	}
	if len(b.APNs) > 0 && !slices.Equal(b.APNs, cur.APNs) {
		apns, err := s.allAPNs(ctx, db)
		if err != nil {
			return u, warn, err
		}
		byName := map[string]int{}
		for _, a := range apns {
			if _, dup := byName[a.APN]; !dup {
				byName[a.APN] = a.APNID
			}
		}
		var ids []int
		var missing []string
		for _, n := range b.APNs {
			if id, ok := byName[n]; ok {
				ids = append(ids, id)
			} else {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			warn = append(warn, fmt.Sprintf("APN %s doesn't exist on this host: the APNs were left as they are", strings.Join(missing, ", ")))
		} else {
			u.DefaultAPN, u.APNList = ptr(ids[0]), ptr(ids)
		}
	}
	if !slices.Equal(b.RoamingRules, cur.RoamingRules) {
		rules, err := s.allRoamingRules(ctx, db)
		if err != nil {
			return u, warn, err
		}
		var ids []int
		ok := true
		for _, want := range b.RoamingRules {
			found := false
			for _, r := range rules {
				if refOf(r) == want {
					ids, found = append(ids, r.RoamingRuleID), true
					break
				}
			}
			ok = ok && found
		}
		if ok {
			u.RoamingRules = ptr(ids)
		} else {
			warn = append(warn, "a roaming rule in the backup doesn't exist on this host: the roaming rules were left as they are")
		}
	}
	if b.IMS && !cur.IMS {
		warn = append(warn, "pyHSS has no IMS record for this subscriber: its IMS settings were not restored")
	}
	if b.IMS && cur.IMS {
		ifc, sh := s.templates()
		has := func(list []TemplateFile, p string) bool {
			for _, t := range list {
				if t.Path == p {
					return true
				}
			}
			return false
		}
		if b.IFCPath != cur.IFCPath && b.IFCPath != "" {
			if has(ifc, b.IFCPath) {
				u.IFCPath = ptr(b.IFCPath)
			} else {
				warn = append(warn, fmt.Sprintf("iFC template %s isn't on this host: the iFC was left as it is", b.IFCPath))
			}
		}
		if b.ShTemplatePath != cur.ShTemplatePath && b.ShTemplatePath != "" {
			if has(sh, b.ShTemplatePath) {
				u.ShTemplatePath = ptr(b.ShTemplatePath)
			} else {
				warn = append(warn, fmt.Sprintf("Sh template %s isn't on this host: it was left as it is", b.ShTemplatePath))
			}
		}
		if b.XCAPProfile != cur.XCAPProfile {
			u.XCAPProfile = ptr(b.XCAPProfile)
		}
		if b.ShProfile != cur.ShProfile {
			u.ShProfile = ptr(b.ShProfile)
		}
	}
	return u, warn, nil
}
