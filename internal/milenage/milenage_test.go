package milenage

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func h(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The implementors' test data of 3GPP TS 35.207, test sets 1 and 2.
func TestTS35207(t *testing.T) {
	cases := []struct {
		name                         string
		k, rand, op, sqn, amf, opc   string
		f1, f1s, f2, f5, f3, f4, f5s string
	}{
		{"set 1", "465b5ce8 b199b49f aa5f0a2e e238a6bc", "23553cbe 9637a89d 218ae64d ae47bf35", "cdc202d5 123e20f6 2b6d676a c72cb318",
			"ff9bb4d0 b607", "b9b9", "cd63cb71 954a9f4e 48a5994e 37a02baf",
			"4a9ffac3 54dfafb3", "01cfaf9e c4e871e9", "a54211d5 e3ba50bf", "aa689c64 8370",
			"b40ba9a3 c58b2a05 bbf0d987 b21bf8cb", "f769bcd7 51044604 12767271 1c6d3441", "451e8bec a43b"},
		{"set 2", "0396eb31 7b6d1c36 f19c1c84 cd6ffd16", "c00d6031 03dcee52 c4478119 494202e8", "ff53bade 17df5d4e 793073ce 9d7579fa",
			"fd8eef40 df7d", "af17", "53c15671 c60a4b73 1c55b4a4 41c0bde2",
			"5df5b318 07e258b0", "a8c016e5 1ef4a343", "d3a628ed 988620f0", "c4778399 5f72",
			"58c433ff 7a7082ac d424220f 2b67c556", "21a8c1f9 29702adb 3e738488 b9f5c5da", "30f11970 61c1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			opc, err := OPc(h(t, c.k), h(t, c.op))
			if err != nil || !bytes.Equal(opc, h(t, c.opc)) {
				t.Fatalf("OPc %x %v", opc, err)
			}
			m, err := New(h(t, c.k), opc)
			if err != nil {
				t.Fatal(err)
			}
			var rand [16]byte
			var sqn [6]byte
			var amf [2]byte
			copy(rand[:], h(t, c.rand))
			copy(sqn[:], h(t, c.sqn))
			copy(amf[:], h(t, c.amf))
			macA, macS := m.F1(rand, sqn, amf)
			res, ck, ik, ak, aks := m.F2345(rand)
			for _, g := range []struct {
				name      string
				got, want []byte
			}{
				{"f1", macA[:], h(t, c.f1)}, {"f1*", macS[:], h(t, c.f1s)}, {"f2", res[:], h(t, c.f2)}, {"f5", ak[:], h(t, c.f5)},
				{"f3", ck[:], h(t, c.f3)}, {"f4", ik[:], h(t, c.f4)}, {"f5*", aks[:], h(t, c.f5s)},
			} {
				if !bytes.Equal(g.got, g.want) {
					t.Errorf("%s = %x, want %x", g.name, g.got, g.want)
				}
			}
		})
	}
}

func TestNewRejectsBadLengths(t *testing.T) {
	if _, err := New(make([]byte, 15), make([]byte, 16)); err == nil {
		t.Fatal("short K accepted")
	}
	if _, err := OPc(make([]byte, 16), make([]byte, 3)); err == nil {
		t.Fatal("short OP accepted")
	}
}
