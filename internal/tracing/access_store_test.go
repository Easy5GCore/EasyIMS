package tracing

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/db"
)

// testDB opens the MariaDB named by EASYIMS_TEST_DB
// (user:password@host:port/database) and migrates it.
func testDB(t *testing.T) *sql.DB {
	t.Helper()
	spec := os.Getenv("EASYIMS_TEST_DB")
	if spec == "" {
		t.Skip("EASYIMS_TEST_DB not set")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, name, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	return d
}

// TestAccessFilterStore stores the real lab traces, then filters the call
// list by access in the database, page by page, and back-fills dialogs
// stored before the access was recorded.
func TestAccessFilterStore(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()
	s := New(d, nil, fakeAgent{}, nil, slog.New(slog.DiscardHandler))
	s.topo, s.topoAt = newTopology(labSite()), time.Now().Add(time.Hour)
	if err := s.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	<-s.in // the cache-flush request
	rows, fx := accessFixture(t)
	for i := 0; i < len(rows); i += 40 {
		if err := s.store(ctx, rows[i:min(i+40, len(rows))]); err != nil {
			t.Fatal(err)
		}
		if i == 160 {
			// As after a prune: dialogs in progress are read back.
			clear(s.dialogs)
		}
	}

	all, err := s.Dialogs(ctx, ListQuery{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	vmID := map[uint64]int{} // stored id → the reference lab id
	byVM := map[int]Dialog{}
	for _, x := range all {
		vmID[x.ID] = fx[x.Key]
		byVM[fx[x.Key]] = x
	}
	if len(byVM) != 19 {
		t.Fatalf("%d dialogs stored, want 19", len(byVM))
	}
	if x := byVM[48849]; !slices.Equal(x.Access, []string{"wifi", "nr"}) || !slices.Equal(x.AccessMO, []string{"wifi"}) || !slices.Equal(x.AccessMT, []string{"nr"}) {
		t.Fatalf("48849: %v MO %v MT %v", x.Access, x.AccessMO, x.AccessMT)
	}
	if x := byVM[55613]; len(x.Access) != 0 || x.AccessMO == nil || x.AccessMT == nil {
		t.Fatalf("55613 (no UE): %#v %#v %#v", x.Access, x.AccessMO, x.AccessMT)
	}

	list := func(q ListQuery) []int {
		t.Helper()
		ds, err := s.Dialogs(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []int
		for _, x := range ds {
			out = append(out, vmID[x.ID])
		}
		return out
	}
	sorted := func(l []int) []int { l = slices.Clone(l); slices.Sort(l); return l }
	nr := []int{48793, 48849, 51187, 51316, 57036, 57064, 57132, 57154, 57208, 57238, 57258, 57269, 57672, 57779, 59747}
	for _, c := range []struct {
		q    ListQuery
		want []int
	}{
		{ListQuery{Access: []string{"wifi"}}, []int{48817, 48849, 51213, 51316}},
		{ListQuery{Access: []string{"lte"}}, []int{57644, 57779}},
		{ListQuery{Access: []string{"nr"}}, nr},
		{ListQuery{Access: []string{"wifi", "lte"}}, []int{48817, 48849, 51213, 51316, 57644, 57779}},
		{ListQuery{Access: []string{"lte,wifi"}}, []int{48817, 48849, 51213, 51316, 57644, 57779}},
		// With the other filters.
		{ListQuery{Access: []string{"wifi"}, Kind: "call"}, []int{48849, 51316}},
		{ListQuery{Access: []string{"nr"}, Kind: "message"}, []int{57258, 57269}},
		{ListQuery{Access: []string{"nr"}, Method: "SUBSCRIBE"}, []int{59747}},
		{ListQuery{Access: []string{"lte"}, Q: "15550009901"}, []int{57779}},
		{ListQuery{Access: []string{"nr", "lte", "wifi"}, Kind: "call"}, []int{48849, 51316, 57064, 57154, 57779}},
	} {
		if got := sorted(list(c.q)); !slices.Equal(got, c.want) {
			t.Errorf("%+v: %v, want %v", c.q, got, c.want)
		}
	}

	// Paging: the filter is in the query, so every page is full and the
	// pages together are the whole list, newest first.
	var paged []int
	var before uint64
	for range 10 {
		ds, err := s.Dialogs(ctx, ListQuery{Access: []string{"nr"}, BeforeID: before, Limit: 4})
		if err != nil {
			t.Fatal(err)
		}
		if len(ds) == 0 {
			break
		}
		if len(ds) < 4 && len(paged)+len(ds) != len(nr) {
			t.Fatalf("a short page before the end: %d after %d", len(ds), len(paged))
		}
		for _, x := range ds {
			paged = append(paged, vmID[x.ID])
		}
		before = ds[len(ds)-1].ID
	}
	if !slices.Equal(sorted(paged), nr) {
		t.Fatalf("pages: %v", paged)
	}
	if !slices.Equal(paged, list(ListQuery{Access: []string{"nr"}})) {
		t.Fatalf("pages %v are not the list in order", paged)
	}

	if _, err := s.Dialogs(ctx, ListQuery{Access: []string{"5g"}}); !errors.As(err, new(InputError)) {
		t.Fatalf("an unknown access: %v", err)
	}

	// The ladder: the caller from its own INVITE, the callee from its
	// REGISTER.
	var callID uint64
	for id, v := range vmID {
		if v == 51316 {
			callID = id
		}
	}
	f, err := s.Flow(ctx, callID)
	if err != nil {
		t.Fatal(err)
	}
	ues := map[string]Participant{}
	for _, p := range f.Participants {
		if p.Role == RoleUE {
			ues[p.Direction] = p
		}
	}
	if p := ues["MO"]; !slices.Equal(p.Access, []string{"nr"}) || p.AccessFrom != AccessFromDialog {
		t.Errorf("caller column: %v %q", p.Access, p.AccessFrom)
	}
	if p := ues["MT"]; !slices.Equal(p.Access, []string{"wifi"}) || p.AccessFrom != AccessFromEarlier {
		t.Errorf("callee column: %v %q", p.Access, p.AccessFrom)
	}
	if !slices.Equal(f.Dialog.Access, []string{"nr", "wifi"}) {
		t.Errorf("flow dialog: %v", f.Dialog.Access)
	}

	// Dialogs stored before the columns existed (NULL) are filled in at
	// start, from the stored REGISTERs and each dialog's SIP.
	want := map[int][2]string{}
	for v, x := range byVM {
		want[v] = [2]string{strings.Join(x.AccessMO, ","), strings.Join(x.AccessMT, ",")}
	}
	if _, err := d.ExecContext(ctx, `UPDATE trace_dialogs SET access_mo = NULL, access_mt = NULL`); err != nil {
		t.Fatal(err)
	}
	if got := list(ListQuery{Access: []string{"nr"}}); len(got) != 0 {
		t.Fatalf("NULL access matched: %v", got)
	}
	s.ueAcc.reset()
	clear(s.dialogs)
	topo := s.cachedTopology(ctx)
	if err := s.primeUEAccess(ctx, topo); err != nil {
		t.Fatal(err)
	}
	if n, err := s.backfillAccess(ctx, topo); err != nil || n != 19 {
		t.Fatalf("back-filled %d: %v", n, err)
	}
	after, err := s.Dialogs(ctx, ListQuery{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range after {
		v := vmID[x.ID]
		if got := [2]string{strings.Join(x.AccessMO, ","), strings.Join(x.AccessMT, ",")}; got != want[v] {
			t.Errorf("back-filled %d: %v, want %v", v, got, want[v])
		}
	}
}
