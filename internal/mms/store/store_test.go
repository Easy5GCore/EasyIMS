package store

import (
	"strings"
	"testing"
)

func TestTokens(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		tok, err := NewToken()
		if err != nil {
			t.Fatal(err)
		}
		if !ValidToken(tok) || seen[tok] {
			t.Fatalf("token %q invalid or repeated", tok)
		}
		seen[tok] = true
		h := HashToken(tok)
		if len(h) != 64 || strings.Contains(h, tok) {
			t.Fatalf("hash %q", h)
		}
	}
	for _, bad := range []string{"", "retrieve", "short", strings.Repeat("A", 26), strings.Repeat("a", 26) + "/x", "../../../etc/passwd"} {
		if ValidToken(bad) {
			t.Errorf("%q accepted as a token", bad)
		}
	}
	if HashToken("abc") == HashToken("abd") {
		t.Error("hash collision")
	}
}

func TestDigits(t *testing.T) {
	for in, want := range map[string]string{"+1 (555) 123-0001": "15551230001", "+15551230001/TYPE=PLMN": "15551230001", "abc": "", "": ""} {
		if got := Digits(in); got != want {
			t.Errorf("Digits(%q) = %q, want %q", in, got, want)
		}
	}
}
