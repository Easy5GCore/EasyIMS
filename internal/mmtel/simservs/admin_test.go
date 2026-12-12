package simservs

import (
	"strings"
	"testing"
)

func TestReprovision(t *testing.T) {
	d := NewDocument(DefaultProvision())
	f := FormOf(d)
	f.CDIVActive, f.CFU = true, Forward{Active: true, Target: "+15551230000"}
	d, err := ApplyForm(d, f)
	if err != nil {
		t.Fatal(err)
	}
	// Drop OCB and TIR; CDIV keeps its rule.
	names := []string{OIP, OIR, TIP, CW, CDIV, ICB}
	n := Reprovision(d, names, DefaultProvision())
	if err := Check(n, nil, Policy{}); err != nil {
		t.Fatal(err)
	}
	g := FormOf(n)
	if strings.Join(g.Provisioned, ",") != strings.Join(names, ",") || g.CFU.Target != "+15551230000" || !g.CFU.Active {
		t.Fatalf("after dropping: %+v", g)
	}
	// Add OCB back: it returns with its three standard rules, deactivated.
	n = Reprovision(n, append(names, OCB), DefaultProvision())
	s := Read(n)
	if !s.OCB.Present || len(s.OCB.Rules) != 3 || !s.OCB.Rules[0].Cond.Deactivated {
		t.Fatalf("OCB not re-provisioned: %+v", s.OCB)
	}
	if d.Child(NS, TIR) == nil {
		t.Fatal("Reprovision changed its input")
	}
}

func TestDescribeChange(t *testing.T) {
	a := FormOf(NewDocument(DefaultProvision()))
	b := a
	b.CFU = Forward{Active: true, Target: "+15551230000"}
	b.ACR = true
	b.OIR = "restricted"
	b.Provisioned = append([]string{}, a.Provisioned[:len(a.Provisioned)-1]...)
	got := DescribeChange(a, b)
	for _, want := range []string{"CFU on to +15551230000", "ACR on", "OIR restricted", "removed " + OCB} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if DescribeChange(a, a) != "No change to the standard settings" {
		t.Error("no-op described as a change")
	}
}
