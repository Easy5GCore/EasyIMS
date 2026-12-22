package corelink

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// PairEvery is how often the active node posts its pair's state to the
// core (POST /link/pair-state): the heartbeat carries it once a minute, too
// seldom for the core's HA page to draw the pair's links live.
const PairEvery = 3 * time.Second

// pairPause is how long an older core that lacks POST /link/pair-state is left
// alone before the next try.
const pairPause = 10 * time.Minute

// RunPair posts the pair's state every PairEvery while linked. It runs on
// the active node only (the standby serves no API and runs no loops). The
// client is kept a minute, so the token is not read on every post.
func (s *Service) RunPair(ctx context.Context) {
	if s.HAPair == nil {
		return
	}
	t := time.NewTicker(PairEvery)
	defer t.Stop()
	var (
		c       *Client
		made    time.Time
		pausing time.Time
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if time.Now().Before(pausing) {
			continue
		}
		p := s.HAPair(ctx)
		if p == nil {
			continue
		}
		if c == nil || time.Since(made) > time.Minute {
			nc, l, err := s.Client(ctx)
			if err != nil || l == nil {
				c = nil
				continue
			}
			c, made = nc, time.Now()
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := c.PostPair(cctx, p)
		cancel()
		s.Done(c)
		var e *Error
		switch {
		case err == nil:
		case errors.As(err, &e) && (e.Status == http.StatusNotFound || e.Status == http.StatusMethodNotAllowed):
			pausing = time.Now().Add(pairPause)
		default:
			c = nil // a new client (token, nodes) next time
		}
	}
}
