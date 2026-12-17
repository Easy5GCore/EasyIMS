package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/backup"
	"github.com/paulmataruso/easyims/internal/backupfmt"
	"github.com/paulmataruso/easyims/internal/backupsched"
	"github.com/paulmataruso/easyims/internal/backuptarget"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/sshkeys"
)

// Scheduled, off-host backups (ADR-0034). The settings, the targets and
// the last runs are JSON in app_settings; every secret (the stored
// passphrase, SFTP passwords and keys, S3 secret keys) is in the secret
// store and write-only in the API.

const (
	backupScheduleName = "backup.schedule"
	backupTargetsName  = "backup.targets"
	backupStateName    = "backup.schedule.state"
	// storedPassphrase is the secret-store name of the passphrase that
	// encrypts scheduled backups when the schedule uses one.
	storedPassphrase = "backup.schedule.passphrase"
	runHistoryKept   = 30
	schedulerTick    = 30 * time.Second
	// Encryption modes of scheduled backups.
	encPassphrase = "passphrase"
	encAge        = "age"
)

// ScheduleEntry is one backup kind's schedule.
type ScheduleEntry struct {
	backupsched.Schedule
	IncludeHistory bool     `json:"include_history" doc:"Full backups only: include call traces and job history (larger)"`
	Targets        []string `json:"targets" doc:"IDs of the targets each backup is copied to (none: kept on this host only)"`
}

// ScheduleEncryption says how backups made with nobody present are encrypted.
type ScheduleEncryption struct {
	Mode          string `json:"mode" enum:"passphrase,age" doc:"passphrase: a stored passphrase (the host can open its own backups). age: an age public key (the host can't)"`
	Recipient     string `json:"recipient,omitempty" maxLength:"2048" doc:"The age public key (age1...), one per line; the identity that opens the backups is kept elsewhere"`
	Passphrase    string `json:"passphrase,omitempty" maxLength:"1024" doc:"Write-only: sets the stored passphrase. Never returned"`
	PassphraseSet bool   `json:"passphrase_set" doc:"A passphrase is stored (read only)"`
}

// BackupScheduleSettings are the schedules of the Backup & restore page.
type BackupScheduleSettings struct {
	Full        ScheduleEntry      `json:"full"`
	Subscribers ScheduleEntry      `json:"subscribers"`
	Encryption  ScheduleEncryption `json:"encryption"`
}

func defaultSchedule(at string) ScheduleEntry {
	return ScheduleEntry{Schedule: backupsched.Schedule{Frequency: backupsched.Daily, Time: at}, Targets: []string{}}
}

func defaultScheduleSettings() BackupScheduleSettings {
	return BackupScheduleSettings{Full: defaultSchedule("02:30"), Subscribers: defaultSchedule("02:45"), Encryption: ScheduleEncryption{Mode: encPassphrase}}
}

// BackupTargetFields are a target's editable settings.
type BackupTargetFields struct {
	Name            string `json:"name" minLength:"1" maxLength:"64"`
	Type            string `json:"type" enum:"sftp,s3,path"`
	Enabled         bool   `json:"enabled" doc:"Disabled targets are skipped by scheduled backups"`
	KeepFull        int    `json:"keep_full" minimum:"0" maximum:"1000" doc:"Full backups kept on this target (0 keeps all); only this host's files are ever deleted"`
	KeepSubscribers int    `json:"keep_subscribers" minimum:"0" maximum:"1000" doc:"Subscriber backups kept on this target (0 keeps all)"`

	// SFTP.
	Host string `json:"host,omitempty" maxLength:"255" doc:"SFTP server"`
	Port int    `json:"port,omitempty" minimum:"0" maximum:"65535" doc:"SFTP port (22 when 0)"`
	User string `json:"user,omitempty" maxLength:"128" doc:"SFTP account"`
	Dir  string `json:"dir,omitempty" maxLength:"512" doc:"Remote directory (created when missing); relative to the account's start directory unless absolute"`
	Auth string `json:"auth,omitempty" enum:"key,password," doc:"key: EasyIMS generates an SSH key pair (add its public key to the account). password: a stored password"`

	// S3.
	Endpoint       string `json:"endpoint,omitempty" maxLength:"255" doc:"S3 endpoint: host[:port] or a URL (https unless http:// is given)"`
	Region         string `json:"region,omitempty" maxLength:"64"`
	Bucket         string `json:"bucket,omitempty" maxLength:"63"`
	Prefix         string `json:"prefix,omitempty" maxLength:"512" doc:"Folder inside the bucket"`
	PathStyle      bool   `json:"path_style,omitempty" doc:"Use path-style requests (MinIO and most self-hosted stores need it)"`
	AccessKey      string `json:"access_key,omitempty" maxLength:"256"`
	VerifyDownload *bool  `json:"verify_download,omitempty" doc:"Read each upload back and check its SHA-256 (default true; costs the download's traffic)"`

	// Local or mounted directory.
	Path string `json:"path,omitempty" maxLength:"512" doc:"Absolute directory on this host, for example a mounted NFS share or USB disk"`
}

// BackupTargetInput is a target to create or change. Secrets are
// write-only: empty keeps what is stored.
type BackupTargetInput struct {
	BackupTargetFields
	Password  string `json:"password,omitempty" maxLength:"1024" doc:"Write-only: the SFTP password (when the login is by password)"`
	SecretKey string `json:"secret_key,omitempty" maxLength:"1024" doc:"Write-only: the S3 secret key"`
}

// BackupTarget is an off-host (or mounted) place backups are copied to.
// Its secrets are write-only: the Set flags say whether they exist.
type BackupTarget struct {
	ID string `json:"id" doc:"Assigned when created"`
	BackupTargetFields
	PublicKey          string `json:"public_key,omitempty" doc:"The generated SSH public key (read only)"`
	AuthorizedKeysLine string `json:"authorized_keys_line,omitempty" doc:"The line to add to the account's authorized_keys (read only)"`
	HostKeyFingerprint string `json:"host_key_fingerprint,omitempty" doc:"The pinned server host key (read only; set by accepting it)"`
	PasswordSet        bool   `json:"password_set,omitempty" doc:"A password is stored (read only)"`
	SecretSet          bool   `json:"secret_set,omitempty" doc:"A secret key is stored (read only)"`

	LastTest *TargetTestRecord `json:"last_test,omitempty"`

	// HostKey is the pinned SFTP host key (authorized_keys format).
	HostKey string `json:"host_key,omitempty" hidden:"true"`
}

// TargetTestRecord is the outcome of the last "Test connection".
type TargetTestRecord struct {
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
}

func (t BackupTarget) verifyDownload() bool { return t.VerifyDownload == nil || *t.VerifyDownload }

func (t BackupTarget) secretName(what string) string { return "backup.target." + t.ID + "." + what }

// where describes the target for messages (no secrets).
func (t BackupTarget) where() string {
	switch t.Type {
	case backuptarget.KindSFTP:
		return fmt.Sprintf("sftp://%s@%s/%s", t.User, backuptargetAddr(t), strings.TrimPrefix(t.Dir, "/"))
	case backuptarget.KindS3:
		return fmt.Sprintf("%s/%s/%s", t.Endpoint, t.Bucket, backuptarget.NormalizePrefix(t.Prefix))
	}
	return t.Path
}

func backuptargetAddr(t BackupTarget) string {
	port := t.Port
	if port == 0 {
		port = 22
	}
	return sshkeys.HostAddr(t.Host, port)
}

// UploadResult is one target's outcome in a run.
type UploadResult struct {
	TargetID   string   `json:"target_id"`
	TargetName string   `json:"target_name"`
	OK         bool     `json:"ok"`
	Error      string   `json:"error,omitempty"`
	Verified   string   `json:"verified,omitempty" doc:"How the copy was verified"`
	SHA256     string   `json:"sha256,omitempty"`
	Pruned     []string `json:"pruned,omitempty" doc:"Old backups deleted from the target by its retention"`
	PruneError string   `json:"prune_error,omitempty"`
	Seconds    float64  `json:"seconds"`
}

// BackupRun is one scheduled or "run now" backup.
type BackupRun struct {
	Kind     string         `json:"kind" enum:"full,subscribers"`
	Trigger  string         `json:"trigger" enum:"schedule,manual" doc:"schedule: the timer; manual: Run now"`
	Started  time.Time      `json:"started"`
	Finished *time.Time     `json:"finished,omitempty" required:"false"`
	OK       bool           `json:"ok" doc:"The backup was made and every upload was verified"`
	Error    string         `json:"error,omitempty"`
	JobID    uint64         `json:"job_id,omitempty"`
	Name     string         `json:"name,omitempty" doc:"The backup file"`
	Size     int64          `json:"size,omitempty"`
	Uploads  []UploadResult `json:"uploads"`
}

type kindState struct {
	// LastSlot is the latest slot a run was started for: it keeps a run
	// from starting twice and survives restarts.
	LastSlot time.Time  `json:"last_slot"`
	Since    time.Time  `json:"since"`
	LastRun  *BackupRun `json:"last_run,omitempty"`
	LastGood *BackupRun `json:"last_good,omitempty"`
}

type scheduleState struct {
	Full        kindState   `json:"full"`
	Subscribers kindState   `json:"subscribers"`
	History     []BackupRun `json:"history"`
}

func (st *scheduleState) kind(k string) *kindState {
	if k == backupfmt.KindSubscribers {
		return &st.Subscribers
	}
	return &st.Full
}

// BackupKindStatus is one schedule's status.
type BackupKindStatus struct {
	Kind     string     `json:"kind" enum:"full,subscribers"`
	Enabled  bool       `json:"enabled"`
	Running  bool       `json:"running"`
	NextRun  *time.Time `json:"next_run,omitempty" required:"false" doc:"The next scheduled run (local time of this host)"`
	LastRun  *BackupRun `json:"last_run,omitempty" required:"false"`
	LastGood *BackupRun `json:"last_good,omitempty" required:"false" doc:"The last run that made a backup and uploaded it everywhere it should"`
	Stale    bool       `json:"stale" doc:"The last good backup is older than twice the interval"`
	Problems []string   `json:"problems"`
}

// BackupStatus is what the Overview card, the Health page and the Backup
// page show.
type BackupStatus struct {
	Now      time.Time          `json:"now"`
	Timezone string             `json:"timezone" doc:"The time zone schedules run in (this host's)"`
	Kinds    []BackupKindStatus `json:"kinds"`
	// LastGood is the newest good backup of any kind, scheduled or not
	// when no schedule is enabled (a manual full backup stored here).
	LastGood *time.Time `json:"last_good,omitempty" required:"false"`
	// Attention is true when a schedule is stale or its last run failed.
	Attention bool     `json:"attention"`
	Problems  []string `json:"problems"`
}

type backupRuntime struct {
	mu      sync.Mutex // guards the stored state and running
	running map[string]bool
}

func (b *backupRuntime) claim(kind string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running == nil {
		b.running = map[string]bool{}
	}
	if b.running[kind] {
		return false
	}
	b.running[kind] = true
	return true
}

func (b *backupRuntime) release(kind string) {
	b.mu.Lock()
	delete(b.running, kind)
	b.mu.Unlock()
}

func (b *backupRuntime) isRunning(kind string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.running[kind]
}

// --- storage ---

func (s *Server) getSetting(ctx context.Context, name string, v any) (bool, error) {
	if s.d.DB == nil {
		return false, nil
	}
	var raw string
	err := s.d.DB.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), v)
}

func (s *Server) putSetting(ctx context.Context, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.d.DB.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, name, string(b))
	return err
}

func (s *Server) scheduleSettings(ctx context.Context) (BackupScheduleSettings, error) {
	out := defaultScheduleSettings()
	if _, err := s.getSetting(ctx, backupScheduleName, &out); err != nil {
		return defaultScheduleSettings(), err
	}
	if out.Full.Targets == nil {
		out.Full.Targets = []string{}
	}
	if out.Subscribers.Targets == nil {
		out.Subscribers.Targets = []string{}
	}
	if out.Encryption.Mode == "" {
		out.Encryption.Mode = encPassphrase
	}
	out.Encryption.Passphrase = ""
	out.Encryption.PassphraseSet = false
	if s.d.Secrets != nil {
		if _, err := s.d.Secrets.Get(ctx, storedPassphrase); err == nil {
			out.Encryption.PassphraseSet = true
		}
	}
	return out, nil
}

func (s *Server) backupTargets(ctx context.Context) ([]BackupTarget, error) {
	out := []BackupTarget{}
	if _, err := s.getSetting(ctx, backupTargetsName, &out); err != nil {
		return nil, err
	}
	for i := range out {
		t := &out[i]
		if t.Type == backuptarget.KindSFTP && t.HostKey != "" {
			if k, err := sshkeys.ParseHostKey(t.HostKey); err == nil {
				t.HostKeyFingerprint = fingerprintOf(k)
			}
		}
		if s.d.Secrets != nil {
			_, e1 := s.d.Secrets.Get(ctx, t.secretName("password"))
			t.PasswordSet = e1 == nil
			_, e2 := s.d.Secrets.Get(ctx, t.secretName("secret_key"))
			t.SecretSet = e2 == nil
		}
		if t.Type == backuptarget.KindSFTP && t.Auth == "key" && t.PublicKey != "" {
			t.AuthorizedKeysLine = sshkeys.AuthorizedKeysLine(t.PublicKey, "easyims-backup-"+t.ID)
		}
	}
	return out, nil
}

func findTarget(ts []BackupTarget, id string) (BackupTarget, int) {
	for i, t := range ts {
		if t.ID == id {
			return t, i
		}
	}
	return BackupTarget{}, -1
}

func (s *Server) loadState(ctx context.Context) (scheduleState, error) {
	var st scheduleState
	_, err := s.getSetting(ctx, backupStateName, &st)
	return st, err
}

// updateState changes the stored state under the lock.
func (s *Server) updateState(ctx context.Context, fn func(*scheduleState)) error {
	s.bk.mu.Lock()
	defer s.bk.mu.Unlock()
	st, err := s.loadState(ctx)
	if err != nil {
		return err
	}
	fn(&st)
	return s.putSetting(ctx, backupStateName, st)
}

func randomTargetID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "t" + hex.EncodeToString(b)
}

// --- opening targets ---

// openTarget connects to a target, reading its secrets from the secret
// store.
func (s *Server) openTarget(ctx context.Context, t BackupTarget) (backuptarget.Target, error) {
	get := func(what string) string {
		if s.d.Secrets == nil {
			return ""
		}
		v, _ := s.d.Secrets.Get(ctx, t.secretName(what))
		return v
	}
	switch t.Type {
	case backuptarget.KindSFTP:
		port := t.Port
		if port == 0 {
			port = 22
		}
		cfg := backuptarget.SFTPConfig{Host: t.Host, Port: port, User: t.User, Dir: t.Dir, HostKey: t.HostKey}
		if t.Auth == "key" {
			cfg.PrivateKey = get("ssh_key")
			if cfg.PrivateKey == "" {
				return nil, errors.New("this target has no SSH key: rotate its key")
			}
		} else {
			cfg.Password = get("password")
		}
		tg, err := backuptarget.DialSFTP(ctx, cfg)
		return tg, explainTargetErr(err)
	case backuptarget.KindS3:
		return backuptarget.DialS3(backuptarget.S3Config{Endpoint: t.Endpoint, Region: t.Region, Bucket: t.Bucket, Prefix: t.Prefix, PathStyle: t.PathStyle,
			AccessKey: t.AccessKey, SecretKey: get("secret_key"), VerifyDownload: t.verifyDownload()})
	case backuptarget.KindPath:
		return backuptarget.NewPath(s.d.Agent, t.Path), nil
	}
	return nil, fmt.Errorf("unknown target type %q", t.Type)
}

func explainTargetErr(err error) error {
	if err == nil {
		return nil
	}
	var mm *sshkeys.HostKeyMismatchError
	switch {
	case errors.As(err, &mm):
		return fmt.Errorf("%w (accept the new host key on the target's page after checking it is expected)", err)
	case errors.Is(err, sshkeys.ErrNoHostKey):
		return fmt.Errorf("%w (use Fetch host key on the target)", err)
	case strings.Contains(err.Error(), "unable to authenticate"):
		return fmt.Errorf("the server refused the login (wrong user, password or SSH key): %w", err)
	}
	return err
}

// --- running a backup ---

var errBackupBusy = errors.New("a backup of this kind is already running")

// scheduledSecret returns what encrypts scheduled backups: the stored
// passphrase, or the age public key.
func (s *Server) scheduledRecipients(ctx context.Context, cfg BackupScheduleSettings) (pass, recipient string, err error) {
	if cfg.Encryption.Mode == encAge {
		if _, err := backupfmt.ParseRecipients(cfg.Encryption.Recipient); err != nil {
			return "", "", fmt.Errorf("the age public key is not valid: %w", err)
		}
		return "", cfg.Encryption.Recipient, nil
	}
	if s.d.Secrets == nil {
		return "", "", errors.New("the secret store is not available")
	}
	p, err := s.d.Secrets.Get(ctx, storedPassphrase)
	if errors.Is(err, secretstore.ErrNotFound) {
		return "", "", errors.New("no passphrase is stored for scheduled backups: set one (or switch to an age public key) under Schedules")
	}
	if err != nil {
		return "", "", err
	}
	return p, "", nil
}

// startScheduledBackup starts a backup job for kind with the stored
// encryption, copying it to the schedule's targets.
func (s *Server) startScheduledBackup(ctx context.Context, kind, trigger string, createdByID uint64, actor audit.Actor) (uint64, error) {
	cfg, err := s.scheduleSettings(ctx)
	if err != nil {
		return 0, err
	}
	entry := cfg.Full
	if kind == backupfmt.KindSubscribers {
		entry = cfg.Subscribers
	}
	pass, recipient, err := s.scheduledRecipients(ctx, cfg)
	if err != nil {
		return 0, err
	}
	targets, err := s.backupTargets(ctx)
	if err != nil {
		return 0, err
	}
	var chosen []BackupTarget
	for _, id := range entry.Targets {
		if t, i := findTarget(targets, id); i >= 0 && t.Enabled {
			chosen = append(chosen, t)
		}
	}
	local, err := s.backupSettings(ctx)
	if err != nil {
		return 0, err
	}
	if !s.bk.claim(kind) {
		return 0, errBackupBusy
	}
	releaseOnce := sync.OnceFunc(func() { s.bk.release(kind) })

	createdBy := "schedule"
	if trigger == "manual" {
		createdBy = actor.Name
	}
	run := &BackupRun{Kind: kind, Trigger: trigger, Started: time.Now().UTC(), Uploads: []UploadResult{}}
	var info *agentapi.BackupInfo
	// idReady closes once the job's id is known (the job may finish first).
	idReady := make(chan struct{})
	// finish records the run (once) and frees the kind.
	finish := func(err error) {
		defer releaseOnce()
		<-idReady
		now := time.Now().UTC()
		run.Finished = &now
		run.OK = err == nil
		if err != nil {
			run.Error = err.Error()
		}
		if info != nil {
			run.Name, run.Size = info.Name, info.Size
		}
		if serr := s.updateState(context.WithoutCancel(ctx), func(st *scheduleState) {
			ks := st.kind(kind)
			cp := *run
			ks.LastRun = &cp
			if run.OK {
				ks.LastGood = &cp
			}
			st.History = append([]BackupRun{cp}, st.History...)
			if len(st.History) > runHistoryKept {
				st.History = st.History[:runHistoryKept]
			}
		}); serr != nil {
			s.d.Log.Error("recording a backup run failed", "err", serr)
		}
		e := audit.Entry{Actor: actor, Action: "backup.run", TargetType: "backup", TargetID: run.Name,
			Details: map[string]any{"kind": kind, "trigger": trigger, "uploads": len(run.Uploads), "job": run.JobID}}
		if err != nil {
			e.Result, e.Error = audit.ResultFailure, err.Error()
		}
		s.auditWrite(ctx, e)
	}

	title := "Scheduled full backup"
	if kind == backupfmt.KindSubscribers {
		title = "Scheduled subscriber backup"
	}
	if trigger == "manual" {
		title = strings.Replace(title, "Scheduled", "Run now:", 1)
	}
	makeStep := func(sc *jobs.StepContext) error {
		if pass != "" {
			sc.Log.Secret("passphrase", pass)
		}
		var err error
		if kind == backupfmt.KindSubscribers {
			rec, rerr := recipientsFor(pass, recipient)
			if rerr != nil {
				finish(rerr)
				return rerr
			}
			info, err = s.makeSubscriberBackup(sc, rec, createdBy, actor)
			if err != nil {
				finish(err)
				return err
			}
		} else {
			info, err = s.d.Agent.CreateBackup(sc, agentapi.BackupCreateRequest{Passphrase: pass, Recipient: recipient, IncludeHistory: entry.IncludeHistory,
				CreatedBy: createdBy, Keep: local.KeepFull}, func(pr agentapi.BackupProgress) {
				if pr.Message != "" {
					sc.Detail(pr.Message)
				}
			})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Actor: actor, Action: "backup.create", TargetType: "backup", TargetID: "full", Result: audit.ResultFailure, Error: err.Error()})
				finish(err)
				return err
			}
			s.auditWrite(ctx, audit.Entry{Actor: actor, Action: "backup.create", TargetType: "backup", TargetID: info.Name,
				Details: map[string]any{"kind": info.Kind, "size": info.Size, "sha256": info.SHA256, "include_history": entry.IncludeHistory, "counts": info.Counts, "trigger": trigger}})
		}
		sc.Detail(fmt.Sprintf("%s (%s)", info.Name, humanBytes(info.Size)))
		if len(chosen) == 0 {
			finish(nil)
		}
		return nil
	}
	steps := []jobs.Step{{Name: "Make the backup and keep it on this host", Do: makeStep}}
	if len(chosen) > 0 {
		steps = append(steps, jobs.Step{Name: fmt.Sprintf("Copy it to %d target(s) and verify each copy (size and SHA-256)", len(chosen)), Do: func(sc *jobs.StepContext) error {
			run.Uploads = s.uploadBackup(sc, info, chosen, actor)
			var failed []string
			for _, u := range run.Uploads {
				if !u.OK {
					failed = append(failed, u.TargetName+": "+u.Error)
				}
			}
			if len(failed) > 0 {
				err := fmt.Errorf("%d of %d upload(s) failed: %s", len(failed), len(run.Uploads), strings.Join(failed, "; "))
				finish(err)
				return err
			}
			finish(nil)
			return nil
		}})
	}
	// The run is on record while it runs, so a restart in the middle shows.
	started := *run
	if err := s.updateState(ctx, func(st *scheduleState) { st.kind(kind).LastRun = &started }); err != nil {
		close(idReady)
		releaseOnce()
		return 0, err
	}
	id, err := s.d.Jobs.Start(ctx, jobs.Spec{Kind: "backup." + kind, Title: title, CreatedBy: createdByID, Trigger: trigger,
		Input: map[string]any{"kind": kind, "trigger": trigger, "include_history": entry.IncludeHistory, "targets": len(chosen), "encryption": cfg.Encryption.Mode},
		Steps: steps, Result: func(*jobs.StepContext) any { return info }})
	if err != nil {
		close(idReady)
		releaseOnce()
		return 0, err
	}
	run.JobID = id
	close(idReady)
	return id, nil
}

func recipientsFor(pass, recipient string) (backupfmt.Recipients, error) {
	if recipient != "" {
		return backupfmt.ParseRecipients(recipient)
	}
	return backupfmt.PassphraseRecipients(pass)
}

// uploadBackup copies a stored backup to each target, verifies the copy
// and applies the target's retention. One target failing doesn't stop the
// others.
func (s *Server) uploadBackup(sc *jobs.StepContext, info *agentapi.BackupInfo, targets []BackupTarget, actor audit.Actor) []UploadResult {
	out := make([]UploadResult, 0, len(targets))
	for _, t := range targets {
		start := time.Now()
		r := UploadResult{TargetID: t.ID, TargetName: t.Name}
		err := func() error {
			tg, err := s.openTarget(sc, t)
			if err != nil {
				return err
			}
			defer tg.Close()
			body, size, err := s.d.Agent.OpenBackup(sc, info.Name, "")
			if err != nil {
				return fmt.Errorf("read the backup from this host: %w", err)
			}
			defer body.Close()
			if size <= 0 {
				size = info.Size
			}
			st, err := tg.Put(sc, info.Name, body, size, info.SHA256)
			if err != nil {
				return err
			}
			r.Verified, r.SHA256 = st.Method, st.SHA256
			keep := t.KeepFull
			if info.Kind == backupfmt.KindSubscribers {
				keep = t.KeepSubscribers
			}
			host, _ := os.Hostname()
			pruned, perr := backuptarget.Prune(sc, tg, host, info.Kind, keep)
			r.Pruned = pruned
			if perr != nil {
				// The copy is good; a retention problem is a warning.
				r.PruneError = perr.Error()
			}
			return nil
		}()
		r.Seconds = time.Since(start).Seconds()
		e := audit.Entry{Actor: actor, Action: "backup.upload", TargetType: "backup", TargetID: info.Name,
			Details: map[string]any{"target": t.Name, "type": t.Type, "size": info.Size, "pruned": len(r.Pruned)}}
		if err != nil {
			r.Error = err.Error()
			e.Result, e.Error = audit.ResultFailure, err.Error()
			sc.Detail(fmt.Sprintf("%s: FAILED: %s", t.Name, err))
		} else {
			r.OK = true
			msg := fmt.Sprintf("%s: stored and verified (%s)", t.Name, r.Verified)
			if len(r.Pruned) > 0 {
				msg += fmt.Sprintf("; retention deleted %d older file(s)", len(r.Pruned))
			}
			if r.PruneError != "" {
				msg += "; retention problem: " + r.PruneError
			}
			sc.Detail(msg)
		}
		s.auditWrite(sc, e)
		out = append(out, r)
	}
	return out
}

// --- the scheduler ---

// RunBackupSchedule starts due scheduled backups until ctx ends. It also
// marks a run that was interrupted by a restart as failed.
func (s *Server) RunBackupSchedule(ctx context.Context) {
	// Let the rest of the service come up (the agent, the restored
	// database after a restore) before the first look.
	select {
	case <-ctx.Done():
		return
	case <-time.After(20 * time.Second):
	}
	s.markInterruptedRuns(ctx)
	t := time.NewTicker(schedulerTick)
	defer t.Stop()
	for {
		s.scheduleTick(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) markInterruptedRuns(ctx context.Context) {
	err := s.updateState(ctx, func(st *scheduleState) {
		now := time.Now().UTC()
		for _, k := range []string{backupfmt.KindFull, backupfmt.KindSubscribers} {
			ks := st.kind(k)
			if ks.LastRun != nil && ks.LastRun.Finished == nil {
				ks.LastRun.Finished, ks.LastRun.Error = &now, "interrupted: EasyIMS restarted while the backup was running"
			}
		}
	})
	if err != nil {
		s.d.Log.Warn("backup schedule: reading the state failed", "err", err)
	}
}

// scheduleTick starts what is due at now.
func (s *Server) scheduleTick(ctx context.Context, now time.Time) {
	cfg, err := s.scheduleSettings(ctx)
	if err != nil {
		s.d.Log.Warn("backup schedule: reading the settings failed", "err", err)
		return
	}
	for _, kind := range []string{backupfmt.KindFull, backupfmt.KindSubscribers} {
		entry := cfg.Full
		if kind == backupfmt.KindSubscribers {
			entry = cfg.Subscribers
		}
		if !entry.Enabled {
			continue
		}
		var slot time.Time
		var due bool
		// Marking the slot before the run starts makes a restart in the
		// middle of it (or a failure to start) wait for the next slot.
		if err := s.updateState(ctx, func(st *scheduleState) {
			ks := st.kind(kind)
			slot, due = entry.Due(now, ks.LastSlot)
			if due {
				ks.LastSlot = slot
			}
		}); err != nil {
			s.d.Log.Warn("backup schedule: reading the state failed", "err", err)
			return
		}
		if !due {
			continue
		}
		s.d.Log.Info("backup schedule: starting", "kind", kind, "slot", slot)
		if _, err := s.startScheduledBackup(ctx, kind, "schedule", 0, audit.SystemActor); err != nil {
			s.d.Log.Warn("backup schedule: the backup didn't start", "kind", kind, "err", err)
			run := BackupRun{Kind: kind, Trigger: "schedule", Started: time.Now().UTC(), Uploads: []UploadResult{}, Error: "didn't start: " + err.Error()}
			fin := run.Started
			run.Finished = &fin
			_ = s.updateState(ctx, func(st *scheduleState) {
				cp := run
				st.kind(kind).LastRun = &cp
				st.History = append([]BackupRun{cp}, st.History...)
				if len(st.History) > runHistoryKept {
					st.History = st.History[:runHistoryKept]
				}
			})
			s.auditWrite(ctx, audit.Entry{Actor: audit.SystemActor, Action: "backup.run", TargetType: "backup", TargetID: kind, Result: audit.ResultFailure, Error: err.Error(),
				Details: map[string]any{"kind": kind, "trigger": "schedule"}})
		}
	}
}

// --- status ---

func (s *Server) backupStatus(ctx context.Context, now time.Time) (*BackupStatus, error) {
	cfg, err := s.scheduleSettings(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.loadState(ctx)
	if err != nil {
		return nil, err
	}
	local := now.In(time.Local)
	out := &BackupStatus{Now: local, Timezone: local.Location().String(), Kinds: []BackupKindStatus{}, Problems: []string{}}
	for _, kind := range []string{backupfmt.KindFull, backupfmt.KindSubscribers} {
		entry := cfg.Full
		label := "Full backup"
		if kind == backupfmt.KindSubscribers {
			entry, label = cfg.Subscribers, "Subscriber backup"
		}
		ks := st.kind(kind)
		k := BackupKindStatus{Kind: kind, Enabled: entry.Enabled, Running: s.bk.isRunning(kind), LastRun: ks.LastRun, LastGood: ks.LastGood, Problems: []string{}}
		if entry.Enabled {
			if n := entry.Next(local); !n.IsZero() {
				k.NextRun = &n
			}
			var good time.Time
			if ks.LastGood != nil && ks.LastGood.Finished != nil {
				good = *ks.LastGood.Finished
			}
			k.Stale = entry.Stale(now, good, ks.Since)
			if k.Stale {
				if good.IsZero() {
					k.Problems = append(k.Problems, fmt.Sprintf("%s: scheduled but no backup has succeeded yet", label))
				} else {
					k.Problems = append(k.Problems, fmt.Sprintf("%s: the last good one is from %s, more than twice the interval ago", label, good.In(time.Local).Format("2006-01-02 15:04")))
				}
			}
			if lr := ks.LastRun; lr != nil && lr.Finished != nil && !lr.OK {
				for _, u := range lr.Uploads {
					if !u.OK {
						k.Problems = append(k.Problems, fmt.Sprintf("%s: the last upload to %s failed: %s", label, u.TargetName, u.Error))
					}
				}
				if len(lr.Uploads) == 0 || allUploadsOK(lr.Uploads) {
					k.Problems = append(k.Problems, fmt.Sprintf("%s: the last run failed: %s", label, lr.Error))
				}
			}
		}
		out.Problems = append(out.Problems, k.Problems...)
		out.Kinds = append(out.Kinds, k)
	}
	out.Attention = len(out.Problems) > 0
	// The newest good full backup: a scheduled one, else any stored here.
	var newest time.Time
	if g := st.Full.LastGood; g != nil && g.Finished != nil {
		newest = *g.Finished
	}
	if s.d.Agent != nil {
		if all, err := s.d.Agent.Backups(ctx); err == nil {
			for _, b := range all {
				if b.Kind == backupfmt.KindFull && b.Label == "" && b.Created.After(newest) {
					newest = b.Created
				}
			}
		}
	}
	if !newest.IsZero() {
		out.LastGood = &newest
	}
	return out, nil
}

func allUploadsOK(us []UploadResult) bool {
	for _, u := range us {
		if !u.OK {
			return false
		}
	}
	return true
}

// validateTarget checks a target's editable fields.
func validateTarget(t *BackupTarget) error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return errors.New("give the target a name")
	}
	switch t.Type {
	case backuptarget.KindSFTP:
		t.Host = strings.TrimSpace(t.Host)
		if t.Host == "" || strings.ContainsAny(t.Host, " /\\@") {
			return errors.New("the SFTP server must be a host name or IP address")
		}
		if t.User == "" || strings.ContainsAny(t.User, " :/\x00") {
			return errors.New("give the SFTP account name")
		}
		if t.Port == 0 {
			t.Port = 22
		}
		if t.Auth != "key" && t.Auth != "password" {
			return errors.New("choose how to log in: an SSH key or a password")
		}
		if strings.ContainsAny(t.Dir, "\x00\n\r") {
			return errors.New("the remote directory has invalid characters")
		}
	case backuptarget.KindS3:
		if _, _, err := backuptarget.ParseEndpoint(t.Endpoint); err != nil {
			return err
		}
		if len(t.Bucket) < 3 || strings.ContainsAny(t.Bucket, " /\\") {
			return errors.New("give the bucket name (3 to 63 characters, no slashes)")
		}
		if t.AccessKey == "" {
			return errors.New("give the access key")
		}
		if strings.ContainsAny(t.Prefix, "\x00\n\r") {
			return errors.New("the prefix has invalid characters")
		}
	case backuptarget.KindPath:
		if err := backup.CheckTargetPath(t.Path, backup.DefaultDir); err != nil {
			return errors.New(strings.TrimPrefix(err.Error(), "invalid request: "))
		}
	default:
		return errors.New("the target type must be sftp, s3 or path")
	}
	return nil
}

// ensureTargetIDsExist drops target IDs that no longer exist.
func filterTargetIDs(ids []string, ts []BackupTarget) []string {
	out := []string{}
	for _, id := range ids {
		if _, i := findTarget(ts, id); i >= 0 && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func fingerprintOf(k ssh.PublicKey) string { return ssh.FingerprintSHA256(k) }

// backupHealth is the Health page's "Scheduled backups" function: shown
// when a schedule is enabled, a warning when the last good backup is
// stale or the last upload failed.
func (s *Server) backupHealth(ctx context.Context) *ims.NFHealth {
	st, err := s.backupStatus(ctx, time.Now())
	if err != nil {
		return nil
	}
	fn := &ims.NFHealth{Key: "backup", Name: "Scheduled backups", Status: "ok", Units: []ims.UnitBrief{}, Metrics: []ims.Metric{}, Problems: []string{},
		Group: ims.GroupPlatform, Checks: []ims.HealthCheck{}, Listeners: []ims.SocketBrief{}, Logs: []ims.HealthLogLine{}}
	enabled := false
	for _, k := range st.Kinds {
		if !k.Enabled {
			continue
		}
		enabled = true
		label := "Full backup"
		if k.Kind == backupfmt.KindSubscribers {
			label = "Subscriber backup"
		}
		m := ims.Metric{Label: label + ": last good", Value: "never"}
		if k.LastGood != nil && k.LastGood.Finished != nil {
			m.Value = k.LastGood.Finished.In(time.Local).Format("2006-01-02 15:04")
		}
		if k.Stale {
			m.Tone = "warn"
		}
		fn.Metrics = append(fn.Metrics, m)
		if k.NextRun != nil {
			fn.Metrics = append(fn.Metrics, ims.Metric{Label: label + ": next run", Value: k.NextRun.Format("2006-01-02 15:04")})
		}
	}
	if !enabled {
		return nil
	}
	if st.Attention {
		fn.Status, fn.Problems = "warn", st.Problems
	}
	return fn
}
