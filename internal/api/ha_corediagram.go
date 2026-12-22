package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/corelink"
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

// registerHACoreDiagram serves GET /ha/core-diagram: the core's own HA
// diagram inputs, so this HA page draws the same diagram as the core's on
// every host.
func (s *Server) registerHACoreDiagram() {
	huma.Register(s.api, huma.Operation{OperationID: "getHACoreDiagram", Method: http.MethodGet, Path: "/ha/core-diagram", Tags: []string{"high-availability"},
		Summary: "The linked core's HA diagram inputs (its GET /link/ha), read live",
		Description: "What EasyOpen5GS's HA page draws its diagram from: the core's HA status, both core nodes' identities, its view of this EasyIMS pair " +
			"and its routing status. available=false with the reason when there is no link or the core does not answer. Needs ha.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HACoreDiagramBody }, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			b := HACoreDiagramBody{At: time.Now().UTC()}
			if s.d.CoreLink != nil && s.d.CoreLink.HAPair != nil {
				b.Pair = s.d.CoreLink.HAPair(ctx)
			}
			if s.d.CoreLink == nil {
				b.Detail = "no packet core link"
				return &struct{ Body HACoreDiagramBody }{Body: b}, nil
			}
			cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			c, _, err := s.d.CoreLink.Client(cctx)
			if err != nil {
				b.Detail = err.Error()
				return &struct{ Body HACoreDiagramBody }{Body: b}, nil
			}
			defer s.d.CoreLink.Done(c)
			v, err := c.HADiagram(cctx)
			if err != nil {
				b.Detail = err.Error()
				return &struct{ Body HACoreDiagramBody }{Body: b}, nil
			}
			b.Available, b.View = true, v
			return &struct{ Body HACoreDiagramBody }{Body: b}, nil
		})
}
