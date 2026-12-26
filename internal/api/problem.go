package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// The standby's API (which does not run huma) answers errors as RFC 9457
// problem documents with a stable machine code: type is
// "urn:easyims:problem:<code>" and code repeats <code>. Clients match on
// code (or type), never on title or detail, which are for people and may
// change. The normal API keeps huma's own error model; huma.NewError is not
// replaced here.

// ProblemTypePrefix prefixes every problem type URN.
const ProblemTypePrefix = "urn:easyims:problem:"

// ProblemDetails is the API's error body (application/problem+json).
type ProblemDetails struct {
	Type   string              `json:"type" doc:"Stable URN of the condition: urn:easyims:problem:<code>" example:"urn:easyims:problem:link.stale_plan"`
	Code   string              `json:"code" doc:"The condition's stable code (type without its prefix). Match on this, never on title or detail" example:"link.stale_plan"`
	Title  string              `json:"title,omitempty" doc:"Short, human-readable summary (the HTTP status text)" example:"Conflict"`
	Status int                 `json:"status,omitempty" doc:"HTTP status code" example:"409"`
	Detail string              `json:"detail,omitempty" doc:"Human-readable explanation; wording may change" example:"the core changed since the plan; plan again"`
	Errors []*huma.ErrorDetail `json:"errors,omitempty" doc:"Field-level details: location is a JSON path into the request (body.dnns[1].subnet)"`
	// LinkState is set on link token errors (link.token_revoked).
	LinkState string `json:"link_state,omitempty" doc:"On link token errors: the link's state as the core sees it (unlinked, linked)" example:"unlinked"`
	// ManagerURL is set on managed_by_easymanager: EasyManager's web URL.
	ManagerURL string `json:"manager_url,omitempty" doc:"On managed_by_easymanager: EasyManager's web URL, where this change is made"`
	// RetryAfter is also sent as the Retry-After header.
	RetryAfter int `json:"retry_after,omitempty" doc:"Seconds to wait before retrying (also sent as the Retry-After header)" example:"30"`

	headers http.Header
}

func (p *ProblemDetails) Error() string { return p.Detail }

// GetStatus is the HTTP status (huma.StatusError).
func (p *ProblemDetails) GetStatus() int { return p.Status }

// ContentType serves problems as application/problem+json.
func (p *ProblemDetails) ContentType(ct string) string {
	if ct == "application/json" {
		return "application/problem+json"
	}
	if ct == "application/cbor" {
		return "application/problem+cbor"
	}
	return ct
}

// Add appends a field detail (huma's request validation uses it).
func (p *ProblemDetails) Add(err error) {
	if c, ok := err.(huma.ErrorDetailer); ok {
		p.Errors = append(p.Errors, c.ErrorDetail())
		return
	}
	p.Errors = append(p.Errors, &huma.ErrorDetail{Message: err.Error()})
}

// GetHeaders carries Retry-After (huma.HeadersError).
func (p *ProblemDetails) GetHeaders() http.Header {
	if p.headers == nil {
		p.headers = http.Header{}
	}
	if p.RetryAfter > 0 && p.headers.Get("Retry-After") == "" {
		p.headers.Set("Retry-After", strconv.Itoa(p.RetryAfter))
	}
	return p.headers
}

// problemCodeOf is the generic code of an HTTP status.
func problemCodeOf(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthenticated"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusNotAcceptable:
		return "not_acceptable"
	case http.StatusConflict:
		return "conflict"
	case http.StatusGone:
		return "gone"
	case http.StatusPreconditionFailed:
		return "precondition_failed"
	case http.StatusRequestEntityTooLarge:
		return "too_large"
	case http.StatusUnsupportedMediaType:
		return "unsupported_media_type"
	case http.StatusUnprocessableEntity:
		return "invalid"
	case http.StatusPreconditionRequired:
		return "precondition_required"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusBadGateway:
		return "agent_error"
	case http.StatusServiceUnavailable:
		return "unavailable"
	case http.StatusGatewayTimeout:
		return "timeout"
	}
	if status >= 500 {
		return "internal"
	}
	return "error"
}

// problem is an error with a stable code. errs are field details
// (huma.ErrorDetail) or plain errors.
func problem(status int, code, detail string, errs ...error) *ProblemDetails {
	if code == "" {
		code = problemCodeOf(status)
	}
	p := &ProblemDetails{Type: ProblemTypePrefix + code, Code: code, Title: http.StatusText(status), Status: status, Detail: detail}
	for _, e := range errs {
		if e != nil {
			p.Add(e)
		}
	}
	return p
}

// withRetryAfter sets the Retry-After seconds of a problem.
func withRetryAfter(p *ProblemDetails, seconds int) *ProblemDetails {
	p.RetryAfter = seconds
	return p
}

// writeProblem writes a problem outside huma (middleware).
func writeProblem(w http.ResponseWriter, p *ProblemDetails) {
	for k, v := range p.GetHeaders() {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	b := new(strings.Builder)
	_ = jsonEncode(b, p)
	_, _ = w.Write([]byte(b.String()))
}

func jsonEncode(w *strings.Builder, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
