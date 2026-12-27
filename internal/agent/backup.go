package agent

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/backup"
	"github.com/paulmataruso/easyims/internal/backupfmt"
)

// Uploads may not exceed this, whatever the configured limit.
const maxUploadLimit = 256 << 30

// SetBackup enables the backup endpoints.
func (s *Server) SetBackup(e *backup.Engine) { s.backup = e }

func (s *Server) backupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/backup/list", s.withBackup(s.handleBackupList))
	mux.HandleFunc("POST /v1/backup/create", s.withBackup(s.handleBackupCreate))
	mux.HandleFunc("POST /v1/backup/store", s.withBackup(s.handleBackupStore))
	mux.HandleFunc("POST /v1/backup/upload", s.withBackup(s.handleBackupUpload))
	mux.HandleFunc("GET /v1/backup/download", s.withBackup(s.handleBackupDownload))
	mux.HandleFunc("POST /v1/backup/delete", s.withBackup(s.handleBackupDelete))
	mux.HandleFunc("POST /v1/backup/prune", s.withBackup(s.handleBackupPrune))
	mux.HandleFunc("POST /v1/backup/inspect", s.withBackup(s.handleBackupInspect))
	mux.HandleFunc("GET /v1/backup/items", s.withBackup(s.handleBackupItems))
	mux.HandleFunc("GET /v1/backup/item", s.withBackup(s.handleBackupItem))
	mux.HandleFunc("POST /v1/backup/discard", s.withBackup(s.handleBackupDiscard))
	mux.HandleFunc("POST /v1/backup/restore", s.withBackup(s.handleRestoreStart))
	s.targetRoutes(mux)
	mux.HandleFunc("GET /v1/backup/restore/status", s.withBackup(s.handleRestoreStatus))
	mux.HandleFunc("POST /v1/backup/restore/report", s.withBackup(s.handleRestoreReport))
}

func (s *Server) withBackup(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.backup == nil {
			writeErr(w, http.StatusServiceUnavailable, "unavailable", errors.New("backups are not set up in this agent"))
			return
		}
		h(w, r)
	}
}

// backupErr maps a backup error to a status and code.
func backupErr(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	switch {
	case errors.Is(err, backup.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not_found", err)
	case errors.Is(err, backup.ErrBusy):
		writeErr(w, http.StatusConflict, "busy", err)
	case errors.Is(err, backup.ErrTooLarge), errors.Is(err, backupfmt.ErrTooLarge), errors.As(err, &maxErr):
		writeErr(w, http.StatusRequestEntityTooLarge, "too_large", err)
	case errors.Is(err, backupfmt.ErrPassphrase):
		writeErr(w, http.StatusBadRequest, "passphrase", err)
	case errors.Is(err, backupfmt.ErrNotBackup), errors.Is(err, backupfmt.ErrNewerFormat), errors.Is(err, backup.ErrInvalid):
		writeErr(w, http.StatusBadRequest, "invalid", err)
	case errors.Is(err, backupfmt.ErrChecksum):
		writeErr(w, http.StatusUnprocessableEntity, "corrupt", err)
	default:
		writeErr(w, http.StatusInternalServerError, "failed", err)
	}
}

func (s *Server) handleBackupList(w http.ResponseWriter, _ *http.Request) {
	list, err := s.backup.List()
	if err != nil {
		backupErr(w, err)
		return
	}
	writeJSON(w, list)
}

// handleBackupCreate makes a full backup, streaming its progress as JSON
// lines; the last line holds the result or the error.
func (s *Server) handleBackupCreate(w http.ResponseWriter, r *http.Request) {
	var req agentapi.BackupCreateRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	if _, err := (backup.CreateOptions{Passphrase: req.Passphrase, Recipient: req.Recipient}).Recipients(); err != nil {
		backupErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	var mu sync.Mutex
	enc := json.NewEncoder(w)
	flusher, _ := w.(http.Flusher)
	send := func(p agentapi.BackupProgress) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(p)
		if flusher != nil {
			flusher.Flush()
		}
	}
	info, err := s.backup.Create(r.Context(), backup.CreateOptions{Passphrase: req.Passphrase, Recipient: req.Recipient, IncludeHistory: req.IncludeHistory, IncludeMMSContent: req.IncludeMMSContent, CreatedBy: req.CreatedBy}, send)
	if err != nil {
		s.log.Warn("agent: backup failed", "err", err)
		send(agentapi.BackupProgress{Stage: "failed", Error: err.Error()})
		return
	}
	if req.Keep > 0 {
		if removed, err := s.backup.Prune(backupfmt.KindFull, req.Keep); err != nil {
			s.log.Warn("agent: pruning backups failed", "err", err)
		} else if len(removed) > 0 {
			s.log.Info("agent: old backups deleted", "names", removed)
			send(agentapi.BackupProgress{Stage: "prune", Message: fmt.Sprintf("Deleted %d older backup(s) (keeping the last %d)", len(removed), req.Keep)})
		}
	}
	s.log.Info("agent: backup made", "name", info.Name, "size", info.Size)
	send(agentapi.BackupProgress{Stage: "done", Info: info})
}

func (s *Server) handleBackupStore(w http.ResponseWriter, r *http.Request) {
	raw, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Backup-Info"))
	var info agentapi.BackupInfo
	if err == nil {
		err = json.Unmarshal(raw, &info)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", fmt.Errorf("bad backup summary: %w", err))
		return
	}
	out, err := s.backup.Store(info, r.Body, 1<<30)
	if err != nil {
		backupErr(w, err)
		return
	}
	s.log.Info("agent: backup stored", "name", out.Name, "size", out.Size)
	writeJSON(w, out)
}

func (s *Server) handleBackupUpload(w http.ResponseWriter, r *http.Request) {
	limit, err := strconv.ParseInt(r.URL.Query().Get("limit"), 10, 64)
	if err != nil || limit <= 0 || limit > maxUploadLimit {
		limit = maxUploadLimit
	}
	up, err := s.backup.Upload(r.Body, limit)
	if err != nil {
		backupErr(w, err)
		return
	}
	writeJSON(w, up)
}

func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	f, err := s.backup.Open(r.URL.Query().Get("name"), r.URL.Query().Get("upload"))
	if err != nil {
		backupErr(w, err)
		return
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = io.Copy(w, f)
}

func (s *Server) handleBackupDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   string `json:"name"`
		Upload string `json:"upload"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	var err error
	if req.Upload != "" {
		err = s.backup.DeleteUpload(req.Upload)
	} else {
		err = s.backup.Delete(req.Name)
		if err == nil {
			s.log.Info("agent: backup deleted", "name", req.Name)
		}
	}
	if err != nil {
		backupErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleBackupDiscard forgets a verified backup whose preview was closed.
func (s *Server) handleBackupDiscard(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Stage string `json:"stage"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	if err := s.backup.DiscardStage(req.Stage); err != nil {
		backupErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleBackupPrune(w http.ResponseWriter, r *http.Request) {
	var req agentapi.BackupPruneRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	removed, err := s.backup.Prune(req.Kind, req.Keep)
	if err != nil {
		backupErr(w, err)
		return
	}
	if removed == nil {
		removed = []string{}
	}
	writeJSON(w, removed)
}

func (s *Server) handleBackupInspect(w http.ResponseWriter, r *http.Request) {
	var req agentapi.BackupInspectRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	out, err := s.backup.Inspect(r.Context(), req.Upload, req.Name, req.Passphrase)
	if err != nil {
		backupErr(w, err)
		return
	}
	writeJSON(w, out)
}

// handleBackupItems lists what restoring a staged backup would change
// (a mock restore: nothing is restored or loaded anywhere).
func (s *Server) handleBackupItems(w http.ResponseWriter, r *http.Request) {
	out, err := s.backup.Items(r.Context(), r.URL.Query().Get("stage"))
	if err != nil {
		backupErr(w, err)
		return
	}
	writeJSON(w, out)
}

// handleBackupItem renders one item of a staged backup on both sides.
func (s *Server) handleBackupItem(w http.ResponseWriter, r *http.Request) {
	out, err := s.backup.Item(r.Context(), r.URL.Query().Get("stage"), r.URL.Query().Get("id"))
	if err != nil {
		backupErr(w, err)
		return
	}
	writeJSON(w, out)
}

func (s *Server) handleRestoreStart(w http.ResponseWriter, r *http.Request) {
	var req agentapi.RestoreStartRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	// A full restore replaces the databases and the files under both nodes
	// of a pair (the standby's replica would diverge, the peer's identity
	// would be restored onto this node): leave the pair first, restore,
	// then pair again.
	if n, err := haNode(); err != nil || n != nil {
		writeErr(w, http.StatusConflict, "ha_paired", fmt.Errorf("this node is part of a high-availability pair: dissolve the pair (or leave it) before a full restore, then pair again"))
		return
	}
	out, err := s.backup.StartRestore(req)
	if err != nil {
		backupErr(w, err)
		return
	}
	s.log.Warn("agent: full restore started", "id", out.ID, "actor", req.Actor)
	writeJSON(w, out)
}

func (s *Server) handleRestoreStatus(w http.ResponseWriter, _ *http.Request) {
	st, err := s.backup.Status()
	if err != nil {
		backupErr(w, err)
		return
	}
	writeJSON(w, st)
}

func (s *Server) handleRestoreReport(w http.ResponseWriter, r *http.Request) {
	var req agentapi.RestoreReport
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	st, err := s.backup.Report(req)
	if err != nil {
		backupErr(w, err)
		return
	}
	writeJSON(w, st)
}
