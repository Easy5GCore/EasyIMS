package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/devices"
)

// DevicesOutput is the devices seen, and where the models come from.
type DevicesOutput struct {
	Devices []devices.Device `json:"devices"`
	// Source says where the model comes from.
	Source string `json:"source" doc:"What the device is read from: the REGISTER's User-Agent (no TAC database is used)"`
}

// registerDevices serves the device behind each subscriber identity: read
// from the User-Agent of the REGISTER the P-CSCF recorded, kept when the
// phone is not registered.
func (s *Server) registerDevices() {
	huma.Register(s.api, huma.Operation{OperationID: "listDevices", Method: http.MethodGet, Path: "/devices",
		Summary: "The last device (vendor, model, OS, from the REGISTER's User-Agent) seen behind each subscriber identity, with when it was last seen and whether it is registered now",
		Tags:    []string{"subscribers"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body DevicesOutput }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			out := DevicesOutput{Devices: []devices.Device{}, Source: "User-Agent"}
			svc := s.d.Devices
			if svc == nil {
				return &struct{ Body DevicesOutput }{Body: out}, nil
			}
			// Take the P-CSCF's current view first, so a phone that just
			// registered shows at once; an unreadable P-CSCF only means the
			// stored devices are listed as not registered.
			st, err := s.d.IMS.UEAccess(ctx, s.d.Agent)
			if err == nil {
				_ = svc.Observe(ctx, st, time.Now())
			} else {
				st = nil
			}
			list, err := svc.List(ctx, st)
			if err != nil {
				return nil, s.internal(err)
			}
			out.Devices = list
			return &struct{ Body DevicesOutput }{Body: out}, nil
		})
}
