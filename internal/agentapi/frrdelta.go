package agentapi

// Parsing frr-reload.py --test output, shared by the API (the review) and
// the agent (the re-check after an apply).

import (
	"regexp"
	"strings"
)

// reLogLine is a frr-reload.py log line (its level may be colored).
var reLogLine = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d,\d+ `)

// FRRDeltaSep joins a delta line to its parent contexts.
const FRRDeltaSep = " > "

// ignoredDelta are lines frr-reload.py reports that EasyIMS leaves alone:
// FRR takes the hostname from the system, and the version line can't be
// removed.
var ignoredDelta = regexp.MustCompile(`^(no )?(hostname|frr version)\b`)

// ParseFRRReload reads frr-reload.py --test output into leaf lines with
// their context ("router bgp 65010 > address-family ipv4 unicast > network
// 10.0.0.0/8").
func ParseFRRReload(out string) (add, del []string) {
	var d struct{ Add, Delete []string }
	d.Add, d.Delete = []string{}, []string{}
	var cur *[]string
	var stack []deltaFrame
	flush := func(upTo int) {
		// Pop frames at or deeper than upTo; a frame without children is a
		// one-line context and is itself an entry.
		for len(stack) > 0 && stack[len(stack)-1].indent >= upTo {
			f := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if !f.kids && cur != nil {
				*cur = append(*cur, joinCtx(stack, f.text))
			}
		}
	}
	lines := strings.Split(out, "\n")
	for i := 0; i < len(lines); i++ {
		raw := strings.TrimRight(lines[i], " \r")
		t := strings.TrimSpace(raw)
		switch {
		case t == "Lines To Delete":
			flush(0)
			cur = &d.Delete
			continue
		case t == "Lines To Add":
			flush(0)
			cur = &d.Add
			continue
		case strings.HasPrefix(t, "====="), t == "", t == "!", cur == nil:
			continue
		case reLogLine.MatchString(raw):
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if t == "exit" || t == "exit-address-family" || t == "exit-vrf" || t == "end" {
			flush(indent)
			continue
		}
		flush(indent)
		if len(stack) > 0 {
			stack[len(stack)-1].kids = true
		}
		stack = append(stack, deltaFrame{indent: indent, text: t})
	}
	flush(0)
	filter := func(l []string) []string {
		out := []string{}
		for _, x := range l {
			if !ignoredDelta.MatchString(x) {
				out = append(out, x)
			}
		}
		return out
	}
	return filter(d.Add), filter(d.Delete)
}

type deltaFrame struct {
	indent int
	text   string
	kids   bool
}

func joinCtx(stack []deltaFrame, leaf string) string {
	var parts []string
	for _, f := range stack {
		parts = append(parts, f.text)
	}
	return strings.Join(append(parts, leaf), FRRDeltaSep)
}
