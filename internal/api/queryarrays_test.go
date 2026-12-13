package api

import (
	"encoding/json"
	"testing"
)

// The web client (openapi-fetch) sends an array query parameter as the
// parameter repeated (identity=a&identity=b). Huma reads only the first
// occurrence, split at commas, unless the parameter is declared with
// explode: /ims/ue-access then filtered on the first identity alone.
func TestArrayQueryParamsExplode(t *testing.T) {
	b, err := OpenAPISpec()
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Parameters  []struct {
				Name    string `json:"name"`
				In      string `json:"in"`
				Explode *bool  `json:"explode"`
				Schema  struct {
					Type string `json:"type"`
				} `json:"schema"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	n := 0
	for path, ops := range spec.Paths {
		for method, op := range ops {
			for _, p := range op.Parameters {
				if p.In != "query" || p.Schema.Type != "array" {
					continue
				}
				n++
				if p.Explode == nil || !*p.Explode {
					t.Errorf("%s %s (%s): array query parameter %q is not explode", method, path, op.OperationID, p.Name)
				}
			}
		}
	}
	if n == 0 {
		t.Error("no array query parameters found: the spec's shape changed")
	}
}

func TestSplitIdentities(t *testing.T) {
	got := splitIdentities([]string{"001010000009901", "15550009902, 001010000009903", "", " "})
	want := []string{"001010000009901", "15550009902", "001010000009903"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}
