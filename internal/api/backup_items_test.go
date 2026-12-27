package api

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/auth"
)

// stubAgent serves the two mock-restore calls on a unix socket and records
// what it was asked for.
func stubAgent(t *testing.T, seen *[]string) *agentapi.Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "a.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/backup/items", func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, "items:"+r.URL.Query().Get("stage"))
		_ = json.NewEncoder(w).Encode(agentapi.MockItems{Stage: r.URL.Query().Get("stage"), Items: []agentapi.MockItem{{ID: "f:/etc/x y/a%41b.conf", Group: "files", Kind: "file", Name: "/etc/x y/a%41b.conf", Status: "changed", Diffable: true, Summary: "1 lines differ"}}})
	})
	mux.HandleFunc("GET /v1/backup/item", func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, "item:"+r.URL.Query().Get("stage")+"|"+r.URL.Query().Get("id"))
		if r.URL.Query().Get("id") == "missing" {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(agentapi.Error{Code: "not_found", Error: "no such item"})
			return
		}
		_ = json.NewEncoder(w).Encode(agentapi.MockItemDiff{ID: r.URL.Query().Get("id"), Name: "n", Language: "yaml", Current: "a", Backup: "b"})
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { _ = srv.Close() })
	return agentapi.NewClient(sock)
}

func TestMockRestoreItemsAPI(t *testing.T) {
	var seen []string
	rig := func(perms ...auth.Permission) *chiAPI {
		r := chi.NewRouter()
		api := humachi.New(r, huma.DefaultConfig("t", "1"))
		p := &auth.Principal{UserID: 1, Username: "pat", Permissions: map[auth.Permission]bool{}}
		for _, x := range perms {
			p.Permissions[x] = true
		}
		api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { next(huma.WithValue(ctx, principalKey, p)) })
		s := &Server{api: api, d: Deps{Log: slog.New(slog.DiscardHandler), Agent: stubAgent(t, &seen)}}
		s.registerBackup()
		return &chiAPI{t: t, h: r}
	}
	api := rig(auth.PermBackupFull)

	w := api.Get("/backups/full/inspect/stage1/items")
	var items agentapi.MockItems
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &items) != nil || len(items.Items) != 1 || items.Stage != "stage1" {
		t.Fatalf("items: %d %s", w.Code, w.Body)
	}
	// An id with slashes, a space and a percent sign (a literal %41 must not turn into A), URL-escaped as the web client sends it.
	id := items.Items[0].ID
	for _, esc := range []string{url.PathEscape(id), strings.ReplaceAll(url.PathEscape(id), "%2F", "%2f")} {
		seen = nil
		w = api.Get("/backups/full/inspect/stage1/items/" + esc)
		var d agentapi.MockItemDiff
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.ID != id || len(seen) != 1 || seen[0] != "item:stage1|"+id {
			t.Fatalf("escaped %q: %d %s seen %v", esc, w.Code, w.Body, seen)
		}
	}
	if w = api.Get("/backups/full/inspect/stage1/items/missing"); w.Code != 404 {
		t.Fatalf("missing: %d", w.Code)
	}
	// Without backup.full nothing is returned and the agent is not asked.
	seen = nil
	api = rig(auth.PermBackupSubscribers)
	for _, p := range []string{"/backups/full/inspect/stage1/items", "/backups/full/inspect/stage1/items/x"} {
		if w = api.Get(p); w.Code != 403 {
			t.Fatalf("%s: %d", p, w.Code)
		}
	}
	if len(seen) != 0 {
		t.Fatalf("the agent was asked: %v", seen)
	}
}

// chiAPI sends requests through a real chi router, as the server does.
type chiAPI struct {
	t *testing.T
	h http.Handler
}

func (c *chiAPI) Get(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, req)
	return w
}
