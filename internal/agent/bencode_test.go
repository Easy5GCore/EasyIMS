package agent

import (
	"reflect"
	"testing"
)

func TestBencodeRoundTrip(t *testing.T) {
	in := map[string]any{"command": "statistics", "list": []any{"a", 3}, "n": 42}
	enc := bencode(in)
	if string(enc) != "d7:command10:statistics4:listl1:ai3ee1:ni42ee" {
		t.Fatalf("encode: %s", enc)
	}
	v, n, err := bdecode(enc)
	if err != nil || n != len(enc) {
		t.Fatal(err, n)
	}
	want := map[string]any{"command": "statistics", "list": []any{"a", int64(3)}, "n": int64(42)}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("decode: %#v", v)
	}
	if _, _, err := bdecode([]byte("d3:abc")); err == nil {
		t.Fatal("truncated input accepted")
	}
}
