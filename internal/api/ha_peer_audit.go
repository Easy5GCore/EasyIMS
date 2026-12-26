package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/haendpoint"
)

// The standby's audit entries go to the active node. A standby writes
// nothing to its database, so what its owner-token scope does is queued in
// audit.QueuePath; the forwarder sends the queue to the active node over the
// pair link as a signed batch (POST /ha/peer/audit, a MAC under the pair's
// endpoint key, like the signed reports), and removes the entries the active
// node took. While the link is down the queue only grows; when it is back
// the backlog goes, oldest first. If this node is promoted first, its API
// imports the queue into its own audit log.

// PeerAuditBatch is what the standby sends.
type PeerAuditBatch struct {
	Node    string         `json:"node" doc:"The sending node: a or b"`
	Sent    time.Time      `json:"sent" doc:"When this batch was sent (a batch older than ten minutes is refused)"`
	Entries []audit.Queued `json:"entries" doc:"The queued entries, oldest first"`
}

// PeerAuditResult is the active node's answer: the ids it wrote (or already had).
type PeerAuditResult struct {
	Accepted []string `json:"accepted" doc:"The ids of the entries now in the audit log; the standby drops exactly these"`
}

// peerAuditMax is the most entries in one batch.
const peerAuditMax = 100

// peerAuditSeen remembers the ids written lately, so a batch whose answer
// was lost is not written twice.
type peerAuditSeen struct {
	mu  sync.Mutex
	ids map[string]struct{}
	ord []string
}

const peerAuditSeenMax = 8192

func (p *peerAuditSeen) has(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.ids[id]
	return ok
}

func (p *peerAuditSeen) add(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ids == nil {
		p.ids = map[string]struct{}{}
	}
	if _, ok := p.ids[id]; ok {
		return
	}
	p.ids[id] = struct{}{}
	p.ord = append(p.ord, id)
	if len(p.ord) > peerAuditSeenMax {
		delete(p.ids, p.ord[0])
		p.ord = p.ord[1:]
	}
}

// registerHAPeerAudit registers the active node's end (the standby answers
// 503 for it: its router does not serve it).
func (s *Server) registerHAPeerAudit() {
	huma.Register(s.api, huma.Operation{OperationID: "postHAPeerAudit", Method: http.MethodPost, Path: "/ha/peer/audit", Tags: []string{"ha"},
		Security: []map[string][]string{{"pair-mac": {}}},
		Summary:  "Active node: take the audit entries of the standby's owner-token scope (pair only)",
		Description: "Called by the standby of the pair, not by clients: a batch of the audit entries the standby wrote while the owner (EasyManager) " +
			"managed it with its token (it has no writable database), signed with a MAC under the pair's endpoint key. The active node checks the MAC, " +
			"that the sender is its peer and that the batch is recent, and writes each entry to its audit log with details.at (when it happened on the " +
			"standby), details.standby (the sending node) and details.forwarded. Answers the ids it took; the standby removes those from its queue and " +
			"sends the rest again later. Entries it already has are answered, not written twice. No sign-in. 404 ha.not_paired on a single node, " +
			"401 ha.unauthorized for a MAC that does not check, 409 ha.stale for an old batch."},
		func(ctx context.Context, in *struct{ Body haendpoint.Signed }) (*struct{ Body PeerAuditResult }, error) {
			res, err := s.takePeerAudit(ctx, in.Body)
			if err != nil {
				return nil, err
			}
			return &struct{ Body PeerAuditResult }{Body: *res}, nil
		})
}

func (s *Server) takePeerAudit(ctx context.Context, sg haendpoint.Signed) (*PeerAuditResult, error) {
	mode, err := s.d.HA.Mode()
	if err != nil || !mode.Paired {
		return nil, problem(http.StatusNotFound, "ha.not_paired", errCoreNotPaired.Error())
	}
	key, err := s.peerReporter().pairKey(ctx)
	if err != nil {
		return nil, problem(http.StatusServiceUnavailable, "ha.agent", "the pair key could not be read")
	}
	var b PeerAuditBatch
	if err := haendpoint.VerifyPeer(key, sg, &b); err != nil {
		return nil, problem(http.StatusUnauthorized, "ha.unauthorized", "the batch's MAC does not check")
	}
	if b.Node != string(mode.Node.Peer.ID) {
		return nil, problem(http.StatusForbidden, "ha.forbidden", "the batch is not from this node's peer")
	}
	if d := time.Since(b.Sent); d > haendpoint.PeerAuditMaxAge || d < -haendpoint.PeerAuditMaxAge {
		return nil, problem(http.StatusConflict, "ha.stale", haendpoint.ErrStale.Error())
	}
	if len(b.Entries) > peerAuditMax {
		return nil, problem(http.StatusUnprocessableEntity, "ha.invalid", "a batch holds at most 100 entries")
	}
	res := &PeerAuditResult{Accepted: []string{}}
	for _, q := range b.Entries {
		if q.ID == "" || q.Entry.Action == "" {
			continue
		}
		if s.peerAudit.has(q.ID) {
			res.Accepted = append(res.Accepted, q.ID)
			continue
		}
		e := q.Entry
		d := map[string]any{}
		for k, v := range e.Details {
			d[k] = v
		}
		d["at"], d["standby"], d["forwarded"] = q.At.UTC().Format(time.RFC3339), b.Node, true
		e.Details = d
		if err := s.writePeerEntry(ctx, e); err != nil {
			s.d.Log.Error("standby audit import", "action", e.Action, "err", err)
			break
		}
		s.peerAudit.add(q.ID)
		res.Accepted = append(res.Accepted, q.ID)
	}
	if len(res.Accepted) == 0 && len(b.Entries) > 0 {
		return nil, problem(http.StatusServiceUnavailable, "ha.audit", "no entry could be written to the audit log")
	}
	return res, nil
}

// StandbyAuditInterval is how often the forwarder looks at the queue when
// nothing wakes it.
var StandbyAuditInterval = 15 * time.Second

// RunStandbyAuditForwarder sends the standby audit queue to the active node
// until ctx ends: when an entry is queued, and every StandbyAuditInterval
// for what could not go (the link was down).
func (s *Server) RunStandbyAuditForwarder(ctx context.Context) {
	if s.auditKick == nil {
		return
	}
	t := time.NewTicker(StandbyAuditInterval)
	defer t.Stop()
	for {
		if n, err := s.forwardStandbyAudit(ctx); err != nil {
			s.d.Log.Debug("standby audit: not sent", "err", err)
		} else if n > 0 {
			s.d.Log.Info("standby audit: sent to the active node", "entries", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.auditKick:
		}
	}
}

var errNoPeer = errors.New("the active node's address is not known")

// forwardStandbyAudit sends one batch of the queue (all of it over a few
// calls) and returns how many entries the active node took.
func (s *Server) forwardStandbyAudit(ctx context.Context) (int, error) {
	dir := s.d.Config.StateDir
	if dir == "" {
		return 0, nil
	}
	total := 0
	for {
		q, err := audit.PeekQueue(audit.QueuePath(dir), peerAuditMax)
		if err != nil || len(q) == 0 {
			return total, err
		}
		mode, err := s.d.HA.Mode()
		if err != nil || !mode.Paired {
			return total, errCoreNotPaired
		}
		rp := s.peerReporter()
		base, _, ok := rp.peerBase()
		if !ok {
			return total, errNoPeer
		}
		key, err := rp.pairKey(ctx)
		if err != nil {
			return total, err
		}
		cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		raw, err := haendpoint.PostPeer(cctx, base, haendpoint.PeerAuditPath, key,
			PeerAuditBatch{Node: string(mode.Node.ID), Sent: time.Now().UTC(), Entries: q})
		cancel()
		if err != nil {
			return total, err
		}
		var res PeerAuditResult
		if err := json.Unmarshal(raw, &res); err != nil {
			return total, err
		}
		if len(res.Accepted) == 0 {
			return total, errors.New("the active node took none of the entries")
		}
		if err := audit.DropQueue(audit.QueuePath(dir), res.Accepted); err != nil {
			return total, err
		}
		total += len(res.Accepted)
		if len(q) < peerAuditMax {
			return total, nil
		}
	}
}

// writePeerEntry writes one forwarded entry to the audit log.
func (s *Server) writePeerEntry(ctx context.Context, e audit.Entry) error {
	if s.onAudit != nil {
		s.onAudit(e)
	}
	if s.d.Audit == nil {
		if s.onAudit != nil {
			return nil
		}
		return errors.New("no audit log")
	}
	return s.d.Audit.Write(context.WithoutCancel(ctx), e)
}

// peerReporter reaches the pair key and the peer's address (the core
// report's helper); one per server, so the key is read once.
func (s *Server) peerReporter() *coreReporter {
	s.peerRepOnce.Do(func() {
		s.peerRep = newCoreReporter(s.d)
		s.peerRep.peerURL = s.peerURL
	})
	return s.peerRep
}
