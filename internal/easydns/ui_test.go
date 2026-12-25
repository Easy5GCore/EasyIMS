package easydns

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every id, state, step and core code the backend emits has words in
// web/src/lib/easydns.ts (the DNS page explains everything it shows).
func TestUIExplainsEveryCode(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "lib", "easydns.ts"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	has := func(code string) bool {
		return strings.Contains(src, "\n  "+code+":") || strings.Contains(src, "\n  \""+code+"\":") ||
			strings.Contains(src, "\n  '"+code+"':")
	}
	for _, c := range append(Codes(), CoreCodes()...) {
		if !has(c) {
			t.Errorf("web/src/lib/easydns.ts has no words for %q", c)
		}
	}
	for _, c := range StepNames() {
		if !has(`"`+c+`"`) && !strings.Contains(src, `"`+c+`":`) {
			t.Errorf("web/src/lib/easydns.ts has no words for the step %q", c)
		}
	}
	// the record types the publication carries
	for _, ty := range []string{"A", "AAAA", "CNAME", "NS", "SRV", "NAPTR", "TXT"} {
		if !has(ty) {
			t.Errorf("no words for record type %s", ty)
		}
	}
}
