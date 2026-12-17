package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"syscall"
	"unicode/utf8"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

const maxFileSize = 8 << 20

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func fileInfo(p string, withContent bool) (agentapi.FileInfo, error) {
	fi := agentapi.FileInfo{Path: p}
	st, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return fi, nil
	}
	if err != nil {
		return fi, err
	}
	if !st.Mode().IsRegular() {
		return fi, fmt.Errorf("%s: not a regular file: %w", p, errInvalid)
	}
	if st.Size() > maxFileSize {
		return fi, fmt.Errorf("%s: file too large: %w", p, errInvalid)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return fi, err
	}
	fi.Exists = true
	fi.SHA256 = sha(b)
	fi.Mode = uint32(st.Mode().Perm())
	fi.Size = st.Size()
	fi.ModTime = st.ModTime().UTC()
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		fi.Owner = lookupUser(sys.Uid)
		fi.Group = lookupGroup(sys.Gid)
	}
	if withContent {
		if !utf8.Valid(b) {
			return fi, fmt.Errorf("%s: not a UTF-8 text file: %w", p, errInvalid)
		}
		fi.Content = string(b)
	}
	return fi, nil
}

func lookupUser(uid uint32) string {
	if u, err := user.LookupId(strconv.Itoa(int(uid))); err == nil {
		return u.Username
	}
	return strconv.Itoa(int(uid))
}

func lookupGroup(gid uint32) string {
	if g, err := user.LookupGroupId(strconv.Itoa(int(gid))); err == nil {
		return g.Name
	}
	return strconv.Itoa(int(gid))
}

func (s *Server) handleRead(w http.ResponseWriter, r *http.Request) {
	var req agentapi.FileReadRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	p, err := checkPath(req.Path)
	if err != nil {
		st, code := statusFor(err)
		writeErr(w, st, code, err)
		return
	}
	fi, err := fileInfo(p, true)
	if err != nil {
		st, code := statusFor(err)
		writeErr(w, st, code, err)
		return
	}
	writeJSON(w, fi)
}

func (s *Server) handleStat(w http.ResponseWriter, r *http.Request) {
	var req agentapi.FileStatRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	out := agentapi.FileStatResponse{Files: []agentapi.FileInfo{}}
	for _, raw := range req.Paths {
		p, err := checkPath(raw)
		if err != nil {
			st, code := statusFor(err)
			writeErr(w, st, code, fmt.Errorf("%s: %w", raw, err))
			return
		}
		fi, err := fileInfo(p, false)
		if err != nil {
			st, code := statusFor(err)
			writeErr(w, st, code, err)
			return
		}
		out.Files = append(out.Files, fi)
	}
	writeJSON(w, out)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	var req agentapi.FileListRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	dir, err := checkDir(req.Dir)
	if err != nil {
		st, code := statusFor(err)
		writeErr(w, st, code, err)
		return
	}
	limit := req.MaxFiles
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	out := agentapi.FileListResponse{Files: []agentapi.FileInfo{}}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() || !pathAllowed(p) {
			return nil
		}
		if len(out.Files) >= limit {
			return fs.SkipAll
		}
		fi, err := fileInfo(p, false)
		if err == nil {
			out.Files = append(out.Files, fi)
		}
		return nil
	})
	if err != nil {
		st, code := statusFor(err)
		writeErr(w, st, code, err)
		return
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
	writeJSON(w, out)
}

var placeholderRe = regexp.MustCompile(`«secret:([A-Za-z0-9_.\-]+)»`)

// substituteSecrets replaces «secret:NAME» placeholders. Unknown names are
// an error: writing a placeholder into a live config would break it.
func substituteSecrets(content string, secrets map[string]string) (string, error) {
	var missing []string
	out := placeholderRe.ReplaceAllStringFunc(content, func(m string) string {
		name := placeholderRe.FindStringSubmatch(m)[1]
		v, ok := secrets[name]
		if !ok {
			missing = append(missing, name)
			return m
		}
		return v
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("no value for secret placeholder(s) %v: %w", missing, errInvalid)
	}
	return out, nil
}

type staged struct {
	req     agentapi.FileWrite
	path    string
	tmp     string
	backup  []byte
	existed bool
	mode    os.FileMode
	uid     int
	gid     int
}

func (s *Server) handleWrite(w http.ResponseWriter, r *http.Request) {
	var req agentapi.FileWriteBatchRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	files, err := s.writeBatch(req)
	if err != nil {
		st, code := statusFor(err)
		writeErr(w, st, code, err)
		return
	}
	for _, f := range req.Files {
		if f.Path == "/etc/hosts" && s.guard != nil {
			// The block just written is the one to put back if something removes it.
			s.guard.recordHosts()
		}
	}
	writeJSON(w, agentapi.FileWriteBatchResponse{Files: files})
}

// writeBatch stages every file next to its target, then renames them into
// place. If any rename fails, already-replaced files are restored.
func (s *Server) writeBatch(req agentapi.FileWriteBatchRequest) ([]agentapi.FileInfo, error) {
	var st []*staged
	cleanup := func() {
		for _, x := range st {
			if x.tmp != "" {
				_ = os.Remove(x.tmp)
			}
		}
	}
	for _, f := range req.Files {
		p, err := checkPath(f.Path)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		x := &staged{req: f, path: p, mode: 0o644, uid: 0, gid: 0}
		cur, err := os.ReadFile(p)
		switch {
		case err == nil:
			x.existed = true
			x.backup = cur
			if info, err := os.Stat(p); err == nil {
				x.mode = info.Mode().Perm()
				if sys, ok := info.Sys().(*syscall.Stat_t); ok {
					x.uid, x.gid = int(sys.Uid), int(sys.Gid)
				}
			}
		case errors.Is(err, os.ErrNotExist):
		default:
			cleanup()
			return nil, err
		}
		if f.ExpectAbsent && x.existed {
			cleanup()
			return nil, fmt.Errorf("%s: file appeared since it was read: %w", p, errConflict)
		}
		if f.ExpectSHA256 != "" && (!x.existed || sha(cur) != f.ExpectSHA256) {
			cleanup()
			return nil, fmt.Errorf("%s: file changed on disk since it was read: %w", p, errConflict)
		}
		if f.Mode != 0 {
			x.mode = os.FileMode(f.Mode) & os.ModePerm
		}
		if f.Owner != "" {
			u, err := user.Lookup(f.Owner)
			if err != nil {
				cleanup()
				return nil, fmt.Errorf("owner %q: %w", f.Owner, errInvalid)
			}
			x.uid, _ = strconv.Atoi(u.Uid)
		}
		if f.Group != "" {
			g, err := user.LookupGroup(f.Group)
			if err != nil {
				cleanup()
				return nil, fmt.Errorf("group %q: %w", f.Group, errInvalid)
			}
			x.gid, _ = strconv.Atoi(g.Gid)
		}
		if !f.Delete {
			content, err := substituteSecrets(f.Content, req.Secrets)
			if err != nil {
				cleanup()
				return nil, fmt.Errorf("%s: %w", p, err)
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				cleanup()
				return nil, err
			}
			tmp, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".easyims-*")
			if err != nil {
				cleanup()
				return nil, err
			}
			x.tmp = tmp.Name()
			st = append(st, x)
			if _, err := tmp.WriteString(content); err != nil {
				_ = tmp.Close()
				cleanup()
				return nil, err
			}
			if err := tmp.Sync(); err != nil {
				_ = tmp.Close()
				cleanup()
				return nil, err
			}
			_ = tmp.Close()
			if err := os.Chmod(x.tmp, x.mode); err != nil {
				cleanup()
				return nil, err
			}
			if err := os.Chown(x.tmp, x.uid, x.gid); err != nil {
				cleanup()
				return nil, err
			}
		} else {
			st = append(st, x)
		}
	}

	var done []*staged
	for _, x := range st {
		var err error
		if x.req.Delete {
			err = os.Remove(x.path)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		} else {
			err = os.Rename(x.tmp, x.path)
			if err == nil {
				x.tmp = ""
			}
		}
		if err != nil {
			s.restore(done)
			cleanup()
			return nil, fmt.Errorf("%s: %w", x.path, err)
		}
		done = append(done, x)
	}
	syncDirs(st)

	out := make([]agentapi.FileInfo, 0, len(st))
	for _, x := range st {
		fi, err := fileInfo(x.path, false)
		if err != nil {
			return nil, err
		}
		out = append(out, fi)
	}
	s.log.Info("agent: files written", "count", len(out))
	return out, nil
}

func (s *Server) restore(done []*staged) {
	for i := len(done) - 1; i >= 0; i-- {
		x := done[i]
		if !x.existed {
			_ = os.Remove(x.path)
			continue
		}
		tmp := x.path + ".easyims-restore"
		if err := os.WriteFile(tmp, x.backup, x.mode); err == nil {
			_ = os.Chown(tmp, x.uid, x.gid)
			_ = os.Rename(tmp, x.path)
		}
	}
}

func syncDirs(st []*staged) {
	seen := map[string]bool{}
	for _, x := range st {
		d := filepath.Dir(x.path)
		if seen[d] {
			continue
		}
		seen[d] = true
		if f, err := os.Open(d); err == nil {
			_ = f.Sync()
			_ = f.Close()
		}
	}
}
