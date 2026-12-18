package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/callrecords"
	"github.com/paulmataruso/easyims/internal/devices"
	"github.com/paulmataruso/easyims/internal/ims"
)

// DevicesOutput is the devices seen, and where the models come from.
type DevicesOutput struct {
	Devices []devices.Device `json:"devices"`
	// Source says where the model comes from.
	Source string `json:"source" doc:"What the device is read from: the REGISTER's User-Agent (no TAC database is used; the TAC is kept beside it)"`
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
			list, err := s.deviceList(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			out.Devices = list
			return &struct{ Body DevicesOutput }{Body: out}, nil
		})
}

// deviceList is the last device of every identity, after taking the P-CSCF's
// current view first so a phone that just registered shows at once; an
// unreadable P-CSCF only means the stored devices are listed as not
// registered. Without the devices service it is empty.
func (s *Server) deviceList(ctx context.Context) ([]devices.Device, error) {
	svc := s.d.Devices
	if svc == nil {
		return []devices.Device{}, nil
	}
	st, err := s.d.IMS.UEAccess(ctx, s.d.Agent)
	if err == nil {
		_ = svc.Observe(ctx, st, time.Now())
	} else {
		st = nil
	}
	return svc.List(ctx, st)
}

// RecordDevice is a device on a call records page, with the record numbers
// it was matched for.
type RecordDevice struct {
	devices.Device
	Numbers []string `json:"numbers" doc:"The numbers on this page's records the device belongs to (the device may be stored under the subscriber's IMSI, so the page matches by these)"`
}

// devicesForRecords are the devices of the numbers a page of call records
// names, and no others: a user with cdr.read but not subscribers.read gets
// the device label of the calls it can already see, not the device list. A
// phone registered with an IMSI-based IMPU is stored under its IMSI, so each
// number is also resolved to its subscriber's IMSI (imsiOf, "" when there is
// none); nothing but the resulting device leaves the endpoint.
func devicesForRecords(all []devices.Device, recs []callrecords.CallRecord, imsiOf func(string) string) []RecordDevice {
	byID := map[string]*RecordDevice{}
	for _, d := range all {
		byID[d.Identity] = &RecordDevice{Device: d, Numbers: []string{}}
	}
	used := map[string]*RecordDevice{}
	for _, r := range recs {
		for _, n := range []string{r.From, r.To, r.ForwardedTo} {
			id := ims.IMPUUser(n)
			if id == "" {
				continue
			}
			ids := []string{id}
			if imsiOf != nil {
				if imsi := imsiOf(id); imsi != "" && imsi != id {
					ids = append(ids, imsi)
				}
			}
			for _, k := range ids {
				d := byID[k]
				if d == nil {
					continue
				}
				if !slices.Contains(d.Numbers, id) {
					d.Numbers = append(d.Numbers, id)
				}
				used[d.Identity] = d
			}
		}
	}
	out := []RecordDevice{}
	for _, d := range all { // keep the list's order
		if u := used[d.Identity]; u != nil {
			out = append(out, *u)
		}
	}
	return out
}
