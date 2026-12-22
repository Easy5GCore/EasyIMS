package api

// The core's HA diagram on this HA page: GET /ha/core-diagram reads the
// linked core's GET /link/ha (what the core's own HA page draws its
// diagram from), so every host of both pairs shows the same diagram. The
// standby has no database and no link, so it reads the active node's
// answer from its signed report (GET /ha/core-diagram-report) and serves
// it without a sign-in, like its /ha/status.

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/haendpoint"
)

// HACoreDiagramBody is the core's HA diagram inputs, read through the link.
type HACoreDiagramBody struct {
	// Available is false when there is no link or the core did not answer.
	Available bool   `json:"available"`
	Detail    string `json:"detail,omitempty" required:"false" doc:"Why the core's view is not available"`
	// View is the core's GET /link/ha answer, unchanged: its HA status, both
	// nodes' identities, its EasyIMS view (with this pair as last reported)
	// and its routing status.
	View map[string]any `json:"view,omitempty" required:"false" doc:"The core's GET /link/ha answer, unchanged"`
	At   time.Time      `json:"at" doc:"When it was read"`
	// Pair is this EasyIMS pair as it would report it now, fresher than
	// the core's copy (the heartbeat carries it once a minute).
	Pair *corelink.Pair `json:"pair,omitempty" required:"false" doc:"This EasyIMS pair now, in the heartbeat's status.pair shape"`
}

// coreDiagramReportPath is the active node's signed core diagram, for its standby.
const coreDiagramReportPath = "/api/v1/ha/core-diagram-report"

// coreDiagramTTL is how long the core's answer is kept: pages poll every
// 3 s and the standby asks through the active node.
const coreDiagramTTL = 2500 * time.Millisecond

// HACoreDiagramReport is the active node's core diagram, signed for its standby.
type HACoreDiagramReport struct {
	Node string            `json:"node" doc:"The reporting node: a or b"`
	At   time.Time         `json:"at"`
	Body HACoreDiagramBody `json:"body"`
}

// HACoreDiagramReportSigned is HACoreDiagramReport with its MAC.
type HACoreDiagramReportSigned haendpoint.Signed

type coreDiagramCache struct {
	mu      sync.Mutex
	body    *HACoreDiagramBody
	at      time.Time
	peer    *HACoreDiagramBody
	peerErr error
	peerAt  time.Time
}

var coreDiagrams coreDiagramCache

// coreDiagram reads the core's answer on the active node (kept coreDiagramTTL).
func (s *Server) coreDiagram(ctx context.Context) HACoreDiagramBody {
	coreDiagrams.mu.Lock()
	if coreDiagrams.body != nil && time.Since(coreDiagrams.at) < coreDiagramTTL {
		b := *coreDiagrams.body
		coreDiagrams.mu.Unlock()
		return b
	}
	coreDiagrams.mu.Unlock()
	b := HACoreDiagramBody{At: time.Now().UTC()}
	if s.d.CoreLink != nil && s.d.CoreLink.HAPair != nil {
		b.Pair = s.d.CoreLink.HAPair(ctx)
	}
	switch {
	case s.d.CoreLink == nil:
		b.Detail = "no packet core link"
	default:
		cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		c, _, err := s.d.CoreLink.Client(cctx)
		if err != nil {
			b.Detail = err.Error()
			break
		}
		v, err := c.HADiagram(cctx)
		s.d.CoreLink.Done(c)
		if err != nil {
			b.Detail = err.Error()
			break
		}
		b.Available, b.View = true, v
	}
	coreDiagrams.mu.Lock()
	coreDiagrams.body, coreDiagrams.at = &b, time.Now()
	coreDiagrams.mu.Unlock()
	return b
}

// peerCoreDiagram reads the active node's core diagram on the standby (kept coreDiagramTTL).
func (s *Server) peerCoreDiagram(ctx context.Context) (HACoreDiagramBody, error) {
	coreDiagrams.mu.Lock()
	if time.Since(coreDiagrams.peerAt) < coreDiagramTTL {
		b, err := coreDiagrams.peer, coreDiagrams.peerErr
		coreDiagrams.mu.Unlock()
		if b != nil {
			return *b, nil
		}
		return HACoreDiagramBody{}, err
	}
	coreDiagrams.mu.Unlock()
	rep := s.haCore
	if rep == nil {
		rep = newCoreReporter(s.d)
	}
	base, node, ok := rep.peerBase()
	var out HACoreDiagramReport
	err := errCoreNotPaired
	if ok {
		var key []byte
		if key, err = rep.pairKey(ctx); err == nil {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err = haendpoint.FetchReportAt(cctx, base, coreDiagramReportPath, key, &out)
			cancel()
		}
	}
	if err == nil && out.Node != node {
		err = errors.New("the answer is not the peer's")
	}
	if err == nil && time.Since(out.At) > coreReportMaxAge {
		err = errors.New("the peer's report is stale")
	}
	coreDiagrams.mu.Lock()
	defer coreDiagrams.mu.Unlock()
	coreDiagrams.peerAt, coreDiagrams.peerErr, coreDiagrams.peer = time.Now(), err, nil
	if err != nil {
		return HACoreDiagramBody{}, err
	}
	coreDiagrams.peer = &out.Body
	return out.Body, nil
}

// standbyCoreDiagram serves GET /api/v1/ha/core-diagram on the standby.
func (s *Server) standbyCoreDiagram(w http.ResponseWriter, req *http.Request, writeJSON func(http.ResponseWriter, any)) {
	b, err := s.peerCoreDiagram(req.Context())
	if err != nil {
		b = HACoreDiagramBody{At: time.Now().UTC(), Detail: "the active node's view could not be read: " + err.Error()}
	}
	writeJSON(w, b)
}

// registerHACoreDiagram serves GET /ha/core-diagram and the active node's
// GET /ha/core-diagram-report.
func (s *Server) registerHACoreDiagram() {
	huma.Register(s.api, huma.Operation{OperationID: "getHACoreDiagram", Method: http.MethodGet, Path: "/ha/core-diagram", Tags: []string{"high-availability"},
		Summary: "The linked core's HA diagram inputs (its GET /link/ha), read live",
		Description: "What EasyOpen5GS's HA page draws its diagram from: the core's HA status, both core nodes' identities, its view of this EasyIMS pair " +
			"and its routing status, with this pair's own report of now. available=false with the reason when there is no link or the core does not answer. " +
			"Kept 2.5 s. Needs ha.read; the standby serves it without a sign-in, read from the active node's signed report."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HACoreDiagramBody }, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			return &struct{ Body HACoreDiagramBody }{Body: s.coreDiagram(ctx)}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "getHACoreDiagramReport", Method: http.MethodGet, Path: "/ha/core-diagram-report", Tags: []string{"high-availability"},
		Summary: "The active node's core diagram, signed for its standby (public)",
		Description: "Needs no sign-in; only the active node serves it (the standby has no link). GET /ha/core-diagram's answer with a MAC under a key both nodes " +
			"derive from the pair key: the standby reads it so its page draws the same diagram. A single node answers 404."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HACoreDiagramReportSigned }, error) {
			rep := s.haCore
			if rep == nil {
				rep = newCoreReporter(s.d)
			}
			mode, err := s.d.HA.Mode()
			if err != nil || !mode.Paired {
				return nil, huma.NewError(http.StatusNotFound, errCoreNotPaired.Error())
			}
			key, err := rep.pairKey(ctx)
			if err != nil {
				return nil, huma.NewError(http.StatusServiceUnavailable, err.Error())
			}
			sg, err := haendpoint.SignReport(key, HACoreDiagramReport{Node: string(mode.Node.ID), At: time.Now().UTC(), Body: s.coreDiagram(ctx)})
			if err != nil {
				return nil, huma.NewError(http.StatusServiceUnavailable, err.Error())
			}
			return &struct{ Body HACoreDiagramReportSigned }{Body: HACoreDiagramReportSigned(sg)}, nil
		})
}
