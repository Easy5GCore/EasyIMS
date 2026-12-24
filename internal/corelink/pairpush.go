package corelink

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"time"
)

// switchTimeout bounds a switchover the core handed over (the controller
// answers within a second; a release then runs on its own).
const switchTimeout = 8 * time.Second

// ranKeep is how many command IDs are remembered.
const ranKeep = 32

var commandID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// takeID records a command ID; false when it was taken before.
func (s *Service) takeID(id string) bool {
	s.ranMu.Lock()
	defer s.ranMu.Unlock()
	if slices.Contains(s.ran, id) {
		return false
	}
	s.ran = append(s.ran, id)
	if len(s.ran) > ranKeep {
		s.ran = s.ran[len(s.ran)-ranKeep:]
	}
	return true
}

// runSwitch runs a switchover command of the core once and posts its
// outcome. A command whose ID is not the core's shape is dropped (there is
// nothing to answer it with); one taken before is dropped too.
func (s *Service) runSwitch(ctx context.Context, c *Client, cmd SwitchCommand) {
	if s.Switchover == nil || !commandID.MatchString(cmd.ID) || !s.takeID(cmd.ID) {
		if s.log != nil {
			s.log.Warn("core link: switchover command dropped", "id", cmd.ID)
		}
		return
	}
	var out SwitchOutcome
	switch {
	case cmd.Pair != "ims" || (cmd.Node != "a" && cmd.Node != "b"):
		out = SwitchOutcome{Code: "refused", Reason: "not a switchover of this EasyIMS pair (pair " + cmd.Pair + ", node " + cmd.Node + ")"}
	case cmd.ExpiresIn <= 0:
		out = SwitchOutcome{Code: "refused", Reason: "the switchover expired before this node took it"}
	default:
		sctx, cancel := context.WithTimeout(ctx, switchTimeout)
		out = s.Switchover(sctx, cmd)
		cancel()
	}
	out.ID = cmd.ID
	if out.Code == "" {
		out.Code = "error"
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err := c.PostSwitchResult(pctx, out)
	cancel()
	s.Done(c)
	if err != nil && s.log != nil {
		s.log.Warn("core link: the switchover's result was not taken", "id", cmd.ID, "code", out.Code, "err", err)
	}
}

// PairEvery is how often the active node posts its pair's state to the
// core (POST /link/pair-state): the heartbeat carries it once a minute, too
// seldom for the core's HA page to draw the pair's links live.
const PairEvery = 3 * time.Second

// pairPause is how long an older core that lacks POST /link/pair-state is left
// alone before the next try.
const pairPause = 10 * time.Minute

// RunPair posts the pair's state every PairEvery while linked. It runs on
// the active node only (the standby serves no API and runs no loops). The
// client is kept a minute, so the token is not read on every post. A newer
// core may answer with a switchover of this pair someone asked for on
// another product's HA diagram: it is run at once (Switchover) and its
// outcome posted back (POST /link/switchover-result).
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
		cmd, err := c.PostPair(cctx, p, s.Switchover != nil)
		cancel()
		s.Done(c)
		if err == nil && cmd != nil {
			s.runSwitch(ctx, c, *cmd)
		}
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
