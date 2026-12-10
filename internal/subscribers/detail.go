package subscribers

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The records below mirror pyHSS 2.0.2's auc, subscriber and
// ims_subscriber tables (lib/database.py) column for column, minus the
// AuC's secret columns. A nil pointer is a NULL column.

// AUCRecord is the SIM's AuC record without ki, opc, pin1, pin2, puk1,
// puk2, adm1, kid, psk and des (see SecretState for those).
type AUCRecord struct {
	AucID        int     `json:"auc_id"`
	IMSI         *string `json:"imsi"`
	ICCID        *string `json:"iccid"`
	AMF          string  `json:"amf" doc:"Authentication management field"`
	SQN          *int64  `json:"sqn" doc:"Authentication sequence number; pyHSS advances it by 100 per batch of vectors"`
	BatchName    *string `json:"batch_name"`
	SIMVendor    *string `json:"sim_vendor"`
	ESIM         *bool   `json:"esim"`
	LPA          *string `json:"lpa" doc:"LPA activation code / URL for the eSIM"`
	Algo         *string `json:"algo" doc:"2G algorithm: 1 COMP128v1, 2 COMP128v2, 3 COMP128v3, other: 2G values derived from Milenage"`
	Misc1        *string `json:"misc1"`
	Misc2        *string `json:"misc2"`
	Misc3        *string `json:"misc3"`
	Misc4        *string `json:"misc4"`
	LastModified *string `json:"last_modified"`
}

// SecretState says which write-only AuC values are set. The values
// themselves are never read by EasyIMS.
type SecretState struct {
	Ki   bool `json:"ki"`
	OPc  bool `json:"opc"`
	PIN1 bool `json:"pin1"`
	PIN2 bool `json:"pin2"`
	PUK1 bool `json:"puk1"`
	PUK2 bool `json:"puk2"`
	ADM1 bool `json:"adm1"`
	KID  bool `json:"kid"`
	PSK  bool `json:"psk"`
	DES  bool `json:"des"`
}

// SubscriberRecord is pyHSS's subscriber record (EPC/5GC subscription).
type SubscriberRecord struct {
	SubscriberID                int        `json:"subscriber_id"`
	IMSI                        *string    `json:"imsi"`
	Enabled                     *bool      `json:"enabled"`
	AucID                       int        `json:"auc_id"`
	DefaultAPN                  int        `json:"default_apn"`
	APNList                     string     `json:"apn_list"`
	MSISDN                      *string    `json:"msisdn"`
	UEAMBRDL                    *int64     `json:"ue_ambr_dl"`
	UEAMBRUL                    *int64     `json:"ue_ambr_ul"`
	NAM                         *int64     `json:"nam" doc:"Network access mode: 0 packet and circuit, 2 packet only"`
	RoamingEnabled              *bool      `json:"roaming_enabled"`
	RoamingRuleList             *string    `json:"roaming_rule_list"`
	SubscribedRAUTAUTimer       *int64     `json:"subscribed_rau_tau_timer"`
	ServingMME                  *string    `json:"serving_mme"`
	ServingMMETimestamp         *time.Time `json:"serving_mme_timestamp"`
	ServingMMERealm             *string    `json:"serving_mme_realm"`
	ServingMMEPeer              *string    `json:"serving_mme_peer"`
	ServingMSC                  *string    `json:"serving_msc"`
	ServingMSCTimestamp         *time.Time `json:"serving_msc_timestamp"`
	ServingVLR                  *string    `json:"serving_vlr"`
	ServingVLRTimestamp         *time.Time `json:"serving_vlr_timestamp"`
	ServingSGSN                 *string    `json:"serving_sgsn"`
	ServingSGSNTimestamp        *time.Time `json:"serving_sgsn_timestamp"`
	LastSeenECI                 *string    `json:"last_seen_eci"`
	LastSeenENodeBID            *string    `json:"last_seen_enodeb_id"`
	LastSeenCellID              *string    `json:"last_seen_cell_id"`
	LastSeenTAC                 *string    `json:"last_seen_tac"`
	LastSeenMCC                 *string    `json:"last_seen_mcc"`
	LastSeenMNC                 *string    `json:"last_seen_mnc"`
	LastLocationUpdateTimestamp *time.Time `json:"last_location_update_timestamp"`
	LastModified                *string    `json:"last_modified"`
}

// IMSRecord is pyHSS's ims_subscriber record.
type IMSRecord struct {
	IMSSubscriberID    int        `json:"ims_subscriber_id"`
	MSISDN             *string    `json:"msisdn"`
	MSISDNList         *string    `json:"msisdn_list"`
	IMSI               *string    `json:"imsi"`
	IFCPath            *string    `json:"ifc_path"`
	PCSCF              *string    `json:"pcscf"`
	PCSCFRealm         *string    `json:"pcscf_realm"`
	PCSCFActiveSession *string    `json:"pcscf_active_session"`
	PCSCFTimestamp     *time.Time `json:"pcscf_timestamp"`
	PCSCFPeer          *string    `json:"pcscf_peer"`
	XCAPProfile        *string    `json:"xcap_profile" doc:"Sh user data (XML); pyHSS also stores Sh-PUR updates here"`
	ShProfile          *string    `json:"sh_profile" doc:"Deprecated; when set, pyHSS reads it instead of xcap_profile"`
	SCSCF              *string    `json:"scscf"`
	SCSCFTimestamp     *time.Time `json:"scscf_timestamp"`
	SCSCFRealm         *string    `json:"scscf_realm"`
	SCSCFPeer          *string    `json:"scscf_peer"`
	ShTemplatePath     *string    `json:"sh_template_path"`
	LastModified       *string    `json:"last_modified"`
}

// APNInfo is an APN from pyHSS's apn table.
type APNInfo struct {
	APNID                      int     `json:"apn_id"`
	APN                        string  `json:"apn"`
	IPVersion                  *int64  `json:"ip_version" doc:"0 IPv4, 1 IPv6, 2 IPv4v6, 3 IPv4 or IPv6"`
	QCI                        *int64  `json:"qci"`
	ARPPriority                *int64  `json:"arp_priority"`
	ARPPreemptionCapability    *bool   `json:"arp_preemption_capability"`
	ARPPreemptionVulnerability *bool   `json:"arp_preemption_vulnerability"`
	AMBRDL                     int64   `json:"apn_ambr_dl"`
	AMBRUL                     int64   `json:"apn_ambr_ul"`
	PGWAddress                 *string `json:"pgw_address"`
	SGWAddress                 *string `json:"sgw_address"`
	ChargingCharacteristics    *string `json:"charging_characteristics"`
}

// RoamingRuleInfo is a roaming rule with its roaming network.
type RoamingRuleInfo struct {
	RoamingRuleID    int     `json:"roaming_rule_id"`
	RoamingNetworkID *int64  `json:"roaming_network_id"`
	NetworkName      *string `json:"network_name"`
	MCC              *string `json:"mcc"`
	MNC              *string `json:"mnc"`
	Preference       *int64  `json:"preference"`
	Allow            *bool   `json:"allow"`
	Enabled          *bool   `json:"enabled"`
}

// ServingAPN is an active PDN session pyHSS knows about (from Gx).
type ServingAPN struct {
	ServingAPNID        int        `json:"serving_apn_id"`
	APNID               *int64     `json:"apn_id"`
	APN                 *string    `json:"apn"`
	PCRFSessionID       *string    `json:"pcrf_session_id"`
	UEIP                *string    `json:"subscriber_routing" doc:"IP address allocated to the UE"`
	IPVersion           *int64     `json:"ip_version"`
	ServingPGW          *string    `json:"serving_pgw"`
	ServingPGWTimestamp *time.Time `json:"serving_pgw_timestamp"`
	ServingPGWRealm     *string    `json:"serving_pgw_realm"`
	ServingPGWPeer      *string    `json:"serving_pgw_peer"`
}

// StaticIP is a subscriber_routing entry: a fixed UE address on an APN.
type StaticIP struct {
	SubscriberRoutingID int     `json:"subscriber_routing_id"`
	APNID               *int64  `json:"apn_id"`
	APN                 *string `json:"apn"`
	IPVersion           *int64  `json:"ip_version"`
	IPAddress           *string `json:"ip_address"`
}

// SubscriberDetail is everything pyHSS holds about a subscriber except
// key material.
type SubscriberDetail struct {
	IMSI         string            `json:"imsi"`
	MSISDN       string            `json:"msisdn"`
	ExtraMSISDNs []string          `json:"extra_msisdns"`
	Enabled      bool              `json:"enabled"`
	Registered   bool              `json:"registered" doc:"An S-CSCF is assigned (the UE is IMS-registered)"`
	AUC          AUCRecord         `json:"auc"`
	Secrets      SecretState       `json:"secrets" doc:"Which write-only values are set; the values are never returned"`
	Subscriber   SubscriberRecord  `json:"subscriber"`
	IMS          *IMSRecord        `json:"ims,omitempty" doc:"Absent if pyHSS has no IMS record for the IMSI"`
	APNs         []APNInfo         `json:"apns" doc:"The subscriber's APNs, default first"`
	MissingAPNs  []int             `json:"missing_apns" doc:"APN ids in apn_list that don't exist"`
	RoamingRules []RoamingRuleInfo `json:"roaming_rules" doc:"The subscriber's roaming rules"`
	ServingAPNs  []ServingAPN      `json:"serving_apns"`
	StaticIPs    []StaticIP        `json:"static_ips"`
}

// TemplateFile is an iFC or Sh template pyHSS can load.
type TemplateFile struct {
	Path string `json:"path" doc:"Value for ifc_path / sh_template_path (pyHSS resolves it from /opt)"`
	Name string `json:"name"`
}

// SubscriberOptions are the choices for a subscriber's references.
type SubscriberOptions struct {
	APNs              []APNInfo         `json:"apns"`
	RoamingRules      []RoamingRuleInfo `json:"roaming_rules"`
	IFCTemplates      []TemplateFile    `json:"ifc_templates"`
	ShTemplates       []TemplateFile    `json:"sh_templates"`
	DefaultIFC        string            `json:"default_ifc"`
	DefaultShTemplate string            `json:"default_sh_template"`
}

// pyHSS loads templates with a Jinja loader rooted at the parent of its
// working directory (/opt/pyhss), so /opt/pyhss/x.xml is "pyhss/x.xml".
const (
	templateDir       = "/opt/pyhss"
	templatePrefix    = "pyhss/"
	defaultIFC        = "pyhss/default_ifc.xml"
	defaultShTemplate = "pyhss/default_sh_user_data.xml"
)

// The AuC columns read, and presence checks for the secret ones: the
// secret values never leave the database.
const aucCols = `auc_id, imsi, iccid, amf, sqn, batch_name, sim_vendor, esim, lpa, algo, misc1, misc2, misc3, misc4, last_modified,
	(ki IS NOT NULL AND ki <> ''), (opc IS NOT NULL AND opc <> ''),
	(pin1 IS NOT NULL AND pin1 <> ''), (pin2 IS NOT NULL AND pin2 <> ''),
	(puk1 IS NOT NULL AND puk1 <> ''), (puk2 IS NOT NULL AND puk2 <> ''),
	(adm1 IS NOT NULL AND adm1 <> ''), (kid IS NOT NULL AND kid <> ''),
	(psk IS NOT NULL AND psk <> ''), (des IS NOT NULL AND des <> '')`

const subCols = `subscriber_id, imsi, enabled, auc_id, default_apn, apn_list, msisdn, ue_ambr_dl, ue_ambr_ul, nam,
	roaming_enabled, roaming_rule_list, subscribed_rau_tau_timer, serving_mme, serving_mme_timestamp, serving_mme_realm,
	serving_mme_peer, serving_msc, serving_msc_timestamp, serving_vlr, serving_vlr_timestamp, serving_sgsn,
	serving_sgsn_timestamp, last_seen_eci, last_seen_enodeb_id, last_seen_cell_id, last_seen_tac, last_seen_mcc,
	last_seen_mnc, last_location_update_timestamp, last_modified`

const imsCols = `ims_subscriber_id, msisdn, msisdn_list, imsi, ifc_path, pcscf, pcscf_realm, pcscf_active_session,
	pcscf_timestamp, pcscf_peer, xcap_profile, sh_profile, scscf, scscf_timestamp, scscf_realm, scscf_peer,
	sh_template_path, last_modified`

type scanner interface{ Scan(...any) error }

func scanAUC(r scanner) (AUCRecord, SecretState, error) {
	var a AUCRecord
	var k SecretState
	err := r.Scan(&a.AucID, &a.IMSI, &a.ICCID, &a.AMF, &a.SQN, &a.BatchName, &a.SIMVendor, &a.ESIM, &a.LPA, &a.Algo,
		&a.Misc1, &a.Misc2, &a.Misc3, &a.Misc4, &a.LastModified,
		&k.Ki, &k.OPc, &k.PIN1, &k.PIN2, &k.PUK1, &k.PUK2, &k.ADM1, &k.KID, &k.PSK, &k.DES)
	return a, k, err
}

func scanSubscriberRecord(r scanner) (SubscriberRecord, error) {
	var x SubscriberRecord
	err := r.Scan(&x.SubscriberID, &x.IMSI, &x.Enabled, &x.AucID, &x.DefaultAPN, &x.APNList, &x.MSISDN, &x.UEAMBRDL,
		&x.UEAMBRUL, &x.NAM, &x.RoamingEnabled, &x.RoamingRuleList, &x.SubscribedRAUTAUTimer, &x.ServingMME,
		&x.ServingMMETimestamp, &x.ServingMMERealm, &x.ServingMMEPeer, &x.ServingMSC, &x.ServingMSCTimestamp,
		&x.ServingVLR, &x.ServingVLRTimestamp, &x.ServingSGSN, &x.ServingSGSNTimestamp, &x.LastSeenECI,
		&x.LastSeenENodeBID, &x.LastSeenCellID, &x.LastSeenTAC, &x.LastSeenMCC, &x.LastSeenMNC,
		&x.LastLocationUpdateTimestamp, &x.LastModified)
	return x, err
}

func scanIMSRecord(r scanner) (IMSRecord, error) {
	var x IMSRecord
	err := r.Scan(&x.IMSSubscriberID, &x.MSISDN, &x.MSISDNList, &x.IMSI, &x.IFCPath, &x.PCSCF, &x.PCSCFRealm,
		&x.PCSCFActiveSession, &x.PCSCFTimestamp, &x.PCSCFPeer, &x.XCAPProfile, &x.ShProfile, &x.SCSCF,
		&x.SCSCFTimestamp, &x.SCSCFRealm, &x.SCSCFPeer, &x.ShTemplatePath, &x.LastModified)
	return x, err
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// splitIDs parses a pyHSS comma-separated id list ("1,2,3"). Entries that
// aren't numbers are dropped.
func splitIDs(s string) []int {
	out := []int{}
	for _, f := range strings.Split(s, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func joinIDs(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	return strings.Join(parts, ",")
}

// summarize fills the top-level fields from the records.
func (d *SubscriberDetail) summarize() {
	d.IMSI = str(d.Subscriber.IMSI)
	d.Enabled = d.Subscriber.Enabled == nil || *d.Subscriber.Enabled // pyHSS treats NULL as enabled
	d.MSISDN = str(d.Subscriber.MSISDN)
	list := ""
	if d.IMS != nil {
		if m := str(d.IMS.MSISDN); m != "" {
			d.MSISDN = m
		}
		list = str(d.IMS.MSISDNList)
		d.Registered = str(d.IMS.SCSCF) != ""
	}
	d.ExtraMSISDNs = []string{}
	for _, m := range strings.Split(list, ",") {
		if m = strings.TrimSpace(m); m != "" && m != d.MSISDN {
			d.ExtraMSISDNs = append(d.ExtraMSISDNs, m)
		}
	}
}

// resolve maps the subscriber's APN and roaming rule ids to the records.
func (d *SubscriberDetail) resolve(apns []APNInfo, rules []RoamingRuleInfo) {
	byID := map[int]APNInfo{}
	for _, a := range apns {
		byID[a.APNID] = a
	}
	d.APNs, d.MissingAPNs = []APNInfo{}, []int{}
	seen := map[int]bool{}
	for _, id := range append([]int{d.Subscriber.DefaultAPN}, splitIDs(d.Subscriber.APNList)...) {
		if seen[id] {
			continue
		}
		seen[id] = true
		if a, ok := byID[id]; ok {
			d.APNs = append(d.APNs, a)
		} else {
			d.MissingAPNs = append(d.MissingAPNs, id)
		}
	}
	ruleByID := map[int]RoamingRuleInfo{}
	for _, r := range rules {
		ruleByID[r.RoamingRuleID] = r
	}
	d.RoamingRules = []RoamingRuleInfo{}
	for _, id := range splitIDs(str(d.Subscriber.RoamingRuleList)) {
		if r, ok := ruleByID[id]; ok {
			d.RoamingRules = append(d.RoamingRules, r)
		}
	}
}

func (s *Service) allAPNs(ctx context.Context, db *sql.DB) ([]APNInfo, error) {
	rows, err := db.QueryContext(ctx, `SELECT apn_id, apn, ip_version, qci, arp_priority, arp_preemption_capability,
		arp_preemption_vulnerability, apn_ambr_dl, apn_ambr_ul, pgw_address, sgw_address, charging_characteristics
		FROM apn ORDER BY apn_id`)
	if err != nil {
		return nil, fmt.Errorf("HSS database: %w", err)
	}
	defer rows.Close()
	out := []APNInfo{}
	for rows.Next() {
		var a APNInfo
		if err := rows.Scan(&a.APNID, &a.APN, &a.IPVersion, &a.QCI, &a.ARPPriority, &a.ARPPreemptionCapability,
			&a.ARPPreemptionVulnerability, &a.AMBRDL, &a.AMBRUL, &a.PGWAddress, &a.SGWAddress, &a.ChargingCharacteristics); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Service) allRoamingRules(ctx context.Context, db *sql.DB) ([]RoamingRuleInfo, error) {
	rows, err := db.QueryContext(ctx, `SELECT r.roaming_rule_id, r.roaming_network_id, n.name, n.mcc, n.mnc, n.preference,
		r.allow, r.enabled FROM roaming_rule r LEFT JOIN roaming_network n ON n.roaming_network_id = r.roaming_network_id
		ORDER BY r.roaming_rule_id`)
	if err != nil {
		return nil, fmt.Errorf("HSS database: %w", err)
	}
	defer rows.Close()
	out := []RoamingRuleInfo{}
	for rows.Next() {
		var r RoamingRuleInfo
		if err := rows.Scan(&r.RoamingRuleID, &r.RoamingNetworkID, &r.NetworkName, &r.MCC, &r.MNC, &r.Preference,
			&r.Allow, &r.Enabled); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// load reads all of a subscriber's records.
func (s *Service) load(ctx context.Context, db *sql.DB, imsi string) (*SubscriberDetail, error) {
	d := &SubscriberDetail{}
	var err error
	d.Subscriber, err = scanSubscriberRecord(db.QueryRowContext(ctx, `SELECT `+subCols+` FROM subscriber WHERE imsi = ?`, imsi))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("HSS database: %w", err)
	}
	d.AUC, d.Secrets, err = scanAUC(db.QueryRowContext(ctx, `SELECT `+aucCols+` FROM auc WHERE auc_id = ?`, d.Subscriber.AucID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("HSS database: subscriber %s refers to a missing AuC record %d", imsi, d.Subscriber.AucID)
	}
	if err != nil {
		return nil, fmt.Errorf("HSS database: %w", err)
	}
	ims, err := scanIMSRecord(db.QueryRowContext(ctx, `SELECT `+imsCols+` FROM ims_subscriber WHERE imsi = ? ORDER BY ims_subscriber_id LIMIT 1`, imsi))
	switch {
	case err == nil:
		d.IMS = &ims
	case !errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("HSS database: %w", err)
	}

	apns, err := s.allAPNs(ctx, db)
	if err != nil {
		return nil, err
	}
	rules, err := s.allRoamingRules(ctx, db)
	if err != nil {
		return nil, err
	}
	d.resolve(apns, rules)

	d.ServingAPNs = []ServingAPN{}
	rows, err := db.QueryContext(ctx, `SELECT sa.serving_apn_id, sa.apn, a.apn, sa.pcrf_session_id, sa.subscriber_routing,
		sa.ip_version, sa.serving_pgw, sa.serving_pgw_timestamp, sa.serving_pgw_realm, sa.serving_pgw_peer
		FROM serving_apn sa LEFT JOIN apn a ON a.apn_id = sa.apn WHERE sa.subscriber_id = ? ORDER BY sa.serving_apn_id`,
		d.Subscriber.SubscriberID)
	if err != nil {
		return nil, fmt.Errorf("HSS database: %w", err)
	}
	for rows.Next() {
		var x ServingAPN
		if err := rows.Scan(&x.ServingAPNID, &x.APNID, &x.APN, &x.PCRFSessionID, &x.UEIP, &x.IPVersion, &x.ServingPGW,
			&x.ServingPGWTimestamp, &x.ServingPGWRealm, &x.ServingPGWPeer); err != nil {
			rows.Close()
			return nil, err
		}
		d.ServingAPNs = append(d.ServingAPNs, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	d.StaticIPs = []StaticIP{}
	rows, err = db.QueryContext(ctx, `SELECT r.subscriber_routing_id, r.apn_id, a.apn, r.ip_version, r.ip_address
		FROM subscriber_routing r LEFT JOIN apn a ON a.apn_id = r.apn_id WHERE r.subscriber_id = ? ORDER BY r.subscriber_routing_id`,
		d.Subscriber.SubscriberID)
	if err != nil {
		return nil, fmt.Errorf("HSS database: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var x StaticIP
		if err := rows.Scan(&x.SubscriberRoutingID, &x.APNID, &x.APN, &x.IPVersion, &x.IPAddress); err != nil {
			return nil, err
		}
		d.StaticIPs = append(d.StaticIPs, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	d.summarize()
	return d, nil
}

// Detail returns everything pyHSS holds about a subscriber, without key
// material.
func (s *Service) Detail(ctx context.Context, imsi string) (*SubscriberDetail, error) {
	db, err := s.conn(ctx)
	if err != nil {
		return nil, err
	}
	return s.load(ctx, db, imsi)
}

// Options lists the APNs, roaming rules and templates a subscriber can use.
func (s *Service) Options(ctx context.Context) (*SubscriberOptions, error) {
	db, err := s.conn(ctx)
	if err != nil {
		return nil, err
	}
	o := &SubscriberOptions{DefaultIFC: defaultIFC, DefaultShTemplate: defaultShTemplate}
	if o.APNs, err = s.allAPNs(ctx, db); err != nil {
		return nil, err
	}
	if o.RoamingRules, err = s.allRoamingRules(ctx, db); err != nil {
		return nil, err
	}
	o.IFCTemplates, o.ShTemplates = s.templates()
	return o, nil
}

var templateNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,200}\.xml$`)

// templates lists the iFC and Sh templates in pyHSS's directory, telling
// them apart by their root element.
func (s *Service) templates() (ifc, sh []TemplateFile) {
	ifc, sh = []TemplateFile{}, []TemplateFile{}
	dir := s.tmplDir
	if dir == "" {
		dir = templateDir
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ifc, sh
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !templateNameRe.MatchString(e.Name()) {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		head, _ := io.ReadAll(io.LimitReader(f, 64<<10))
		_ = f.Close()
		t := TemplateFile{Path: templatePrefix + e.Name(), Name: e.Name()}
		switch {
		case bytes.Contains(head, []byte("<IMSSubscription")):
			ifc = append(ifc, t)
		case bytes.Contains(head, []byte("<Sh-Data")):
			sh = append(sh, t)
		}
	}
	sort.Slice(ifc, func(i, j int) bool { return ifc[i].Path < ifc[j].Path })
	sort.Slice(sh, func(i, j int) bool { return sh[i].Path < sh[j].Path })
	return ifc, sh
}
