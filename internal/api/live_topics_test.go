package api

import (
	"strings"
	"testing"
	"time"
)

// Every status topic mirrors a real GET endpoint, is read at least every 5 s
// and has a unique name.
func TestLiveTopicsMirrorRealEndpoints(t *testing.T) {
	s := &Server{}
	_ = s.handler()
	oa := s.api.OpenAPI()
	seen := map[string]bool{}
	for _, tp := range liveTopics {
		if seen[tp.name] || !strings.HasPrefix(tp.name, "status:") {
			t.Errorf("bad or duplicate topic %q", tp.name)
		}
		seen[tp.name] = true
		if tp.period > 5*time.Second {
			t.Errorf("%s: period %v is slower than 5 s", tp.name, tp.period)
		}
		path, _, _ := strings.Cut(tp.path, "?")
		item := oa.Paths[path]
		if item == nil || item.Get == nil {
			t.Errorf("%s: no GET %s", tp.name, path)
			continue
		}
		if _, ok := operationAuth[item.Get.OperationID]; !ok {
			t.Errorf("%s: %s has no recorded permissions", tp.name, item.Get.OperationID)
		}
	}
}
