package daemon

import (
	"context"
	"crypto/hmac"
	"crypto/md5" //nolint:gosec // RFC 7616 MD5 is what phones implement
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/store"
)

// nonceLife is how long a Digest nonce is accepted.
const nonceLife = 5 * time.Minute

// authenticate decides whether the request may act for rec. It returns
// the method that let it in, or "" and the WWW-Authenticate value to
// send (empty: 403).
func (s *Server) authenticate(ctx context.Context, r *http.Request, src netip.Addr, rec store.Record) (method, challenge string) {
	digest := false
	for _, m := range s.cfg.Ut.Auth {
		switch m {
		case "ims":
			if s.boundTo(ctx, src, rec) {
				return "ims", ""
			}
		case "subnet":
			if !s.inSubnets(src) {
				continue
			}
			// The identity the phone says it acts for (TS 24.109 §5.2.3.4)
			// must be this subscriber's when it is given.
			if ii := strings.Trim(strings.TrimSpace(r.Header.Get("X-3GPP-Intended-Identity")), `"`); ii != "" {
				if o, err := s.be.Find(ctx, ii); err != nil || o.IMSI != rec.IMSI {
					continue
				}
			}
			return "subnet", ""
		case "digest":
			digest = true
			if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "digest ") {
				if ok, _ := s.checkDigest(r, src, rec, h[7:]); ok {
					return "digest", ""
				}
			}
		}
	}
	if digest && rec.HasUtPass {
		stale := false
		if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "digest ") {
			_, stale = s.checkDigest(r, src, rec, h[7:])
		}
		return "", s.challenge(src, stale)
	}
	return "", ""
}

// boundTo reports whether src registered one of rec's identities.
func (s *Server) boundTo(ctx context.Context, src netip.Addr, rec store.Record) bool {
	bs, err := s.be.Bindings(ctx, src.String())
	if err != nil {
		s.log.Warn("ut: bindings", "err", err)
		return false
	}
	for _, b := range bs {
		imsi := b.IMSI
		if imsi == "" {
			if o, err := s.be.Find(ctx, b.IMPU); err == nil {
				imsi = o.IMSI
			}
		}
		if imsi == rec.IMSI {
			return true
		}
	}
	return false
}

func (s *Server) inSubnets(a netip.Addr) bool {
	for _, p := range s.subnets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// newNonce is base64url(unix seconds ‖ HMAC(key, seconds ‖ client)[:16]):
// stateless, bound to the client address, and dated.
func (s *Server) newNonce(src netip.Addr, at time.Time) string {
	b := make([]byte, 8, 24)
	binary.BigEndian.PutUint64(b, uint64(at.Unix()))
	return base64.RawURLEncoding.EncodeToString(append(b, s.nonceMAC(b, src)...))
}

func (s *Server) nonceMAC(ts []byte, src netip.Addr) []byte {
	m := hmac.New(sha256.New, s.nonceKey)
	m.Write(ts)
	m.Write([]byte(src.String()))
	return m.Sum(nil)[:16]
}

// nonceState: 0 bad, 1 fresh, 2 stale (valid but old).
func (s *Server) nonceState(n string, src netip.Addr) int {
	raw, err := base64.RawURLEncoding.DecodeString(n)
	if err != nil || len(raw) != 24 {
		return 0
	}
	if !hmac.Equal(raw[8:], s.nonceMAC(raw[:8], src)) {
		return 0
	}
	at := time.Unix(int64(binary.BigEndian.Uint64(raw[:8])), 0)
	if age := s.now().Sub(at); age < -time.Minute || age > nonceLife {
		return 2
	}
	return 1
}

func (s *Server) challenge(src netip.Addr, stale bool) string {
	c := fmt.Sprintf(`Digest realm=%q, nonce=%q, qop="auth", algorithm=MD5`, s.cfg.Ut.Realm, s.newNonce(src, s.now()))
	if stale {
		c += ", stale=true"
	}
	return c
}

// parseDigest splits `k=v, k="v"` pairs (RFC 7616 §3.4).
func parseDigest(h string) map[string]string {
	out := map[string]string{}
	for len(h) > 0 {
		h = strings.TrimLeft(h, " \t,")
		eq := strings.IndexByte(h, '=')
		if eq < 0 {
			break
		}
		k := strings.ToLower(strings.TrimSpace(h[:eq]))
		h = strings.TrimLeft(h[eq+1:], " \t")
		var v string
		if strings.HasPrefix(h, `"`) {
			var b strings.Builder
			i := 1
			for ; i < len(h); i++ {
				if h[i] == '\\' && i+1 < len(h) {
					i++
					b.WriteByte(h[i])
					continue
				}
				if h[i] == '"' {
					break
				}
				b.WriteByte(h[i])
			}
			v = b.String()
			if i < len(h) {
				i++
			}
			h = h[i:]
		} else {
			end := strings.IndexByte(h, ',')
			if end < 0 {
				end = len(h)
			}
			v = strings.TrimSpace(h[:end])
			h = h[end:]
		}
		out[k] = v
	}
	return out
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s)) //nolint:gosec
	return hex.EncodeToString(h[:])
}

// checkDigest verifies an Authorization: Digest value. stale reports a
// correct response with an expired nonce.
func (s *Server) checkDigest(r *http.Request, src netip.Addr, rec store.Record, h string) (ok, stale bool) {
	p := parseDigest(h)
	if p["realm"] != s.cfg.Ut.Realm || p["username"] == "" || p["response"] == "" {
		return false, false
	}
	if alg := p["algorithm"]; alg != "" && !strings.EqualFold(alg, "MD5") {
		return false, false
	}
	if u := p["uri"]; u != r.URL.RequestURI() && u != r.URL.EscapedPath() && u != r.RequestURI {
		return false, false
	}
	ha1 := rec.HA1For(p["username"])
	if ha1 == "" {
		return false, false
	}
	state := s.nonceState(p["nonce"], src)
	if state == 0 {
		return false, false
	}
	ha2 := md5hex(r.Method + ":" + p["uri"])
	var want string
	switch p["qop"] {
	case "auth":
		want = md5hex(ha1 + ":" + p["nonce"] + ":" + p["nc"] + ":" + p["cnonce"] + ":auth:" + ha2)
	case "":
		want = md5hex(ha1 + ":" + p["nonce"] + ":" + ha2)
	default:
		return false, false
	}
	if subtle.ConstantTimeCompare([]byte(want), []byte(strings.ToLower(p["response"]))) != 1 {
		return false, false
	}
	if state == 2 {
		return false, true
	}
	return true, false
}
