package testphone

import (
	"context"
	"strings"
	"sync"
	"time"
)

// What counts as the test phone's: its two numbers and its two IMSIs.
type synthSet struct {
	at   time.Time
	nums map[string]bool
}

var synthMu sync.Mutex

// bareNumber reduces a number or a SIP/tel URI as the S-CSCF logs it to its
// digits: "sip:+99900000001@ims.example;user=phone" -> "99900000001".
func bareNumber(v string) string {
	v = strings.TrimSpace(v)
	for _, p := range []string{"sip:", "sips:", "tel:"} {
		v = strings.TrimPrefix(v, p)
	}
	if i := strings.IndexAny(v, "@;>"); i >= 0 {
		v = v[:i]
	}
	return digitsOnly(v)
}

// IsSyntheticNumber reports whether a number (or SIP/tel URI, or IMSI)
// belongs to a test line. Call records and usage reports (ADR-0036) leave
// such calls out; the answer is cached for 30 seconds.
func (s *Service) IsSyntheticNumber(ctx context.Context, number string) bool {
	n := bareNumber(number)
	if n == "" {
		return false
	}
	synthMu.Lock()
	defer synthMu.Unlock()
	if s.nums == nil || time.Since(s.nums.at) > 30*time.Second {
		set := synthSet{at: time.Now(), nums: map[string]bool{}}
		if st, err := s.Settings(ctx); err == nil {
			set.nums[st.MSISDNA], set.nums[st.MSISDNB] = true, true
		}
		if ls, err := s.loadState(ctx); err == nil {
			for _, l := range []lineState{ls.A, ls.B} {
				if l.IMSI != "" {
					set.nums[l.IMSI] = true
				}
				if l.MSISDN != "" {
					set.nums[l.MSISDN] = true // a number the lines had before it was changed
				}
			}
		}
		s.nums = &set
	}
	return s.nums.nums[n]
}
