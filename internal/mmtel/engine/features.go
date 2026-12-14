package engine

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Dialled feature codes (ADR-0029 Q5) let phones without Ut change their
// services, US style: *72 and a number forwards all calls, *73 stops it,
// *67 before a number hides the caller ID for that call. kamailio-tas gets
// the caller's INVITE (originating iFC) before the S-CSCF sends star codes
// to the PSTN gateway, so codes are matched on the Request-URI as dialled.
// A change code ends the call with an answer (easyims-mmtel makes the
// change, recorded in the subscriber's history); a per-call code is
// removed from the Request-URI and the call goes on.

// Feature names, as the configuration uses them.
const (
	FeatureCFUOn    = "cfu_on"    // forward all calls (to the number after the code)
	FeatureCFUOff   = "cfu_off"   // stop forwarding all calls
	FeatureCFBOn    = "cfb_on"    // forward when busy
	FeatureCFBOff   = "cfb_off"   //
	FeatureCFNROn   = "cfnr_on"   // forward on no answer
	FeatureCFNROff  = "cfnr_off"  //
	FeatureDNDOn    = "dnd_on"    // Do Not Disturb
	FeatureDNDOff   = "dnd_off"   //
	FeatureACROn    = "acr_on"    // anonymous call rejection
	FeatureACROff   = "acr_off"   //
	FeatureHideOnce = "hide_once" // hide the caller ID on this call
	FeatureShowOnce = "show_once" // show the caller ID on this call
)

// Features lists the feature codes in the order the GUI shows them.
var Features = []string{FeatureCFUOn, FeatureCFUOff, FeatureCFBOn, FeatureCFBOff, FeatureCFNROn, FeatureCFNROff,
	FeatureDNDOn, FeatureDNDOff, FeatureACROn, FeatureACROff, FeatureHideOnce, FeatureShowOnce}

// DefaultFeatureCodes are the North American vertical service codes.
var DefaultFeatureCodes = map[string]string{
	FeatureCFUOn: "*72", FeatureCFUOff: "*73", FeatureCFBOn: "*90", FeatureCFBOff: "*91",
	FeatureCFNROn: "*92", FeatureCFNROff: "*93", FeatureDNDOn: "*78", FeatureDNDOff: "*79",
	FeatureACROn: "*77", FeatureACROff: "*87", FeatureHideOnce: "*67", FeatureShowOnce: "*82",
}

// FeatureTakesNumber reports whether a number follows the code: forwarding
// targets (optional: alone, the code turns the last target on again) and
// the number called with a per-call code (required).
func FeatureTakesNumber(f string) bool {
	switch f {
	case FeatureCFUOn, FeatureCFBOn, FeatureCFNROn, FeatureHideOnce, FeatureShowOnce:
		return true
	}
	return false
}

// PerCall reports whether a feature applies to the call it starts rather
// than changing the subscriber's settings.
func PerCall(f string) bool { return f == FeatureHideOnce || f == FeatureShowOnce }

// The spoken confirmations' messages besides the features' own (a change
// code's feature name names what is said after it).
const (
	PromptNumber        = "number"          // before the forwarding number, read digit by digit
	PromptNotAvailable  = "not_available"   // the service is off or not provided
	PromptNotAllowed    = "not_allowed"     // the forwarding target is refused
	PromptBadNumber     = "bad_number"      // not a telephone number
	PromptDialNumber    = "dial_number"     // the number is missing
	PromptDialCodeAlone = "dial_code_alone" // the code takes no number
	PromptTryLater      = "try_later"       // the change could not be stored
)

// Refusal reasons the engine gives (reason phrases of the answer).
const (
	WhyDialNumber    = "Dial the number after the code"
	WhyDialCodeAlone = "Dial the code alone"
	WhyNotANumber    = "Not a telephone number"
)

// FeatureCodeRe is the form of a code: * or # and one to four digits.
var FeatureCodeRe = regexp.MustCompile(`^[*#][0-9]{1,4}$`)

// FeatureAnswers are the responses a change code's call may end with.
var FeatureAnswers = []int{403, 404, 480, 486, 487, 603}

// CheckFeatureCodes reports what is wrong with a set of codes: unknown
// features, malformed codes, a code used twice, or a code that starts
// another (the digits after it would be ambiguous).
func CheckFeatureCodes(codes map[string]string) []error {
	var errs []error
	type fc struct{ f, c string }
	var seen []fc
	for _, f := range slices.Sorted(maps.Keys(codes)) {
		c := codes[f]
		if !slices.Contains(Features, f) {
			errs = append(errs, fmt.Errorf("unknown feature %q", f))
			continue
		}
		if c == "" {
			continue
		}
		if !FeatureCodeRe.MatchString(c) {
			errs = append(errs, fmt.Errorf("%s: %q is not * or # and 1–4 digits", f, c))
			continue
		}
		for _, o := range seen {
			switch {
			case o.c == c:
				errs = append(errs, fmt.Errorf("%s and %s both use %s", o.f, f, c))
			case strings.HasPrefix(c, o.c) || strings.HasPrefix(o.c, c):
				errs = append(errs, fmt.Errorf("%s (%s) and %s (%s): one code starts the other", o.f, o.c, f, c))
			}
		}
		seen = append(seen, fc{f, c})
	}
	return errs
}

var dialledNumberRe = regexp.MustCompile(`^\+?[0-9]{1,20}$`)

// featureHit is a feature code found in a Request-URI.
type featureHit struct {
	Feature, Code, Number string
	// URI is the Request-URI without the code (per-call features).
	URI string
	// Code and reason of a refusal (a malformed number).
	Refuse int
	Why    string
}

// matchFeature finds a configured code at the start of the dialled user
// part. The number may be separated from the code by '*' and end in '#'
// (GSM habits); visual separators are ignored.
func matchFeature(cfg Config, ruri string) (featureHit, bool) {
	if len(cfg.FeatureCodes) == 0 {
		return featureHit{}, false
	}
	prefix, user, rest, ok := splitDialled(ruri)
	if !ok {
		return featureHit{}, false
	}
	type fc struct{ feature, code string }
	var codes []fc
	for f, c := range cfg.FeatureCodes {
		if c != "" {
			codes = append(codes, fc{f, c})
		}
	}
	// Longest first, so a code is never taken for a shorter one it starts
	// with (the settings refuse such pairs anyway).
	slices.SortFunc(codes, func(a, b fc) int {
		return cmp.Or(cmp.Compare(len(b.code), len(a.code)), cmp.Compare(a.code, b.code))
	})
	for _, c := range codes {
		if !strings.HasPrefix(user, c.code) {
			continue
		}
		h := featureHit{Feature: c.feature, Code: c.code}
		arg := strings.TrimSuffix(user[len(c.code):], "#")
		arg = strings.TrimPrefix(arg, "*")
		arg = strings.Map(func(r rune) rune {
			if strings.ContainsRune("-.() ", r) {
				return -1
			}
			return r
		}, arg)
		switch {
		case arg == "" && PerCall(c.feature):
			h.Refuse, h.Why = 484, WhyDialNumber
		case arg == "":
		case !FeatureTakesNumber(c.feature):
			h.Refuse, h.Why = 484, WhyDialCodeAlone
		case !dialledNumberRe.MatchString(arg):
			h.Refuse, h.Why = 484, WhyNotANumber
		default:
			h.Number = arg
		}
		if PerCall(c.feature) && h.Refuse == 0 {
			h.URI = prefix + h.Number + rest
		}
		return h, true
	}
	return featureHit{}, false
}

// splitDialled splits a sip:, sips: or tel: Request-URI into the scheme,
// the dialled digits (unescaped: phones send '#' as %23) and the rest (user
// parameters such as phone-context, the host and URI parameters).
func splitDialled(ruri string) (prefix, user, rest string, ok bool) {
	ruri = strings.TrimSpace(strings.Trim(strings.TrimSpace(ruri), "<>"))
	low := strings.ToLower(ruri)
	var i int
	switch {
	case strings.HasPrefix(low, "sip:"), strings.HasPrefix(low, "tel:"):
		i = 4
	case strings.HasPrefix(low, "sips:"):
		i = 5
	default:
		return "", "", "", false
	}
	body := ruri[i:]
	end := strings.IndexAny(body, ";@")
	if strings.HasPrefix(low, "sip") {
		at := strings.IndexByte(body, '@')
		if at < 0 {
			return "", "", "", false
		}
		if end < 0 || end > at {
			end = at
		}
	} else if end < 0 {
		end = len(body)
	}
	u, err := url.PathUnescape(body[:end])
	if err != nil || u == "" {
		return "", "", "", false
	}
	return ruri[:i], u, body[end:], true
}

// featureService names a change code's service for logs and metrics.
func featureService(f string) string {
	switch f {
	case FeatureCFUOn, FeatureCFUOff:
		return "CFU"
	case FeatureCFBOn, FeatureCFBOff:
		return "CFB"
	case FeatureCFNROn, FeatureCFNROff:
		return "CFNR"
	case FeatureDNDOn, FeatureDNDOff:
		return "DND"
	case FeatureACROn, FeatureACROff:
		return "ACR"
	}
	return "OIR"
}

// featureDisabled: the service family behind a change code is off
// network-wide.
func featureDisabled(cfg Config, f string) (bool, string) {
	switch f {
	case FeatureCFUOn, FeatureCFUOff, FeatureCFBOn, FeatureCFBOff, FeatureCFNROn, FeatureCFNROff:
		return cfg.DisableCDIV, "Call forwarding is not available"
	case FeatureACROn, FeatureACROff:
		return cfg.DisableICB, "Anonymous call rejection is not available"
	case FeatureHideOnce:
		return cfg.DisableOIR, "Caller ID blocking is not available"
	}
	return false, ""
}
