package api

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// heldTTL is how long an opened backup or an uploaded Open5GS dump stays
// in memory for the user who opened it.
const heldTTL = 30 * time.Minute

// held keeps values that must not be written to disk (decrypted
// subscriber backups, Open5GS dumps with SIM keys) in memory for a while,
// for the user who made them. wipe clears a value's secrets when it is
// dropped.
type held[T any] struct {
	mu    sync.Mutex
	items map[string]*heldItem[T]
	wipe  func(T)
	max   int // per user
}

type heldItem[T any] struct {
	owner   uint64
	expires time.Time
	value   T
}

func newHeld[T any](wipe func(T), maxPerUser int) *held[T] {
	return &held[T]{items: map[string]*heldItem[T]{}, wipe: wipe, max: maxPerUser}
}

func heldID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// expire drops expired items; the caller holds mu.
func (h *held[T]) expire(now time.Time) {
	for id, it := range h.items {
		if now.After(it.expires) {
			h.drop(id)
		}
	}
}

func (h *held[T]) drop(id string) {
	if it, ok := h.items[id]; ok {
		if h.wipe != nil {
			h.wipe(it.value)
		}
		delete(h.items, id)
	}
}

// put keeps v for owner and returns its id. A user's oldest item goes
// when they hold too many.
func (h *held[T]) put(owner uint64, v T) (string, time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	h.expire(now)
	n := 0
	var oldest string
	for id, it := range h.items {
		if it.owner == owner {
			n++
			if oldest == "" || it.expires.Before(h.items[oldest].expires) {
				oldest = id
			}
		}
	}
	if h.max > 0 && n >= h.max {
		h.drop(oldest)
	}
	id := heldID()
	exp := now.Add(heldTTL)
	h.items[id] = &heldItem[T]{owner: owner, expires: exp, value: v}
	return id, exp
}

// get returns owner's item id.
func (h *held[T]) get(owner uint64, id string) (T, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.expire(time.Now())
	it, ok := h.items[id]
	if !ok || it.owner != owner {
		var zero T
		return zero, false
	}
	return it.value, true
}

// remove drops owner's item id.
func (h *held[T]) remove(owner uint64, id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	it, ok := h.items[id]
	if !ok || it.owner != owner {
		return false
	}
	h.drop(id)
	return true
}

// sweep drops expired items (run periodically, so secrets don't wait for
// the next request to go).
func (h *held[T]) sweep() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.expire(time.Now())
}
