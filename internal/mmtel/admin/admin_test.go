package admin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
	"github.com/paulmataruso/easyims/internal/mmtel/store"
)

type memStore struct {
	recs map[string]store.Record
	hist map[string][]store.Version
	bind map[string][]store.Binding
}

func newMem() *memStore {
	return &memStore{recs: map[string]store.Record{}, hist: map[string][]store.Version{}, bind: map[string][]store.Binding{}}
}

func (m *memStore) Get(_ context.Context, imsi string) (store.Record, error) {
	r, ok := m.recs[imsi]
	if !ok {
		return r, store.ErrNotFound
	}
	return r, nil
}

func (m *memStore) Put(_ context.Context, c store.Change) (store.Record, error) {
	r, ok := m.recs[c.IMSI]
	if (c.Expect == 0) == ok || (ok && r.Version != c.Expect) {
		return r, store.ErrConflict
	}
	r.IMSI, r.Doc, r.ETag, r.DND, r.Version, r.UpdatedAt, r.UpdatedBy = c.IMSI, c.Doc, store.ETag(c.Doc), c.DND, r.Version+1, time.Now(), c.Source+":"+c.Actor
	if c.MSISDN != "" {
		r.MSISDN = c.MSISDN
	}
	m.recs[c.IMSI] = r
	m.hist[c.IMSI] = append([]store.Version{{Version: r.Version, Doc: c.Doc, DND: c.DND, Source: c.Source, Actor: c.Actor, Summary: c.Summary}}, m.hist[c.IMSI]...)
	return r, nil
}

func (m *memStore) SetMSISDN(_ context.Context, imsi, msisdn string) error {
	r := m.recs[imsi]
	r.MSISDN = msisdn
	m.recs[imsi] = r
	return nil
}

func (m *memStore) SetUtPassword(_ context.Context, imsi, ha1, realm string) error {
	r := m.recs[imsi]
	r = r.WithHA1(ha1)
	r.HasUtPass, r.UtRealm = ha1 != "", realm
	m.recs[imsi] = r
	return nil
}

func (m *memStore) Delete(_ context.Context, imsi string) error { delete(m.recs, imsi); return nil }

func (m *memStore) History(_ context.Context, imsi string, limit int) ([]store.Version, error) {
	return m.hist[imsi], nil
}

func (m *memStore) SubscriberBindings(_ context.Context, imsi string) ([]store.Binding, error) {
	return m.bind[imsi], nil
}

const (
	imsi   = "001010000000001"
	msisdn = "15550001234"
)

func settings() Settings {
	return Settings{Domain: "ims.example.org", Provision: simservs.DefaultProvision(), Forbidden: []string{"911", "112"}}
}

func TestFormLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newMem()
	a := NewWith(m)
	sub, err := a.Get(ctx, imsi, msisdn, settings())
	if err != nil || sub.Exists || len(sub.Form.Provisioned) != 8 || sub.Form.CFU.Active {
		t.Fatalf("defaults: %+v %v", sub, err)
	}
	f := sub.Form
	f.CFU = simservs.Forward{Active: true, Target: "+15559990000"}
	f.ACR = true
	f.ICBActive = true
	sub, err = a.PutForm(ctx, imsi, msisdn, f, 0, "admin", settings())
	if err != nil {
		t.Fatal(err)
	}
	if !sub.Exists || sub.Version != 1 || !sub.Form.CFU.Active || !sub.Form.ACR || !strings.Contains(sub.XML, "+15559990000") {
		t.Fatalf("after save: %+v", sub)
	}
	if h, _ := a.History(ctx, imsi); len(h) != 1 || !strings.Contains(h[0].Summary, "CFU on to +15559990000") || h[0].Source != "gui" {
		t.Fatalf("history: %+v", h)
	}

	// A stale version is refused.
	if _, err := a.PutForm(ctx, imsi, msisdn, f, 0, "admin", settings()); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale save: %v", err)
	}
	// Emergency numbers and the subscriber's own number are refused.
	bad := sub.Form
	bad.CFB = simservs.Forward{Active: true, Target: "911"}
	if _, err := a.PutForm(ctx, imsi, msisdn, bad, sub.Version, "admin", settings()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("forward to 911: %v", err)
	}
	bad.CFB = simservs.Forward{Active: true, Target: "+" + msisdn}
	if _, err := a.PutForm(ctx, imsi, msisdn, bad, sub.Version, "admin", settings()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("forward to self: %v", err)
	}

	// The operator may remove a service.
	f = sub.Form
	f.Provisioned = []string{simservs.OIP, simservs.OIR, simservs.CDIV}
	sub, err = a.PutForm(ctx, imsi, msisdn, f, sub.Version, "admin", settings())
	if err != nil || len(sub.Form.Provisioned) != 3 || strings.Contains(sub.XML, "incoming-communication-barring") {
		t.Fatalf("remove services: %+v %v", sub, err)
	}

	// DND, then roll back to version 1.
	sub, err = a.SetDND(ctx, imsi, msisdn, true, sub.Version, "admin", settings())
	if err != nil || !sub.DND || sub.Version != 3 {
		t.Fatalf("dnd: %+v %v", sub, err)
	}
	sub, err = a.Rollback(ctx, imsi, msisdn, 1, sub.Version, "admin", settings())
	if err != nil || sub.DND || !sub.Form.ACR || len(sub.Form.Provisioned) != 8 || sub.Version != 4 {
		t.Fatalf("rollback: %+v %v", sub, err)
	}
	if _, err := a.Rollback(ctx, imsi, msisdn, 99, sub.Version, "admin", settings()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}
}

func TestXMLAndPassword(t *testing.T) {
	ctx := context.Background()
	m := newMem()
	a := NewWith(m)
	if _, err := a.PutXML(ctx, imsi, msisdn, "<not-simservs/>", 0, "admin", settings()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad xml: %v", err)
	}
	sub, _ := a.Get(ctx, imsi, msisdn, settings())
	xml := strings.Replace(sub.XML, `<communication-waiting active="true"`, `<communication-waiting active="false"`, 1)
	sub, err := a.PutXML(ctx, imsi, msisdn, xml, 0, "admin", settings())
	if err != nil || sub.Form.CW {
		t.Fatalf("xml save: %+v %v", sub, err)
	}

	if err := a.SetUtPassword(ctx, imsi, msisdn, "short", settings()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short password: %v", err)
	}
	if err := a.SetUtPassword(ctx, imsi, msisdn, "correct horse battery", settings()); err != nil {
		t.Fatal(err)
	}
	r := m.recs[imsi]
	if !r.HasUtPass || r.HA1For("+"+msisdn) == "" || r.HA1For(imsi) == "" || r.HA1For("someone") != "" {
		t.Fatalf("password not stored for the usernames: %+v", r)
	}
	if err := a.SetUtPassword(ctx, imsi, msisdn, "", settings()); err != nil || m.recs[imsi].HasUtPass {
		t.Fatal("password not cleared")
	}
}

func TestProvision(t *testing.T) {
	ctx := context.Background()
	m := newMem()
	a := NewWith(m)
	n, err := a.Provision(ctx, map[string]string{imsi: msisdn, "001010000000002": ""}, "admin", settings())
	if err != nil || n != 2 {
		t.Fatalf("provision: %d %v", n, err)
	}
	if n, _ := a.Provision(ctx, map[string]string{imsi: msisdn}, "admin", settings()); n != 0 {
		t.Fatal("an existing document was provisioned again")
	}
	if err := a.SyncMSISDN(ctx, imsi, "+1 555 000 9999"); err != nil || m.recs[imsi].MSISDN != "15550009999" {
		t.Fatalf("msisdn sync: %v %q", err, m.recs[imsi].MSISDN)
	}
}

func (m *memStore) All(_ context.Context, fn func(store.Record) error) error {
	for _, r := range m.recs {
		if err := fn(r); err != nil {
			return err
		}
	}
	return nil
}

const unsupportedXML = `<simservs xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap" xmlns:cp="urn:ietf:params:xml:ns:common-policy">` +
	`<incoming-communication-barring active="true"><cp:ruleset><cp:rule id="b"><cp:conditions><cp:sphere value="work"/></cp:conditions>` +
	`<cp:actions><allow>false</allow></cp:actions></cp:rule></cp:ruleset></incoming-communication-barring></simservs>`

func TestUnsupportedRulesAreListedAndEditable(t *testing.T) {
	ctx := context.Background()
	m := newMem()
	a := NewWith(m)
	// A stored document from before the network refused such conditions.
	m.recs[imsi] = store.Record{IMSI: imsi, MSISDN: msisdn, Doc: []byte(unsupportedXML), ETag: store.ETag([]byte(unsupportedXML)), Version: 1}
	m.recs["001010000000002"] = store.Record{IMSI: "001010000000002", Doc: []byte(`<simservs xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap"/>`), Version: 1}
	got, err := a.Unsupported(ctx)
	if err != nil || len(got) != 1 || got[0].IMSI != imsi || got[0].Rules[0].Rule != "b" || !got[0].Rules[0].Barring || got[0].Rules[0].Conditions[0] != "cp:sphere" {
		t.Fatalf("%+v %v", got, err)
	}
	// The operator can still change other things in that document, but not
	// add the condition to a new rule.
	sub, err := a.Get(ctx, imsi, msisdn, settings())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetDND(ctx, imsi, msisdn, true, sub.Version, "admin", settings()); err != nil {
		t.Fatalf("DND: %v", err)
	}
	sub, _ = a.Get(ctx, imsi, msisdn, settings())
	same := strings.Replace(sub.XML, `id="b"`, `id="c"`, 1)
	if _, err := a.PutXML(ctx, imsi, msisdn, same, sub.Version, "admin", settings()); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), simservs.UnsupportedPhrase) {
		t.Fatalf("a new rule with the condition: %v", err)
	}
	on := settings()
	on.StoreUnsupported = true
	if _, err := a.PutXML(ctx, imsi, msisdn, same, sub.Version, "admin", on); err != nil {
		t.Fatalf("with the site option: %v", err)
	}
}
