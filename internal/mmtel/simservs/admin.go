package simservs

import (
	"fmt"
	"strings"

	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

// Reprovision gives doc exactly the services in names, an operator change
// a phone may not make: services kept stay as they are, services added
// come from the provisioning template p (so their standard rules exist,
// deactivated), and services dropped are removed with their rules.
func Reprovision(doc *xcap.Element, names []string, p Provision) *xcap.Element {
	p.CDIV, p.OIP, p.OIR, p.TIP = has(names, CDIV), has(names, OIP), has(names, OIR), has(names, TIP)
	p.TIR, p.CW, p.ICB, p.OCB = has(names, TIR), has(names, CW), has(names, ICB), has(names, OCB)
	tpl := NewDocument(p)
	out := doc.Clone()
	kept := out.Children[:0]
	for _, n := range out.Children {
		if e, ok := n.(*xcap.Element); ok && e.Space == NS && has(ServiceNames, e.Local) && !has(names, e.Local) {
			continue
		}
		kept = append(kept, n)
	}
	out.Children = kept
	for _, e := range tpl.Elements() {
		if out.Child(NS, e.Local) == nil {
			out.Append(e.Clone())
		}
	}
	return out
}

// DescribeChange puts the difference between two forms in words for the
// history ("CFU on to +15551234, ACR off").
func DescribeChange(a, b Form) string {
	var out []string
	onOff := func(v bool) string {
		if v {
			return "on"
		}
		return "off"
	}
	flag := func(name string, x, y bool) {
		if x != y {
			out = append(out, name+" "+onOff(y))
		}
	}
	fwd := func(name string, x, y Forward) {
		switch {
		case x == y:
		case y.Active && y.Target != "":
			out = append(out, fmt.Sprintf("%s on to %s", name, y.Target))
		case x.Active != y.Active:
			out = append(out, name+" "+onOff(y.Active))
		default:
			out = append(out, fmt.Sprintf("%s target %q", name, y.Target))
		}
	}
	for _, s := range ServiceNames {
		if has(a.Provisioned, s) != has(b.Provisioned, s) {
			if has(b.Provisioned, s) {
				out = append(out, "added "+s)
			} else {
				out = append(out, "removed "+s)
			}
		}
	}
	flag("forwarding", a.CDIVActive, b.CDIVActive)
	if a.NoReplyTimer != b.NoReplyTimer {
		out = append(out, fmt.Sprintf("no-reply time %ds", b.NoReplyTimer))
	}
	fwd("CFU", a.CFU, b.CFU)
	fwd("CFB", a.CFB, b.CFB)
	fwd("CFNRy", a.CFNR, b.CFNR)
	fwd("CFNRc", a.CFNRc, b.CFNRc)
	fwd("CFNL", a.CFNL, b.CFNL)
	flag("incoming barring", a.ICBActive, b.ICBActive)
	flag("BAIC", a.BAIC, b.BAIC)
	flag("ACR", a.ACR, b.ACR)
	flag("outgoing barring", a.OCBActive, b.OCBActive)
	flag("BAOC", a.BAOC, b.BAOC)
	flag("BOIC", a.BOIC, b.BOIC)
	flag("BOIC-exHC", a.BOICExHC, b.BOICExHC)
	flag("OIP", a.OIP, b.OIP)
	if a.OIR != b.OIR {
		out = append(out, "OIR "+b.OIR)
	}
	flag("TIP", a.TIP, b.TIP)
	flag("TIR", a.TIR, b.TIR)
	flag("call waiting", a.CW, b.CW)
	if len(out) == 0 {
		return "No change to the standard settings"
	}
	return strings.Join(out, ", ")
}
