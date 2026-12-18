package corelink

// The device names EasyIMS reads from its subscribers' SIP registrations,
// reported to the linked EasyOpen5GS (POST /link/devices) so its Subscribers
// page can show "iPhone · iOS 27.3" instead of a bare TAC. Optional on the
// core's side: a core without the call answers 404 or 405 and EasyIMS stops
// asking for 10 minutes.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"time"

	"github.com/paulmataruso/easyims/internal/devices"
)

// maxDevicesPerCall is the core's limit for one call.
const maxDevicesPerCall = 5000

// resendEvery is how long a report that did not change is held back.
const resendEvery = 10 * time.Minute

// unsupportedFor is how long a core without the call is left alone.
const unsupportedFor = 10 * time.Minute

// DeviceReport is one subscriber's device.
type DeviceReport struct {
	IMSI       string    `json:"imsi"`
	Name       string    `json:"name"`
	ModelName  string    `json:"model_name,omitempty"`
	Vendor     string    `json:"vendor,omitempty"`
	Model      string    `json:"model,omitempty"`
	OS         string    `json:"os,omitempty"`
	TAC        string    `json:"tac,omitempty"`
	Recognised bool      `json:"recognised"`
	Registered bool      `json:"registered"`
	LastSeen   time.Time `json:"last_seen"`
}

// PutDevices is POST /link/devices.
func (c *Client) PutDevices(ctx context.Context, devices []DeviceReport) error {
	return c.do(ctx, http.MethodPost, "/link/devices",
		map[string]any{"sent_at": time.Now().UTC(), "devices": devices}, nil)
}

// devicesState is what the last send looked like.
type devicesState struct {
	linkID      string
	hash        string
	sentAt      time.Time
	unsupported time.Time
}

// digest identifies what the core would store, without the times a phone
// refreshes every minute.
func digest(in []DeviceReport) string {
	h := sha256.New()
	for _, d := range in {
		_, _ = h.Write([]byte(d.IMSI + "\x00" + d.Name + "\x00" + d.ModelName + "\x00" + d.TAC + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sendDevices reports the devices when they changed, or every resendEvery.
// It never fails the heartbeat: a core without the call (404/405) is left
// alone for 10 minutes, any other failure is tried again at the next beat.
func (s *Service) sendDevices(ctx context.Context, c *Client, linkID string, now time.Time) {
	if s.Devices == nil {
		return
	}
	s.mu.Lock()
	st := s.devState
	s.mu.Unlock()
	if st.linkID != linkID {
		st = devicesState{linkID: linkID} // another core: start again
	}
	if !st.unsupported.IsZero() && now.Sub(st.unsupported) < unsupportedFor {
		return
	}
	list, err := s.Devices(ctx)
	if err != nil {
		if s.log != nil {
			s.log.Warn("core link: devices not read", "err", err)
		}
		return
	}
	if len(list) == 0 {
		if s.log != nil {
			s.log.Debug("core link: no device to report")
		}
		return
	}
	if len(list) > maxDevicesPerCall {
		list = list[:maxDevicesPerCall]
	}
	h := digest(list)
	if h == st.hash && now.Sub(st.sentAt) < resendEvery {
		return
	}
	err = c.PutDevices(ctx, list)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch e := err.(type) {
	case nil:
		s.devState = devicesState{linkID: linkID, hash: h, sentAt: now}
	case *Error:
		if e.Status == http.StatusNotFound || e.Status == http.StatusMethodNotAllowed {
			s.devState = devicesState{linkID: linkID, unsupported: now}
			return
		}
		if s.log != nil {
			s.log.Warn("core link: devices not sent", "err", err)
		}
	default:
		if s.log != nil {
			s.log.Warn("core link: devices not sent", "err", err)
		}
	}
}

// ReportsFrom turns the stored devices (newest first) into the core's
// per-IMSI reports. imsiOf resolves an identity (an IMSI or an MSISDN) to the
// subscriber's IMSI, "" when there is none; an identity that is not a
// subscriber (a test line, a deleted one) is left out. When two identities
// resolve to one IMSI the newest wins.
func ReportsFrom(list []devices.Device, imsiOf func(identity string) string) []DeviceReport {
	seen := map[string]bool{}
	out := make([]DeviceReport, 0, len(list))
	for _, d := range list {
		imsi := imsiOf(d.Identity)
		if imsi == "" || seen[imsi] || d.Label == "" {
			continue
		}
		seen[imsi] = true
		out = append(out, DeviceReport{IMSI: imsi, Name: d.Label, ModelName: d.Device, Vendor: d.Vendor, Model: d.Model, OS: d.OS,
			TAC: d.IMEITAC, Recognised: d.Recognised, Registered: d.Registered, LastSeen: d.LastSeen.UTC()})
	}
	return out
}
