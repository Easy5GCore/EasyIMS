package agent

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/haendpoint"
)

func TestHAEndpointKey(t *testing.T) {
	old := pairKeyFile
	t.Cleanup(func() { pairKeyFile = old })
	pairKeyFile = filepath.Join(t.TempDir(), "pair.key")
	s := &Server{}
	rec := httptest.NewRecorder()
	s.handleHAEndpointKey(rec, httptest.NewRequest(http.MethodGet, "/v1/ha/endpoint-key", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("not paired: %d %s", rec.Code, rec.Body)
	}
	k := []byte("0123456789abcdef0123456789abcdef")
	if err := os.WriteFile(pairKeyFile, []byte(hex.EncodeToString(k)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	s.handleHAEndpointKey(rec, httptest.NewRequest(http.MethodGet, "/v1/ha/endpoint-key", nil))
	var out agentapi.HAEndpointKey
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("paired: %d %s", rec.Code, rec.Body)
	}
	if out.Key != hex.EncodeToString(haendpoint.DeriveKey(k)) || out.Key == hex.EncodeToString(k) {
		t.Error("the key is not the derived one")
	}
}
