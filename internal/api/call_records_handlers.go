package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/callrecords"
	"github.com/paulmataruso/easyims/internal/settingsver"
)

// Call records and usage reports (ADR-0036). They name callers and the
// numbers they called: reading needs cdr.read, a CSV download cdr.export
// (audited), the retention system.write.

// CallRecordFilter is the list's and the export's filter.
type CallRecordFilter struct {
	Number    string `query:"number" maxLength:"64" doc:"Part of the calling, called or forwarded-to number"`
	From      string `query:"from" doc:"Started at or after (RFC 3339, or YYYY-MM-DD for midnight UTC)"`
	To        string `query:"to" doc:"Started before (RFC 3339, or YYYY-MM-DD for midnight UTC)"`
	Result    string `query:"result" enum:"answered,busy,no_answer,cancelled,declined,unreachable,failed," doc:"How the call ended"`
	Direction string `query:"direction" enum:"onnet,pstn_out,pstn_in,pbx_out,pbx_in,service," doc:"Between subscribers, to or from the PSTN, a PBX, or a gateway service code"`
	Access    string `query:"access" enum:"lte,nr,wifi," doc:"Either side's access"`
	Carrier   string `query:"carrier" maxLength:"64" doc:"The PSTN carrier"`
}

func (f CallRecordFilter) filter() (callrecords.Filter, error) {
	from, err := callrecords.ParseTime(f.From)
	if err != nil {
		return callrecords.Filter{}, err
	}
	to, err := callrecords.ParseTime(f.To)
	if err != nil {
		return callrecords.Filter{}, err
	}
	return callrecords.Filter{Number: f.Number, From: from, To: to, Result: f.Result, Direction: f.Direction, Access: f.Access, Carrier: f.Carrier}, nil
}

// CallRecordPage is a page of records with the correlator's state.
type CallRecordPage struct {
	callrecords.CallRecordList
	Collector callrecords.CollectorStatus    `json:"collector"`
	Settings  callrecords.CallRecordSettings `json:"settings"`
	// Devices are the devices behind the numbers on this page only, so the
	// page shows device labels without subscribers.read.
	Devices []RecordDevice `json:"devices" doc:"The last device seen behind each number named by the records of this page, not the whole device list"`
}

func (s *Server) callRecordsErr(err error) error {
	var ie callrecords.InputError
	if errors.As(err, &ie) {
		return huma.Error422UnprocessableEntity(ie.Msg)
	}
	if errors.Is(err, callrecords.ErrNotFound) {
		return huma.Error404NotFound("no such call record")
	}
	return s.internal(err)
}

func (s *Server) registerCallRecords() {
	svc := func() *callrecords.Service { return s.d.CallRecords }
	tags := []string{"call-records"}

	type listInput struct {
		CallRecordFilter
		Offset int `query:"offset" minimum:"0" maximum:"10000000" default:"0"`
		Limit  int `query:"limit" minimum:"1" maximum:"500" default:"50"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listCallRecords", Method: http.MethodGet, Path: "/call-records",
		Summary: "Calls, newest first, filtered, a page at a time", Tags: tags},
		func(ctx context.Context, in *listInput) (*struct{ Body CallRecordPage }, error) {
			if _, err := require(ctx, auth.PermCDRRead); err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, s.callRecordsErr(err)
			}
			p, err := svc().List(ctx, f, in.Offset, in.Limit)
			if err != nil {
				return nil, s.callRecordsErr(err)
			}
			st, err := svc().Settings(ctx)
			if err != nil {
				return nil, s.callRecordsErr(err)
			}
			devs := []RecordDevice{}
			if len(p.Records) > 0 {
				if all, err := s.deviceList(ctx); err == nil {
					devs = devicesForRecords(all, p.Records, s.imsiOfNumber(ctx))
				}
			}
			return &struct{ Body CallRecordPage }{Body: CallRecordPage{CallRecordList: *p, Collector: svc().Status(), Settings: st, Devices: devs}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getCallAccessUsage", Method: http.MethodGet, Path: "/call-records-access-usage",
		Summary: "Calls of the last 24 hours, in all and by the access (LTE, 5G NR, Wi-Fi) of either side", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body callrecords.AccessUsage }, error) {
			if _, err := require(ctx, auth.PermCDRRead); err != nil {
				return nil, err
			}
			u, err := svc().AccessUsageSince(ctx, time.Now().Add(-24*time.Hour))
			if err != nil {
				return nil, s.callRecordsErr(err)
			}
			return &struct{ Body callrecords.AccessUsage }{Body: *u}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getCallRecord", Method: http.MethodGet, Path: "/call-records/{id}",
		Summary: "One call record", Tags: tags},
		func(ctx context.Context, in *struct {
			ID uint64 `path:"id"`
		}) (*struct{ Body callrecords.CallRecord }, error) {
			if _, err := require(ctx, auth.PermCDRRead); err != nil {
				return nil, err
			}
			r, err := svc().Get(ctx, in.ID)
			if err != nil {
				return nil, s.callRecordsErr(err)
			}
			return &struct{ Body callrecords.CallRecord }{Body: *r}, nil
		})

	type exportInput struct {
		CallRecordFilter
		Limit int `query:"limit" minimum:"1" maximum:"1000000" default:"100000" doc:"Most records, newest first"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "exportCallRecords", Method: http.MethodGet, Path: "/call-records-export",
		Summary: "Download the records matching a filter as CSV", Tags: tags},
		func(ctx context.Context, in *exportInput) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermCDRExport); err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, s.callRecordsErr(err)
			}
			name := fmt.Sprintf("easyims-call-records-%s.csv", time.Now().UTC().Format("20060102T150405Z"))
			actor := actorOf(ctx)
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				hc.SetHeader("Content-Type", "text/csv; charset=utf-8")
				hc.SetHeader("Content-Disposition", `attachment; filename="`+name+`"`)
				hc.SetHeader("Cache-Control", "no-store")
				w := hc.BodyWriter()
				n, err := svc().ExportCSV(hc.Context(), f, in.Limit, w)
				if err != nil {
					_, _ = fmt.Fprintf(w, "# export incomplete: %s\n", err)
				}
				e := audit.Entry{Actor: actor, Action: "call.records.export", TargetType: "call-records",
					Details: map[string]any{"number": in.Number, "from": in.From, "to": in.To, "result": in.Result,
						"direction": in.Direction, "access": in.Access, "carrier": in.Carrier, "records": n}, Result: audit.ResultSuccess}
				if err != nil {
					e.Result, e.Error = audit.ResultFailure, err.Error()
				}
				s.auditWrite(context.WithoutCancel(hc.Context()), e)
			}}, nil
		})

	type usageInput struct {
		From string `query:"from" doc:"Started at or after (RFC 3339, or YYYY-MM-DD for midnight UTC); default 30 days ago"`
		To   string `query:"to" doc:"Started before; default tomorrow midnight UTC"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "callUsageReport", Method: http.MethodGet, Path: "/call-usage",
		Summary: "Usage report: totals, per day, per subscriber, top callers and PSTN minutes per carrier", Tags: tags},
		func(ctx context.Context, in *usageInput) (*struct{ Body callrecords.CallUsage }, error) {
			if _, err := require(ctx, auth.PermCDRRead); err != nil {
				return nil, err
			}
			from, err := callrecords.ParseTime(in.From)
			if err != nil {
				return nil, s.callRecordsErr(err)
			}
			to, err := callrecords.ParseTime(in.To)
			if err != nil {
				return nil, s.callRecordsErr(err)
			}
			now := time.Now().UTC()
			if to.IsZero() {
				to = now.Truncate(24*time.Hour).AddDate(0, 0, 1)
			}
			if from.IsZero() {
				from = to.AddDate(0, 0, -30)
			}
			if !from.Before(to) {
				return nil, huma.Error422UnprocessableEntity("from must be before to")
			}
			u, err := svc().Usage(ctx, from, to)
			if err != nil {
				return nil, s.callRecordsErr(err)
			}
			return &struct{ Body callrecords.CallUsage }{Body: *u}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putCallRecordSettings", Method: http.MethodPut, Path: "/call-records-settings",
		Summary: "Set how long call records are kept", Tags: tags},
		func(ctx context.Context, in *struct {
			Body callrecords.CallRecordSettings
		}) (*struct {
			Body callrecords.CallRecordSettings
		}, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			before, err := svc().Settings(ctx)
			if err != nil {
				return nil, s.callRecordsErr(err)
			}
			if err := svc().SaveSettings(ctx, in.Body); err != nil {
				return nil, s.callRecordsErr(err)
			}
			s.recordSetting(ctx, histCallRecs, before, in.Body, settingsver.SourceSave, actorOf(ctx), "")
			s.auditWrite(ctx, audit.Entry{Action: "call.records.settings", TargetType: "call-records", Result: audit.ResultSuccess,
				Details: map[string]any{"retention_days": in.Body.RetentionDays}})
			return &struct {
				Body callrecords.CallRecordSettings
			}{Body: in.Body}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "collectCallRecords", Method: http.MethodPost, Path: "/call-records-collect",
		Summary: "Read the S-CSCF's accounting and the gateway's CDR now", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			if _, err := require(ctx, auth.PermCDRRead); err != nil {
				return nil, err
			}
			svc().Collect(ctx)
			return nil, nil
		})
}

// imsiOfNumber looks a record number up among the subscribers (read-only)
// and gives its IMSI; each number is looked up once per page.
func (s *Server) imsiOfNumber(ctx context.Context) func(string) string {
	if s.d.Subscribers == nil {
		return nil
	}
	seen := map[string]string{}
	return func(n string) string {
		if v, ok := seen[n]; ok {
			return v
		}
		imsi := ""
		if sub, err := s.d.Subscribers.Find(ctx, n); err == nil {
			imsi = sub.IMSI
		}
		seen[n] = imsi
		return imsi
	}
}
