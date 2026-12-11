package observability

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPromQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		switch {
		case r.URL.Path == "/api/v1/query" && q == "one":
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1765440000,"3.2"]}]}}`))
		case r.URL.Path == "/api/v1/query" && q == "none":
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		case r.URL.Path == "/api/v1/query" && q == "nan":
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1765440000,"NaN"]}]}}`))
		case r.URL.Path == "/api/v1/query" && q == "scalar":
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"scalar","result":[1765440000,"7"]}}`))
		case r.URL.Path == "/api/v1/query":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"status":"error","errorType":"bad_data","error":"parse error"}`))
		case r.URL.Path == "/api/v1/query_range":
			if r.URL.Query().Get("step") != "60" {
				t.Errorf("step = %q", r.URL.Query().Get("step"))
			}
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[1765440000,"1"],[1765440060,"NaN"],[1765440120,"2"]]}]}}`))
		}
	}))
	defer srv.Close()
	p := Prom{URL: srv.URL}
	ctx := context.Background()

	if v, err := p.Query(ctx, "one"); err != nil || v != 3.2 {
		t.Fatalf("one: %v %v", v, err)
	}
	if v, err := p.Query(ctx, "scalar"); err != nil || v != 7 {
		t.Fatalf("scalar: %v %v", v, err)
	}
	for _, q := range []string{"none", "nan"} {
		if _, err := p.Query(ctx, q); !errors.Is(err, ErrNoData) {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := p.Query(ctx, "bad("); err == nil || err.Error() != "prometheus: bad_data: parse error" {
		t.Fatalf("bad: %v", err)
	}
	pts, err := p.QueryRange(ctx, "x", time.Unix(1765440000, 0), time.Unix(1765440120, 0), time.Minute)
	if err != nil || len(pts) != 2 || pts[0].V != 1 || pts[1].V != 2 || pts[1].T.Unix() != 1765440120 {
		t.Fatalf("range: %+v %v", pts, err)
	}
}
