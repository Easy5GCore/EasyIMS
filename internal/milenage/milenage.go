// Package milenage implements the MILENAGE algorithm set of 3GPP TS 35.206
// (f1, f1*, f2, f3, f4, f5, f5*) with the example constants of the
// specification. EasyIMS uses the UE side of it in the built-in test phone
// (ADR-0037): it answers the HSS's authentication challenge like a SIM
// would. It is checked against the implementors' test data of TS 35.207.
package milenage

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"
)

// Milenage holds K and OPc for one subscriber. The zero value is not usable;
// create it with New.
type Milenage struct {
	block cipher.Block
	opc   [16]byte
}

// New returns the algorithm set for the key K and the operator variant
// OPc, both 16 bytes.
func New(k, opc []byte) (*Milenage, error) {
	if len(k) != 16 || len(opc) != 16 {
		return nil, errors.New("milenage: K and OPc must be 16 bytes")
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	m := &Milenage{block: b}
	copy(m.opc[:], opc)
	return m, nil
}

// OPc derives OPc = E_K(OP) xor OP.
func OPc(k, op []byte) ([]byte, error) {
	if len(k) != 16 || len(op) != 16 {
		return nil, errors.New("milenage: K and OP must be 16 bytes")
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 16)
	b.Encrypt(out, op)
	xor(out, op)
	return out, nil
}

func xor(dst, src []byte) {
	for i := range dst {
		dst[i] ^= src[i]
	}
}

// rot rotates the 128-bit value left by n bytes.
func rot(in [16]byte, n int) (out [16]byte) {
	for i := range in {
		out[(i+16-n)%16] = in[i]
	}
	return out
}

// out computes OUTn = E_K(rot(TEMP xor OPc, r) xor c) xor OPc.
func (m *Milenage) out(temp [16]byte, r int, c byte) (o [16]byte) {
	var x [16]byte
	for i := range x {
		x[i] = temp[i] ^ m.opc[i]
	}
	x = rot(x, r)
	x[15] ^= c
	m.block.Encrypt(o[:], x[:])
	xor(o[:], m.opc[:])
	return o
}

func (m *Milenage) temp(rand [16]byte) (t [16]byte) {
	var x [16]byte
	for i := range x {
		x[i] = rand[i] ^ m.opc[i]
	}
	m.block.Encrypt(t[:], x[:])
	return t
}

// F1 returns MAC-A (f1) and MAC-S (f1*) for the challenge RAND, the sequence
// number SQN (6 bytes) and the authentication management field AMF (2 bytes).
func (m *Milenage) F1(rand [16]byte, sqn [6]byte, amf [2]byte) (macA, macS [8]byte) {
	t := m.temp(rand)
	var in1 [16]byte
	copy(in1[0:], sqn[:])
	copy(in1[6:], amf[:])
	copy(in1[8:], sqn[:])
	copy(in1[14:], amf[:])
	var x [16]byte
	for i := range x {
		x[i] = in1[i] ^ m.opc[i]
	}
	x = rot(x, 8)
	for i := range x {
		x[i] ^= t[i]
	}
	var o [16]byte
	m.block.Encrypt(o[:], x[:])
	xor(o[:], m.opc[:])
	copy(macA[:], o[0:8])
	copy(macS[:], o[8:16])
	return macA, macS
}

// F2345 returns RES (f2), CK (f3), IK (f4), AK (f5) and AK* (f5*) for RAND.
func (m *Milenage) F2345(rand [16]byte) (res [8]byte, ck, ik [16]byte, ak, akStar [6]byte) {
	t := m.temp(rand)
	o2 := m.out(t, 0, 1)
	copy(res[:], o2[8:16])
	copy(ak[:], o2[0:6])
	ck = m.out(t, 4, 2)
	ik = m.out(t, 8, 4)
	o5 := m.out(t, 12, 8)
	copy(akStar[:], o5[0:6])
	return res, ck, ik, ak, akStar
}
