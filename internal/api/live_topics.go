package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/live"
)

// liveHeader marks the producers' own requests (they are not logged).
const liveHeader = "X-Easy-Live"

// liveTopic is one status topic: the REST GET it mirrors and how often it is
// read while a browser watches. Nothing is slower than 5 s.
type liveTopic struct {
	name   string
	path   string // GET path under /api/v1, with any fixed query
	period time.Duration
}

// liveTopics lists every status topic, with its REST endpoint.
var liveTopics = []liveTopic{
	{"status:system", "/system", 3 * time.Second},
	{"status:services", "/services", 2 * time.Second},
	{"status:health", "/ims/health", 3 * time.Second},
	{"status:ims-overview", "/ims/overview", 3 * time.Second},
	{"status:ue-access", "/ims/ue-access", 2 * time.Second},
	{"status:call-access-usage", "/call-records-access-usage", 5 * time.Second},
	{"status:voicemail-mailboxes", "/voicemail/mailboxes", 5 * time.Second},
	{"status:ha-status", "/ha/status", 2 * time.Second},
	{"status:ha-cluster", "/ha/cluster", 2 * time.Second},
	{"status:ha-core", "/ha/core", 3 * time.Second},
	{"status:ha-pairing", "/ha/pairing", 3 * time.Second},
	{"status:ha-operation", "/ha/operation", 2 * time.Second},
	{"status:testphone", "/testphone", 3 * time.Second},
	{"status:testphone-call", "/testphone/calls/current", 2 * time.Second},
	{"status:sms", "/sms/status", 3 * time.Second},
	{"status:sms-registrations", "/sms/registrations", 3 * time.Second},
	{"status:sms-queue", "/sms/queue?limit=500", 3 * time.Second},
	{"status:mms", "/mms/status", 3 * time.Second},
	{"status:pstn", "/pstn/status", 3 * time.Second},
	{"status:charging", "/charging/status", 3 * time.Second},
	{"status:mmtel", "/mmtel/status", 3 * time.Second},
	{"status:trace", "/trace/status", 3 * time.Second},
	{"status:alerts", "/alerts/active", 2 * time.Second},
	{"status:jobs", "/jobs?limit=200", 2 * time.Second},
	{"status:jobs-recent", "/jobs?limit=8", 2 * time.Second},
	{"status:routing", "/network/routing/status", 2 * time.Second},
	{"status:routing-ospf-routes", "/network/routing/ospf/routes", 5 * time.Second},
	{"status:routing-events", "/network/routing/events?limit=50", 3 * time.Second},
	{"status:network", "/network", 3 * time.Second},
	{"status:network-tx", "/network/transactions", 3 * time.Second},
	{"status:bindings", "/ims/bindings", 3 * time.Second},
	{"status:bindings-tx", "/ims/bindings/tx", 2 * time.Second},
	{"status:core-status", "/packet-core/status", 3 * time.Second},
	{"status:core-link", "/packet-core/link", 3 * time.Second},
	{"status:pool-routes", "/packet-core/pool-routes", 5 * time.Second},
	{"status:backup", "/backup/status", 5 * time.Second},
	{"status:observability", "/observability", 5 * time.Second},
	{"status:host-time", "/system/time", 5 * time.Second},
	{"status:dns-servers", "/dns/servers", 5 * time.Second},
	{"status:dns-bind", "/dns/bind", 5 * time.Second},
	{"status:dns-records", "/dns/records", 5 * time.Second},
	{"status:dns-handover", "/dns/handover", 3 * time.Second},
}

// LiveTopicNames lists the status topics (for tests and docs).
func LiveTopicNames() []string {
	out := make([]string, len(liveTopics))
	for i, t := range liveTopics {
		out[i] = t.name
	}
	return out
}

// liveSystem acts for the producers: it reads, so it may read anything; a
// client is let in by the permissions of the endpoint (see Allowed).
func liveSystem() *auth.Principal {
	p := &auth.Principal{Username: "live-status", Via: "internal", Permissions: map[auth.Permission]bool{}}
	for _, a := range auth.AllPermissions {
		p.Permissions[a.Name] = true
	}
	return p
}

// registerLive registers the status topics. Each producer asks the router
// for the same GET the page's REST query makes, so the websocket carries
// the identical JSON.
func (s *Server) registerLive() {
	if s.d.Live == nil {
		return
	}
	perms := s.livePermissions()
	for _, t := range liveTopics {
		s.d.Live.Register(t.name, t.period, s.restProducer(t.path), live.WithPerm(perms[t.path]))
	}
}

// livePermissions maps each topic path to the permissions of its operation.
func (s *Server) livePermissions() map[string]string {
	out := map[string]string{}
	if s.api == nil {
		return out
	}
	oa := s.api.OpenAPI()
	for _, t := range liveTopics {
		path, _, _ := strings.Cut(t.path, "?")
		item := oa.Paths[path]
		if item == nil || item.Get == nil {
			continue
		}
		out[t.path] = strings.Join(operationAuth[item.Get.OperationID].Permissions, " ")
	}
	return out
}

func (s *Server) restProducer(path string) live.Producer {
	return func(ctx context.Context) (any, error) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil).WithContext(context.WithValue(ctx, principalKey, liveSystem()))
		req.Header.Set(liveHeader, "1")
		req.Host = "localhost"
		rec := httptest.NewRecorder()
		s.inner.ServeHTTP(rec, req)
		if rec.Code < 200 || rec.Code > 299 {
			var pb struct {
				Detail string `json:"detail"`
				Title  string `json:"title"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &pb)
			msg := pb.Detail
			if msg == "" {
				msg = pb.Title
			}
			return nil, fmt.Errorf("%s: %d %s", path, rec.Code, msg)
		}
		return json.RawMessage(rec.Body.Bytes()), nil
	}
}
