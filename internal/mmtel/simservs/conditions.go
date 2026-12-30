package simservs

import (
	"fmt"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

// UnsupportedPhrase is the xcap-error phrase for a rule condition the
// network cannot evaluate.
const UnsupportedPhrase = "condition not supported by this network"

// unsupportedConditions are the rule conditions a phone may send but the
// TAS cannot evaluate: presence and location-based ones need a presence
// source and external lists a list server that EasyIMS does not have.
// They are refused at write (TS 24.623 §5.3.1.2 constraint-failure) so
// the user is not told a rule is saved that never fires.
var unsupportedConditions = map[string]bool{
	"cp:sphere":          true,
	"presence-status":    true,
	"ocp:external-list":  true,
	"ocp:other-identity": true,
}

// IsUnsupportedCondition reports whether a condition name (as Check
// writes them: "busy", "cp:identity", "ocp:external-list") is one the
// engine cannot evaluate.
func IsUnsupportedCondition(name string) bool { return unsupportedConditions[name] }

// dateTimeLayouts are the xs:dateTime forms a validity range may use: with
// a zone (Z or an offset) or without, with or without fractional seconds.
var dateTimeLayouts = []string{
	"2006-01-02T15:04:05Z07:00",
	"2006-01-02T15:04:05",
}

// ParseDateTime reads an xs:dateTime. A value without a zone is read in
// loc (the site's time zone; UTC when nil).
func ParseDateTime(s string, loc *time.Location) (time.Time, error) {
	s = strings.TrimSpace(s)
	if loc == nil {
		loc = time.UTC
	}
	for _, l := range dateTimeLayouts {
		if t, err := time.ParseInLocation(l, s, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not an xs:dateTime (for example 2030-01-31T08:00:00Z)", s)
}

// Holds reports whether now is inside one of the ranges, the start
// included and the end excluded (RFC 4745 §6.1). An empty start or end is
// open. A range with an unreadable time never holds. loc reads times that
// carry no zone.
func Holds(ranges []TimeRange, now time.Time, loc *time.Location) bool {
	for _, r := range ranges {
		if r.From == "" && r.Until == "" {
			continue
		}
		if r.From != "" {
			f, err := ParseDateTime(r.From, loc)
			if err != nil || now.Before(f) {
				continue
			}
		}
		if r.Until != "" {
			u, err := ParseDateTime(r.Until, loc)
			if err != nil || !now.Before(u) {
				continue
			}
		}
		return true
	}
	return false
}

// LoadLocation reads the site's time zone name; blank is UTC.
func LoadLocation(name string) (*time.Location, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, "UTC") {
		return time.UTC, nil
	}
	return time.LoadLocation(name)
}

// UnsupportedRule is a stored rule with a condition the engine cannot
// evaluate.
type UnsupportedRule struct {
	Service    string   `json:"service" doc:"The service element the rule is in (communication-diversion, incoming-communication-barring, outgoing-communication-barring)"`
	Rule       string   `json:"rule" doc:"The rule's id"`
	Conditions []string `json:"conditions" doc:"The conditions that cannot be evaluated"`
	Barring    bool     `json:"barring" doc:"A barring rule: it lets calls through while the site does not treat unknown barring conditions as a match"`
}

// FindUnsupported lists the rules of a document that have a condition the
// engine cannot evaluate.
func FindUnsupported(doc *xcap.Element) []UnsupportedRule {
	var out []UnsupportedRule
	if doc == nil {
		return nil
	}
	for _, svc := range doc.Elements() {
		if svc.Space != NS || (svc.Local != CDIV && svc.Local != ICB && svc.Local != OCB) {
			continue
		}
		for _, r := range rulesOf(svc) {
			var bad []string
			for _, c := range conditionsOf(r) {
				if IsUnsupportedCondition(c) {
					bad = append(bad, c)
				}
			}
			if len(bad) == 0 {
				continue
			}
			id, _ := r.Attr("", "id")
			out = append(out, UnsupportedRule{Service: svc.Local, Rule: id, Conditions: bad, Barring: svc.Local != CDIV})
		}
	}
	return out
}

// unsupportedIn returns "service|rule|condition" for every unsupported
// condition in a document: the ones a change already carries are not
// refused again, so a phone can still edit around a rule saved before the
// network refused such conditions.
func unsupportedIn(doc *xcap.Element) map[string]bool {
	out := map[string]bool{}
	for _, u := range FindUnsupported(doc) {
		for _, c := range u.Conditions {
			out[u.Service+"|"+u.Rule+"|"+c] = true
		}
	}
	return out
}

// rulesOf are the cp:rule elements of a service's ruleset.
func rulesOf(svc *xcap.Element) []*xcap.Element {
	rs := svc.Child(NSCP, "ruleset")
	if rs == nil {
		return nil
	}
	var out []*xcap.Element
	for _, r := range rs.Elements() {
		if r.Space == NSCP && r.Local == "rule" {
			out = append(out, r)
		}
	}
	return out
}

// checkConditionValues validates the content of the conditions that carry
// some: a validity needs readable times, an identity needs ids.
func checkConditionValues(r *xcap.Element, id string) error {
	c := r.Child(NSCP, "conditions")
	if c == nil {
		return nil
	}
	for _, e := range c.Elements() {
		if e.Space != NSCP {
			continue
		}
		switch e.Local {
		case "validity":
			n := 0
			for _, ch := range e.Elements() {
				if ch.Space != NSCP || ch.Local != "from" && ch.Local != "until" {
					return schemaErr("rule %q: <cp:validity> holds only <cp:from> and <cp:until>", id)
				}
				if _, err := ParseDateTime(ch.Text(), nil); err != nil {
					return schemaErr("rule %q: %v", id, err)
				}
				n++
			}
			if n == 0 {
				return schemaErr("rule %q: <cp:validity> needs a <cp:from> and <cp:until>", id)
			}
		case "identity":
			for _, ch := range e.Elements() {
				if ch.Space != NSCP {
					continue
				}
				switch ch.Local {
				case "one":
					if v, ok := ch.Attr("", "id"); !ok || strings.TrimSpace(v) == "" {
						return schemaErr("rule %q: <cp:one> needs an id", id)
					}
				case "many", "except":
				default:
					return schemaErr("rule %q: <cp:identity> has no child <%s>", id, ch.Local)
				}
			}
		}
	}
	return nil
}
