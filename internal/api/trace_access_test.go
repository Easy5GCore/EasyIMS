package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/tracing"
)

// TestTraceAccessQuery sends the trace list's access filter through the
// real operation, as the web UI does (repeated access parameters), against
// the MariaDB named by EASYIMS_TEST_DB (user:password@host:port/database).
func TestTraceAccessQuery(t *testing.T) {
	spec := os.Getenv("EASYIMS_TEST_DB")
	if spec == "" {
		t.Skip("EASYIMS_TEST_DB not set")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, name, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	// A database of its own: the tracing package's tests, which may run at
	// the same time, clear the trace tables of the shared one.
	main, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	defer main.Close()
	name += "_trace_api"
	if _, err := main.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS `"+name+"`"); err != nil {
		t.Skipf("cannot create a database for this test: %v", err)
	}
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM trace_messages`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM trace_dialogs`); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct{ key, kind, mo, mt string }{
		{"wifi-to-nr", "call", "wifi", "nr"},
		{"nr-reg", "registration", "nr", ""},
		{"lte-sms", "message", "lte", ""},
		{"pstn-in", "call", "", "nr"},
		{"no-ue", "call", "", ""},
	} {
		if _, err := d.ExecContext(ctx, `INSERT INTO trace_dialogs (dkey, kind, method, first_ts, last_ts, search, access_mo, access_mt)
			VALUES (?, ?, 'INVITE', NOW(6), NOW(6), '', ?, ?)`, r.key, r.kind, r.mo, r.mt); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _, _ = d.ExecContext(context.Background(), `DELETE FROM trace_dialogs`) })

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			p := &auth.Principal{Username: "test", Permissions: map[auth.Permission]bool{auth.PermLogsRead: true}}
			next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), principalKey, p)))
		})
	})
	s := &Server{d: Deps{Trace: tracing.New(d, nil, nil, nil, slog.New(slog.DiscardHandler))},
		api: humachi.New(r, huma.DefaultConfig("test", "0"))}
	s.registerTrace()

	get := func(query string) (int, []tracing.Dialog) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/trace/dialogs?"+query, nil))
		var out struct{ Dialogs []tracing.Dialog }
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, out.Dialogs
	}
	keys := func(ds []tracing.Dialog) []string {
		var k []string
		for _, x := range ds {
			k = append(k, x.Key)
		}
		slices.Sort(k)
		return k
	}
	for _, c := range []struct {
		query string
		want  []string
	}{
		{"", []string{"lte-sms", "no-ue", "nr-reg", "pstn-in", "wifi-to-nr"}},
		{"access=wifi", []string{"wifi-to-nr"}},
		{"access=nr", []string{"nr-reg", "pstn-in", "wifi-to-nr"}},
		{"access=lte&access=wifi", []string{"lte-sms", "wifi-to-nr"}},
		{"access=nr&kind=call", []string{"pstn-in", "wifi-to-nr"}},
		{"access=nr&access=lte&access=wifi&limit=2", nil}, // checked below
	} {
		code, ds := get(c.query)
		if code != http.StatusOK {
			t.Fatalf("%q: HTTP %d", c.query, code)
		}
		if c.want == nil {
			if len(ds) != 2 {
				t.Errorf("%q: %d dialogs, want 2", c.query, len(ds))
			}
			continue
		}
		if got := keys(ds); !slices.Equal(got, c.want) {
			t.Errorf("%q: %v, want %v", c.query, got, c.want)
		}
	}
	if _, ds := get("access=wifi"); len(ds) == 1 {
		x := ds[0]
		if !slices.Equal(x.Access, []string{"wifi", "nr"}) || !slices.Equal(x.AccessMO, []string{"wifi"}) || !slices.Equal(x.AccessMT, []string{"nr"}) {
			t.Errorf("wifi-to-nr: access %v MO %v MT %v", x.Access, x.AccessMO, x.AccessMT)
		}
	}
	for _, q := range []string{"access=5g", "access=nr&access=lte&access=wifi&access=nr"} {
		if code, _ := get(q); code != http.StatusUnprocessableEntity {
			t.Errorf("%q: HTTP %d, want 422", q, code)
		}
	}
}
