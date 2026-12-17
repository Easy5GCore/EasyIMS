package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/backupfmt"
	"github.com/paulmataruso/easyims/internal/ims"
	mmadmin "github.com/paulmataruso/easyims/internal/mmtel/admin"
	"github.com/paulmataruso/easyims/internal/subbackup"
	"github.com/paulmataruso/easyims/internal/version"
)

// Subscriber backups (ADR-0032): every subscriber with its keys, made and
// read in easyims-api (which reads the HSS) and stored by the agent with
// the full backups. An opened backup stays in memory only, for the user
// who opened it, until it is restored or for heldTTL.

// subOpened is an opened subscriber backup.
type subOpened struct {
	manifest backupfmt.Manifest
	records  []subbackup.Record
	source   string
}

// mmtelForBackup is the MMTel service and its rules when MMTel is in use.
func (s *Server) mmtelForBackup(ctx context.Context) (subbackup.MMTel, *mmadmin.Settings) {
	if s.d.MMTel == nil || s.d.IMS == nil {
		return nil, nil
	}
	st, err := s.d.IMS.Load(ctx)
	if err != nil || !st.Deployed || !st.Site.MMTel.Enabled {
		return nil, nil
	}
	set := ims.MMTelSettings(st.Site)
	return s.d.MMTel, &set
}

// SubscriberBackupOpened is an opened subscriber backup compared with
// this host.
type SubscriberBackupOpened struct {
	Session  string             `json:"session" doc:"Pass to the restore"`
	Expires  time.Time          `json:"expires"`
	Manifest backupfmt.Manifest `json:"manifest"`
	Rows     []subbackup.Row    `json:"rows"`
	Summary  subbackup.Summary  `json:"summary"`
	Warnings []string           `json:"warnings"`
}

// makeSubscriberBackup collects every subscriber with its keys, encrypts
// the backup to rec, stores it with the full backups (through the agent)
// and prunes the old ones. It audits the outcome.
func (s *Server) makeSubscriberBackup(ctx context.Context, rec backupfmt.Recipients, createdBy string, actor audit.Actor) (*agentapi.BackupInfo, error) {
	mm, _ := s.mmtelForBackup(ctx)
	recs, err := subbackup.Collect(ctx, s.d.Subscribers, mm)
	if err != nil {
		return nil, subErr(err)
	}
	defer subbackup.Wipe(recs)
	host, _ := os.Hostname()
	now := time.Now().UTC().Truncate(time.Second)
	counts := subbackup.Counts(recs)
	m := backupfmt.Manifest{Created: now, EasyIMSVersion: version.Version, Hostname: host, CreatedBy: createdBy}
	pr, pw := io.Pipe()
	go func() { _ = pw.CloseWithError(subbackup.WriteTo(pw, rec, m, recs)) }()
	info, err := s.d.Agent.StoreBackup(ctx, agentapi.BackupInfo{Name: backupfmt.FileName(backupfmt.KindSubscribers, host, now), Kind: backupfmt.KindSubscribers,
		Created: now, CreatedBy: createdBy, Hostname: host, EasyIMSVersion: version.Version, Counts: counts}, pr)
	_ = pr.Close()
	if err != nil {
		s.auditWrite(ctx, audit.Entry{Actor: actor, Action: "backup.create", TargetType: "backup", TargetID: "subscribers", Result: audit.ResultFailure, Error: err.Error()})
		return nil, s.backupErr(err)
	}
	s.auditWrite(ctx, audit.Entry{Actor: actor, Action: "backup.create", TargetType: "backup", TargetID: info.Name,
		Details: map[string]any{"kind": info.Kind, "size": info.Size, "sha256": info.SHA256, "counts": counts}})
	if set, err := s.backupSettings(ctx); err == nil && set.KeepSubscribers > 0 {
		if _, err := s.d.Agent.PruneBackups(ctx, backupfmt.KindSubscribers, set.KeepSubscribers); err != nil {
			s.d.Log.Warn("pruning subscriber backups failed", "err", err)
		}
	}
	return info, nil
}

func (s *Server) registerSubscriberBackups(tags []string, list func(context.Context, string) (*backupList, error),
	download func(context.Context, string) (*huma.StreamResponse, error), remove func(context.Context, string) (*struct{}, error)) {

	huma.Register(s.api, huma.Operation{OperationID: "listSubscriberBackups", Method: http.MethodGet, Path: "/backups/subscribers", Summary: "Subscriber backups stored on this host, newest first", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*backupList, error) {
			if _, err := require(ctx, auth.PermBackupSubscribers); err != nil {
				return nil, err
			}
			return list(ctx, backupfmt.KindSubscribers)
		})

	type subscriberBackupCreateInput struct {
		Body struct {
			Passphrase string `json:"passphrase" minLength:"12" maxLength:"1024" doc:"Encrypts the backup; it can't be opened without it"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "createSubscriberBackup", Method: http.MethodPost, Path: "/backups/subscribers",
		Summary: "Back up every subscriber with its keys (encrypted) and store it on this host", Tags: tags},
		func(ctx context.Context, in *subscriberBackupCreateInput) (*struct{ Body agentapi.BackupInfo }, error) {
			p, err := require(ctx, auth.PermBackupSubscribers)
			if err != nil {
				return nil, err
			}
			if err := backupfmt.CheckPassphrase(in.Body.Passphrase); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			rec, err := backupfmt.PassphraseRecipients(in.Body.Passphrase)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			info, err := s.makeSubscriberBackup(ctx, rec, p.Username, actorOf(ctx))
			if err != nil {
				return nil, err
			}
			return &struct{ Body agentapi.BackupInfo }{Body: *info}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "downloadSubscriberBackup", Method: http.MethodGet, Path: "/backups/subscribers/{name}/download", Summary: "Download a subscriber backup (encrypted, as stored)", Tags: tags},
		func(ctx context.Context, in *backupNamePath) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermBackupSubscribers); err != nil {
				return nil, err
			}
			if backupfmt.KindOfName(in.Name) != backupfmt.KindSubscribers {
				return nil, huma.Error404NotFound("not a subscriber backup")
			}
			return download(ctx, in.Name)
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteSubscriberBackup", Method: http.MethodDelete, Path: "/backups/subscribers/{name}", Summary: "Delete a stored subscriber backup", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *backupNamePath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermBackupSubscribers); err != nil {
				return nil, err
			}
			if backupfmt.KindOfName(in.Name) != backupfmt.KindSubscribers {
				return nil, huma.Error404NotFound("not a subscriber backup")
			}
			return remove(ctx, in.Name)
		})

	huma.Register(s.api, huma.Operation{OperationID: "uploadSubscriberBackup", Method: http.MethodPost, Path: "/backups/subscribers/upload",
		Summary: "Upload a subscriber backup file to restore (kept encrypted, as uploaded, until it is opened)", Tags: tags, RequestBody: binaryBody},
		func(ctx context.Context, in *rawUpload) (*struct{ Body agentapi.BackupUpload }, error) {
			if _, err := require(ctx, auth.PermBackupSubscribers); err != nil {
				return nil, err
			}
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			up, err := s.d.Agent.UploadBackup(ctx, in.body, min(s.uploadLimit(ctx), 1<<30))
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "backup.upload", TargetType: "backup", TargetID: "subscribers", Result: audit.ResultFailure, Error: err.Error(),
					Details: map[string]any{"filename": in.Filename}})
				return nil, s.backupErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.upload", TargetType: "backup", TargetID: up.ID, Details: map[string]any{"filename": in.Filename, "size": up.Size, "kind": "subscribers"}})
			return &struct{ Body agentapi.BackupUpload }{Body: *up}, nil
		})

	type subscriberBackupOpenInput struct {
		Body struct {
			Upload     string `json:"upload,omitempty" maxLength:"64" doc:"An uploaded file's id"`
			Name       string `json:"name,omitempty" maxLength:"200" doc:"Or a subscriber backup stored on this host"`
			Passphrase string `json:"passphrase" minLength:"1" maxLength:"4096" doc:"The backup's passphrase, or the text of an age identity file when it was made to an age public key"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "openSubscriberBackup", Method: http.MethodPost, Path: "/backups/subscribers/open",
		Summary: "Decrypt a subscriber backup and compare it with this host's subscribers; nothing changes (keys stay on the server)", Tags: tags},
		func(ctx context.Context, in *subscriberBackupOpenInput) (*struct{ Body SubscriberBackupOpened }, error) {
			p, err := require(ctx, auth.PermBackupSubscribers)
			if err != nil {
				return nil, err
			}
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			if (in.Body.Upload == "") == (in.Body.Name == "") {
				return nil, huma.Error422UnprocessableEntity("give an uploaded file or a stored backup")
			}
			if in.Body.Name != "" && backupfmt.KindOfName(in.Body.Name) != backupfmt.KindSubscribers {
				return nil, huma.Error422UnprocessableEntity("this is a full backup: restore it under System, Backup & restore")
			}
			body, _, err := s.d.Agent.OpenBackup(ctx, in.Body.Name, in.Body.Upload)
			if err != nil {
				return nil, s.backupErr(err)
			}
			m, recs, err := subbackup.Read(io.LimitReader(body, 1<<30), in.Body.Passphrase, 1<<30)
			_ = body.Close()
			if err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			if in.Body.Upload != "" {
				// It is in memory now; the encrypted upload isn't needed.
				_ = s.d.Agent.DeleteUpload(ctx, in.Body.Upload)
			}
			mm, _ := s.mmtelForBackup(ctx)
			host, err := subbackup.Collect(ctx, s.d.Subscribers, mm)
			if err != nil {
				subbackup.Wipe(recs)
				return nil, subErr(err)
			}
			rows, sum := subbackup.Compare(recs, host)
			subbackup.Wipe(host)
			source := in.Body.Name
			if source == "" {
				source = "uploaded file"
			}
			id, exp := s.subOpen.put(p.UserID, &subOpened{manifest: m, records: recs, source: source})
			warnings := []string{}
			if m.EasyIMSVersion != version.Version {
				warnings = append(warnings, fmt.Sprintf("Made by EasyIMS %s; this host runs %s.", m.EasyIMSVersion, version.Version))
			}
			if hn, _ := os.Hostname(); m.Hostname != hn {
				warnings = append(warnings, fmt.Sprintf("Made on %s, another host.", m.Hostname))
			}
			if mm == nil && m.Counts["mmtel_services"] > 0 {
				warnings = append(warnings, "The backup holds supplementary services (MMTel), which isn't in use on this host: they are not restored.")
			}
			if rows == nil {
				rows = []subbackup.Row{}
			}
			return &struct{ Body SubscriberBackupOpened }{Body: SubscriberBackupOpened{Session: id, Expires: exp, Manifest: m, Rows: rows, Summary: sum, Warnings: warnings}}, nil
		})

	type subscriberRestoreInput struct {
		Body struct {
			Session string `json:"session" maxLength:"64"`
			Mode    string `json:"mode" enum:"add_missing,add_update,replace" doc:"add_missing: only subscribers this host lacks; add_update: also update the ones that differ; replace: make this host's subscribers exactly the backup's (deletes the others)"`
			Confirm string `json:"confirm,omitempty" maxLength:"32" doc:"For replace: the word REPLACE"`
		}
	}
	type subscriberRestoreOutput struct {
		Body struct {
			Results []subbackup.Result `json:"results"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "restoreSubscriberBackup", Method: http.MethodPost, Path: "/backups/subscribers/restore",
		Summary: "Restore subscribers from an opened subscriber backup", Tags: tags},
		func(ctx context.Context, in *subscriberRestoreInput) (*subscriberRestoreOutput, error) {
			p, err := require(ctx, auth.PermBackupSubscribers)
			if err != nil {
				return nil, err
			}
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			if !subbackup.ValidMode(in.Body.Mode) {
				return nil, huma.Error422UnprocessableEntity("unknown mode")
			}
			if in.Body.Mode == subbackup.ModeReplace && in.Body.Confirm != "REPLACE" {
				return nil, huma.Error422UnprocessableEntity("type REPLACE to confirm: subscribers that aren't in the backup are deleted")
			}
			op, ok := s.subOpen.get(p.UserID, in.Body.Session)
			if !ok {
				return nil, huma.Error404NotFound("the opened backup expired; open it again")
			}
			mm, mmSet := s.mmtelForBackup(ctx)
			host, err := subbackup.Collect(ctx, s.d.Subscribers, mm)
			if err != nil {
				return nil, subErr(err)
			}
			res := subbackup.Apply(ctx, s.d.Subscribers, mm, mmSet, op.records, host, in.Body.Mode, p.Username, nil)
			subbackup.Wipe(host)
			// New subscribers the backup has no services for get the
			// defaults, as when they are created by hand.
			withServices := map[string]bool{}
			msisdn := map[string]string{}
			for _, r := range op.records {
				withServices[r.IMSI] = r.MMTel != nil
				msisdn[r.IMSI] = r.MSISDN
			}
			fresh := map[string]string{}
			counts := map[string]int{}
			changed := map[string][]string{}
			for _, r := range res {
				counts[r.Status]++
				if r.Status == "created" || r.Status == "updated" || r.Status == "deleted" {
					changed[r.Status] = append(changed[r.Status], r.IMSI)
				}
				if r.Status == "created" && !withServices[r.IMSI] && msisdn[r.IMSI] != "" {
					fresh[r.IMSI] = msisdn[r.IMSI]
				}
			}
			if len(fresh) > 0 && mmSet != nil {
				s.mmtelHook(ctx, "restore", "", func(set mmadmin.Settings) error {
					_, err := s.d.MMTel.Provision(ctx, fresh, p.Username, set)
					return err
				})
			}
			s.subOpen.remove(p.UserID, in.Body.Session)
			result := audit.ResultSuccess
			if counts["failed"] > 0 {
				result = audit.ResultFailure
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.subscribers.restore", TargetType: "backup", TargetID: op.source, Result: result,
				Details: map[string]any{"mode": in.Body.Mode, "backup_host": op.manifest.Hostname, "backup_created": op.manifest.Created,
					"counts": counts, "created": changed["created"], "updated": changed["updated"], "deleted": changed["deleted"]}})
			out := &subscriberRestoreOutput{}
			out.Body.Results = res
			if out.Body.Results == nil {
				out.Body.Results = []subbackup.Result{}
			}
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "closeSubscriberBackup", Method: http.MethodDelete, Path: "/backups/subscribers/open/{session}",
		Summary: "Forget an opened subscriber backup", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *struct {
			Session string `path:"session" maxLength:"64"`
		}) (*struct{}, error) {
			p, err := require(ctx, auth.PermBackupSubscribers)
			if err != nil {
				return nil, err
			}
			s.subOpen.remove(p.UserID, in.Session)
			return nil, nil
		})
}
