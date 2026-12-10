package ims

import (
	"fmt"
	"strings"
)

// merge3 merges two line-based edits of base: ours (the live file, with the
// admin's edits) and theirs (EasyIMS's new rendering). It reports the lines
// where both changed the same place differently. Like diff3, a region that
// only one side changed takes that side's version.
func merge3(base, ours, theirs string) (string, []string) {
	b, o, t := splitKeep(base), splitKeep(ours), splitKeep(theirs)
	mo, mt := matchLines(b, o), matchLines(b, t)
	var out []string
	var conflicts []string
	i, jo, jt := 0, 0, 0
	resolve := func(rb, ro, rt []string, baseLine int) {
		switch {
		case equal(ro, rb):
			out = append(out, rt...)
		case equal(rt, rb), equal(ro, rt):
			out = append(out, ro...)
		default:
			out = append(out, ro...) // keep the admin's text; the caller decides
			conflicts = append(conflicts, fmt.Sprintf("near line %d: %s", baseLine+1, summarize(ro, rt)))
		}
	}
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
