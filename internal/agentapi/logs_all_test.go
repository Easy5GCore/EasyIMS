package agentapi

import "testing"

func TestLogQueryAllRoundTrip(t *testing.T) {
	q := LogQuery{All: true, MaxPriority: 7}
	v := q.Values()
	if v.Get("all") != "1" {
		t.Fatalf("values %v lack all=1", v)
	}
	got, err := ParseLogQuery(v)
	if err != nil || !got.All {
		t.Fatalf("parse: %+v %v", got, err)
	}
	if v := (LogQuery{MaxPriority: 7}).Values(); v.Has("all") {
		t.Errorf("all set without All: %v", v)
	}
}
