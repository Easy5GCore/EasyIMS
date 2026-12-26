package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/hostcfg"
	"github.com/paulmataruso/easyims/internal/tlsutil"
)

// HostTime is the time page: the settings and chrony's live state.
type HostTime struct {
	Settings hostcfg.TimeSettings `json:"settings"`
	State    agentapi.TimeState   `json:"state"`
	Core     HostTimeCore         `json:"core"`
}

// HostTimeCore is the linked core's NTP service as this host's time source.
type HostTimeCore struct {
	Linked bool `json:"linked" doc:"EasyIMS is linked to an EasyOpen5GS core"`
	On     bool `json:"on" doc:"The core's NTP servers are this host's preferred time sources (default on)"`
	// Servers are the core's NTP service addresses from its last manifest.
	Servers []string `json:"servers" doc:"The core's NTP service addresses (empty: the core serves none, or an older core)"`
}

// hostTimeCore reads the link's side of the time settings.
func (s *Server) hostTimeCore(ctx context.Context) HostTimeCore {
	out := HostTimeCore{On: true, Servers: []string{}}
	if s.d.CoreLink == nil {
		return out
	}
	if l, err := s.d.CoreLink.Link(ctx); err == nil && l != nil {
		out.Linked, out.Servers = true, corelink.NTPServers(l.CoreNTP)
	}
	if off, err := s.d.CoreLink.CoreNTPOff(ctx); err == nil {
		out.On = !off
	}
	return out
}

// TLSState is the UI certificate and the appliance CA.
type TLSState struct {
	Certificate tlsutil.CertInfo `json:"certificate"`
	CA          tlsutil.CertInfo `json:"ca"`
	// Suggested names for a new certificate: the hostname and the host's addresses.
	SuggestedNames []string `json:"suggested_names"`
	SuggestedIPs   []string `json:"suggested_ips"`
	// Staged is a certificate made ahead of its use (POST /system/tls/stage), not served yet.
	Staged *tlsutil.Staged `json:"staged,omitempty" required:"false" doc:"A staged certificate: its key is announced as next_spki and served only after POST /system/tls/activate"`
}

func (s *Server) registerHost() {
	tags := []string{"system"}

	huma.Register(s.api, huma.Operation{OperationID: "getHostTime", Method: http.MethodGet, Path: "/system/time",
		Summary: "Time sources, chrony's state, timezone and hostname", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HostTime }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			st, err := s.d.Agent.TimeState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body HostTime }{Body: HostTime{Settings: hostcfg.ParseTime(st.EasyIMSSources, st.EasyIMSConf, st.UbuntuPools), State: *st, Core: s.hostTimeCore(ctx)}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putHostTime", Method: http.MethodPut, Path: "/system/time",
		Summary: "Set the time sources; chrony checks the configuration, restarts, and the previous one comes back if it fails", Tags: tags},
		func(ctx context.Context, in *struct{ Body hostcfg.TimeSettings }) (*struct{ Body HostTime }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			t := in.Body
			if t.Servers == nil {
				t.Servers = []hostcfg.TimeServer{}
			}
			if t.Allow == nil {
				t.Allow = []string{}
			}
			if err := t.Validate(); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			src, conf := t.Render()
			// The chrony files are a component of the configuration editor:
			// hold it while they change and record the change as a version.
			// (A standby has no configuration history to hold or record into.)
			if s.d.Config2 != nil {
				release, err := s.d.Config2.Reserve(chronyComponent)
				if err != nil {
					return nil, huma.Error409Conflict(err.Error())
				}
				defer release()
			}
			s.recordChrony(ctx, configengine.SourceExternal, audit.Actor{}, "before time settings change")
			st, err := s.d.Agent.TimeApply(ctx, agentapi.TimeApplyRequest{Sources: src, Conf: conf, UbuntuPools: t.UbuntuPools})
			hosts := []string{}
			for _, x := range t.Servers {
				hosts = append(hosts, x.Host)
			}
			details := map[string]any{"servers": hosts, "ubuntu_pools": t.UbuntuPools, "allow": t.Allow, "local_stratum": t.LocalStratum}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "host.time", TargetType: "host", Result: audit.ResultFailure, Error: err.Error(), Details: details})
				if agentapi.IsCode(err, "invalid") {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				return nil, err
			}
			s.recordChrony(ctx, configengine.SourceEasyIMS, actorOf(ctx), "Time settings")
			s.auditWrite(ctx, audit.Entry{Action: "host.time", TargetType: "host", Result: audit.ResultSuccess, Details: details})
			return &struct{ Body HostTime }{Body: HostTime{Settings: hostcfg.ParseTime(st.EasyIMSSources, st.EasyIMSConf, st.UbuntuPools), State: *st, Core: s.hostTimeCore(ctx)}}, nil
		})

	timeOut := func(ctx context.Context, st *agentapi.TimeState) *struct{ Body HostTime } {
		return &struct{ Body HostTime }{Body: HostTime{Settings: hostcfg.ParseTime(st.EasyIMSSources, st.EasyIMSConf, st.UbuntuPools), State: *st, Core: s.hostTimeCore(ctx)}}
	}
	huma.Register(s.api, huma.Operation{OperationID: "syncHostTime", Method: http.MethodPost, Path: "/system/time/sync",
		Summary: "Synchronise the clock now: chrony measures every source at once and steps the clock to them (takes about 10 seconds)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HostTime }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			st, err := s.d.Agent.TimeSync(ctx)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "host.time.sync", TargetType: "host", Result: audit.ResultFailure, Error: err.Error()})
				if agentapi.IsCode(err, "invalid") {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				return nil, err
			}
			details := map[string]any{"synchronized": st.Synchronized}
			if st.Tracking != nil {
				details["offset_s"] = st.Tracking.Offset
				details["reference"] = st.Tracking.Reference
			}
			s.auditWrite(ctx, audit.Entry{Action: "host.time.sync", TargetType: "host", Result: audit.ResultSuccess, Details: details})
			return timeOut(ctx, st), nil
		})

	type timeSetIn struct {
		Body struct {
			Time time.Time `json:"time" doc:"The new time (RFC 3339, any offset); refused while the clock is synchronised to a time server"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "setHostTime", Method: http.MethodPost, Path: "/system/time/set",
		Summary: "Set the clock by hand, for a host without a usable time server", Tags: tags},
		func(ctx context.Context, in *timeSetIn) (*struct{ Body HostTime }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			before := time.Now().UTC()
			to := in.Body.Time.UTC()
			details := map[string]any{"from": before.Format(time.RFC3339), "to": to.Format(time.RFC3339)}
			st, err := s.d.Agent.TimeSet(ctx, agentapi.TimeSetRequest{Unix: to.Unix()})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "host.time.set", TargetType: "host", Result: audit.ResultFailure, Error: err.Error(), Details: details})
				if agentapi.IsCode(err, "invalid") {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				return nil, err
			}
			s.auditWrite(ctx, audit.Entry{Action: "host.time.set", TargetType: "host", Result: audit.ResultSuccess, Details: details})
			return timeOut(ctx, st), nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putHostTimeCore", Method: http.MethodPut, Path: "/system/time/core",
		Summary: "Take this host's time from the linked core's NTP service, or stop", Tags: tags,
		Description: "on=true (the default) makes the linked EasyOpen5GS core's NTP service addresses this host's preferred chrony sources; the other sources stay as fallback. " +
			"Both nodes of a pair follow it. The link writes its own source file (/etc/chrony/sources.d/easyims-core.sources) and chrony re-reads its sources without a restart."},
		func(ctx context.Context, in *struct {
			Body struct {
				On bool `json:"on"`
			}
		}) (*struct{ Body HostTime }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.CoreLink == nil {
				return nil, huma.Error409Conflict("no packet core link")
			}
			err := s.d.CoreLink.SetCoreNTPOff(ctx, !in.Body.On)
			s.auditWrite(ctx, audit.Entry{Action: "host.time.core", TargetType: "host", Result: resultOf(err), Error: errText(err), Details: map[string]any{"on": in.Body.On}})
			if err != nil {
				return nil, err
			}
			st, err := s.d.Agent.TimeState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body HostTime }{Body: HostTime{Settings: hostcfg.ParseTime(st.EasyIMSSources, st.EasyIMSConf, st.UbuntuPools), State: *st, Core: s.hostTimeCore(ctx)}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listTimezones", Method: http.MethodGet, Path: "/system/timezones", Summary: "Timezones the host knows", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []string }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			tz, err := s.d.Agent.Timezones(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body []string }{Body: tz}, nil
		})

	type hostIn struct {
		Body struct {
			Hostname string `json:"hostname,omitempty" required:"false"`
			Timezone string `json:"timezone,omitempty" required:"false"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "putHostSettings", Method: http.MethodPut, Path: "/system/host", Summary: "Change the hostname and/or timezone", Tags: tags},
		func(ctx context.Context, in *hostIn) (*struct{ Body HostTime }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if in.Body.Hostname == "" && in.Body.Timezone == "" {
				return nil, huma.Error422UnprocessableEntity("nothing to change")
			}
			st, err := s.d.Agent.HostSettings(ctx, agentapi.HostSettingsRequest{Hostname: in.Body.Hostname, Timezone: in.Body.Timezone})
			details := map[string]any{"hostname": in.Body.Hostname, "timezone": in.Body.Timezone}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "host.settings", TargetType: "host", Result: audit.ResultFailure, Error: err.Error(), Details: details})
				if agentapi.IsCode(err, "invalid") {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				return nil, err
			}
			s.auditWrite(ctx, audit.Entry{Action: "host.settings", TargetType: "host", Result: audit.ResultSuccess, Details: details})
			return &struct{ Body HostTime }{Body: HostTime{Settings: hostcfg.ParseTime(st.EasyIMSSources, st.EasyIMSConf, st.UbuntuPools), State: *st, Core: s.hostTimeCore(ctx)}}, nil
		})

	tlsState := func(ctx context.Context) (*TLSState, error) {
		if s.d.TLS == nil {
			return nil, huma.Error409Conflict("the UI is served without TLS (http.insecure)")
		}
		ci, err := s.d.TLS.Info()
		if err != nil {
			return nil, err
		}
		_, ca, err := s.d.TLS.CA()
		if err != nil {
			return nil, err
		}
		out := &TLSState{Certificate: ci, CA: ca, SuggestedNames: []string{}, SuggestedIPs: []string{}}
		if st, err := s.d.TLS.Staged(); err == nil {
			out.Staged = st
		}
		if h, err := s.d.Agent.Host(ctx); err == nil {
			out.SuggestedNames = append(out.SuggestedNames, h.Hostname)
			for _, ifc := range h.Interfaces {
				for _, a := range ifc.Addresses {
					ip, _, err := net.ParseCIDR(a)
					if err == nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
						out.SuggestedIPs = append(out.SuggestedIPs, ip.String())
					}
				}
			}
		}
		return out, nil
	}
	huma.Register(s.api, huma.Operation{OperationID: "getTLS", Method: http.MethodGet, Path: "/system/tls", Summary: "The UI's TLS certificate and the appliance CA", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body TLSState }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			st, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TLSState }{Body: *st}, nil
		})

	type issueIn struct {
		Body struct {
			DNSNames []string `json:"dns_names"`
			IPs      []string `json:"ips"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "issueTLS", Method: http.MethodPost, Path: "/system/tls/issue",
		Summary: "Replace the UI certificate with one from the appliance CA (served immediately, no restart)", Tags: tags},
		func(ctx context.Context, in *issueIn) (*struct{ Body TLSState }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			var names []string
			for _, n := range in.Body.DNSNames {
				if n = strings.TrimSpace(n); n != "" {
					if !validDNSName(n) {
						return nil, huma.Error422UnprocessableEntity(n + " is not a valid DNS name")
					}
					names = append(names, n)
				}
			}
			var ips []net.IP
			for _, x := range in.Body.IPs {
				if x = strings.TrimSpace(x); x != "" {
					ip := net.ParseIP(x)
					if ip == nil {
						return nil, huma.Error422UnprocessableEntity(x + " is not an IP address")
					}
					ips = append(ips, ip)
				}
			}
			ci, err := s.d.TLS.Issue(names, ips)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "tls.issue", TargetType: "certificate", Result: audit.ResultFailure, Error: err.Error()})
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "tls.issue", TargetType: "certificate", TargetID: ci.Fingerprint, Result: audit.ResultSuccess,
				Details: map[string]any{"dns_names": ci.DNSNames, "ips": ci.IPs, "not_after": ci.NotAfter}})
			st, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TLSState }{Body: *st}, nil
		})

	type uploadIn struct {
		Body struct {
			Certificate string `json:"certificate" doc:"PEM: the server certificate, then any intermediates"`
			Key         string `json:"key" doc:"PEM private key; stored on the host only, never returned"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "uploadTLS", Method: http.MethodPut, Path: "/system/tls",
		Summary: "Install your own certificate and key (checked, then served immediately)", Tags: tags},
		func(ctx context.Context, in *uploadIn) (*struct{ Body TLSState }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			ci, err := s.d.TLS.Upload([]byte(in.Body.Certificate), []byte(in.Body.Key))
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "tls.upload", TargetType: "certificate", Result: audit.ResultFailure, Error: err.Error()})
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "tls.upload", TargetType: "certificate", TargetID: ci.Fingerprint, Result: audit.ResultSuccess,
				Details: map[string]any{"subject": ci.Subject, "issuer": ci.Issuer, "not_after": ci.NotAfter}})
			st, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TLSState }{Body: *st}, nil
		})

	type stageIn struct {
		Body struct {
			Source      string   `json:"source" enum:"issue,upload" doc:"issue: a new key and a certificate from the appliance CA; upload: your own certificate and key"`
			DNSNames    []string `json:"dns_names,omitempty" required:"false" doc:"For issue: the names (empty: those of the served certificate)"`
			IPs         []string `json:"ips,omitempty" required:"false" doc:"For issue: the addresses (empty: those of the served certificate)"`
			Certificate string   `json:"certificate,omitempty" required:"false" doc:"For upload: PEM, the server certificate, then any intermediates"`
			Key         string   `json:"key,omitempty" required:"false" doc:"For upload: PEM private key; stored on the host only, never returned"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "stageTLS", Method: http.MethodPost, Path: "/system/tls/stage", DefaultStatus: http.StatusCreated,
		Summary: "Make the next certificate and key ahead of use (not served until activated)",
		Description: "A deliberate key change is made in two steps so nobody that pins this node loses it: stage makes the next key and certificate and answers " +
			"{next_spki, next_fingerprint} over the old, trusted connection; GET /owner/nodes shows next_spki, the owner records it and acknowledges it " +
			"(POST /owner/pins/ack); POST /system/tls/activate then serves it. The automatic renewal never changes the key.", Tags: tags},
		func(ctx context.Context, in *stageIn) (*struct{ Body TLSState }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			var st *tlsutil.Staged
			var err error
			switch in.Body.Source {
			case "upload":
				st, err = s.d.TLS.StageUpload([]byte(in.Body.Certificate), []byte(in.Body.Key))
			default:
				var names []string
				for _, n := range in.Body.DNSNames {
					if n = strings.TrimSpace(n); n != "" {
						if !validDNSName(n) {
							return nil, huma.Error422UnprocessableEntity(n + " is not a valid DNS name")
						}
						names = append(names, n)
					}
				}
				var ips []net.IP
				for _, x := range in.Body.IPs {
					if x = strings.TrimSpace(x); x != "" {
						ip := net.ParseIP(x)
						if ip == nil {
							return nil, huma.Error422UnprocessableEntity(x + " is not an IP address")
						}
						ips = append(ips, ip)
					}
				}
				st, err = s.d.TLS.StageIssue(names, ips)
			}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "tls.stage", TargetType: "certificate", Result: audit.ResultFailure, Error: err.Error()})
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "tls.stage", TargetType: "certificate", TargetID: st.Fingerprint, Result: audit.ResultSuccess,
				Details: map[string]any{"source": st.Source, "next_spki": st.SPKI, "key_changed": st.KeyChanged}})
			out, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TLSState }{Body: *out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "discardStagedTLS", Method: http.MethodDelete, Path: "/system/tls/stage",
		Summary: "Drop the staged certificate", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body TLSState }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			if err := s.d.TLS.Discard(); err != nil {
				return nil, err
			}
			s.auditWrite(ctx, audit.Entry{Action: "tls.stage_discard", TargetType: "certificate", Result: audit.ResultSuccess})
			out, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TLSState }{Body: *out}, nil
		})

	type activateIn struct {
		Body struct {
			SPKI  string `json:"spki" doc:"The staged key's SPKI (next_spki): a guard against activating another stage than the one the owner acknowledged"`
			Force bool   `json:"force,omitempty" required:"false" doc:"Switch although the owner has not acknowledged the staged key: it stops trusting this node until it pins it again"`
		}
	}
	type activateOut struct {
		TLSState
		Warnings []string `json:"warnings" doc:"Who was left without the new pin (a forced switch)"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "activateTLS", Method: http.MethodPost, Path: "/system/tls/activate",
		Summary: "Serve the staged certificate (after the owner acknowledged its key, or with force)",
		Description: "Refused with 409 tls.not_acknowledged while the owner has not acknowledged the staged key (POST /owner/pins/ack), unless force is set; " +
			"a forced switch answers a warning. Served immediately, no restart. Pinners accept the old or the new key until they have seen the new one; " +
			"after that the old key is refused.", Tags: tags},
		func(ctx context.Context, in *activateIn) (*struct{ Body activateOut }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			ci, missing, err := s.d.TLS.Activate(in.Body.SPKI, in.Body.Force, s.pinnersRequired(ctx))
			var na *tlsutil.NotAckedError
			switch {
			case errors.As(err, &na):
				return nil, problem(http.StatusConflict, "tls.not_acknowledged", err.Error())
			case errors.Is(err, tlsutil.ErrNotStaged):
				return nil, problem(http.StatusConflict, "tls.not_staged", err.Error())
			case errors.Is(err, tlsutil.ErrStageMismatch):
				return nil, huma.Error422UnprocessableEntity(err.Error())
			case err != nil:
				s.auditWrite(ctx, audit.Entry{Action: "tls.activate", TargetType: "certificate", Result: audit.ResultFailure, Error: err.Error()})
				return nil, err
			}
			warn := []string{}
			for _, m := range missing {
				warn = append(warn, m+" has not acknowledged the new key and stops trusting this node until it pins it again")
			}
			s.auditWrite(ctx, audit.Entry{Action: "tls.activate", TargetType: "certificate", TargetID: ci.Fingerprint, Result: audit.ResultSuccess,
				Details: map[string]any{"spki": ci.SPKI, "forced": in.Body.Force, "unacknowledged": missing}})
			out, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body activateOut }{Body: activateOut{TLSState: *out, Warnings: warn}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "downloadCA", Method: http.MethodGet, Path: "/system/tls/ca.pem",
		Summary: "The appliance CA certificate, to install as trusted in browsers", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			pemBytes, _, err := s.d.TLS.CA()
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				hc.SetHeader("Content-Type", "application/x-pem-file")
				hc.SetHeader("Content-Disposition", `attachment; filename="easyims-ca.pem"`)
				_, _ = hc.BodyWriter().Write(pemBytes)
			}}, nil
		})
}

func validDNSName(n string) bool {
	if len(n) > 253 {
		return false
	}
	n = strings.TrimPrefix(n, "*.")
	for _, l := range strings.Split(n, ".") {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return false
		}
		for _, c := range l {
			if !(c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				return false
			}
		}
	}
	return true
}

// chronyComponent is the configuration component of the time settings.
const chronyComponent = "chrony"

// chronyTimeFiles are the chrony files the time settings change: EasyIMS's
// two, and Ubuntu's pool file, which "Use Ubuntu's NTS pools" parks and
// brings back.
var chronyTimeFiles = []string{
	"/etc/chrony/sources.d/easyims.sources",
	"/etc/chrony/conf.d/easyims.conf",
	"/etc/chrony/sources.d/ubuntu-ntp-pools.sources",
}

// recordChrony records the time settings' chrony files in the configuration
// history: before a change, what is live (if the history lacks it); after
// it, the change as one version of the component, a parked pool file as
// removed. A failure is logged, not returned: the time settings were
// applied either way.
func (s *Server) recordChrony(ctx context.Context, source string, actor audit.Actor, reason string) {
	if s.d.Config2 == nil {
		return
	}
	st, err := s.d.Agent.StatFiles(ctx, chronyTimeFiles)
	if err != nil {
		s.d.Log.Warn("time settings: history", "err", err)
		return
	}
	var files []configengine.RecordedFile
	for _, f := range st {
		if !f.Exists {
			if source != configengine.SourceExternal {
				files = append(files, configengine.RecordedFile{Path: f.Path, Deleted: true})
			}
			continue
		}
		live, err := s.d.Agent.ReadFile(ctx, f.Path)
		if err != nil {
			s.d.Log.Warn("time settings: history", "path", f.Path, "err", err)
			return
		}
		masked, _ := configengine.Mask(chronyComponent, f.Path, live.Content)
		files = append(files, configengine.RecordedFile{Path: f.Path, Content: masked, RawSHA: live.SHA256})
	}
	if source == configengine.SourceExternal {
		for _, f := range files {
			if err := s.d.Config2.RecordWrite(ctx, chronyComponent, f.Path, f.Content, f.RawSHA, source, "", 0, reason); err != nil {
				s.d.Log.Warn("time settings: history", "path", f.Path, "err", err)
			}
		}
		return
	}
	if err := s.d.Config2.RecordChange(ctx, chronyComponent, files, actor.Name, actor.ID, reason); err != nil {
		s.d.Log.Warn("time settings: history", "err", err)
	}
}

// pinnersRequired are the pinners whose acknowledgement a key change waits
// for: the owner, when the node has one.
func (s *Server) pinnersRequired(ctx context.Context) []string {
	if s.d.Owner == nil {
		return nil
	}
	if rec, err := s.d.Owner.Current(ctx); err == nil && rec != nil {
		return []string{"owner"}
	}
	return nil
}
