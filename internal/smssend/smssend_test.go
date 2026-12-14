package smssend

import (
	"reflect"
	"strings"
	"testing"
)

func TestNormaliseNumber(t *testing.T) {
	for in, want := range map[string]string{
		"+1 (555) 010-1234": "+15550101234",
		"15550101234":       "15550101234",
		" 5551234 ":         "5551234",
		"+44.20.7946.0000":  "+442079460000",
	} {
		if got, err := NormaliseNumber(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "12", "abc", "+1555x", "1234567890123456", "+"} {
		if _, err := NormaliseNumber(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestParseNumbers(t *testing.T) {
	nums, bad, dups := ParseNumbers("+15550101234, 15550101234\n+15550105678;oops\n\n 5551234 ")
	if !reflect.DeepEqual(nums, []string{"+15550101234", "+15550105678", "5551234"}) || !reflect.DeepEqual(bad, []string{"oops"}) || dups != 1 {
		t.Fatalf("%v %v %d", nums, bad, dups)
	}
}

func TestSettings(t *testing.T) {
	s := SendSettings{AllowedSenders: []string{"+1 555 0100", "55555", "x"}, DefaultSender: "55555"}
	probs := s.Normalize()
	if len(probs) != 1 || !strings.Contains(probs[0], `"x"`) {
		t.Fatalf("%v", probs)
	}
	if s.RatePerMinute != 60 || s.MaxParts != 10 || s.MaxRecipients != 1000 {
		t.Fatalf("defaults not filled: %+v", s)
	}
	if !s.SenderAllowed("+15550100", "+15550000000") || !s.SenderAllowed("55555", "") || !s.SenderAllowed("15550000000", "+15550000000") {
		t.Fatal("allowed senders refused")
	}
	if s.SenderAllowed("12345", "+15550000000") {
		t.Fatal("an unlisted sender was allowed")
	}
	if p := (&SendSettings{RatePerMinute: 99999}).Normalize(); len(p) == 0 {
		t.Fatal("a rate over the limit was accepted")
	}
}
