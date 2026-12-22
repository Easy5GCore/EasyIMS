package hanet

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// GuardTable is the egress guard's nftables table. The HA controller is its
// only writer; the product's firewall render deletes only its own table and
// never flushes the ruleset.
const GuardTable = "easyims-ha-guard"

// GuardScript is the nftables script that sets the guard (on) or removes
// it (off), atomically: the table is created empty if missing, deleted, and
// (on) written again with the floating set.
func GuardScript(on bool, floating []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "add table inet %s\ndelete table inet %s\n", GuardTable, GuardTable)
	if !on {
		return b.String()
	}
	fmt.Fprintf(&b, "table inet %s {\n", GuardTable)
	b.WriteString("\tset floating {\n\t\ttype ipv4_addr\n")
	if len(floating) > 0 {
		fmt.Fprintf(&b, "\t\telements = { %s }\n", strings.Join(floating, ", "))
	}
	b.WriteString("\t}\n")
	b.WriteString("\tchain egress {\n\t\ttype filter hook postrouting priority 300; policy accept;\n")
	b.WriteString("\t\toifname != \"lo\" ip saddr @floating counter drop comment \"EasyIMS HA guard: no floating source leaves a node that is not active\"\n")
	b.WriteString("\t}\n}\n")
	return b.String()
}

// Guard sets (on) or removes (off) the egress guard: packets from a floating
// source that leave through any interface but lo are dropped. With the
// floating set unknown the guard is still set (empty) and the error says
// so.
func (n *Net) Guard(ctx context.Context, on bool) error {
	var addrs []string
	var ferr error
	if on {
		fl, err := n.floatingSet(ctx)
		ferr = err
		for _, a := range sortedAddrs(fl) {
			addrs = append(addrs, a.String())
		}
	}
	err := step(ctx, fmt.Sprintf("egress guard on=%t", on), func() error {
		if err := os.MkdirAll(filepath.Dir(n.paths.GuardFile), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(n.paths.GuardFile, []byte(GuardScript(on, addrs)), 0o600); err != nil {
			return err
		}
		_, err := n.run.Run(ctx, "nft", "-f", n.paths.GuardFile)
		return err
	})
	if err != nil {
		return fmt.Errorf("egress guard (on=%t): %w", on, err)
	}
	if ferr != nil {
		return fmt.Errorf("egress guard set without the floating set: %w", ferr)
	}
	return nil
}

// guardState reads the guard: "on" (the table with every floating
// address), "partial" (the table, without some), "off" (no table) or
// "unknown".
func (n *Net) guardState(ctx context.Context) string {
	out, err := n.run.Run(ctx, "nft", "list", "table", "inet", GuardTable)
	if err != nil {
		if strings.Contains(out+err.Error(), "No such file or directory") {
			return "off"
		}
		return "unknown"
	}
	if !strings.Contains(out, "drop") {
		return "partial"
	}
	fl, ferr := n.floatingSet(ctx)
	if ferr != nil {
		return "unknown"
	}
	for a := range fl {
		if !containsWord(out, a.String()) {
			return "partial"
		}
	}
	return "on"
}

// containsWord: s contains w delimited by non-address characters.
func containsWord(s, w string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], w)
		if j < 0 {
			return false
		}
		j += i
		before := j == 0 || !isAddrChar(s[j-1])
		after := j+len(w) == len(s) || !isAddrChar(s[j+len(w)])
		if before && after {
			return true
		}
		i = j + 1
	}
}

func isAddrChar(c byte) bool { return c == '.' || (c >= '0' && c <= '9') }
