package testphone

import (
	"crypto/md5" //nolint:gosec // Digest AKAv1-MD5 (RFC 3310) is defined with MD5.
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/paulmataruso/easyims/internal/milenage"
)

// Credentials are the SIM values of a test line. They never leave the
// process: no String, no JSON, no log.
type Credentials struct {
	K, OPc []byte
	AMF    [2]byte
}

// sqnWindow is how far ahead of the last accepted sequence number a
// challenge may be and still be taken (TS 33.102 Annex C.2.2, delta of
// 2^28; the HSS counts up by small steps).
const sqnWindow = 1 << 28

func sqnToInt(b [6]byte) uint64 {
	var v uint64
	for _, x := range b {
		v = v<<8 | uint64(x)
	}
	return v
}

func intToSQN(v uint64) (b [6]byte) {
	for i := 5; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
	return b
}

// ErrNetworkAuth means the AUTN of a challenge did not verify: the network
// is not the one that holds this SIM's key (TS 33.102 6.3.3).
var ErrNetworkAuth = errors.New("the network's authentication token (AUTN) did not verify: the HSS holds a different key for this line")

// Challenge is the outcome of answering a 401 with an AKA challenge.
type Challenge struct {
	// Resync is set when the sequence number was not acceptable: send the
	// AUTS (base64) in the next REGISTER instead of a response.
	Resync string
	// Authorization is the complete Authorization header value otherwise.
	Authorization string
	// SQN is the sequence number the network used (valid when Resync is empty).
	SQN uint64
}

// Answer answers one WWW-Authenticate challenge of a REGISTER: it checks
// the network's AUTN, the sequence number against sqnMS (the highest value
// this line accepted), and computes the Digest AKAv1-MD5 response of RFC
// 3310 (the password is RES, as raw bytes). cnonce is supplied by the
// caller so tests are deterministic.
func Answer(c Credentials, wwwAuth, username, method, uri string, sqnMS uint64, cnonce string) (*Challenge, error) {
	p := authParams(wwwAuth)
	alg := strings.ToUpper(p["algorithm"])
	if alg != "" && !strings.HasPrefix(alg, "AKAV1-MD5") && !strings.HasPrefix(alg, "AKAV2-MD5") {
		return nil, fmt.Errorf("the S-CSCF asked for %q, not Digest AKA", p["algorithm"])
	}
	nonce, realm := p["nonce"], p["realm"]
	raw, err := base64.StdEncoding.DecodeString(nonce)
	if err != nil || len(raw) < 32 {
		return nil, errors.New("the challenge's nonce does not carry RAND and AUTN")
	}
	var rand [16]byte
	copy(rand[:], raw[:16])
	autn := raw[16:32]
	m, err := milenage.New(c.K, c.OPc)
	if err != nil {
		return nil, err
	}
	res, ck, ik, ak, akStar := m.F2345(rand)

	var sqnXorAK [6]byte
	copy(sqnXorAK[:], autn[:6])
	var sqn [6]byte
	for i := range sqn {
		sqn[i] = sqnXorAK[i] ^ ak[i]
	}
	var amf [2]byte
	copy(amf[:], autn[6:8])
	macA, _ := m.F1(rand, sqn, amf)
	if string(macA[:]) != string(autn[8:16]) {
		return nil, ErrNetworkAuth
	}
	got := sqnToInt(sqn)
	if got <= sqnMS || got-sqnMS > sqnWindow {
		// Synchronisation failure: AUTS = (SQN_MS xor AK*) || MAC-S, with
		// the AMF of a resynchronisation, 0x0000 (TS 33.102 6.3.3).
		ms := intToSQN(sqnMS)
		_, macS := m.F1(rand, ms, [2]byte{})
		auts := make([]byte, 14)
		for i := range ms {
			auts[i] = ms[i] ^ akStar[i]
		}
		copy(auts[6:], macS[:])
		return &Challenge{Resync: base64.StdEncoding.EncodeToString(auts), SQN: got}, nil
	}
	_, _ = ck, ik // the P-CSCF keeps CK and IK; without IPsec nothing here uses them

	ha1 := md5hex(username + ":" + realm + ":" + string(res[:]))
	ha2 := md5hex(method + ":" + uri)
	var resp string
	hdr := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s"`, username, realm, nonce, uri)
	if strings.Contains(p["qop"], "auth") {
		const nc = "00000001"
		resp = md5hex(ha1 + ":" + nonce + ":" + nc + ":" + cnonce + ":auth:" + ha2)
		hdr += fmt.Sprintf(`, qop=auth, nc=%s, cnonce="%s"`, nc, cnonce)
	} else {
		resp = md5hex(ha1 + ":" + nonce + ":" + ha2)
	}
	hdr += fmt.Sprintf(`, response="%s", algorithm=%s`, resp, orDefault(p["algorithm"], "AKAv1-MD5"))
	if o := p["opaque"]; o != "" {
		hdr += fmt.Sprintf(`, opaque="%s"`, o)
	}
	return &Challenge{Authorization: hdr, SQN: got}, nil
}

// ResyncAuthorization is the Authorization header that carries an AUTS.
func ResyncAuthorization(wwwAuth, username, uri, auts string) string {
	p := authParams(wwwAuth)
	return fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", response="", algorithm=%s, auts="%s"`,
		username, p["realm"], p["nonce"], uri, orDefault(p["algorithm"], "AKAv1-MD5"), auts)
}

func orDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s)) //nolint:gosec // see the import
	return hex.EncodeToString(h[:])
}
