package subbackup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/backupfmt"
	"github.com/paulmataruso/easyims/internal/mmtel/admin"
	"github.com/paulmataruso/easyims/internal/subscribers"
)

func key(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return strings.ToUpper(hex.EncodeToString(b))
}

func rec(t *testing.T, imsi, msisdn string) subscribers.BackupRecord {
	return subscribers.BackupRecord{IMSI: imsi, MSISDN: msisdn, ExtraMSISDNs: []string{}, Enabled: true, Ki: key(t), OPc: key(t), AMF: "8000",
		SQN: 1000, APNs: []string{"ims", "internet"}, IMS: true, IFCPath: "pyhss/default_ifc.xml"}
}

type fakeHSS struct {
	recs     map[string]subscribers.BackupRecord
	restored []string
	deleted  []string
}

func (f *fakeHSS) ExportAll(context.Context) ([]subscribers.BackupRecord, error) {
	var out []subscribers.BackupRecord
	for _, r := range f.recs {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IMSI < out[j].IMSI })
	return out, nil
}

func (f *fakeHSS) RestoreRecord(_ context.Context, b subscribers.BackupRecord, cur *subscribers.BackupRecord) ([]string, error) {
	if b.IMSI == "001010000000099" {
		return nil, errors.New("HSS: boom")
	}
	f.recs[b.IMSI] = b
	f.restored = append(f.restored, b.IMSI)
	return nil, nil
}

func (f *fakeHSS) Delete(_ context.Context, imsi string) error {
	delete(f.recs, imsi)
	f.deleted = append(f.deleted, imsi)
	return nil
}

type fakeMM struct {
	docs map[string]admin.ServicesBackup
}

func (f *fakeMM) Export(context.Context) (map[string]admin.ServicesBackup, error) { return f.docs, nil }
func (f *fakeMM) RestoreServices(_ context.Context, imsi, _ string, b admin.ServicesBackup, _ string, _ admin.Settings) (bool, error) {
	f.docs[imsi] = b
	return true, nil
}
func (f *fakeMM) Delete(_ context.Context, imsi string) error { delete(f.docs, imsi); return nil }

func TestRoundTripCompareApply(t *testing.T) {
	ctx := context.Background()
	a, b, c := rec(t, "001010000000001", "15550000001"), rec(t, "001010000000002", "15550000002"), rec(t, "001010000000003", "15550000003")
	src := &fakeHSS{recs: map[string]subscribers.BackupRecord{a.IMSI: a, b.IMSI: b, c.IMSI: c}}
	mm := &fakeMM{docs: map[string]admin.ServicesBackup{a.IMSI: {Doc: "<simservs/>", UtHA1: "ha1"}}}
	recs, err := Collect(ctx, src, mm)
	if err != nil || len(recs) != 3 {
		t.Fatalf("collect %d %v", len(recs), err)
	}
	pass := key(t)
	var buf bytes.Buffer
	if err := Write(&buf, pass, backupfmt.Manifest{Hostname: "ims1", Created: time.Now()}, recs); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(buf.Bytes(), []byte(a.Ki)) {
		t.Fatal("key in the clear")
	}
	m, back, err := Read(bytes.NewReader(buf.Bytes()), pass, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if m.Kind != backupfmt.KindSubscribers || m.Counts["subscribers"] != 3 || m.Counts["mmtel_services"] != 1 || len(back) != 3 {
		t.Fatalf("manifest %+v, %d records", m, len(back))
	}

	// The host: a is identical, b changed (new keys, other number), c is
	// missing, d exists only here.
	b2 := b
	b2.Ki, b2.MSISDN, b2.SQN = key(t), "15550000022", 99999
	d := rec(t, "001010000000004", "15550000004")
	hostHSS := &fakeHSS{recs: map[string]subscribers.BackupRecord{a.IMSI: a, b.IMSI: b2, d.IMSI: d}}
	hostMM := &fakeMM{docs: map[string]admin.ServicesBackup{a.IMSI: {Doc: "<simservs/>", UtHA1: "ha1"}}}
	host, _ := Collect(ctx, hostHSS, hostMM)
	rows, sum := Compare(back, host)
	if sum != (Summary{New: 1, Identical: 1, Different: 1, OnlyHere: 1}) {
		t.Fatalf("summary %+v rows %+v", sum, rows)
	}
	for _, r := range rows {
		if r.IMSI == b.IMSI && (!strings.Contains(strings.Join(r.Fields, ","), "keys") || !strings.Contains(strings.Join(r.Fields, ","), "msisdn")) {
			t.Fatalf("fields %v", r.Fields)
		}
	}

	set := &admin.Settings{}
	res := Apply(ctx, hostHSS, hostMM, set, back, host, ModeAddMissing, "admin", nil)
	if got := statuses(res); got != "skipped,skipped,created" {
		t.Fatalf("add missing: %s", got)
	}
	host, _ = Collect(ctx, hostHSS, hostMM)
	res = Apply(ctx, hostHSS, hostMM, set, back, host, ModeAddUpdate, "admin", nil)
	if got := statuses(res); got != "unchanged,updated,unchanged" {
		t.Fatalf("add and update: %s", got)
	}
	host, _ = Collect(ctx, hostHSS, hostMM)
	res = Apply(ctx, hostHSS, hostMM, set, back, host, ModeReplace, "admin", nil)
	if got := statuses(res); got != "unchanged,unchanged,unchanged,deleted" || len(hostHSS.deleted) != 1 {
		t.Fatalf("replace: %s", got)
	}

	if _, _, err := Read(bytes.NewReader(buf.Bytes()), pass+"x", 1<<20); !errors.Is(err, backupfmt.ErrPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
}

func statuses(rs []Result) string {
	var s []string
	for _, r := range rs {
		s = append(s, r.Status)
	}
	return strings.Join(s, ",")
}
