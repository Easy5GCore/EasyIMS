package agent

import (
	"io"
	"net/http"
	"strconv"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/backup"
)

// Local and mounted-path backup targets (ADR-0034): easyims-api is
// sandboxed, so the agent writes the copies.
func (s *Server) targetRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/backup/target/put", s.withBackup(s.handleTargetPut))
	mux.HandleFunc("GET /v1/backup/target/get", s.withBackup(s.handleTargetGet))
	mux.HandleFunc("POST /v1/backup/target/test", s.withBackup(s.handleTargetDir("test")))
	mux.HandleFunc("POST /v1/backup/target/list", s.withBackup(s.handleTargetDir("list")))
	mux.HandleFunc("POST /v1/backup/target/delete", s.withBackup(s.handleTargetDir("delete")))
}

func (s *Server) handleTargetPut(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	size, err := backup.ParseSize(q.Get("size"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	sum, err := s.backup.TargetPut(q.Get("dir"), q.Get("name"), size, q.Get("sha256"), r.Body)
	if err != nil {
		backupErr(w, err)
		return
	}
	s.log.Info("agent: backup copied to a target directory", "dir", q.Get("dir"), "name", q.Get("name"))
	writeJSON(w, agentapi.TargetPutResult{SHA256: sum})
}

func (s *Server) handleTargetGet(w http.ResponseWriter, r *http.Request) {
	f, size, err := s.backup.TargetOpen(r.URL.Query().Get("dir"), r.URL.Query().Get("name"))
	if err != nil {
		backupErr(w, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, _ = io.Copy(w, f)
}

func (s *Server) handleTargetDir(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req agentapi.TargetDirRequest
		if err := decode(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid", err)
			return
		}
		switch op {
		case "test":
			if err := s.backup.TargetTest(req.Dir); err != nil {
				backupErr(w, err)
				return
			}
			writeJSON(w, map[string]bool{"ok": true})
		case "delete":
			if err := s.backup.TargetDelete(req.Dir, req.Name); err != nil {
				backupErr(w, err)
				return
			}
			s.log.Info("agent: backup deleted from a target directory", "dir", req.Dir, "name", req.Name)
			writeJSON(w, map[string]bool{"ok": true})
		default:
			files, err := s.backup.TargetList(req.Dir)
			if err != nil {
				backupErr(w, err)
				return
			}
			out := make([]agentapi.TargetFile, 0, len(files))
			for _, f := range files {
				out = append(out, agentapi.TargetFile{Name: f.Name, Size: f.Size, ModTime: f.ModTime})
			}
			writeJSON(w, out)
		}
	}
}
