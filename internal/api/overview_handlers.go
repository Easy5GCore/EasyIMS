package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/sms"
)

// overviewTTL is how long the figures are reused: every open Overview page
// polls them, and each read asks three daemons, the kernel and Prometheus.
const overviewTTL = 5 * time.Second

// overviewCache holds the last figures. The mutex is held while they are
// gathered, so simultaneous requests share one round of reads.
type overviewCache struct {
	mu  sync.Mutex
	at  time.Time
	val *ims.IMSOverview
}

func (s *Server) registerOverview() {
	huma.Register(s.api, huma.Operation{OperationID: "getIMSOverview", Method: http.MethodGet, Path: "/ims/overview",
		Summary: "Traffic at a glance: registered UEs, calls, media sessions, recent errors and IPsec SAs, with a one-hour trend", Tags: []string{"ims"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ims.IMSOverview }, error) {
			if _, err := require(ctx, auth.PermServicesRead); err != nil {
				return nil, err
			}
			o, err := s.overviewCached(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body ims.IMSOverview }{Body: *o}, nil
		})
}

// overviewCached returns the Overview figures, reading them again when the
// cached ones are older than overviewTTL. The Overview page and the alert
// evaluator share it.
func (s *Server) overviewCached(ctx context.Context) (*ims.IMSOverview, error) {
	c := &s.overview
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.val == nil || time.Since(c.at) > overviewTTL {
		// Not the request's context: a client going away mustn't
		// leave a half-read result in the cache.
		gctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		o, err := s.d.IMS.Overview(gctx, s.d.Agent)
		if err == nil {
			o.SMS = s.smsOverview(gctx)
		}
		cancel()
		if err != nil {
			return nil, err
		}
		c.val, c.at = o, time.Now()
	}
	return c.val, nil
}

// smsOverview reads the built-in SMSC's counters for the Overview; nil
// when the built-in SMSC isn't on.
func (s *Server) smsOverview(ctx context.Context) *ims.SMSOverview {
	c, _, err := s.smsClient(ctx)
	if err != nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	st, err := c.Status(cctx)
	return smsOverviewFrom(st, err)
}

// smsOverviewFrom turns the SMSC's status into the Overview figures.
func smsOverviewFrom(st *sms.SMSCStatus, err error) *ims.SMSOverview {
	if err != nil || st == nil {
		return &ims.SMSOverview{Reason: "The SMSC isn't answering"}
	}
	return &ims.SMSOverview{Available: true, Registered: st.Registered, Queued: st.Waiting, Delivered: st.Delivered, Failed: st.Failed + st.Expired}
}
