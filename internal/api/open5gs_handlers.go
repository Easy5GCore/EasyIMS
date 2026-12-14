package api

import (
	"context"
	"errors"
	"net/http"
	"time"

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

// heldDump is an uploaded mongodump, held in memory (it holds SIM keys).
type heldDump struct {
	dump *open5gs.Dump
	name string
}

// Open5GSDump is an uploaded Open5GS MongoDB dump.
type Open5GSDump struct {
	ID        string          `json:"id"`
	Expires   time.Time       `json:"expires" doc:"It is forgotten then, or after an import"`
	Name      string          `json:"name" doc:"The uploaded file's name"`
	Format    string          `json:"format" doc:"What the file was read as"`
	Size      int64           `json:"size" doc:"Bytes uploaded"`
	Databases []Open5GSDumpDB `json:"databases"`
	Default   string          `json:"default" doc:"The database to read: open5gs when the dump has it"`
}

// Open5GSDumpDB is a database in a dump.
type Open5GSDumpDB struct {
	Name        string `json:"name"`
	Subscribers int    `json:"subscribers"`
}

// maxDump bounds an uploaded dump (read into memory).
const maxDump = 512 << 20

type dumpPath struct {
	ID string `path:"id" pattern:"^[0-9a-f]{32}$"`
}

func importErr(err error) error {
	if errors.Is(err, open5gs.ErrURI) || errors.Is(err, open5gs.ErrDump) {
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

	huma.Register(s.api, huma.Operation{OperationID: "uploadOpen5GSDump", Method: http.MethodPost, Path: "/open5gs/dumps",
		Summary: "Upload an Open5GS MongoDB dump (mongodump --archive, a subscribers.bson, or a tar/zip of a dump directory; gzip or not). It is read in memory and kept there only, for 30 minutes or until an import.",
		Tags:    tags, RequestBody: binaryBody},
		func(ctx context.Context, in *rawUpload) (*struct{ Body Open5GSDump }, error) {
			p, err := require(ctx, auth.PermSubscribersWrite)
			if err != nil {
				return nil, err
			}
			d, err := open5gs.ParseDump(in.body, in.Filename, min(s.uploadLimit(ctx), maxDump))
			if err != nil {
				return nil, importErr(err)
			}
			name := in.Filename
			if name == "" {
				name = "uploaded dump"
			}
			id, exp := s.dumps.put(p.UserID, &heldDump{dump: d, name: name})
			out := Open5GSDump{ID: id, Expires: exp, Name: name, Format: d.Format, Size: d.Size, Default: d.Default(), Databases: []Open5GSDumpDB{}}
			for _, db := range d.Databases() {
				out.Databases = append(out.Databases, Open5GSDumpDB{Name: db, Subscribers: d.Count(db)})
			}
			return &struct{ Body Open5GSDump }{Body: out}, nil
		})

	type dumpScanInput struct {
		ID   string `path:"id" pattern:"^[0-9a-f]{32}$"`
		Body struct {
			Database string `json:"database,omitempty" maxLength:"64" doc:"The database to read (default: the dump's open5gs one)"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "scanOpen5GSDump", Method: http.MethodPost, Path: "/open5gs/dumps/{id}/scan",
		Summary: "Read the subscribers in an uploaded dump and compare them with the HSS (keys stay on the server)", Tags: tags},
		func(ctx context.Context, in *dumpScanInput) (*struct{ Body open5gs.Scan }, error) {
			p, err := require(ctx, auth.PermSubscribersWrite)
			if err != nil {
				return nil, err
			}
			h, ok := s.dumps.get(p.UserID, in.ID)
			if !ok {
				return nil, huma.Error404NotFound("the uploaded dump expired; upload it again")
			}
			db := in.Body.Database
			if db == "" {
				db = h.dump.Default()
			}
			res, err := h.dump.Scan(ctx, db, s.d.Subscribers)
			if err != nil {
				return nil, importErr(err)
			}
			return &struct{ Body open5gs.Scan }{Body: *res}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteOpen5GSDump", Method: http.MethodDelete, Path: "/open5gs/dumps/{id}",
		Summary: "Forget an uploaded dump", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *dumpPath) (*struct{}, error) {
			p, err := require(ctx, auth.PermSubscribersWrite)
			if err != nil {
				return nil, err
			}
			s.dumps.remove(p.UserID, in.ID)
			return nil, nil
		})

	type importInput struct {
		Body struct {
			URI      string   `json:"uri,omitempty" maxLength:"1024"`
			Dump     string   `json:"dump,omitempty" maxLength:"32" doc:"An uploaded dump's id, instead of the MongoDB connection"`
			Database string   `json:"database,omitempty" maxLength:"64" doc:"The dump's database to read (default: its open5gs one)"`
			IMSIs    []string `json:"imsis" minItems:"1" maxItems:"5000"`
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
			p, err := require(ctx, auth.PermSubscribersWrite)
			if err != nil {
				return nil, err
			}
			var res []open5gs.Result
			targetType, target := "open5gs", ""
			if in.Body.Dump != "" {
				h, ok := s.dumps.get(p.UserID, in.Body.Dump)
				if !ok {
					return nil, huma.Error404NotFound("the uploaded dump expired; upload it again")
				}
				db := in.Body.Database
				if db == "" {
					db = h.dump.Default()
				}
				targetType, target = "open5gs-dump", h.name+" ("+db+")"
				res, err = h.dump.Import(ctx, db, in.Body.IMSIs, s.d.Subscribers)
				if err == nil {
					// Imported: the keys don't stay in memory any longer.
					s.dumps.remove(p.UserID, in.Body.Dump)
				}
			} else {
				uri, uerr := s.open5gsURI(ctx, in.Body.URI, false)
				if uerr != nil {
					return nil, importErr(uerr)
				}
				target = open5gs.RedactURI(uri)
				res, err = open5gs.Import(ctx, uri, in.Body.IMSIs, s.d.Subscribers)
			}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "subscriber.import", TargetType: targetType, TargetID: target, Result: audit.ResultFailure, Error: err.Error()})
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
			s.auditWrite(ctx, audit.Entry{Action: "subscriber.import", TargetType: targetType, TargetID: target,
				Details: map[string]any{"created": counts["created"], "skipped": counts["skipped"], "failed": counts["failed"], "imsis": created}})
			out := &importOutput{}
			out.Body.Results = res
			return out, nil
		})
}
