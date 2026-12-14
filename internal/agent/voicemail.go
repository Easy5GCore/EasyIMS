package agent

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Voicemail messages (ADR-0033): app_voicemail keeps them as files in the
// voicemail instance's spool, one directory per mailbox with a folder per
// state (INBOX new, Old heard, Urgent...), each message a msgNNNN.txt
// beside its recording. easyims-api lists, plays and deletes them through
// these operations only; nothing else under the spool is touched. The
// spool belongs to the asterisk user, so nothing there is trusted: links
// are never followed and only regular files are read.

// vmSpool is the mailboxes' directory (a variable for tests).
var vmSpool = "/var/lib/asterisk-voicemail/spool/voicemail/easyims"

var (
	vmBoxRe = regexp.MustCompile(`^[0-9]{3,20}$`)
	vmMsgRe = regexp.MustCompile(`^msg[0-9]{4}$`)
	// vmFolders are app_voicemail's folders, in listing order.
	vmFolders = []string{"INBOX", "Urgent", "Old", "Work", "Family", "Friends"}
	// vmAudio are the recording formats served, in order of preference.
	vmAudio = []string{"wav16", "wav", "WAV"}
)

func (s *Server) voicemailRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/voicemail/messages", s.handleVMMessages)
	mux.HandleFunc("POST /v1/voicemail/delete", s.handleVMDelete)
	mux.HandleFunc("POST /v1/voicemail/rename", s.handleVMRename)
	mux.HandleFunc("POST /v1/voicemail/purge", s.handleVMPurge)
	mux.HandleFunc("POST /v1/voicemail/sweep", s.handleVMSweep)
	mux.HandleFunc("GET /v1/voicemail/audio", s.handleVMAudio)
}

func vmCheck(box, folder, id string) error {
	if !vmBoxRe.MatchString(box) {
		return fmt.Errorf("%w: a mailbox is 3–20 digits", errInvalid)
	}
	if folder != "" && !slices.Contains(vmFolders, folder) {
		return fmt.Errorf("%w: unknown folder", errInvalid)
	}
	if id != "" && !vmMsgRe.MatchString(id) {
		return fmt.Errorf("%w: a message id is msg and four digits", errInvalid)
	}
	return nil
}

// vmDir is a mailbox's directory; ok is false when it does not exist (or
// is not a real directory).
func vmDir(box string) (string, bool) {
	d := filepath.Join(vmSpool, box)
	fi, err := os.Lstat(d)
	return d, err == nil && fi.IsDir()
}

func vmWriteErr(w http.ResponseWriter, err error) {
	st, code := statusFor(err)
	writeErr(w, st, code, err)
}

func (s *Server) handleVMMessages(w http.ResponseWriter, r *http.Request) {
	var req agentapi.VoicemailRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if err := vmCheck(req.Mailbox, "", ""); err != nil {
		vmWriteErr(w, err)
		return
	}
	writeJSON(w, vmList(req.Mailbox))
}

// vmList reads a mailbox.
func vmList(box string) agentapi.VoicemailBox {
	out := agentapi.VoicemailBox{Mailbox: box, Messages: []agentapi.VoicemailMessage{}, Greeting: []string{}}
	dir, ok := vmDir(box)
	if !ok {
		return out
	}
	out.Exists = true
	for _, f := range vmFolders {
		ents, err := os.ReadDir(filepath.Join(dir, f))
		if err != nil {
			continue
		}
		for _, e := range ents {
			id, ok := strings.CutSuffix(e.Name(), ".txt")
			if !ok || !vmMsgRe.MatchString(id) || !e.Type().IsRegular() {
				continue
			}
			m := vmInfo(filepath.Join(dir, f, e.Name()))
			m.Folder, m.ID = f, id
			if _, size, err := vmAudioFile(filepath.Join(dir, f), id); err == nil {
				m.Size = size
			}
			out.Messages = append(out.Messages, m)
		}
	}
	out.Counts = vmCountsOf(out.Messages)
	sort.SliceStable(out.Messages, func(i, j int) bool { return out.Messages[i].Time > out.Messages[j].Time })
	for _, g := range []string{"unavail", "busy", "greet", "temp"} {
		for _, ext := range vmAudio {
			if fi, err := os.Lstat(filepath.Join(dir, g+"."+ext)); err == nil && fi.Mode().IsRegular() {
				out.Greeting = append(out.Greeting, g)
				break
			}
		}
	}
	return out
}

// vmCountsOf counts as app_voicemail does: INBOX is new, Old is heard,
// Urgent is new and urgent.
func vmCountsOf(ms []agentapi.VoicemailMessage) agentapi.VoicemailCounts {
	var c agentapi.VoicemailCounts
	for _, m := range ms {
		switch m.Folder {
		case "INBOX":
			c.New++
		case "Old":
			c.Old++
		case "Urgent":
			c.Urgent++
		}
	}
	return c
}

// vmInfo reads a message's .txt ([message] key=value lines).
func vmInfo(path string) agentapi.VoicemailMessage {
	var m agentapi.VoicemailMessage
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 64<<10))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "origtime":
			m.Time, _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		case "duration":
			m.Duration, _ = strconv.Atoi(strings.TrimSpace(v))
		case "callerid":
			m.CallerID = strings.TrimSpace(v)
		case "msg_id":
			m.MsgID = strings.TrimSpace(v)
		case "flag":
			m.Urgent = strings.EqualFold(strings.TrimSpace(v), "Urgent")
		}
	}
	return m
}

// vmAudioFile finds a message's recording.
func vmAudioFile(folderDir, id string) (string, int64, error) {
	for _, ext := range vmAudio {
		p := filepath.Join(folderDir, id+"."+ext)
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
			return p, fi.Size(), nil
		}
	}
	return "", 0, os.ErrNotExist
}

func (s *Server) handleVMAudio(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	box, folder, id := q.Get("mailbox"), q.Get("folder"), q.Get("id")
	if err := vmCheck(box, folder, id); err != nil || folder == "" || id == "" {
		writeErr(w, http.StatusBadRequest, "invalid", errors.New("mailbox, folder and id are required"))
		return
	}
	dir, ok := vmDir(box)
	if !ok {
		vmWriteErr(w, os.ErrNotExist)
		return
	}
	p, size, err := vmAudioFile(filepath.Join(dir, folder), id)
	if err != nil {
		vmWriteErr(w, err)
		return
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		vmWriteErr(w, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, _ = io.Copy(w, io.LimitReader(f, size))
}

// vmRemove deletes a message's files (the .txt, the recordings, and any
// other format app_voicemail kept).
func vmRemove(folderDir, id string) (bool, error) {
	ents, err := os.ReadDir(folderDir)
	if err != nil {
		return false, err
	}
	found := false
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), id+".") && (e.Type().IsRegular() || e.Type()&os.ModeSymlink != 0) {
			if err := os.Remove(filepath.Join(folderDir, e.Name())); err != nil {
				return found, err
			}
			found = true
		}
	}
	return found, nil
}

func (s *Server) handleVMDelete(w http.ResponseWriter, r *http.Request) {
	var req agentapi.VoicemailRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if err := vmCheck(req.Mailbox, req.Folder, req.ID); err != nil || req.Folder == "" || req.ID == "" {
		writeErr(w, http.StatusBadRequest, "invalid", errors.New("mailbox, folder and id are required"))
		return
	}
	dir, ok := vmDir(req.Mailbox)
	if !ok {
		vmWriteErr(w, os.ErrNotExist)
		return
	}
	found, err := vmRemove(filepath.Join(dir, req.Folder), req.ID)
	if err != nil {
		vmWriteErr(w, err)
		return
	}
	if !found {
		vmWriteErr(w, os.ErrNotExist)
		return
	}
	s.log.Info("voicemail: message deleted", "mailbox", req.Mailbox, "folder", req.Folder, "id", req.ID)
	c := vmList(req.Mailbox).Counts
	writeJSON(w, c)
}

func (s *Server) handleVMRename(w http.ResponseWriter, r *http.Request) {
	var req agentapi.VoicemailRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if err := vmCheck(req.Mailbox, "", ""); err != nil {
		vmWriteErr(w, err)
		return
	}
	if err := vmCheck(req.To, "", ""); err != nil {
		vmWriteErr(w, err)
		return
	}
	from, ok := vmDir(req.Mailbox)
	if !ok {
		writeJSON(w, map[string]bool{"moved": false})
		return
	}
	to := filepath.Join(vmSpool, req.To)
	if _, err := os.Lstat(to); err == nil {
		vmWriteErr(w, fmt.Errorf("%w: mailbox %s already has messages", errConflict, req.To))
		return
	}
	if err := os.Rename(from, to); err != nil {
		vmWriteErr(w, err)
		return
	}
	s.log.Info("voicemail: mailbox renumbered", "from", req.Mailbox, "to", req.To)
	writeJSON(w, map[string]bool{"moved": true})
}

func (s *Server) handleVMPurge(w http.ResponseWriter, r *http.Request) {
	var req agentapi.VoicemailRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if err := vmCheck(req.Mailbox, "", ""); err != nil {
		vmWriteErr(w, err)
		return
	}
	dir, ok := vmDir(req.Mailbox)
	if ok {
		// RemoveAll does not follow links inside the tree.
		if err := os.RemoveAll(dir); err != nil {
			vmWriteErr(w, err)
			return
		}
		s.log.Info("voicemail: mailbox deleted", "mailbox", req.Mailbox)
	}
	writeJSON(w, map[string]bool{"deleted": ok})
}

func (s *Server) handleVMSweep(w http.ResponseWriter, r *http.Request) {
	var req agentapi.VoicemailRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if req.Days < 1 || req.Days > 3650 {
		writeErr(w, http.StatusBadRequest, "invalid", errors.New("days must be 1–3650"))
		return
	}
	out := vmSweep(time.Now().Add(-time.Duration(req.Days) * 24 * time.Hour))
	if out.Deleted > 0 {
		s.log.Info("voicemail: heard messages past retention deleted", "messages", out.Deleted, "mailboxes", len(out.Changed))
	}
	writeJSON(w, out)
}

// vmSweep deletes heard messages left before cutoff.
func vmSweep(cutoff time.Time) agentapi.VoicemailSweep {
	out := agentapi.VoicemailSweep{Changed: map[string]agentapi.VoicemailCounts{}}
	ents, err := os.ReadDir(vmSpool)
	if err != nil {
		return out
	}
	for _, e := range ents {
		if !e.IsDir() || !vmBoxRe.MatchString(e.Name()) {
			continue
		}
		n := 0
		for _, m := range vmList(e.Name()).Messages {
			if m.Folder != "Old" || m.Time == 0 || time.Unix(m.Time, 0).After(cutoff) {
				continue
			}
			if ok, err := vmRemove(filepath.Join(vmSpool, e.Name(), "Old"), m.ID); err == nil && ok {
				n++
			}
		}
		if n > 0 {
			out.Deleted += n
			out.Changed[e.Name()] = vmList(e.Name()).Counts
		}
	}
	return out
}
