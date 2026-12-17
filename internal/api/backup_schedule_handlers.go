package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/crypto/ssh"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/backupfmt"
	"github.com/paulmataruso/easyims/internal/backuptarget"
	"github.com/paulmataruso/easyims/internal/sshkeys"
)

// Scheduled, off-host backups (ADR-0034): the settings, targets, status
// and "run now". Everything needs backup.full (admin only); subscriber
// schedules and runs also need backup.subscribers, because the file holds
// every subscriber's keys and leaves the host.

type backupTargetBody struct{ Body BackupTarget }

type backupJobResult struct {
	Body struct {
		JobID uint64 `json:"job_id"`
	}
}

type targetIDPath struct {
	ID string `path:"id" maxLength:"16" pattern:"^t[0-9a-f]{8}$"`
}

func (s *Server) targetsOrErr(ctx context.Context) ([]BackupTarget, error) {
	ts, err := s.backupTargets(ctx)
	if err != nil {
		return nil, s.internal(err)
	}
	return ts, nil
}

func (s *Server) saveTargets(ctx context.Context, ts []BackupTarget) error {
	// The derived fields are never stored.
	out := make([]BackupTarget, len(ts))
	for i, t := range ts {
		t.AuthorizedKeysLine, t.HostKeyFingerprint, t.PasswordSet, t.SecretSet = "", "", false, false
		out[i] = t
	}
	return s.putSetting(ctx, backupTargetsName, out)
}

func (s *Server) putSecret(ctx context.Context, name, value, desc string) error {
	_, err := s.d.Secrets.Put(ctx, name, value, desc)
	return err
}

func (s *Server) registerBackupSchedule() {
	tags := []string{"backup"}

	huma.Register(s.api, huma.Operation{OperationID: "getBackupSchedule", Method: http.MethodGet, Path: "/backup/schedule",
		Summary: "The schedules of full and subscriber backups and how they are encrypted", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body BackupScheduleSettings }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			set, err := s.scheduleSettings(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body BackupScheduleSettings }{Body: set}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putBackupSchedule", Method: http.MethodPut, Path: "/backup/schedule",
		Summary: "Change the backup schedules and their encryption. A passphrase is write-only. A schedule that is enabled never runs for a time that has already passed.", Tags: tags},
		func(ctx context.Context, in *struct{ Body BackupScheduleSettings }) (*struct{ Body BackupScheduleSettings }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			before, err := s.scheduleSettings(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			set := in.Body
			if set.Subscribers.Enabled || before.Subscribers.Enabled {
				if _, err := require(ctx, auth.PermBackupSubscribers); err != nil {
					return nil, err
				}
			}
			for _, e := range []ScheduleEntry{set.Full, set.Subscribers} {
				if err := e.Validate(); err != nil {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
			}
			ts, err := s.targetsOrErr(ctx)
			if err != nil {
				return nil, err
			}
			set.Full.Targets = filterTargetIDs(set.Full.Targets, ts)
			set.Subscribers.Targets = filterTargetIDs(set.Subscribers.Targets, ts)
			pass := set.Encryption.Passphrase
			set.Encryption.Passphrase = ""
			switch set.Encryption.Mode {
			case encPassphrase:
				if pass != "" {
					if err := backupfmt.CheckPassphrase(pass); err != nil {
						return nil, huma.Error422UnprocessableEntity(err.Error())
					}
				}
				if (set.Full.Enabled || set.Subscribers.Enabled) && pass == "" && !before.Encryption.PassphraseSet {
					return nil, huma.Error422UnprocessableEntity("enter the passphrase that encrypts scheduled backups, or choose an age public key")
				}
				set.Encryption.Recipient = strings.TrimSpace(set.Encryption.Recipient)
			case encAge:
				set.Encryption.Recipient = strings.TrimSpace(set.Encryption.Recipient)
				if _, err := backupfmt.ParseRecipients(set.Encryption.Recipient); err != nil {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
			default:
				return nil, huma.Error422UnprocessableEntity("the encryption mode must be passphrase or age")
			}
			if pass != "" {
				if err := s.putSecret(ctx, storedPassphrase, pass, "Encrypts scheduled backups (Backup & restore, Schedules)"); err != nil {
					return nil, s.internal(err)
				}
			}
			stored := set
			stored.Encryption.PassphraseSet = false
			if err := s.putSetting(ctx, backupScheduleName, stored); err != nil {
				return nil, s.internal(err)
			}
			// An enabled schedule starts counting now: it doesn't run for a
			// slot that has already passed.
			now := time.Now()
			if err := s.updateState(ctx, func(st *scheduleState) {
				for _, k := range []struct {
					kind  string
					entry ScheduleEntry
				}{{backupfmt.KindFull, set.Full}, {backupfmt.KindSubscribers, set.Subscribers}} {
					ks := st.kind(k.kind)
					if !k.entry.Enabled {
						ks.Since = time.Time{}
						continue
					}
					if ks.Since.IsZero() {
						ks.Since = now.UTC()
					}
					if latest := k.entry.Latest(now); latest.After(ks.LastSlot) {
						ks.LastSlot = latest
					}
				}
			}); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.schedule", TargetType: "backup", TargetID: "schedule", Details: map[string]any{
				"full": set.Full, "subscribers": set.Subscribers, "encryption_mode": set.Encryption.Mode, "recipient": set.Encryption.Recipient,
				"passphrase_changed": pass != "", "before_full": before.Full, "before_subscribers": before.Subscribers}})
			out, err := s.scheduleSettings(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body BackupScheduleSettings }{Body: out}, nil
		})

	type ageKey struct {
		Identity  string `json:"identity" doc:"The secret key, as the text of an age identity file. Shown once: it is not stored on this host. Keep it away from this host; restores need it"`
		Recipient string `json:"recipient" doc:"The public key to put in the schedule's encryption settings"`
		FileName  string `json:"file_name"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "generateBackupAgeKey", Method: http.MethodPost, Path: "/backup/schedule/age-key",
		Summary: "Generate an age key pair for scheduled backups (the secret half is returned once and not kept)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ageKey }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			id, rec, err := backupfmt.GenerateIdentity()
			if err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.age_key", TargetType: "backup", TargetID: "schedule", Details: map[string]any{"recipient": rec}})
			return &struct{ Body ageKey }{Body: ageKey{Identity: id, Recipient: rec, FileName: "easyims-backup-" + time.Now().UTC().Format("20060102") + ".age-identity.txt"}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getBackupStatus", Method: http.MethodGet, Path: "/backup/status",
		Summary: "Last run, last good backup and next run of each schedule, and what needs attention", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body BackupStatus }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			st, err := s.backupStatus(ctx, time.Now())
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body BackupStatus }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listBackupRuns", Method: http.MethodGet, Path: "/backup/runs",
		Summary: "The last scheduled and \"Run now\" backups with their uploads, newest first", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []BackupRun }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			st, err := s.loadState(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			if st.History == nil {
				st.History = []BackupRun{}
			}
			return &struct{ Body []BackupRun }{Body: st.History}, nil
		})

	type runInput struct {
		Body struct {
			Kind string `json:"kind" enum:"full,subscribers"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "runBackupNow", Method: http.MethodPost, Path: "/backup/schedule/run",
		Summary: "Make a backup now with the schedule's stored encryption and copy it to the schedule's targets (a job)", Tags: tags},
		func(ctx context.Context, in *runInput) (*backupJobResult, error) {
			p, err := require(ctx, auth.PermBackupFull)
			if err != nil {
				return nil, err
			}
			if in.Body.Kind == backupfmt.KindSubscribers {
				if _, err := require(ctx, auth.PermBackupSubscribers); err != nil {
					return nil, err
				}
			}
			id, err := s.startScheduledBackup(ctx, in.Body.Kind, "manual", p.UserID, actorOf(ctx))
			switch {
			case errors.Is(err, errBackupBusy):
				return nil, huma.Error409Conflict(err.Error())
			case err != nil:
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			out := &backupJobResult{}
			out.Body.JobID = id
			return out, nil
		})

	// Targets.
	huma.Register(s.api, huma.Operation{OperationID: "listBackupTargets", Method: http.MethodGet, Path: "/backup/targets",
		Summary: "Targets backups are copied to (SFTP, S3-compatible, local or mounted path)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []BackupTarget }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			ts, err := s.targetsOrErr(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body []BackupTarget }{Body: ts}, nil
		})

	audited := func(t BackupTarget) map[string]any {
		return map[string]any{"id": t.ID, "name": t.Name, "type": t.Type, "where": t.where(), "enabled": t.Enabled, "keep_full": t.KeepFull, "keep_subscribers": t.KeepSubscribers}
	}

	huma.Register(s.api, huma.Operation{OperationID: "createBackupTarget", Method: http.MethodPost, Path: "/backup/targets",
		Summary: "Add a backup target. An SFTP target with key login gets a generated SSH key pair (add its public key to the account), then fetch and accept the server's host key.", Tags: tags, DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *struct{ Body BackupTargetInput }) (*backupTargetBody, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			t := BackupTarget{ID: randomTargetID(), BackupTargetFields: in.Body.BackupTargetFields}
			if err := validateTarget(&t); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			ts, err := s.targetsOrErr(ctx)
			if err != nil {
				return nil, err
			}
			for _, o := range ts {
				if strings.EqualFold(o.Name, t.Name) {
					return nil, huma.Error409Conflict("a target with this name exists")
				}
			}
			switch t.Type {
			case backuptarget.KindSFTP:
				if t.Auth == "password" {
					if in.Body.Password == "" {
						return nil, huma.Error422UnprocessableEntity("enter the SFTP password")
					}
					if err := s.putSecret(ctx, t.secretName("password"), in.Body.Password, "SFTP password of backup target "+t.Name); err != nil {
						return nil, s.internal(err)
					}
				} else if err := s.newTargetKey(ctx, &t); err != nil {
					return nil, s.internal(err)
				}
			case backuptarget.KindS3:
				if in.Body.SecretKey == "" {
					return nil, huma.Error422UnprocessableEntity("enter the S3 secret key")
				}
				if err := s.putSecret(ctx, t.secretName("secret_key"), in.Body.SecretKey, "S3 secret key of backup target "+t.Name); err != nil {
					return nil, s.internal(err)
				}
			}
			if err := s.saveTargets(ctx, append(ts, t)); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.target.create", TargetType: "backup_target", TargetID: t.ID, Details: audited(t)})
			return s.targetResponse(ctx, t.ID)
		})

	huma.Register(s.api, huma.Operation{OperationID: "updateBackupTarget", Method: http.MethodPut, Path: "/backup/targets/{id}",
		Summary: "Change a backup target. Empty secrets keep what is stored; changing an SFTP server clears its pinned host key.", Tags: tags},
		func(ctx context.Context, in *struct {
			ID   string `path:"id" maxLength:"16" pattern:"^t[0-9a-f]{8}$"`
			Body BackupTargetInput
		}) (*backupTargetBody, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			ts, err := s.targetsOrErr(ctx)
			if err != nil {
				return nil, err
			}
			old, i := findTarget(ts, in.ID)
			if i < 0 {
				return nil, huma.Error404NotFound("no such target")
			}
			t := old
			t.BackupTargetFields = in.Body.BackupTargetFields
			if t.Type != old.Type {
				return nil, huma.Error422UnprocessableEntity("a target's type can't change: add a new target")
			}
			if err := validateTarget(&t); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			for j, o := range ts {
				if j != i && strings.EqualFold(o.Name, t.Name) {
					return nil, huma.Error409Conflict("a target with this name exists")
				}
			}
			if t.Type == backuptarget.KindSFTP {
				if t.Host != old.Host || t.Port != old.Port {
					t.HostKey = ""
				}
				switch {
				case t.Auth == "password" && in.Body.Password != "":
					if err := s.putSecret(ctx, t.secretName("password"), in.Body.Password, "SFTP password of backup target "+t.Name); err != nil {
						return nil, s.internal(err)
					}
				case t.Auth == "password" && !old.PasswordSet:
					return nil, huma.Error422UnprocessableEntity("enter the SFTP password")
				case t.Auth == "key" && t.PublicKey == "":
					if err := s.newTargetKey(ctx, &t); err != nil {
						return nil, s.internal(err)
					}
				}
			}
			if t.Type == backuptarget.KindS3 && in.Body.SecretKey != "" {
				if err := s.putSecret(ctx, t.secretName("secret_key"), in.Body.SecretKey, "S3 secret key of backup target "+t.Name); err != nil {
					return nil, s.internal(err)
				}
			}
			t.LastTest = nil
			ts[i] = t
			if err := s.saveTargets(ctx, ts); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.target.update", TargetType: "backup_target", TargetID: t.ID, Details: map[string]any{
				"before": audited(old), "after": audited(t), "password_changed": in.Body.Password != "", "secret_changed": in.Body.SecretKey != ""}})
			return s.targetResponse(ctx, t.ID)
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteBackupTarget", Method: http.MethodDelete, Path: "/backup/targets/{id}",
		Summary: "Remove a backup target and its stored secrets (files already on it stay)", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *targetIDPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			ts, err := s.targetsOrErr(ctx)
			if err != nil {
				return nil, err
			}
			old, i := findTarget(ts, in.ID)
			if i < 0 {
				return nil, huma.Error404NotFound("no such target")
			}
			if err := s.saveTargets(ctx, slices.Delete(ts, i, i+1)); err != nil {
				return nil, s.internal(err)
			}
			for _, w := range []string{"password", "ssh_key", "secret_key"} {
				_ = s.d.Secrets.Delete(ctx, old.secretName(w))
			}
			// Schedules no longer name it.
			if set, err := s.scheduleSettings(ctx); err == nil {
				set.Full.Targets = slices.DeleteFunc(set.Full.Targets, func(x string) bool { return x == old.ID })
				set.Subscribers.Targets = slices.DeleteFunc(set.Subscribers.Targets, func(x string) bool { return x == old.ID })
				set.Encryption.PassphraseSet = false
				_ = s.putSetting(ctx, backupScheduleName, set)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.target.delete", TargetType: "backup_target", TargetID: old.ID, Details: audited(old)})
			return nil, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "testBackupTarget", Method: http.MethodPost, Path: "/backup/targets/{id}/test",
		Summary: "Test connection: log in, write and delete a small file, and list the backups there", Tags: tags},
		func(ctx context.Context, in *targetIDPath) (*struct{ Body sshkeys.TestResult }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			ts, err := s.targetsOrErr(ctx)
			if err != nil {
				return nil, err
			}
			t, i := findTarget(ts, in.ID)
			if i < 0 {
				return nil, huma.Error404NotFound("no such target")
			}
			start := time.Now()
			tctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			res := sshkeys.TestResult{}
			tg, err := s.openTarget(tctx, t)
			if err == nil {
				defer tg.Close()
				res.Message, err = tg.Test(tctx)
			}
			res.OK = err == nil
			if err != nil {
				res.Message = err.Error()
			}
			res.DurationMS = time.Since(start).Milliseconds()
			t.LastTest = &TargetTestRecord{At: time.Now().UTC(), OK: res.OK, Message: res.Message}
			ts[i] = t
			if err := s.saveTargets(ctx, ts); err != nil {
				s.d.Log.Warn("recording a target test failed", "err", err)
			}
			e := audit.Entry{Action: "backup.target.test", TargetType: "backup_target", TargetID: t.ID, Details: map[string]any{"name": t.Name, "ok": res.OK}}
			if !res.OK {
				e.Result, e.Error = audit.ResultFailure, res.Message
			}
			s.auditWrite(ctx, e)
			return &struct{ Body sshkeys.TestResult }{Body: res}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "fetchBackupTargetHostKey", Method: http.MethodPost, Path: "/backup/targets/{id}/host-key/fetch",
		Summary: "Connect to the SFTP server and return the host key it presents, to compare its fingerprint with the server's", Tags: tags},
		func(ctx context.Context, in *targetIDPath) (*struct{ Body sshkeys.HostKeyInfo }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			info, _, err := s.fetchTargetHostKey(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			return &struct{ Body sshkeys.HostKeyInfo }{Body: *info}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "acceptBackupTargetHostKey", Method: http.MethodPost, Path: "/backup/targets/{id}/host-key/accept",
		Summary: "Pin the host key the server presents, if its fingerprint is the one given (the one the administrator checked)", Tags: tags},
		func(ctx context.Context, in *struct {
			ID   string `path:"id" maxLength:"16" pattern:"^t[0-9a-f]{8}$"`
			Body struct {
				Fingerprint string `json:"fingerprint" maxLength:"128" doc:"SHA256:... as shown by the fetch"`
			}
		}) (*backupTargetBody, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			info, t, err := s.fetchTargetHostKey(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if info.Fingerprint != strings.TrimSpace(in.Body.Fingerprint) {
				return nil, huma.Error409Conflict(sshkeys.ErrHostKeyChanged.Error())
			}
			ts, _ := s.targetsOrErr(ctx)
			t, i := findTarget(ts, t.ID)
			if i < 0 {
				return nil, huma.Error404NotFound("no such target")
			}
			t.HostKey = info.Key
			ts[i] = t
			if err := s.saveTargets(ctx, ts); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.target.host_key", TargetType: "backup_target", TargetID: t.ID, Details: map[string]any{"name": t.Name, "fingerprint": info.Fingerprint, "type": info.Type, "previous": info.Pinned}})
			return s.targetResponse(ctx, t.ID)
		})

	huma.Register(s.api, huma.Operation{OperationID: "rotateBackupTargetKey", Method: http.MethodPost, Path: "/backup/targets/{id}/rotate-key",
		Summary: "Generate a new SSH key pair for an SFTP target (add the new public key to the account, then test)", Tags: tags},
		func(ctx context.Context, in *targetIDPath) (*backupTargetBody, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			ts, err := s.targetsOrErr(ctx)
			if err != nil {
				return nil, err
			}
			t, i := findTarget(ts, in.ID)
			if i < 0 {
				return nil, huma.Error404NotFound("no such target")
			}
			if t.Type != backuptarget.KindSFTP || t.Auth != "key" {
				return nil, huma.Error422UnprocessableEntity("only an SFTP target with key login has an SSH key")
			}
			if err := s.newTargetKey(ctx, &t); err != nil {
				return nil, s.internal(err)
			}
			t.LastTest = nil
			ts[i] = t
			if err := s.saveTargets(ctx, ts); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.target.rotate_key", TargetType: "backup_target", TargetID: t.ID, Details: map[string]any{"name": t.Name}})
			return s.targetResponse(ctx, t.ID)
		})

	type targetFilePath struct {
		ID   string `path:"id" maxLength:"16" pattern:"^t[0-9a-f]{8}$"`
		Name string `path:"name" maxLength:"200" pattern:"^easyims-[A-Za-z0-9-]+\\.easyims-(backup|subscribers)$"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "downloadBackupTargetFile", Method: http.MethodGet, Path: "/backup/targets/{id}/files/{name}/download",
		Summary: "Download a backup file from a target, read back from it and streamed as stored (encrypted)", Tags: tags},
		func(ctx context.Context, in *targetFilePath) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			if !backupfmt.ValidName(in.Name) {
				return nil, huma.Error404NotFound("not a backup file name")
			}
			if backupfmt.KindOfName(in.Name) == backupfmt.KindSubscribers {
				// The file holds every subscriber's keys.
				if _, err := require(ctx, auth.PermBackupSubscribers); err != nil {
					return nil, err
				}
			}
			ts, err := s.targetsOrErr(ctx)
			if err != nil {
				return nil, err
			}
			t, i := findTarget(ts, in.ID)
			if i < 0 {
				return nil, huma.Error404NotFound("no such target")
			}
			// The connection lives as long as the stream, not the 60 s a
			// listing gets; the request context ends it when the client goes.
			tg, err := s.openTarget(ctx, t)
			if err != nil {
				return nil, huma.Error502BadGateway(err.Error())
			}
			body, size, err := tg.Open(ctx, in.Name)
			if err != nil {
				tg.Close()
				s.auditWrite(ctx, audit.Entry{Action: "backup.download", TargetType: "backup", TargetID: in.Name, Result: audit.ResultFailure, Error: err.Error(),
					Details: map[string]any{"target": t.Name}})
				return nil, huma.Error502BadGateway(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.download", TargetType: "backup", TargetID: in.Name, Details: map[string]any{"size": size, "target": t.Name}})
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				defer tg.Close()
				defer body.Close()
				hc.SetHeader("Content-Type", "application/octet-stream")
				hc.SetHeader("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, in.Name))
				hc.SetHeader("Cache-Control", "no-store")
				if size > 0 {
					hc.SetHeader("Content-Length", strconv.FormatInt(size, 10))
				}
				_, _ = io.Copy(hc.BodyWriter(), body)
			}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listBackupTargetFiles", Method: http.MethodGet, Path: "/backup/targets/{id}/files",
		Summary: "The backup files on a target (names EasyIMS makes), newest first", Tags: tags},
		func(ctx context.Context, in *targetIDPath) (*struct{ Body []backuptarget.Object }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			ts, err := s.targetsOrErr(ctx)
			if err != nil {
				return nil, err
			}
			t, i := findTarget(ts, in.ID)
			if i < 0 {
				return nil, huma.Error404NotFound("no such target")
			}
			tctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			tg, err := s.openTarget(tctx, t)
			if err != nil {
				return nil, huma.Error502BadGateway(err.Error())
			}
			defer tg.Close()
			objs, err := tg.List(tctx)
			if err != nil {
				return nil, huma.Error502BadGateway(err.Error())
			}
			return &struct{ Body []backuptarget.Object }{Body: objs}, nil
		})
}

func (s *Server) targetResponse(ctx context.Context, id string) (*backupTargetBody, error) {
	ts, err := s.targetsOrErr(ctx)
	if err != nil {
		return nil, err
	}
	t, i := findTarget(ts, id)
	if i < 0 {
		return nil, huma.Error404NotFound("no such target")
	}
	return &backupTargetBody{Body: t}, nil
}

// newTargetKey generates an SSH key pair for t: the private half goes to
// the secret store, the public half onto t.
func (s *Server) newTargetKey(ctx context.Context, t *BackupTarget) error {
	kp, err := sshkeys.GenerateKey("easyims-backup-" + t.ID)
	if err != nil {
		return err
	}
	if err := s.putSecret(ctx, t.secretName("ssh_key"), kp.PrivatePEM, "SSH private key of backup target "+t.Name); err != nil {
		return err
	}
	t.PublicKey = kp.Public
	return nil
}

// fetchTargetHostKey connects to an SFTP target and returns the key it
// presents (and the target).
func (s *Server) fetchTargetHostKey(ctx context.Context, id string) (*sshkeys.HostKeyInfo, BackupTarget, error) {
	ts, err := s.targetsOrErr(ctx)
	if err != nil {
		return nil, BackupTarget{}, err
	}
	t, i := findTarget(ts, id)
	if i < 0 {
		return nil, t, huma.Error404NotFound("no such target")
	}
	if t.Type != backuptarget.KindSFTP {
		return nil, t, huma.Error422UnprocessableEntity("only SFTP targets have a host key")
	}
	port := t.Port
	if port == 0 {
		port = 22
	}
	addr := sshkeys.HostAddr(t.Host, port)
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	k, err := sshkeys.FetchHostKey(tctx, addr)
	if err != nil {
		return nil, t, huma.Error502BadGateway(fmt.Sprintf("fetch the host key from %s: %v", addr, err))
	}
	info := &sshkeys.HostKeyInfo{Key: sshkeys.MarshalHostKey(k), Type: k.Type(), Fingerprint: ssh.FingerprintSHA256(k), Pinned: t.HostKeyFingerprint}
	info.Matches = info.Pinned == info.Fingerprint
	return info, t, nil
}
