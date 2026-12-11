package observability

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/paulmataruso/easyims/internal/auth"
)

// TestGrafanaLive runs the proxy against a real Grafana provisioned by
// EasyIMS. It is skipped unless EASYIMS_GRAFANA_SOCKET names Grafana's
// socket (on an appliance: /run/grafana/grafana.sock, run as a member of
// the grafana group). It signs in test users easyims-test-admin and
// easyims-test-viewer.
func TestGrafanaLive(t *testing.T) {
	sock := os.Getenv("EASYIMS_GRAFANA_SOCKET")
	if sock == "" {
		t.Skip("EASYIMS_GRAFANA_SOCKET not set")
	}
	front := func(role, login string) *httptest.Server {
		p := principalOf(t, role)
		p.Username, p.DisplayName = login, "EasyIMS test "+role
		srv := httptest.NewServer(NewProxy(ProxyOptions{
			Upstream:    Upstream{Socket: sock},
			Principal:   func(*http.Request) *auth.Principal { return p },
			DropCookies: []string{"easyims_session"},
			Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	get := func(srv *httptest.Server, path string, hdr map[string]string, out any) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if out != nil && resp.StatusCode == http.StatusOK {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatalf("%s: %v: %s", path, err, b)
			}
		}
		return resp.StatusCode
	}

	admin := front("admin", "easyims-test-admin")
	viewer := front("viewer", "easyims-test-viewer")

	var user struct {
		Login string `json:"login"`
	}
	if code := get(admin, "/grafana/api/user", nil, &user); code != http.StatusOK || user.Login != "easyims-test-admin" {
		t.Fatalf("admin /api/user: %d %+v", code, user)
	}
	var orgs []struct {
		Role string `json:"role"`
	}
	if get(admin, "/grafana/api/user/orgs", nil, &orgs); len(orgs) != 1 || orgs[0].Role != "Admin" {
		t.Errorf("admin orgs %+v", orgs)
	}
	// A viewer posing as admin through the auth.proxy headers stays a viewer.
	spoof := map[string]string{HeaderUser: "easyims-test-admin", HeaderRole: "Admin", "X_WEBAUTH_ROLE": "Admin"}
	if code := get(viewer, "/grafana/api/user", spoof, &user); code != http.StatusOK || user.Login != "easyims-test-viewer" {
		t.Fatalf("viewer /api/user: %d %+v", code, user)
	}
	orgs = nil
	if get(viewer, "/grafana/api/user/orgs", spoof, &orgs); len(orgs) != 1 || orgs[0].Role != "Viewer" {
		t.Errorf("viewer orgs %+v", orgs)
	}

	var found []struct {
		UID         string `json:"uid"`
		FolderTitle string `json:"folderTitle"`
	}
	get(viewer, "/grafana/api/search?type=dash-db&tag=easyims", nil, &found)
	ds, err := Dashboards()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		ok := false
		for _, f := range found {
			if f.UID == d.UID && f.FolderTitle == "EasyIMS" {
				ok = true
			}
		}
		if !ok {
			t.Errorf("dashboard %s is not provisioned in folder EasyIMS: %+v", d.UID, found)
		}
	}
	var dsrc struct {
		UID  string `json:"uid"`
		Type string `json:"type"`
	}
	if code := get(admin, "/grafana/api/datasources/uid/"+DatasourceUID, nil, &dsrc); code != http.StatusOK || dsrc.Type != "prometheus" {
		t.Errorf("datasource: %d %+v", code, dsrc)
	}

	// A query as the dashboards send it: POST with the browser's Origin.
	body := `{"queries":[{"refId":"A","datasource":{"uid":"` + DatasourceUID + `"},"expr":"up","instant":true}],"from":"now-5m","to":"now"}`
	req, _ := http.NewRequest(http.MethodPost, viewer.URL+"/grafana/api/ds/query", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", viewer.URL)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"up"`) {
		t.Errorf("query: %d %s", resp.StatusCode, b)
	}

	// The dashboard page itself.
	req, _ = http.NewRequest(http.MethodGet, viewer.URL+"/grafana/d/"+HomeDashboardUID, nil)
	req.Header.Set("Accept", "text/html")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `<base href="`+SubPath+`"`) {
		t.Errorf("dashboard page: %d", resp.StatusCode)
	}

	// Grafana Live.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(viewer.URL, "http")+"/grafana/api/live/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {viewer.URL}}})
	if err != nil {
		code := 0
		if res != nil {
			code = res.StatusCode
		}
		t.Fatalf("Grafana Live: %v (HTTP %d)", err, code)
	}
	c.Close(websocket.StatusNormalClosure, "")
}
