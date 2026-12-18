// Package coreimport imports the subscribers of the linked EasyOpen5GS core
// into the IMS HSS: a preview that classifies every core subscriber (no keys
// are fetched for it), and an import that fetches the SIM keys of the chosen
// ones from the core, 100 at a time, and hands them straight to the HSS.
// Keys never reach a log, a job result, an audit entry or an API answer.
package coreimport

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/subscribers"
)

// Core is the part of the link client the import uses.
type Core interface {
	AllSubscribers(ctx context.Context) ([]corelink.SubscriberItem, error)
	Manifest(ctx context.Context) (*corelink.CoreInfo, error)
	Keys(ctx context.Context, imsis []string) (*corelink.KeysResult, error)
	IMSAccess(ctx context.Context, imsis []string) (*corelink.IMSAccessResult, error)
}

// HSS is the part of the subscriber service the import uses.
type HSS interface {
	Get(ctx context.Context, imsi string) (*subscribers.Subscriber, error)
	Find(ctx context.Context, id string) (*subscribers.Subscriber, error)
	List(ctx context.Context, query string, limit, offset int) (*subscribers.Page, error)
	Create(ctx context.Context, in subscribers.Input) (*subscribers.Subscriber, error)
	Overwrite(ctx context.Context, in subscribers.OverwriteInput) (*subscribers.Subscriber, []string, error)
}

// Sync remembers the core's digest of each imported subscriber.
type Sync interface {
	Digests(ctx context.Context, linkID string) (map[string]string, error)
	Put(ctx context.Context, linkID, imsi, digest, action string) error
}

// Hooks keep the services that follow the HSS in step (MMTel, voicemail).
type Hooks interface {
	Created(ctx context.Context, imsi, msisdn string)
	Overwritten(ctx context.Context, imsi, msisdn string)
}

// Statuses of a preview entry.
const (
	StatusNew         = "new"
	StatusExisting    = "existing"
	StatusNotEligible = "not_eligible"
	StatusConflict    = "conflict"
)

// Reasons a subscriber is not eligible or in conflict.
const (
	ReasonNoMSISDN    = "no_msisdn"
	ReasonBadMSISDN   = "bad_msisdn"
	ReasonNoKeys      = "no_keys"
	ReasonBadIMSI     = "bad_imsi"
	ReasonMSISDNInUse = "msisdn_in_use"
)

// CoreEntry is one core subscriber as the preview shows it. It carries no keys.
type CoreEntry struct {
	IMSI           string   `json:"imsi"`
	MSISDNs        []string `json:"msisdns"`
	Status         string   `json:"status" enum:"new,existing,not_eligible,conflict"`
	Reason         string   `json:"reason,omitempty" required:"false" enum:",no_msisdn,bad_msisdn,no_keys,bad_imsi,msisdn_in_use"`
	Holder         string   `json:"holder,omitempty" required:"false" doc:"For msisdn_in_use: the IMSI of the EasyIMS subscriber that has the number"`
	NeedsIMSAccess bool     `json:"needs_ims_access" doc:"The core subscriber has no session on the IMS data network yet"`
	ChangedOnCore  bool     `json:"changed_on_core" doc:"Existing: the core's subscriber differs from what was imported (or it was not imported from the core)"`
	KeyType        string   `json:"key_type,omitempty" required:"false"`
	Digest         string   `json:"-"`
}

// CoreCounts summarises a preview.
type CoreCounts struct {
	Core           int `json:"core" doc:"Subscribers on the core"`
	New            int `json:"new" doc:"Eligible and not in EasyIMS: an import creates them"`
	Existing       int `json:"existing" doc:"Already in EasyIMS: an import skips them, a force overwrite replaces their SIM keys and numbers"`
	NotEligible    int `json:"not_eligible" doc:"Not IMS subscribers: no MSISDN, no keys or a bad IMSI"`
	NoMSISDN       int `json:"no_msisdn" doc:"Of the not eligible: without a phone number (IMS has no number to give them)"`
	Conflict       int `json:"conflict" doc:"A phone number belongs to a different EasyIMS subscriber"`
	NeedsIMSAccess int `json:"needs_ims_access" doc:"Subscribers without an ims session on the core"`
	ChangedOnCore  int `json:"changed_on_core" doc:"Existing subscribers that differ on the core since the last import"`
	OnlyInEasyIMS  int `json:"only_in_easyims" doc:"In EasyIMS but not on the core: never touched"`
}

// CorePreview is the answer of the dry run.
type CorePreview struct {
	LinkID      string      `json:"link_id"`
	CoreVersion string      `json:"core_version,omitempty" required:"false"`
	IMSDNN      string      `json:"ims_dnn" doc:"The core's IMS data network"`
	KeysScope   bool        `json:"keys_scope" doc:"The link may copy SIM keys (subscribers.keys). Off: the preview works, an import does not"`
	CoreCounts  CoreCounts  `json:"counts"`
	Entries     []CoreEntry `json:"entries"`
	At          time.Time   `json:"at"`
}

var (
	imsiRe   = regexp.MustCompile(`^[0-9]{15}$`)
	msisdnRe = regexp.MustCompile(`^[0-9]{1,14}$`)
)

// normMSISDNs normalises the core's numbers (no +, no spaces), dropping
// empty and repeated ones; bad reports a number that is not 1-14 digits.
func normMSISDNs(in []string) (out []string, bad bool) {
	seen := map[string]bool{}
	for _, m := range in {
		m = strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(m), " ", ""), "+")
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		if !msisdnRe.MatchString(m) {
			bad = true
			continue
		}
		out = append(out, m)
	}
	return out, bad
}

// facts are what classify knows about a subscriber besides the core's item.
type facts struct {
	imsDNN   string
	exists   bool
	holderOf func(msisdn string) string // IMSI of another subscriber holding the number
	stored   string                     // digest at the last import ("" none)
}

// classify decides what an import does with one core subscriber (pure).
func classify(it corelink.SubscriberItem, f facts) CoreEntry {
	nums, bad := normMSISDNs(it.MSISDN)
	e := CoreEntry{IMSI: it.IMSI, MSISDNs: nums, KeyType: it.KeyType, Digest: it.Digest}
	if e.MSISDNs == nil {
		e.MSISDNs = []string{}
	}
	e.NeedsIMSAccess = true
	for _, d := range it.DNNs {
		if strings.EqualFold(d, f.imsDNN) {
			e.NeedsIMSAccess = false
		}
	}
	switch {
	case !imsiRe.MatchString(it.IMSI):
		e.Status, e.Reason = StatusNotEligible, ReasonBadIMSI
	case len(nums) == 0 && bad:
		e.Status, e.Reason = StatusNotEligible, ReasonBadMSISDN
	case len(nums) == 0:
		e.Status, e.Reason = StatusNotEligible, ReasonNoMSISDN
	case it.KeyType != "opc" && it.KeyType != "op":
		e.Status, e.Reason = StatusNotEligible, ReasonNoKeys
	default:
		e.Status = StatusNew
		if f.exists {
			e.Status = StatusExisting
			e.ChangedOnCore = f.stored == "" || f.stored != it.Digest
		}
		for _, m := range nums {
			if h := f.holderOf(m); h != "" && h != it.IMSI {
				e.Status, e.Reason, e.Holder = StatusConflict, ReasonMSISDNInUse, h
				break
			}
		}
	}
	if e.Status == StatusNotEligible {
		e.NeedsIMSAccess = false // not an IMS subscriber: nothing to give
	}
	return e
}

func count(entries []CoreEntry, keysScope bool, total, onlyIn int) CoreCounts {
	c := CoreCounts{Core: total, OnlyInEasyIMS: onlyIn}
	for _, e := range entries {
		switch e.Status {
		case StatusNew:
			c.New++
		case StatusExisting:
			c.Existing++
			if e.ChangedOnCore {
				c.ChangedOnCore++
			}
		case StatusNotEligible:
			c.NotEligible++
			if e.Reason == ReasonNoMSISDN {
				c.NoMSISDN++
			}
		case StatusConflict:
			c.Conflict++
		}
		if e.NeedsIMSAccess && (e.Status == StatusNew || e.Status == StatusExisting) {
			c.NeedsIMSAccess++
		}
	}
	return c
}

// Build reads the core's list and the HSS and classifies every subscriber.
// It never fetches keys.
func Build(ctx context.Context, core Core, hss HSS, sync Sync, linkID string, keysScope bool) (*CorePreview, error) {
	info, err := core.Manifest(ctx)
	if err != nil {
		return nil, err
	}
	items, err := core.AllSubscribers(ctx)
	if err != nil {
		return nil, err
	}
	digests, err := sync.Digests(ctx, linkID)
	if err != nil {
		return nil, err
	}
	dnn := info.IMSDNN()
	p := &CorePreview{LinkID: linkID, CoreVersion: info.Product.Version, IMSDNN: dnn, KeysScope: keysScope, Entries: make([]CoreEntry, 0, len(items)), At: time.Now().UTC()}
	holders := map[string]string{}
	holderOf := func(m string) string {
		if h, ok := holders[m]; ok {
			return h
		}
		h := ""
		if s, err := hss.Find(ctx, m); err == nil && s.IMSI != "" {
			h = s.IMSI
		}
		holders[m] = h
		return h
	}
	matched := 0
	for _, it := range items {
		exists := false
		if imsiRe.MatchString(it.IMSI) {
			if _, err := hss.Get(ctx, it.IMSI); err == nil {
				exists = true
			} else if !errors.Is(err, subscribers.ErrNotFound) {
				return nil, err
			}
		}
		if exists {
			matched++
		}
		p.Entries = append(p.Entries, classify(it, facts{imsDNN: dnn, exists: exists, holderOf: holderOf, stored: digests[it.IMSI]}))
	}
	sort.SliceStable(p.Entries, func(i, j int) bool { return p.Entries[i].IMSI < p.Entries[j].IMSI })
	onlyIn := 0
	if pg, err := hss.List(ctx, "", 1, 0); err == nil && pg.Total > matched {
		onlyIn = pg.Total - matched
	}
	p.CoreCounts = count(p.Entries, keysScope, len(items), onlyIn)
	return p, nil
}
