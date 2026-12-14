// Package subbackup makes and restores subscriber backups: every
// subscriber in the HSS with its key material (K, OPc, AMF, SQN and the
// SIM's other secrets), numbers, HSS and IMS settings, and its MMTel
// supplementary services. The archive is an EasyIMS backup of kind
// "subscribers" (internal/backupfmt); its subscribers.json exists only
// inside the encrypted archive and in memory.
//
// A restore compares the backup with the host first (new, identical,
// different, only on this host) and then, in the mode chosen, writes
// through the same service layer as the Subscribers page, so the HSS, the
// S-CSCF's view of it and the MMTel documents stay consistent.
package subbackup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"time"

	"github.com/paulmataruso/easyims/internal/backupfmt"
	"github.com/paulmataruso/easyims/internal/mmtel/admin"
	"github.com/paulmataruso/easyims/internal/subscribers"
)

// DataFile is the archive entry holding the subscribers.
const DataFile = "subscribers.json"

// Record is one subscriber in a subscriber backup.
type Record struct {
	subscribers.BackupRecord
	// MMTel is the subscriber's supplementary services (nil when none
	// were stored, or MMTel wasn't in use).
	MMTel *admin.ServicesBackup `json:"mmtel,omitempty"`
}

type payload struct {
	Subscribers []Record `json:"subscribers"`
}

// HSS is what a subscriber backup needs from the subscriber service.
type HSS interface {
	ExportAll(ctx context.Context) ([]subscribers.BackupRecord, error)
	RestoreRecord(ctx context.Context, b subscribers.BackupRecord, cur *subscribers.BackupRecord) ([]string, error)
	Delete(ctx context.Context, imsi string) error
}

// MMTel is what a subscriber backup needs from the MMTel service.
type MMTel interface {
	Export(ctx context.Context) (map[string]admin.ServicesBackup, error)
	RestoreServices(ctx context.Context, imsi, msisdn string, b admin.ServicesBackup, actor string, set admin.Settings) (bool, error)
	Delete(ctx context.Context, imsi string) error
}

// Collect reads every subscriber with its keys and, when mm is set, its
// MMTel services.
func Collect(ctx context.Context, hss HSS, mm MMTel) ([]Record, error) {
	subs, err := hss.ExportAll(ctx)
	if err != nil {
		return nil, err
	}
	var services map[string]admin.ServicesBackup
	if mm != nil {
		if services, err = mm.Export(ctx); err != nil {
			return nil, fmt.Errorf("MMTel services: %w", err)
		}
	}
	out := make([]Record, 0, len(subs))
	for _, s := range subs {
		r := Record{BackupRecord: s}
		if x, ok := services[s.IMSI]; ok {
			r.MMTel = &x
		}
		out = append(out, r)
	}
	return out, nil
}

// Counts summarizes records for the manifest.
func Counts(recs []Record) map[string]int {
	c := map[string]int{"subscribers": len(recs)}
	for _, r := range recs {
		if r.IMS {
			c["ims_records"]++
		}
		if r.MMTel != nil {
			c["mmtel_services"]++
		}
		c["msisdns"] += 1 + len(r.ExtraMSISDNs)
	}
	return c
}

// Write writes a subscriber backup of recs to w, encrypted to passphrase.
// m supplies the creation details; kind, counts and contents are set here.
func Write(w io.Writer, passphrase string, m backupfmt.Manifest, recs []Record) error {
	rec, err := backupfmt.PassphraseRecipients(passphrase)
	if err != nil {
		return err
	}
	return WriteTo(w, rec, m, recs)
}

// WriteTo is Write encrypted to rec (a passphrase or age public keys).
func WriteTo(w io.Writer, rec backupfmt.Recipients, m backupfmt.Manifest, recs []Record) error {
	b, err := json.Marshal(payload{Subscribers: recs})
	if err != nil {
		return err
	}
	defer clear(b)
	m.Kind = backupfmt.KindSubscribers
	m.Counts = Counts(recs)
	m.Contents = []backupfmt.Item{{Type: "subscribers", Name: "Subscribers", Path: DataFile, Bytes: int64(len(b)),
		Description: "Every subscriber with its key material (K, OPc, AMF, SQN, SIM secrets), numbers, HSS and IMS settings and MMTel services"}}
	if m.Created.IsZero() {
		m.Created = time.Now().UTC()
	}
	bw, err := backupfmt.NewWriterTo(w, rec, m)
	if err != nil {
		return err
	}
	if err := bw.AddFile(DataFile, backupfmt.FileMeta{Mode: 0o600, ModTime: m.Created}, bytes.NewReader(b), int64(len(b))); err != nil {
		return err
	}
	return bw.Close()
}

// ErrWrongKind means a full backup was given where a subscriber backup
// was expected.
var ErrWrongKind = errors.New("this is a full EasyIMS backup, not a subscriber backup: restore it under System, Backup & restore")

// Read decrypts, verifies and parses a subscriber backup.
func Read(src io.Reader, passphrase string, max int64) (backupfmt.Manifest, []Record, error) {
	m, files, err := backupfmt.ReadAll(src, passphrase, max)
	if err != nil {
		return backupfmt.Manifest{}, nil, err
	}
	defer func() {
		for _, b := range files {
			clear(b)
		}
	}()
	if m.Kind != backupfmt.KindSubscribers {
		return m, nil, ErrWrongKind
	}
	raw, ok := files[DataFile]
	if !ok {
		return m, nil, fmt.Errorf("%w: %s is missing", backupfmt.ErrChecksum, DataFile)
	}
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return m, nil, fmt.Errorf("unreadable %s: %w", DataFile, err)
	}
	seen := map[string]bool{}
	for _, r := range p.Subscribers {
		if seen[r.IMSI] {
			return m, nil, fmt.Errorf("the backup holds subscriber %s twice", r.IMSI)
		}
		seen[r.IMSI] = true
	}
	return m, p.Subscribers, nil
}

// Statuses of a subscriber in a comparison.
const (
	StatusNew       = "new"
	StatusIdentical = "identical"
	StatusDifferent = "different"
	StatusOnlyHere  = "only_here"
)

// Row is one subscriber in a comparison of a backup with the host.
type Row struct {
	IMSI   string `json:"imsi"`
	MSISDN string `json:"msisdn"`
	Status string `json:"status" enum:"new,identical,different,only_here" doc:"new: only in the backup; identical; different: in both with differences; only_here: on this host but not in the backup"`
	// Fields name what differs (no values; key material shows as keys
	// and sim_secrets).
	Fields []string `json:"fields"`
}

// Summary counts a comparison's rows by status.
type Summary struct {
	New       int `json:"new"`
	Identical int `json:"identical"`
	Different int `json:"different"`
	OnlyHere  int `json:"only_here"`
}

func mmtelDiffers(b, cur *admin.ServicesBackup) bool {
	if b == nil {
		return false // nothing to restore: the host's services stay
	}
	return cur == nil || b.Doc != cur.Doc || b.DND != cur.DND || b.UtHA1 != cur.UtHA1
}

// Compare compares backup with the host's records.
func Compare(backup, host []Record) ([]Row, Summary) {
	byIMSI := make(map[string]*Record, len(host))
	for i := range host {
		byIMSI[host[i].IMSI] = &host[i]
	}
	var rows []Row
	var sum Summary
	inBackup := map[string]bool{}
	for _, b := range backup {
		inBackup[b.IMSI] = true
		cur := byIMSI[b.IMSI]
		row := Row{IMSI: b.IMSI, MSISDN: b.MSISDN, Fields: []string{}}
		switch {
		case cur == nil:
			row.Status = StatusNew
			sum.New++
		default:
			row.Fields = append(row.Fields, subscribers.Differences(b.BackupRecord, cur.BackupRecord)...)
			if mmtelDiffers(b.MMTel, cur.MMTel) {
				row.Fields = append(row.Fields, "mmtel")
			}
			if len(row.Fields) == 0 {
				row.Status = StatusIdentical
				sum.Identical++
			} else {
				row.Status = StatusDifferent
				sum.Different++
			}
		}
		rows = append(rows, row)
	}
	for _, h := range host {
		if !inBackup[h.IMSI] {
			rows = append(rows, Row{IMSI: h.IMSI, MSISDN: h.MSISDN, Status: StatusOnlyHere, Fields: []string{}})
			sum.OnlyHere++
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].IMSI < rows[j].IMSI })
	return rows, sum
}

// Restore modes.
const (
	ModeAddMissing = "add_missing"
	ModeAddUpdate  = "add_update"
	ModeReplace    = "replace"
)

// ValidMode reports whether mode is a restore mode.
func ValidMode(mode string) bool {
	return slices.Contains([]string{ModeAddMissing, ModeAddUpdate, ModeReplace}, mode)
}

// Result is one subscriber's restore outcome.
type Result struct {
	IMSI     string   `json:"imsi"`
	Status   string   `json:"status" enum:"created,updated,unchanged,deleted,skipped,failed"`
	Detail   string   `json:"detail,omitempty"`
	Warnings []string `json:"warnings"`
}

// Apply restores backup onto the host in mode. host is the host's
// records as read just before (Collect); mmSet is nil when MMTel isn't in
// use (services in the backup are then not restored). progress, if set,
// is called after each subscriber.
func Apply(ctx context.Context, hss HSS, mm MMTel, mmSet *admin.Settings, backup, host []Record, mode, actor string, progress func(done, total int)) []Result {
	byIMSI := make(map[string]*Record, len(host))
	for i := range host {
		byIMSI[host[i].IMSI] = &host[i]
	}
	inBackup := map[string]bool{}
	var out []Result
	total := len(backup)
	if mode == ModeReplace {
		for _, h := range host {
			if !slices.ContainsFunc(backup, func(b Record) bool { return b.IMSI == h.IMSI }) {
				total++
			}
		}
	}
	done := 0
	step := func(r Result) {
		if r.Warnings == nil {
			r.Warnings = []string{}
		}
		out = append(out, r)
		done++
		if progress != nil {
			progress(done, total)
		}
	}
	for _, b := range backup {
		inBackup[b.IMSI] = true
		if err := ctx.Err(); err != nil {
			step(Result{IMSI: b.IMSI, Status: "failed", Detail: err.Error()})
			continue
		}
		cur := byIMSI[b.IMSI]
		if cur != nil && mode == ModeAddMissing {
			step(Result{IMSI: b.IMSI, Status: "skipped", Detail: "already on this host (add missing only)"})
			continue
		}
		var curRec *subscribers.BackupRecord
		var curMM *admin.ServicesBackup
		if cur != nil {
			curRec, curMM = &cur.BackupRecord, cur.MMTel
		}
		differs := cur == nil || len(subscribers.Differences(b.BackupRecord, cur.BackupRecord)) > 0
		res := Result{IMSI: b.IMSI, Status: "unchanged"}
		if differs {
			warn, err := hss.RestoreRecord(ctx, b.BackupRecord, curRec)
			res.Warnings = append(res.Warnings, warn...)
			if err != nil {
				res.Status, res.Detail = "failed", err.Error()
				step(res)
				continue
			}
			res.Status = "updated"
			if cur == nil {
				res.Status = "created"
			}
		}
		if b.MMTel != nil && mmtelDiffers(b.MMTel, curMM) {
			switch {
			case mm == nil || mmSet == nil:
				res.Warnings = append(res.Warnings, "MMTel isn't in use on this host: the subscriber's supplementary services were not restored")
			default:
				changed, err := mm.RestoreServices(ctx, b.IMSI, b.MSISDN, *b.MMTel, actor, *mmSet)
				if err != nil {
					res.Warnings = append(res.Warnings, "supplementary services not restored: "+err.Error())
				} else if changed && res.Status == "unchanged" {
					res.Status = "updated"
				}
			}
		}
		step(res)
	}
	if mode == ModeReplace {
		for _, h := range host {
			if inBackup[h.IMSI] {
				continue
			}
			if err := hss.Delete(ctx, h.IMSI); err != nil && !errors.Is(err, subscribers.ErrNotFound) {
				step(Result{IMSI: h.IMSI, Status: "failed", Detail: "delete: " + err.Error()})
				continue
			}
			res := Result{IMSI: h.IMSI, Status: "deleted"}
			if mm != nil && mmSet != nil {
				if err := mm.Delete(ctx, h.IMSI); err != nil {
					res.Warnings = append(res.Warnings, "its supplementary services were not deleted: "+err.Error())
				}
			}
			step(res)
		}
	}
	return out
}

// Wipe drops the key material from records.
func Wipe(recs []Record) {
	for i := range recs {
		recs[i] = Record{}
	}
}
