package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// SecretRotation is the outcome of a rotation: a deployment job, or a
// change applied at once (SMPP).
type SecretRotation struct {
	JobID   uint64 `json:"job_id,omitempty" required:"false"`
	Message string `json:"message"`
}

// HistoryScrubState is the last history scrub and the current rules.
type HistoryScrubState struct {
	RulesVersion int                       `json:"rules_version"`
	Last         *configengine.ScrubReport `json:"last,omitempty" required:"false"`
}

// newSMPPPassword is a new password for EasyIMS's SMPP account: SMPP 3.4
// allows 8 characters; VectorCore takes any length, and the account only
// works from 127.0.0.1.
func newSMPPPassword() (string, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return strings.NewReplacer("+", "x", "/", "y", "=", "").Replace(base64.StdEncoding.EncodeToString(b)), nil
}

func (s *Server) registerSecrets() {
	tags := []string{"system"}

	huma.Register(s.api, huma.Operation{OperationID: "listRotatableSecrets", Method: http.MethodGet, Path: "/secrets/rotatable",
		Summary: "Secrets EasyIMS generates for the deployed site, with the files, services and database accounts rotating each one touches", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []ims.RotatableSecret }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			list, err := s.d.IMS.RotatableSecrets(ctx)
			if err != nil {
				return nil, s.imsErr(err)
			}
			if _, _, err := s.smsClient(ctx); err == nil {
				list = append(list, ims.RotatableSecret{Name: smsSecret, Kind: "smpp", Title: "SMSC test-message SMPP password",
					Description: "EasyIMS's SMPP account on the built-in SMSC (SMS → Test message).",
					Copies:      []string{}, Files: []string{}, Units: []string{},
					Impact: []string{"Nothing restarts: the SMSC takes the new password over its API at once."}})
			}
			return &struct{ Body []ims.RotatableSecret }{Body: list}, nil
		})

	type rotateInput struct {
		Name string `path:"name" pattern:"^[A-Za-z0-9_.\\-]+$" maxLength:"128"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "rotateSecret", Method: http.MethodPost, Path: "/secrets/{name}/rotate",
		Summary: "Give a generated secret a new random value: the site in force is deployed again, which sets it on database accounts, rewrites the files that hold it and restarts only the services whose files changed",
		Tags:    tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *rotateInput) (*struct{ Body SecretRotation }, error) {
			p, err := require(ctx, auth.PermConfigAdvanced)
			if err != nil {
				return nil, err
			}
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			fail := func(err error) {
				s.auditWrite(ctx, audit.Entry{Action: "secret.rotate", TargetType: "secret", TargetID: in.Name, Result: audit.ResultFailure, Error: err.Error()})
			}
			if in.Name == smsSecret {
				if err := s.rotateSMPP(ctx); err != nil {
					fail(err)
					return nil, err
				}
				s.auditWrite(ctx, audit.Entry{Action: "secret.rotate", TargetType: "secret", TargetID: in.Name, Result: audit.ResultSuccess,
					Details: map[string]any{"kind": "smpp"}})
				return &struct{ Body SecretRotation }{Body: SecretRotation{Message: "New SMPP password set on the SMSC"}}, nil
			}
			id, err := s.d.IMS.RotateSecret(ctx, in.Name, p.UserID, p.Username, clientIP(ctx))
			if err != nil {
				fail(err)
				if errors.Is(err, ims.ErrNotRotatable) {
					return nil, huma.Error422UnprocessableEntity(in.Name + ": " + err.Error() + "; change it with Change instead")
				}
				return nil, s.imsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "secret.rotate", TargetType: "secret", TargetID: in.Name, Result: audit.ResultSuccess,
				Details: map[string]any{"kind": "deploy", "job_id": id}})
			return &struct{ Body SecretRotation }{Body: SecretRotation{JobID: id, Message: "Deploying with a new value"}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getHistoryScrub", Method: http.MethodGet, Path: "/secrets/history-scrub",
		Summary: "The last re-masking of secret values stored in the configuration history and job logs (counts only)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HistoryScrubState }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			last, err := s.d.Config2.ScrubStatus(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body HistoryScrubState }{Body: HistoryScrubState{RulesVersion: configengine.MaskRulesVersion, Last: last}}, nil
		})

	type scrubInput struct {
		Body struct {
			DryRun bool `json:"dry_run,omitempty" required:"false" doc:"Count only; change nothing"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "runHistoryScrub", Method: http.MethodPost, Path: "/secrets/history-scrub",
		Summary: "Re-mask secret values stored in the configuration history, deployed versions, drafts and job logs with the current rules (runs by itself at startup when the rules change)",
		Tags:    tags},
		func(ctx context.Context, in *scrubInput) (*struct{ Body configengine.ScrubReport }, error) {
			if _, err := require(ctx, auth.PermConfigAdvanced); err != nil {
				return nil, err
			}
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
			defer cancel()
			rep, err := s.d.Config2.ScrubHistory(sctx, in.Body.DryRun, "manual", actorOf(ctx))
			if err != nil {
				return nil, s.internal(fmt.Errorf("history scrub: %w", err))
			}
			return &struct{ Body configengine.ScrubReport }{Body: *rep}, nil
		})
}

// rotateSMPP gives EasyIMS's SMPP account a new password and sets it on
// the SMSC; on failure the previous password is put back.
func (s *Server) rotateSMPP(ctx context.Context) error {
	c, _, err := s.smsClient(ctx)
	if err != nil {
		return err
	}
	old, err := s.smsPassword(ctx)
	if err != nil {
		return s.internal(err)
	}
	pw, err := newSMPPPassword()
	if err != nil {
		return s.internal(err)
	}
	if _, err := s.d.Secrets.Put(ctx, smsSecret, pw, "EasyIMS's SMPP password on the built-in SMSC (test messages; rotated)"); err != nil {
		return s.internal(err)
	}
	if err := c.EnsureAccount(ctx, smsSystemID, pw); err != nil {
		if _, perr := s.d.Secrets.Put(ctx, smsSecret, old, "EasyIMS's SMPP password on the built-in SMSC (test messages)"); perr != nil && !errors.Is(perr, secretstore.ErrNotFound) {
			s.d.Log.Error("put back the SMPP password", "err", perr)
		}
		return smsErr(err)
	}
	return nil
}
