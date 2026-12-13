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
	"github.com/paulmataruso/easyims/internal/chargingrec"
	"github.com/paulmataruso/easyims/internal/settingsver"
)

// Charging records (ADR-0031, amendment "Charging records"): the calls and
// SMS the IMS charged or tried to charge, for the Charging page's list.
// They name subscribers and whom they called, like the SIP trace: reading
// them needs logs.read, their retention system.write.

// ChargingRecordFilter is the list's and the export's filter.
type ChargingRecordFilter struct {
	Subscriber string `query:"subscriber" maxLength:"64" doc:"Part of the subscriber's or the other party's identity (number, IMSI, URI)"`
	From       string `query:"from" doc:"Started at or after (RFC 3339, or YYYY-MM-DD for midnight UTC)"`
	To         string `query:"to" doc:"Started before (RFC 3339, or YYYY-MM-DD for midnight UTC)"`
	Mode       string `query:"mode" enum:"ocs,chf," doc:"Charging mode"`
	Result     string `query:"result" enum:"charged,unanswered,out_of_credit,refused,uncharged,rejected,not_applicable,lost_midcall,unreachable,expired,released," doc:"How the charging ended"`
	Kind       string `query:"kind" enum:"call,sms," doc:"Calls or SMS"`
}

func (f ChargingRecordFilter) filter() (chargingrec.Filter, error) {
	from, err := chargingrec.ParseTime(f.From)
	if err != nil {
		return chargingrec.Filter{}, err
	}
	to, err := chargingrec.ParseTime(f.To)
	if err != nil {
		return chargingrec.Filter{}, err
	}
	return chargingrec.Filter{Subscriber: f.Subscriber, From: from, To: to, Mode: f.Mode, Result: f.Result, Kind: f.Kind}, nil
}

// ChargingRecordPage is a page of records with the collector's state.
type ChargingRecordPage struct {
	chargingrec.ChargingRecordList
	Collector chargingrec.ChargingRecordCollector `json:"collector"`
	Settings  chargingrec.ChargingRecordSettings  `json:"settings"`
}

func (s *Server) chargingRecordsErr(err error) error {
	var ie chargingrec.InputError
	if errors.As(err, &ie) {
		return huma.Error422UnprocessableEntity(ie.Msg)
	}
	return s.internal(err)
}

func (s *Server) registerChargingRecords() {
	svc := func() *chargingrec.Service { return s.d.ChargingRecords }
	tags := []string{"charging"}

	type listInput struct {
		ChargingRecordFilter
		Offset int `query:"offset" minimum:"0" maximum:"10000000" default:"0"`
		Limit  int `query:"limit" minimum:"1" maximum:"500" default:"50"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listChargingRecords", Method: http.MethodGet, Path: "/charging/records",
		Summary: "Charged calls and SMS, newest first, filtered, a page at a time", Tags: tags},
		func(ctx context.Context, in *listInput) (*struct{ Body ChargingRecordPage }, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, s.chargingRecordsErr(err)
			}
			p, err := svc().List(ctx, f, in.Offset, in.Limit)
			if err != nil {
				return nil, s.chargingRecordsErr(err)
			}
			st, err := svc().Settings(ctx)
			if err != nil {
				return nil, s.chargingRecordsErr(err)
			}
			return &struct{ Body ChargingRecordPage }{Body: ChargingRecordPage{ChargingRecordList: *p, Collector: svc().Status(), Settings: st}}, nil
		})

	type exportInput struct {
		ChargingRecordFilter
		Limit int `query:"limit" minimum:"1" maximum:"1000000" default:"100000" doc:"Most records, newest first"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "exportChargingRecords", Method: http.MethodGet, Path: "/charging/records/export",
		Summary: "Download the records matching a filter as CSV", Tags: tags},
		func(ctx context.Context, in *exportInput) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, s.chargingRecordsErr(err)
			}
			name := fmt.Sprintf("easyims-charging-records-%s.csv", time.Now().UTC().Format("20060102T150405Z"))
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
				e := audit.Entry{Actor: actor, Action: "charging.records.export", TargetType: "charging",
					Details: map[string]any{"subscriber": in.Subscriber, "from": in.From, "to": in.To, "mode": in.Mode,
						"result": in.Result, "kind": in.Kind, "records": n}, Result: audit.ResultSuccess}
				if err != nil {
					e.Result, e.Error = audit.ResultFailure, err.Error()
				}
				s.auditWrite(context.WithoutCancel(hc.Context()), e)
			}}, nil
		})

	type settingsOut struct {
		Body chargingrec.ChargingRecordSettings
	}
	huma.Register(s.api, huma.Operation{OperationID: "putChargingRecordSettings", Method: http.MethodPut, Path: "/charging/records/settings",
		Summary: "Set how long charging records are kept", Tags: tags},
		func(ctx context.Context, in *struct {
			Body chargingrec.ChargingRecordSettings
		}) (*settingsOut, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			before, err := svc().Settings(ctx)
			if err != nil {
				return nil, s.chargingRecordsErr(err)
			}
			if err := svc().SaveSettings(ctx, in.Body); err != nil {
				return nil, s.chargingRecordsErr(err)
			}
			s.recordSetting(ctx, histChargeRecs, before, in.Body, settingsver.SourceSave, actorOf(ctx), "")
			s.auditWrite(ctx, audit.Entry{Action: "charging.records.settings", TargetType: "charging", Result: audit.ResultSuccess,
				Details: map[string]any{"retention_days": in.Body.RetentionDays, "max_records": in.Body.MaxRecords}})
			return &settingsOut{Body: in.Body}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "collectChargingRecords", Method: http.MethodPost, Path: "/charging/records/collect",
		Summary: "Collect the records the S-CSCF, the SMSC and the gateway have written since the last collection, now",
		Tags:    tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			svc().Collect(ctx)
			return nil, nil
		})
}
