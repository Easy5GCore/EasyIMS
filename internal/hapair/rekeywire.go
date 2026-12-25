package hapair

import (
	"bytes"
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/hajoin"
)

// The pair-link key rotation's wire: how the two nodes agree on new
// WireGuard keys while the pair is running. The messages travel over the
// management network (ha0 is the thing being changed), to the other node's
// web UI, and are authenticated with the pair key (the one that signs the
// heartbeats): a message that does not carry a valid proof is refused, and
// so is a reply. The new keys are public keys, so nothing secret is sent;
// the proof is what stops a stranger from putting a key of its own on the
// pair link.

// Rekey operations (RekeyMsg.Op).
const (
	RekeyPrepare = "prepare" // make and stage a new key; tell the sender its public key
	RekeyCommit  = "commit"  // switch the pair link to the staged keys in a moment
	RekeyConfirm = "confirm" // check the pair link with the new keys and keep them
	RekeyAbort   = "abort"   // put the old keys back and forget the staged ones
)

const (
	// rekeySkew is how far a message's time may be from this node's clock.
	rekeySkew = 2 * time.Minute
	// rekeyMaxBody bounds a message.
	rekeyMaxBody = 16 << 10
)

// RekeyMsg and RekeyReply are the messages (types in internal/hajoin, which
// the API and the agent share).
type (
	RekeyMsg   = hajoin.RekeyMsg
	RekeyReply = hajoin.RekeyReply
)

// RekeyPeer carries a message to the other node (HTTPRekeyPeer on a host).
type RekeyPeer interface {
	Send(ctx context.Context, to netip.Addr, m RekeyMsg) (RekeyReply, error)
}

// rekeyMACKey derives the proof key from the pair key.
func rekeyMACKey(pairKeyHex string) ([]byte, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(pairKeyHex))
	if err != nil || len(raw) != 32 {
		return nil, errors.New("the pair key is not 64 hex characters")
	}
	return hkdf.Key(sha256.New, raw, []byte("easyims-ha-rekey-v1"), "rekey proof", 32)
}

func rekeyMAC(key []byte, label string, v any) string {
	b, _ := json.Marshal(v)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(label + "\n"))
	m.Write(b)
	return base64.RawStdEncoding.EncodeToString(m.Sum(nil))
}

func signMsg(m RekeyMsg, key []byte) RekeyMsg {
	m.MAC = ""
	m.MAC = rekeyMAC(key, "msg", m)
	return m
}

func validMsg(m RekeyMsg, key []byte) bool {
	got := m.MAC
	m.MAC = ""
	want := rekeyMAC(key, "msg", m)
	return hmac.Equal([]byte(got), []byte(want))
}

// reply answers m (bound to its nonce, so it cannot be replayed to
// another request).
func replyTo(m RekeyMsg, key []byte, ok bool, errText, newKey string) RekeyReply {
	r := RekeyReply{ID: m.ID, Op: m.Op, Nonce: m.Nonce, OK: ok, Error: errText, NewKey: newKey}
	r.MAC = rekeyMAC(key, "reply", r)
	return r
}

func validReply(r RekeyReply, key []byte, m RekeyMsg) bool {
	if r.ID != m.ID || r.Op != m.Op || r.Nonce != m.Nonce {
		return false
	}
	got := r.MAC
	r.MAC = ""
	return hmac.Equal([]byte(got), []byte(rekeyMAC(key, "reply", r)))
}

func newRekeyID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// seenNonces refuses a replayed message within the clock window.
var seenNonces = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

func fresh(nonce string, now time.Time) bool {
	seenNonces.Lock()
	defer seenNonces.Unlock()
	for k, t := range seenNonces.at {
		if now.Sub(t) > 2*rekeySkew {
			delete(seenNonces.at, k)
		}
	}
	if _, dup := seenNonces.at[nonce]; dup {
		return false
	}
	seenNonces.at[nonce] = now
	return true
}

// call signs a message, sends it to the other node's management address
// and checks the reply's proof. A refusal (reply not OK) is an error.
func (r *run) rekeyCall(ctx context.Context, node hanode.Node, m RekeyMsg) (RekeyReply, error) {
	if r.env.Peer == nil {
		return RekeyReply{}, errors.New("no way to reach the other node in this environment")
	}
	pk, err := r.read(ha.PairKeyFile)
	if err != nil {
		return RekeyReply{}, fmt.Errorf("pair key: %w", err)
	}
	key, err := rekeyMACKey(string(pk))
	if err != nil {
		return RekeyReply{}, err
	}
	var nb [12]byte
	_, _ = rand.Read(nb[:])
	m.From, m.Nonce, m.At = string(node.ID), hex.EncodeToString(nb[:]), r.env.Now().UTC()
	m = signMsg(m, key)
	rep, err := r.env.Peer.Send(ctx, node.Peer.Management, m)
	if err != nil {
		return rep, fmt.Errorf("the other node (%s) did not answer the %s message: %w", node.Peer.Management, m.Op, err)
	}
	if !validReply(rep, key, m) {
		return rep, fmt.Errorf("the other node's answer to %s does not carry a valid proof (another pair key, or not the other node)", m.Op)
	}
	if !rep.OK {
		return rep, fmt.Errorf("the other node refused %s: %s", m.Op, rep.Error)
	}
	return rep, nil
}

// HTTPRekeyPeer sends the messages to the other node's web UI (on port).
// The certificate is not checked: each node has its own self-signed one by
// default, and what matters is the proof both messages carry (the pair
// key), which a stranger cannot make.
func HTTPRekeyPeer(port uint16) RekeyPeer { return httpRekeyPeer{port: port} }

type httpRekeyPeer struct{ port uint16 }

func (h httpRekeyPeer) Send(ctx context.Context, to netip.Addr, m RekeyMsg) (RekeyReply, error) {
	var out RekeyReply
	hc := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, //nolint:gosec // authenticated by the message proofs (see above)
			Proxy:           nil,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	body, _ := json.Marshal(m)
	url := "https://" + netip.AddrPortFrom(to, h.port).String() + "/api/v1/ha/pairing/peer/rekey"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, rekeyMaxBody))
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return out, json.Unmarshal(b, &out)
}
