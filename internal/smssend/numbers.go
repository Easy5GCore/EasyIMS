// Package smssend sends SMS from EasyIMS (ADR-0039): to numbers, to every
// subscriber with a number, or to a saved recipient list. A send is a
// durable job that submits each message to the built-in SMSC over SMPP at
// a limited rate and then follows each recipient's delivery in the SMSC's
// message records. Everything here is metadata about sends; the message
// text lives in the send's row until its retention ends.
package smssend

import (
	"fmt"
	"strings"
)

// NormaliseNumber cleans a typed number: spaces, dots, dashes and
// brackets go; "+" is kept at the front (international form); 3 to 15
// digits remain. Digits without "+" are left for the SMSC's numbering
// plan to read, as for a subscriber dialling them.
func NormaliseNumber(v string) (string, error) {
	v = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "", "\t", "").Replace(strings.TrimSpace(v))
	plus := strings.HasPrefix(v, "+")
	d := strings.TrimPrefix(v, "+")
	if len(d) < 3 || len(d) > 15 {
		return "", fmt.Errorf("%q: a number needs 3 to 15 digits", v)
	}
	for _, r := range d {
		if r < '0' || r > '9' {
			return "", fmt.Errorf("%q is not a number", v)
		}
	}
	if plus {
		return "+" + d, nil
	}
	return d, nil
}

// digitsOf is the number's digits, the key that makes two spellings of a
// number the same recipient.
func digitsOf(n string) string { return strings.TrimPrefix(n, "+") }

// ParseNumbers splits free text (one number per line, or separated by
// commas, semicolons or spaces) into normalised, de-duplicated numbers.
// invalid are the entries that are not numbers; dups counts repeats.
func ParseNumbers(text string) (numbers, invalid []string, dups int) {
	f := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ';' })
	return NormaliseList(f)
}

// NormaliseList normalises and de-duplicates a list of entries.
func NormaliseList(in []string) (numbers, invalid []string, dups int) {
	seen := map[string]bool{}
	numbers, invalid = []string{}, []string{}
	for _, e := range in {
		if strings.TrimSpace(e) == "" {
			continue
		}
		n, err := NormaliseNumber(e)
		if err != nil {
			invalid = append(invalid, strings.TrimSpace(e))
			continue
		}
		if seen[digitsOf(n)] {
			dups++
			continue
		}
		seen[digitsOf(n)] = true
		numbers = append(numbers, n)
	}
	return
}
