package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/open5gs"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// Open5GSConnection is the saved MongoDB connection, password hidden.
type Open5GSConnection struct {
	Saved bool   `json:"saved"`
	URI   string `json:"uri,omitempty"`
}

func (s *Server) open5gsURI(ctx context.Context, given string, save bool) (string, error) {
	if given != "" {
		if save {
			if _, err := s.d.Secrets.Put(ctx, open5gs.SecretURI, given, "Open5GS MongoDB (subscriber import)"); err != nil {
				return "", err
			}
		}
		return given, nil
	}
	uri, err := s.d.Secrets.Get(ctx, open5gs.SecretURI)
	if errors.Is(err, secretstore.ErrNotFound) {
		return "", huma.Error422UnprocessableEntity("enter the Open5GS MongoDB URI")
	}
	return uri, err
}

func importErr(err error) error {
	if errors.Is(err, open5gs.ErrURI) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	var he huma.StatusError
	if errors.As(err, &he) {
		return err
	}
	return huma.Error502BadGateway(err.Error())
}

func (s *Server) registerOpen5GS() {
	tags := []string{"open5gs"}

	huma.Register(s.api, huma.Operation{OperationID: "getOpen5GSConnection", Method: http.MethodGet, Path: "/open5gs/connection", Summary: "The saved Open5GS MongoDB connection", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body Open5GSConnection }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			out := Open5GSConnection{}
			if uri, err := s.d.Secrets.Get(ctx, open5gs.SecretURI); err == nil {
				out.Saved, out.URI = true, open5gs.RedactURI(uri)
			}
			return &struct{ Body Open5GSConnection }{Body: out}, nil
		})

	type scanInput struct {
		Body struct {
			URI  string `json:"uri,omitempty" maxLength:"1024" doc:"mongodb://user:password@host:27017/open5gs; empty to use the saved one"`
			Save bool   `json:"save,omitempty" doc:"Remember the URI (stored encrypted)"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "scanOpen5GS", Method: http.MethodPost, Path: "/open5gs/scan",
		Summary: "Read the subscribers in Open5GS (read-only) and compare them with the HSS", Tags: tags},
		func(ctx context.Context, in *scanInput) (*struct{ Body open5gs.Scan }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			if in.Body.Save {
				if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
					return nil, err
				}
			}
			uri, err := s.open5gsURI(ctx, in.Body.URI, in.Body.Save)
			if err != nil {
				return nil, importErr(err)
			}
			res, err := open5gs.ScanSubscribers(ctx, uri, s.d.Subscribers)
			if err != nil {
				return nil, importErr(err)
			}
			return &struct{ Body open5gs.Scan }{Body: *res}, nil
		})

	type importInput struct {
		Body struct {
			URI   string   `json:"uri,omitempty" maxLength:"1024"`
			IMSIs []string `json:"imsis" minItems:"1" maxItems:"5000"`
		}
	}
	type importOutput struct {
		Body struct {
			Results []open5gs.Result `json:"results"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "importOpen5GS", Method: http.MethodPost, Path: "/open5gs/import",
		Summary: "Create the chosen Open5GS subscribers in the HSS; keys go from Open5GS straight to the HSS", Tags: tags},
		func(ctx context.Context, in *importInput) (*importOutput, error) {
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			uri, err := s.open5gsURI(ctx, in.Body.URI, false)
			if err != nil {
				return nil, importErr(err)
			}
			res, err := open5gs.Import(ctx, uri, in.Body.IMSIs, s.d.Subscribers)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "subscriber.import", TargetType: "open5gs", TargetID: open5gs.RedactURI(uri), Result: audit.ResultFailure, Error: err.Error()})
				return nil, importErr(err)
			}
			counts := map[string]int{}
			var created []string
			for _, r := range res {
				counts[r.Status]++
				if r.Status == "created" {
					created = append(created, r.IMSI)
				}
			}
			s.auditWrite(ctx, audit.Entry{Action: "subscriber.import", TargetType: "open5gs", TargetID: open5gs.RedactURI(uri),
				Details: map[string]any{"created": counts["created"], "skipped": counts["skipped"], "failed": counts["failed"], "imsis": created}})
			out := &importOutput{}
			out.Body.Results = res
			return out, nil
		})
}
