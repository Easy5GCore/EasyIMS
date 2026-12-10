package logs

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Filter is what the log viewer, exports and live streams select on. The
// text filters are applied by the agent to the redacted message.
type Filter struct {
	Functions []string
	Units     []string
	// MaxPriority keeps entries with priority <= MaxPriority (0 emerg … 7 debug).
	MaxPriority int
	Since       time.Time
	Until       time.Time
	// Text is matched literally and case-insensitively, or as an RE2
	// regular expression when Regex is set.
	Text  string
	Regex bool
	// Quick filters.
	CallID     string
	Subscriber string // IMSI, MSISDN or IMPU
	IP         string
}

// Limits on filter values.
const (
	maxTextLen   = 512
	maxListItems = 64
)

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ParseFilter reads a filter from query parameters: fn and unit
// (comma-separated), prio (0-7), since and until (RFC 3339), q, re=1,
// callid, sub and ip.
func ParseFilter(v url.Values) (Filter, error) {
	f := Filter{
		Functions:   splitList(v.Get("fn")),
		Units:       splitList(v.Get("unit")),
		MaxPriority: 7,
		Text:        v.Get("q"),
		Regex:       v.Get("re") == "1",
		CallID:      strings.TrimSpace(v.Get("callid")),
		Subscriber:  strings.TrimSpace(v.Get("sub")),
		IP:          strings.TrimSpace(v.Get("ip")),
	}
	if p := v.Get("prio"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return f, errors.New("prio must be 0-7")
		}
		f.MaxPriority = n
	}
	for key, t := range map[string]*time.Time{"since": &f.Since, "until": &f.Until} {
		if s := v.Get(key); s != "" {
			ts, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return f, fmt.Errorf("%s: use RFC 3339 (2006-01-02T15:04:05Z)", key)
			}
			*t = ts.UTC()
		}
	}
	return f, f.Validate()
}

// Values encodes the filter as query parameters (the inverse of ParseFilter).
func (f Filter) Values() url.Values {
	v := url.Values{}
	set := func(k, s string) {
		if s != "" {
			v.Set(k, s)
		}
	}
	set("fn", strings.Join(f.Functions, ","))
	set("unit", strings.Join(f.Units, ","))
	if f.MaxPriority != 7 {
		v.Set("prio", strconv.Itoa(f.MaxPriority))
	}
	if !f.Since.IsZero() {
		v.Set("since", f.Since.UTC().Format(time.RFC3339Nano))
	}
	if !f.Until.IsZero() {
		v.Set("until", f.Until.UTC().Format(time.RFC3339Nano))
	}
	set("q", f.Text)
	if f.Regex && f.Text != "" {
		v.Set("re", "1")
	}
	set("callid", f.CallID)
	set("sub", f.Subscriber)
	set("ip", f.IP)
	return v
}

// Validate checks the filter's values and patterns.
func (f Filter) Validate() error {
	if f.MaxPriority < 0 || f.MaxPriority > 7 {
		return errors.New("prio must be 0-7")
	}
	if len(f.Functions) > maxListItems || len(f.Units) > maxListItems {
		return errors.New("too many functions or units")
	}
	for _, s := range []string{f.Text, f.CallID, f.Subscriber, f.IP} {
		if len(s) > maxTextLen {
			return fmt.Errorf("filter text longer than %d characters", maxTextLen)
		}
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && !f.Until.After(f.Since) {
		return errors.New("until must be after since")
	}
	_, err := f.Patterns()
	return err
}

// Patterns returns the RE2 patterns an entry's message must all match.
func (f Filter) Patterns() ([]string, error) {
	var out []string
	if f.Text != "" {
		if f.Regex {
			if _, err := regexp.Compile(f.Text); err != nil {
				return nil, fmt.Errorf("regular expression: %w", err)
			}
			out = append(out, f.Text)
		} else {
			out = append(out, "(?i)"+regexp.QuoteMeta(f.Text))
		}
	}
	if f.CallID != "" {
		out = append(out, regexp.QuoteMeta(f.CallID))
	}
	if f.Subscriber != "" {
		p, err := subscriberPattern(f.Subscriber)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if f.IP != "" {
		p, err := ipPattern(f.IP)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// subscriberPattern matches an IMSI or MSISDN as a whole number (also
// inside an IMPI/IMPU such as sip:001010000000001@… or tel:+15551234),
// or an IMPU's user part.
func subscriberPattern(s string) (string, error) {
	if strings.IndexFunc(s, unicode.IsSpace) >= 0 {
		return "", errors.New("subscriber: no spaces")
	}
	lower := strings.ToLower(s)
	for _, scheme := range []string{"sip:", "sips:", "tel:"} {
		lower = strings.TrimPrefix(lower, scheme)
	}
	digits := strings.TrimPrefix(lower, "+")
	if allDigits(digits) {
		return `(^|[^0-9])` + digits + `($|[^0-9])`, nil
	}
	return "(?i)" + regexp.QuoteMeta(lower), nil
}

// ipPattern matches an address as a whole, in its usual and (for IPv6)
// fully expanded form, the latter being how the kernel logs it.
func ipPattern(s string) (string, error) {
	a, err := netip.ParseAddr(strings.Trim(s, "[]"))
	if err != nil {
		return "", fmt.Errorf("ip: %q is not an IP address", s)
	}
	if a.Is4() || a.Is4In6() {
		return `(^|[^0-9.])` + regexp.QuoteMeta(a.Unmap().String()) + `($|[^0-9])`, nil
	}
	forms := []string{regexp.QuoteMeta(a.String())}
	if x := a.StringExpanded(); x != a.String() {
		forms = append(forms, regexp.QuoteMeta(x))
	}
	return `(?i)(^|[^0-9a-f:])(` + strings.Join(forms, "|") + `)($|[^0-9a-f:])`, nil
}
