// Package textmerge is the line-based three-way merge (diff3-like) used to
// keep the admin's hand edits across deployments and to rebase a draft onto
// a live file that changed under it.
package textmerge

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Conflict is one place where both sides changed the same lines of the base
// differently.
type Conflict struct {
	// ID identifies the conflict by what is in it, so an answer given for
	// one review still names the same conflict when it is applied.
	ID string `json:"id"`
	// Line is the 1-based line of the base where the conflict starts.
	Line int `json:"line"`
	// Ours and Theirs are the two sides' lines (newlines included).
	Ours   string `json:"ours"`
	Theirs string `json:"theirs"`
}

// Summary is a one-line description for logs and previews.
func (c Conflict) Summary() string {
	return fmt.Sprintf("near line %d: %s", c.Line, summarize(splitKeep(c.Ours), splitKeep(c.Theirs)))
}

// Merge3 merges two line-based edits of base: ours (for example the live
// file with the admin's edits, or a draft) and theirs (a new rendering, or
// the live file the draft must catch up with). It reports the places
// where both changed the same lines differently, as text like "near line 3:
// yours ..., new ...". Like diff3, a region that only one side changed takes
// that side's version; where both sides changed the same region and replaced
// it line for line, each line is settled on its own, so neighbouring
// changes are no conflict. The merged text keeps ours on a conflict.
func Merge3(base, ours, theirs string) (string, []string) {
	merged, cs := Merge(base, ours, theirs, func(Conflict) bool { return true })
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Summary()
	}
	return merged, out
}

// Merge is Merge3 with the conflicts as data: pickOurs says for each
// conflict whether the merged text takes ours (true) or theirs. It returns
// all conflicts in file order.
func Merge(base, ours, theirs string, pickOurs func(Conflict) bool) (string, []Conflict) {
	b, o, t := splitKeep(base), splitKeep(ours), splitKeep(theirs)
	mo, mt := matchLines(b, o), matchLines(b, t)
	var out []string
	var conflicts []Conflict
	conflict := func(line int, ro, rt []string) {
		jo, jt := strings.Join(ro, ""), strings.Join(rt, "")
		h := sha256.Sum256([]byte(jo + "\x00" + jt))
		c := Conflict{ID: hex.EncodeToString(h[:6]), Line: line + 1, Ours: jo, Theirs: jt}
		conflicts = append(conflicts, c)
		if pickOurs(c) {
			out = append(out, ro...)
		} else {
			out = append(out, rt...)
		}
	}
	resolve := func(rb, ro, rt []string, baseLine int) {
		switch {
		case equal(ro, rb):
			out = append(out, rt...)
		case equal(rt, rb), same(ro, rt):
			out = append(out, ro...)
		case len(ro) == len(rb) && len(rt) == len(rb):
			// Both sides replaced the region line for line: settle each
			// line on its own. Neighbouring lines that clash form one
			// conflict.
			var co, ct []string
			start := 0
			flush := func() {
				if len(co) > 0 {
					conflict(baseLine+start, co, ct)
					co, ct = nil, nil
				}
			}
			for i := range rb {
				switch {
				case ro[i] == rb[i]:
					flush()
					out = append(out, rt[i])
				case rt[i] == rb[i], sameLine(ro[i], rt[i]):
					flush()
					out = append(out, ro[i])
				default:
					if len(co) == 0 {
						start = i
					}
					co, ct = append(co, ro[i]), append(ct, rt[i])
				}
			}
			flush()
		default:
			conflict(baseLine, ro, rt)
		}
	}
	i, jo, jt := 0, 0, 0
	for {
		k := i
		for k < len(b) && (mo[k] < 0 || mt[k] < 0) {
			k++
		}
		if k == len(b) {
			resolve(b[i:], o[jo:], t[jt:], i)
			break
		}
		resolve(b[i:k], o[jo:mo[k]], t[jt:mt[k]], i)
		out = append(out, b[k])
		i, jo, jt = k+1, mo[k]+1, mt[k]+1
	}
	return strings.Join(out, ""), conflicts
}

func summarize(ours, theirs []string) string {
	first := func(l []string) string {
		for _, x := range l {
			if s := strings.TrimSpace(x); s != "" {
				if len(s) > 80 {
					s = s[:80] + "…"
				}
				return s
			}
		}
		return "(removed)"
	}
	return fmt.Sprintf("yours %q, new %q", first(ours), first(theirs))
}

// splitKeep splits into lines that keep their newline, so joining restores the text.
func splitKeep(s string) []string {
	if s == "" {
		return nil
	}
	return strings.SplitAfter(s, "\n")
}

// same reports whether both sides made the same change: line for line
// equal, or differing only in a trailing comment one of them added (sameLine).
// The merge then keeps ours, so an admin's comment survives a rendering that
// now writes the same setting.
func same(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameLine(a[i], b[i]) {
			return false
		}
	}
	return true
}

// sameLine reports whether two lines are equal once a trailing comment
// ("# ..." after the content and whitespace) and trailing
// whitespace are dropped. Comment-only and blank lines must match exactly,
// so two different comments never count as the same line.
func sameLine(a, b string) bool {
	if a == b {
		return true
	}
	ca, cb := uncommented(a), uncommented(b)
	return ca != "" && ca == cb
}

// uncommented is the line without its trailing comment and trailing
// whitespace, or "" for a blank or comment-only line. A '#' counts as a
// comment only after whitespace and outside single or double quotes.
func uncommented(l string) string {
	t := strings.TrimRight(l, " \t\r\n")
	var quote byte
	for i := 0; i < len(t); i++ {
		c := t[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#' && (i == 0 || t[i-1] == ' ' || t[i-1] == '\t'):
			t = strings.TrimRight(t[:i], " \t")
			if strings.TrimSpace(t) == "" {
				return ""
			}
			return t
		}
	}
	if strings.TrimSpace(t) == "" {
		return ""
	}
	return t
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// matchLines maps each line of a to its partner in b in a longest common
// subsequence, or -1. Common prefix and suffix are matched directly, so the
// quadratic part only covers the region that differs.
func matchLines(a, b []string) []int {
	m := make([]int, len(a))
	for i := range m {
		m[i] = -1
	}
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		m[pre] = pre
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		m[len(a)-1-suf] = len(b) - 1 - suf
		suf++
	}
	ra, rb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	n, k := len(ra), len(rb)
	if n == 0 || k == 0 {
		return m
	}
	// dp[i][j] = LCS length of ra[i:], rb[j:].
	dp := make([][]int32, n+1)
	for i := range dp {
		dp[i] = make([]int32, k+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := k - 1; j >= 0; j-- {
			switch {
			case ra[i] == rb[j]:
				dp[i][j] = dp[i+1][j+1] + 1
			case dp[i+1][j] >= dp[i][j+1]:
				dp[i][j] = dp[i+1][j]
			default:
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	for i, j := 0, 0; i < n && j < k; {
		switch {
		case ra[i] == rb[j]:
			m[pre+i] = pre + j
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			i++
		default:
			j++
		}
	}
	return m
}
