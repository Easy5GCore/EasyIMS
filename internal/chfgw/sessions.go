package chfgw

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// session is one Diameter credit-control session (one call at the
// S-CSCF) and the CHF charging data resource behind it.
type session struct {
	mu sync.Mutex // serialises the session's CCRs

	id          string     // Diameter Session-Id
	peer        string     // Origin-Host of the S-CSCF that opened it
	sub         subscriber // charged identity, from the CCR-Initial
	token       string     // notification token (the last notifyUri segment)
	apiRoot     string     // the CHF holding the resource
	rootSource  string     // static or nrf
	resourceURI string     // {apiRoot}/nchf-convergedcharging/{v}/chargingdata/{ref}
	failover    bool       // the CHF answered FAILOVER_SUPPORTED
	seq         uint32     // last invocationSequenceNumber sent
	localSeq    uint32     // last localSequenceNumber sent in a usedUnitContainer
	window      uint32     // longest grant or validity time last given, seconds
	closed      bool       // released or dropped; later CCRs get 5002
	restored    bool       // read back from state.dir at start
	usage       usage      // what the session's charging record needs
	// lastNumber and lastAnswer are the last answered CC-Request-Number
	// and its answer, kept on disk so a retransmission after a restart is
	// answered the same.
	lastNumber uint32
	lastAnswer *answer

	reauth   atomic.Bool  // the CHF asked for re-authorisation
	lastSeen atomic.Int64 // unix nanoseconds of the last CCR or notification
}

func (s *session) touch(now time.Time) { s.lastSeen.Store(now.UnixNano()) }

// sessionStore holds the open sessions, a short replay cache, and the
// expiry rule.
type sessionStore struct {
	max     int
	maxIdle time.Duration
	state   *stateDir // nil: sessions live in memory only

	mu      sync.Mutex
	byID    map[string]*session
	byToken map[string]*session
	replays map[string]*replay
}

// replay remembers the answer to one CCR (Session-Id and CC-Request-Number)
// so a retransmission (RFC 6733 T bit, or a duplicate after a peer
// failover) gets the same answer instead of charging twice.
type replay struct {
	done chan struct{} // closed when the first copy has been answered
	ans  *answer       // nil while in progress, or when nothing may be replayed
	at   time.Time
}

// replayTTL is how long an answer is kept for retransmissions. cdp
// retransmits within its transaction timeout (seconds).
const replayTTL = 60 * time.Second

func newSessionStore(max int, maxIdle time.Duration) *sessionStore {
	return &sessionStore{max: max, maxIdle: maxIdle, byID: map[string]*session{},
		byToken: map[string]*session{}, replays: map[string]*replay{}}
}

// get returns an open session.
func (st *sessionStore) get(id string) *session {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.byID[id]
}

// byNotifyToken returns the session a notification is for.
func (st *sessionStore) byNotifyToken(token string) *session {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.byToken[token]
}

// errSessionExists and errTooMany say why create refused.
type createError int

const (
	errSessionExists createError = iota + 1
	errTooMany
)

func (e createError) Error() string {
	if e == errSessionExists {
		return "a session with this Session-Id is already open"
	}
	return "too many open sessions"
}

// create opens a session, unless one with the id exists or the store is
// full.
func (st *sessionStore) create(id, peer string, now time.Time) (*session, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.byID[id]; ok {
		return nil, errSessionExists
	}
	if len(st.byID) >= st.max {
		return nil, errTooMany
	}
	s := &session{id: id, peer: peer, token: newToken()}
	s.touch(now)
	st.byID[id] = s
	st.byToken[s.token] = s
	return s, nil
}

// insert adds a session read back from state.dir; false when one with
// its id or token is open already, or the store is full.
func (st *sessionStore) insert(s *session) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.byID[s.id] != nil || st.byToken[s.token] != nil || len(st.byID) >= st.max {
		return false
	}
	st.byID[s.id] = s
	st.byToken[s.token] = s
	return true
}

// remove closes a session (and deletes its file).
func (st *sessionStore) remove(s *session) {
	st.mu.Lock()
	s.closed = true
	if st.byID[s.id] == s {
		delete(st.byID, s.id)
	}
	if st.byToken[s.token] == s {
		delete(st.byToken, s.token)
	}
	st.mu.Unlock()
	if st.state != nil {
		_ = st.state.remove(s.id) // counted in the state's errors
	}
}

// save writes the session's file, if sessions are kept on disk. The
// caller holds s.mu.
func (st *sessionStore) save(s *session) error {
	if st.state == nil || s.closed {
		return nil
	}
	return st.state.save(s)
}

// seedReplay makes the answer to a restored session's last request the
// one a retransmission of it gets.
func (st *sessionStore) seedReplay(s *session, now time.Time) {
	if s.lastAnswer == nil {
		return
	}
	done := make(chan struct{})
	close(done)
	st.mu.Lock()
	st.replays[replayKey(s.id, s.lastNumber)] = &replay{done: done, ans: s.lastAnswer, at: now}
	st.mu.Unlock()
}

// count is the number of open sessions.
func (st *sessionStore) count() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.byID)
}

// idleLimit is how long s may go without a CCR: sessions.max_idle, or
// twice the last grant or validity time plus a minute when that is longer
// (the S-CSCF reports at the latest when the grant runs out).
func (st *sessionStore) idleLimit(window uint32) time.Duration {
	limit := st.maxIdle
	if window == 0 {
		return limit
	}
	if w := 2*time.Duration(window)*time.Second + time.Minute; w > limit {
		limit = w
	}
	return limit
}

// idle reports whether s has gone without a request beyond its limit.
func (st *sessionStore) idle(s *session, now time.Time) bool {
	return now.Sub(time.Unix(0, s.lastSeen.Load())) > st.idleLimit(s.window)
}

// expire drops sessions idle beyond their limit and old replay entries;
// it returns the sessions dropped, which the gateway then releases on
// their CHF: the S-CSCF has evidently lost the call.
func (st *sessionStore) expire(now time.Time) []*session {
	st.mu.Lock()
	all := make([]*session, 0, len(st.byID))
	for _, s := range st.byID {
		all = append(all, s)
	}
	for k, r := range st.replays {
		if r.ans != nil && now.Sub(r.at) > replayTTL {
			delete(st.replays, k)
		}
	}
	st.mu.Unlock()
	var dropped []*session
	for _, s := range all {
		// A session busy with a CCR is not idle; skip it rather than wait.
		if !s.mu.TryLock() {
			continue
		}
		if !s.closed && st.idle(s, now) {
			st.remove(s)
			dropped = append(dropped, s)
		}
		s.mu.Unlock()
	}
	return dropped
}

// beginReplay registers a CCR by key. When an earlier copy was answered it
// returns that answer; when one is in progress it waits for it (or for
// the deadline). Otherwise it returns nil and the caller must call
// finishReplay.
func (st *sessionStore) beginReplay(key string, wait <-chan struct{}) (*answer, bool) {
	for {
		st.mu.Lock()
		r, ok := st.replays[key]
		if !ok {
			st.replays[key] = &replay{done: make(chan struct{})}
			st.mu.Unlock()
			return nil, false
		}
		st.mu.Unlock()
		select {
		case <-r.done:
			if r.ans != nil {
				return r.ans, true
			}
			// The first copy produced nothing reusable; run this one.
			st.mu.Lock()
			if st.replays[key] == r {
				delete(st.replays, key)
			}
			st.mu.Unlock()
		case <-wait:
			return nil, true
		}
	}
}

// finishReplay records the answer for key (nil: do not replay it, as for
// "CHF unreachable", so a retransmission tries again).
func (st *sessionStore) finishReplay(key string, a *answer, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	r := st.replays[key]
	if r == nil {
		return
	}
	r.ans, r.at = a, now
	if a == nil {
		delete(st.replays, key)
	}
	close(r.done)
}

func replayKey(sessionID string, number uint32) string {
	var b strings.Builder
	b.WriteString(sessionID)
	b.WriteByte(0)
	b.WriteString(hex.EncodeToString([]byte{byte(number >> 24), byte(number >> 16), byte(number >> 8), byte(number)}))
	return b.String()
}

// newToken is the random notifyUri segment that names a session to the CHF
// (it reveals nothing about the call).
func newToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
