package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/catalog"
	"github.com/paulmataruso/easyims/internal/cfgformat"
	"github.com/paulmataruso/easyims/internal/configengine"
)

func (s *Server) configErr(err error) error {
	switch {
	case errors.Is(err, configengine.ErrUnknownComponent), errors.Is(err, configengine.ErrUnknownFile):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, configengine.ErrNoChanges):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, configengine.ErrConflict):
		return huma.Error409Conflict(err.Error() + "; review the draft again")
	case errors.Is(err, configengine.ErrValidation), errors.Is(err, cfgformat.ErrUnknownSetting), errors.Is(err, configengine.ErrReservedSecret):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, configengine.ErrBadTarget):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, configengine.ErrStalePreview), errors.Is(err, configengine.ErrExternalChanges),
		errors.Is(err, configengine.ErrDraftChoice), errors.Is(err, configengine.ErrBusy):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, configengine.ErrUnresolved):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, configengine.ErrMissingSecrets), errors.Is(err, configengine.ErrNotRestorable), errors.Is(err, configengine.ErrTargetRequired):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return s.agentErr(err)
}

// ComponentInfo is a component with its file list.
type ComponentInfo struct {
	configengine.Component
	Files    []configengine.ManagedFile `json:"files"`
	HasDraft bool                       `json:"has_draft"`
	Busy     bool                       `json:"busy"`
	Error    string                     `json:"error,omitempty"`
}

type componentPath struct {
	Component string `path:"component"`
}

type filePath struct {
	Component  string `path:"component"`
	Path       string `query:"path" required:"true" doc:"Absolute path of the managed file"`
	AllModules bool   `query:"all_modules" doc:"Also list the parameters of Kamailio modules the component doesn't load"`
}

// CatalogDocs is the settings catalog of one project, as seen by a component.
type CatalogDocs struct {
	Project string          `json:"project"`
	Title   string          `json:"title"`
	Version string          `json:"version"`
	Sources []string        `json:"sources"`
	Entries []catalog.Entry `json:"entries"`
}

func (s *Server) registerConfig() {
	tags := []string{"config"}
	eng := s.d.Config2

	huma.Register(s.api, huma.Operation{OperationID: "listComponents", Method: http.MethodGet, Path: "/config/components", Summary: "Managed components", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []ComponentInfo }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			out := []ComponentInfo{}
			for _, c := range eng.Components() {
				ci := ComponentInfo{Component: c, Busy: eng.IsBusy(c.Name), Files: []configengine.ManagedFile{}}
				if fs, err := eng.Files(ctx, c.Name); err != nil {
					ci.Error = err.Error()
				} else {
					ci.Files = fs
					for _, f := range fs {
						if f.InDraft {
							ci.HasDraft = true
						}
					}
				}
				out = append(out, ci)
			}
			return &struct{ Body []ComponentInfo }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getComponent", Method: http.MethodGet, Path: "/config/components/{component}", Summary: "One component with its files", Tags: tags},
		func(ctx context.Context, in *componentPath) (*struct{ Body ComponentInfo }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			c, err := eng.Component(in.Component)
			if err != nil {
				return nil, s.configErr(err)
			}
			fs, err := eng.Files(ctx, c.Name)
			if err != nil {
				return nil, s.configErr(err)
			}
			ci := ComponentInfo{Component: c, Files: fs, Busy: eng.IsBusy(c.Name)}
			for _, f := range fs {
				if f.InDraft {
					ci.HasDraft = true
				}
			}
			return &struct{ Body ComponentInfo }{Body: ci}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getConfigFile", Method: http.MethodGet, Path: "/config/components/{component}/file",
		Summary: "A file's live content, draft and settings (secrets shown as placeholders)", Tags: tags},
		func(ctx context.Context, in *filePath) (*struct{ Body *configengine.FileContent }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			fc, err := eng.FileWith(ctx, in.Component, in.Path, configengine.FileOptions{AllModules: in.AllModules})
			if err != nil {
				return nil, s.configErr(err)
			}
			return &struct{ Body *configengine.FileContent }{Body: fc}, nil
		})

	type putDraftInput struct {
		Component string `path:"component"`
		Path      string `query:"path" required:"true"`
		Body      struct {
			Content string `json:"content" maxLength:"4194304"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "putDraftFile", Method: http.MethodPut, Path: "/config/components/{component}/draft/file",
		Summary: "Replace a file's draft content (Advanced mode)", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *putDraftInput) (*struct{}, error) {
			p, err := require(ctx, auth.PermConfigAdvanced)
			if err != nil {
				return nil, err
			}
			if err := eng.PutDraftFile(ctx, in.Component, in.Path, in.Body.Content, p.UserID); err != nil {
				return nil, s.configErr(err)
			}
			return nil, nil
		})

	type settingsInput struct {
		Component  string `path:"component"`
		Path       string `query:"path" required:"true"`
		AllModules bool   `query:"all_modules"`
		Body       struct {
			Changes []cfgformat.Change `json:"changes" minItems:"1"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "changeSettings", Method: http.MethodPost, Path: "/config/components/{component}/draft/settings",
		Summary: "Change settings in the draft (GUI view); returns the updated file", Tags: tags},
		func(ctx context.Context, in *settingsInput) (*struct{ Body *configengine.FileContent }, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			for _, ch := range in.Body.Changes {
				if ch.Secret {
					// Same permission as changing a secret on the Secrets page.
					if _, err := require(ctx, auth.PermConfigAdvanced); err != nil {
						return nil, err
					}
					break
				}
			}
			fc, stored, err := eng.ApplySettings(ctx, in.Component, in.Path, in.Body.Changes, p.UserID,
				p.Can(auth.PermConfigAdvanced), configengine.FileOptions{AllModules: in.AllModules})
			if err != nil {
				if errors.Is(err, configengine.ErrUnknownComponent) || errors.Is(err, configengine.ErrUnknownFile) {
					return nil, s.configErr(err)
				}
				if errors.Is(err, configengine.ErrSecretPermission) {
					return nil, huma.Error403Forbidden(err.Error())
				}
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			for _, name := range stored {
				// Names only: the value never leaves the secret store.
				s.auditWrite(ctx, audit.Entry{Action: "secret.set", TargetType: "secret", TargetID: name,
					Details: map[string]any{"via": "settings", "component": in.Component, "path": in.Path}})
			}
			return &struct{ Body *configengine.FileContent }{Body: fc}, nil
		})

	type catalogInput struct {
		Project   string `path:"project" enum:"kamailio,pyhss,rtpengine,redis,mariadb"`
		Component string `query:"component" doc:"Include the routing-script switches of this component"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getCatalog", Method: http.MethodGet, Path: "/config/catalog/{project}",
		Summary: "Settings catalog of a project: every setting with type, default, docs and impact", Tags: tags},
		func(ctx context.Context, in *catalogInput) (*struct{ Body CatalogDocs }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			cat, err := catalog.Default()
			if err != nil {
				return nil, s.internal(err)
			}
			p := cat.Project(in.Project)
			if p == nil {
				return nil, huma.Error404NotFound("no such catalog")
			}
			return &struct{ Body CatalogDocs }{Body: CatalogDocs{Project: p.Name, Title: p.Title, Version: p.Version,
				Sources: p.Sources, Entries: p.For(in.Component)}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getDraft", Method: http.MethodGet, Path: "/config/components/{component}/draft", Summary: "The component's draft", Tags: tags},
		func(ctx context.Context, in *componentPath) (*struct{ Body *configengine.Draft }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			d, err := eng.GetDraft(ctx, in.Component)
			if err != nil {
				return nil, s.configErr(err)
			}
			if d == nil {
				d = &configengine.Draft{Component: in.Component, Files: map[string]configengine.DraftFile{}}
			}
			return &struct{ Body *configengine.Draft }{Body: d}, nil
		})

	type discardInput struct {
		Component string `path:"component"`
		Path      string `query:"path" doc:"Discard only this file; omit to discard the whole draft"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "discardDraft", Method: http.MethodDelete, Path: "/config/components/{component}/draft",
		Summary: "Discard the draft (or one file of it)", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *discardInput) (*struct{}, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			if err := eng.DiscardDraft(ctx, in.Component, in.Path, p.UserID); err != nil {
				return nil, s.configErr(err)
			}
			return nil, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "reviewDraft", Method: http.MethodPost, Path: "/config/components/{component}/review",
		Summary: "Diff the draft against the live files and run the native validator", Tags: tags},
		func(ctx context.Context, in *componentPath) (*struct{ Body *configengine.Review }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			r, err := eng.Review(ctx, in.Component)
			if err != nil {
				return nil, s.configErr(err)
			}
			return &struct{ Body *configengine.Review }{Body: r}, nil
		})

	type applyInput struct {
		Component string `path:"component"`
		Body      struct {
			Reason      string                       `json:"reason,omitempty" maxLength:"512"`
			Resolutions map[string]map[string]string `json:"resolutions,omitempty" required:"false" doc:"Answers for the draft's conflicts with changes made to the live file outside EasyIMS: file path, then conflict id (from the review), then live (keep the live lines) or mine (use the draft's). Every conflict needs an answer."`
		}
	}
	type applyOutput struct {
		Body struct {
			JobID uint64 `json:"job_id"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "applyDraft", Method: http.MethodPost, Path: "/config/components/{component}/apply",
		Summary: "Validate, write, restart/reload and verify; rolls back automatically on failure", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *applyInput) (*applyOutput, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			id, err := eng.Apply(ctx, configengine.ApplyRequest{Component: in.Component, Reason: in.Body.Reason,
				ActorID: p.UserID, ActorName: p.Username, ActorIP: clientIP(ctx), Resolutions: in.Body.Resolutions})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "config.apply", TargetType: "component", TargetID: in.Component, Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.configErr(err)
			}
			out := &applyOutput{}
			out.Body.JobID = id
			return out, nil
		})

	type revInput struct {
		Component string `path:"component"`
		Path      string `query:"path"`
		Limit     int    `query:"limit" default:"100" maximum:"500"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listRevisions", Method: http.MethodGet, Path: "/config/components/{component}/revisions", Summary: "Revision history", Tags: tags},
		func(ctx context.Context, in *revInput) (*struct{ Body []configengine.RevisionMeta }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			if _, err := eng.Component(in.Component); err != nil {
				return nil, s.configErr(err)
			}
			rs, err := eng.Revisions(ctx, in.Component, in.Path, in.Limit)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []configengine.RevisionMeta }{Body: rs}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getRevision", Method: http.MethodGet, Path: "/config/revisions/{id}", Summary: "One revision with content", Tags: tags},
		func(ctx context.Context, in *idPath) (*struct{ Body *configengine.Revision }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			r, err := eng.GetRevision(ctx, in.ID)
			if err != nil {
				return nil, huma.Error404NotFound(err.Error())
			}
			return &struct{ Body *configengine.Revision }{Body: r}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "restoreRevision", Method: http.MethodPost, Path: "/config/revisions/{id}/restore",
		Summary: "Load a revision into the draft for review and apply", Tags: tags},
		func(ctx context.Context, in *idPath) (*struct{ Body *configengine.RevisionMeta }, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			r, err := eng.RestoreToDraft(ctx, in.ID, p.UserID)
			if err != nil {
				return nil, s.configErr(err)
			}
			return &struct{ Body *configengine.RevisionMeta }{Body: &r.RevisionMeta}, nil
		})

	type versionsInput struct {
		Component string `path:"component"`
		Limit     int    `query:"limit" default:"100" maximum:"500"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listVersions", Method: http.MethodGet, Path: "/config/components/{component}/versions",
		Summary: "Component versions: the configuration after each apply, deployment, rollback or external change", Tags: tags},
		func(ctx context.Context, in *versionsInput) (*struct {
			Body []configengine.ComponentVersion
		}, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			vs, err := eng.Versions(ctx, in.Component, in.Limit)
			if err != nil {
				if errors.Is(err, configengine.ErrUnknownComponent) {
					return nil, s.configErr(err)
				}
				return nil, s.internal(err)
			}
			return &struct {
				Body []configengine.ComponentVersion
			}{Body: vs}, nil
		})

	type previewInput struct {
		Component string `path:"component"`
		Body      configengine.RollbackTarget
	}
	huma.Register(s.api, huma.Operation{OperationID: "previewRollback", Method: http.MethodPost, Path: "/config/components/{component}/rollback/preview",
		Summary: "Diff the live files against a revision or version, validate it and list what needs confirming; changes nothing", Tags: tags},
		func(ctx context.Context, in *previewInput) (*struct{ Body *configengine.RollbackPreview }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			pv, err := eng.PreviewRollback(ctx, in.Component, in.Body)
			if err != nil {
				return nil, s.configErr(err)
			}
			return &struct{ Body *configengine.RollbackPreview }{Body: pv}, nil
		})

	type rollbackInput struct {
		Component string `path:"component"`
		Body      struct {
			configengine.RollbackTarget
			Reason string `json:"reason,omitempty" maxLength:"512"`
			// Expect is required: a file the preview didn't show is never
			// overwritten.
			Expect            map[string]string `json:"expect" doc:"Live sha256 of each file the preview showed (its live_sha), by path"`
			OverwriteExternal bool              `json:"overwrite_external,omitempty" doc:"Confirm overwriting changes made outside EasyIMS (they stay in the history)"`
			Draft             string            `json:"draft,omitempty" enum:"keep,discard" doc:"What happens to unapplied draft edits of the files the rollback changes"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "rollback", Method: http.MethodPost, Path: "/config/components/{component}/rollback",
		Summary: "Roll a file or the whole component back: validate, write, restart/reload, verify; restores automatically on failure",
		Tags:    tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *rollbackInput) (*applyOutput, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			b := in.Body
			id, err := eng.Rollback(ctx, configengine.RollbackRequest{Component: in.Component, Target: b.RollbackTarget, Reason: b.Reason,
				ActorID: p.UserID, ActorName: p.Username, ActorIP: clientIP(ctx),
				Expect: b.Expect, OverwriteExternal: b.OverwriteExternal, Draft: b.Draft})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "config.rollback", TargetType: "component", TargetID: in.Component, Result: audit.ResultFailure,
					Error: err.Error(), Details: map[string]any{"revision": b.Revision, "version": b.Version, "reason": b.Reason}})
				return nil, s.configErr(err)
			}
			out := &applyOutput{}
			out.Body.JobID = id
			return out, nil
		})

	type changesInput struct {
		Component string `query:"component"`
		Limit     int    `query:"limit" default:"50" maximum:"200"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listChanges", Method: http.MethodGet, Path: "/config/changes", Summary: "Applied and failed change sets", Tags: tags},
		func(ctx context.Context, in *changesInput) (*struct{ Body []configengine.ChangeSet }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			cs, err := eng.Changes(ctx, in.Component, in.Limit)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []configengine.ChangeSet }{Body: cs}, nil
		})
}
