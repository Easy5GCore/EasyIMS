package chfgw

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// fakeCHF is a small Nchf_ConvergedCharging server for tests: Create
// (201 + Location, or 200 for one-time events), Update, Release, problem
// answers per subscriber, a forced status, a delay, and a required token.
type fakeCHF struct {
	mu        sync.Mutex
	requests  []fakeRequest
	resources map[string]bool
	nextRef   int

	status       int               // answer every request with this status (0: normal)
	delay        time.Duration     // wait before answering
	token        string            // required Bearer token ("" none)
	refuse       map[string]string // subscriberIdentifier -> cause
	grant        uint32            // granted time (0: as requested)
	failover     bool              // answer FAILOVER_SUPPORTED
	anyRef       bool              // accept Update/Release for refs it did not create
	absoluteLoc  bool              // absolute Location (default relative, as SigScale)
	singularUnit bool              // grant service units as "serviceSpecificUnit"
	sigscale     bool              // as SigScale CHF: events need requestedUnit (else 400) and get 201 + Location
	notifyURIs   []string
}

type fakeRequest struct {
	Method, Path, Auth string
	ProtoMajor         int
	Body               map[string]any
	Upgrade            string // the Upgrade header (an h2c upgrade attempt)
}

func newFakeCHF() *fakeCHF {
	return &fakeCHF{resources: map[string]bool{}, refuse: map[string]string{}}
}

func (f *fakeCHF) set(fn func(f *fakeCHF)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeCHF) count(suffix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r.Method == http.MethodPost && strings.HasSuffix(r.Path, suffix) {
			n++
		}
	}
	return n
}

func (f *fakeCHF) last() fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return fakeRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func (f *fakeCHF) all() []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRequest(nil), f.requests...)
}

func (f *fakeCHF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	f.mu.Lock()
	f.requests = append(f.requests, fakeRequest{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.ProtoMajor, body, r.Header.Get("Upgrade")})
	status, delay, token := f.status, f.delay, f.token
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
		writeProblem(w, http.StatusUnauthorized, "")
		return
	}
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	const collection = "/nchf-convergedcharging/v3/chargingdata"
	rest, ok := strings.CutPrefix(r.URL.Path, collection)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case rest == "":
		sub, _ := body["subscriberIdentifier"].(string)
		if cause, ok := f.refuse[sub]; ok {
			code := http.StatusForbidden
			if cause == "USER_UNKNOWN" {
				code = http.StatusNotFound
			}
			if cause == "CHARGING_FAILED" {
				code = http.StatusBadRequest
			}
			writeProblem(w, code, cause)
			return
		}
		if n, _ := body["notifyUri"].(string); n != "" {
			f.notifyURIs = append(f.notifyURIs, n)
		}
		if f.sigscale {
			// SigScale CHF picks the rating context from nodeFunctionality
			// and crashes (500) on anything else.
			switch path(body, "nfConsumerIdentification", "nodeFunctionality") {
			case "IMS_Node", "SMSF":
			default:
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		if one, _ := body["oneTimeEvent"].(bool); one {
			if !f.sigscale {
				writeJSON(w, http.StatusOK, map[string]any{"multipleUnitInformation": f.mui(body, true)})
				return
			}
			// SigScale: units only as requestedUnit.serviceSpecificUnit;
			// a usedUnitContainer is refused.
			if path(body, "multipleUnitUsage", 0, "usedUnitContainer") != nil ||
				path(body, "multipleUnitUsage", 0, "requestedUnit", "serviceSpecificUnit") == nil {
				writeProblem(w, http.StatusBadRequest, "CHARGING_FAILED")
				return
			}
		}
		f.nextRef++
		ref := fmt.Sprintf("ref%d", f.nextRef)
		f.resources[ref] = true
		loc := collection + "/" + ref
		if f.absoluteLoc {
			loc = "http://" + r.Host + loc
		}
		w.Header().Set("Location", loc)
		writeJSON(w, http.StatusCreated, f.answer(body))
	case strings.HasSuffix(rest, "/update"), strings.HasSuffix(rest, "/release"):
		ref := strings.Trim(strings.TrimSuffix(strings.TrimSuffix(rest, "/update"), "/release"), "/")
		if !f.resources[ref] && !f.anyRef {
			w.WriteHeader(http.StatusNotFound) // as SigScale: no body
			return
		}
		if strings.HasSuffix(rest, "/release") {
			delete(f.resources, ref)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusOK, f.answer(body))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeCHF) answer(body map[string]any) map[string]any {
	a := map[string]any{"invocationSequenceNumber": body["invocationSequenceNumber"], "multipleUnitInformation": f.mui(body, false)}
	if f.failover {
		a["sessionFailover"] = "FAILOVER_SUPPORTED"
	}
	return a
}

func (f *fakeCHF) mui(body map[string]any, event bool) []any {
	var out []any
	muu, _ := body["multipleUnitUsage"].([]any)
	for _, x := range muu {
		u, _ := x.(map[string]any)
		info := map[string]any{"ratingGroup": u["ratingGroup"], "resultCode": "SUCCESS"}
		if req, ok := u["requestedUnit"].(map[string]any); ok && (!event || f.sigscale) {
			g := map[string]any{}
			if t, ok := req["time"]; ok {
				g["time"] = t
				if f.grant != 0 {
					g["time"] = f.grant
				}
			}
			s, ok := req["serviceSpecificUnits"]
			if !ok {
				s, ok = req["serviceSpecificUnit"]
			}
			if ok {
				if f.singularUnit {
					g["serviceSpecificUnit"] = s
				} else {
					g["serviceSpecificUnits"] = s
				}
			}
			info["grantedUnit"] = g
			if !f.sigscale {
				info["validityTime"] = 600
			}
		}
		out = append(out, info)
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeProblem(w http.ResponseWriter, status int, cause string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "cause": cause})
}
