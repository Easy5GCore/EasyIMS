package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/owner"
)

// TestOwnershipPolicy walks every registered write operation: each is either
// in an owned area or explicitly exempt, so a new endpoint has to decide
// (add it to ownershipPolicy) before this test passes.
func TestOwnershipPolicy(t *testing.T) {
	b, err := OpenAPISpec()
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	writes := map[string]string{}
	for path, ops := range spec.Paths {
		for method, op := range ops {
			if method == "get" || method == "head" {
				continue
			}
			writes[op.OperationID] = strings.ToUpper(method) + " " + path
		}
	}
	if len(writes) < 150 {
		t.Fatalf("only %d write operations found; the walk is broken", len(writes))
	}
	for id, what := range writes {
		pol, ok := ownershipPolicy[id]
		switch {
		case !ok:
			t.Errorf("%s (%s) is not in ownershipPolicy: decide whether EasyManager owns it (an owned Area) or it is exempt (a reason)", id, what)
		case (pol.Area == "") == (pol.Exempt == ""):
			t.Errorf("%s (%s) must have exactly one of Area and Exempt", id, what)
		case pol.Area != "" && !slices.Contains(owner.Areas, pol.Area):
			t.Errorf("%s has an unknown area %q", id, pol.Area)
		}
	}
	for id := range ownershipPolicy {
		if _, ok := writes[id]; !ok {
			t.Errorf("ownershipPolicy names %s, which is not a write operation of the API", id)
		}
	}
	// The contract's examples.
	owned := []string{"saveIMSSite", "deployIMS", "applyNetwork", "switchoverHA", "deployPSTN", "saveCharging", "putBackupSettings", "restartOSUpdateServices", "createFullBackup"}
	exempt := []string{"createSubscriber", "updateUser", "setUserPassword", "acknowledgeCrashes", "acknowledgeEmergency", "setHAMaintenance", "startTrace"}
	for _, id := range owned {
		if p, ok := ownershipPolicy[id]; !ok || p.Area == "" {
			t.Errorf("%s must be owned", id)
		}
	}
	for _, id := range exempt {
		if p, ok := ownershipPolicy[id]; !ok || p.Area != "" {
			t.Errorf("%s must be exempt", id)
		}
	}
	// Every owned area is used.
	used := map[owner.Area]bool{}
	for _, p := range ownershipPolicy {
		used[p.Area] = true
	}
	for _, a := range owner.Areas {
		if !used[a] {
			t.Errorf("area %s has no operation", a)
		}
	}
}
