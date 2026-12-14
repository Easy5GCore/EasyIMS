package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/backupfmt"
)

// Errors of the backup store.
var (
	ErrNotFound = errors.New("no such backup")
	ErrInvalid  = errors.New("invalid request")
	ErrTooLarge = errors.New("the upload is larger than the limit set under System, Backup & restore")
)

const sidecarExt = ".json"

// writeArchive writes a backup to the store under name: a .partial file
// renamed into place once complete, with its plaintext summary beside it.
func (e *Engine) writeArchive(name string, enc backupfmt.Recipients, m backupfmt.Manifest, fill func(*backupfmt.Writer) error) (*agentapi.BackupInfo, error) {
	final := filepath.Join(e.Dir, name)
	part := final + ".partial"
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(part)
		}
	}()
	h := sha256.New()
	cw := &countWriter{w: io.MultiWriter(f, h)}
	bw, err := backupfmt.NewWriterTo(cw, enc, m)
	if err != nil {
		return nil, err
	}
	if err := fill(bw); err != nil {
		return nil, err
	}
	if err := bw.Close(); err != nil {
		return nil, err
	}
	if err := f.Sync(); err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	info := &agentapi.BackupInfo{Name: name, Kind: m.Kind, Size: cw.n, Created: m.Created, CreatedBy: m.CreatedBy, Hostname: m.Hostname,
		EasyIMSVersion: m.EasyIMSVersion, Label: m.Label, Counts: m.Counts, IncludeHistory: m.Options.IncludeHistory, SHA256: hex.EncodeToString(h.Sum(nil))}
	if err := e.writeSidecar(info); err != nil {
		return nil, err
	}
	if err := os.Rename(part, final); err != nil {
		return nil, err
	}
	ok = true
	return info, nil
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func (e *Engine) writeSidecar(info *agentapi.BackupInfo) error {
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(e.Dir, info.Name+sidecarExt)
	if err := os.WriteFile(p+".tmp", append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// List returns the stored backups, newest first.
func (e *Engine) List() ([]agentapi.BackupInfo, error) {
	ents, err := os.ReadDir(e.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return []agentapi.BackupInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []agentapi.BackupInfo{}
	for _, x := range ents {
		if !x.Type().IsRegular() || !backupfmt.ValidName(x.Name()) {
			continue
		}
		info := agentapi.BackupInfo{Name: x.Name(), Kind: backupfmt.KindOfName(x.Name()), Counts: map[string]int{}}
		if b, err := os.ReadFile(filepath.Join(e.Dir, x.Name()+sidecarExt)); err == nil {
			_ = json.Unmarshal(b, &info)
			info.Name = x.Name()
		}
		if fi, err := x.Info(); err == nil {
			info.Size = fi.Size()
			if info.Created.IsZero() {
				info.Created = fi.ModTime().UTC()
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.After(out[j].Created)
		}
		return out[i].Name > out[j].Name
	})
	return out, nil
}

// backupPath resolves a stored backup's name.
func (e *Engine) backupPath(name string) (string, error) {
	if !backupfmt.ValidName(name) {
		return "", fmt.Errorf("%w: %q is not a backup name", ErrInvalid, name)
	}
	p := filepath.Join(e.Dir, name)
	if _, err := os.Stat(p); err != nil {
		return "", ErrNotFound
	}
	return p, nil
}

var uploadRe = regexp.MustCompile(`^[0-9a-f]{24}$`)

func (e *Engine) uploadPath(id string) (string, error) {
	if !uploadRe.MatchString(id) {
		return "", fmt.Errorf("%w: bad upload id", ErrInvalid)
	}
	p := filepath.Join(e.dir("uploads"), id+".upload")
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("%w: the upload expired or was used; upload the file again", ErrNotFound)
	}
	return p, nil
}

// Open opens a stored backup (name) or an upload (id), as stored.
func (e *Engine) Open(name, upload string) (*os.File, error) {
	var p string
	var err error
	if upload != "" {
		p, err = e.uploadPath(upload)
	} else {
		p, err = e.backupPath(name)
	}
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

// Delete removes a stored backup and its summary.
func (e *Engine) Delete(name string) error {
	p, err := e.backupPath(name)
	if err != nil {
		return err
	}
	_ = os.Remove(p + sidecarExt)
	return os.Remove(p)
}

// DeleteUpload removes an upload.
func (e *Engine) DeleteUpload(id string) error {
	p, err := e.uploadPath(id)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

// Prune deletes the oldest backups of kind beyond keep (0 keeps all).
// Safety copies made before a restore are counted apart: the two newest
// are kept.
func (e *Engine) Prune(kind string, keep int) ([]string, error) {
	if kind != backupfmt.KindFull && kind != backupfmt.KindSubscribers {
		return nil, fmt.Errorf("%w: kind %q", ErrInvalid, kind)
	}
	list, err := e.List()
	if err != nil {
		return nil, err
	}
	var removed []string
	n, safety := 0, 0
	for _, b := range list {
		if b.Kind != kind {
			continue
		}
		if b.Label != "" {
			safety++
			if safety > 2 {
				if err := e.Delete(b.Name); err == nil {
					removed = append(removed, b.Name)
				}
			}
			continue
		}
		n++
		if keep > 0 && n > keep {
			if err := e.Delete(b.Name); err != nil {
				return removed, err
			}
			removed = append(removed, b.Name)
		}
	}
	return removed, nil
}

// limitReader fails once more than max bytes were read.
type limitReader struct {
	r   io.Reader
	n   int64
	max int64
}

func (l *limitReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	l.n += int64(n)
	if l.max > 0 && l.n > l.max {
		return n, ErrTooLarge
	}
	return n, err
}

// Upload stores an uploaded backup (encrypted, as uploaded) for
// inspection; it is deleted after a restore or a day.
func (e *Engine) Upload(r io.Reader, max int64) (*agentapi.BackupUpload, error) {
	if err := os.MkdirAll(e.dir("uploads"), 0o700); err != nil {
		return nil, err
	}
	e.cleanUploads(24 * time.Hour)
	if free, err := freeBytes(e.Dir); err == nil && max > 0 && free < max+256<<20 {
		// The limit may be far above the real size: check as it arrives.
		max = min(max, free-256<<20)
		if max <= 0 {
			return nil, fmt.Errorf("not enough free space in %s for an upload", e.Dir)
		}
	}
	id := randomID()
	p := filepath.Join(e.dir("uploads"), id+".upload")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	n, err := io.Copy(f, &limitReader{r: r, max: max})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(p)
		return nil, err
	}
	if n == 0 {
		_ = os.Remove(p)
		return nil, fmt.Errorf("%w: the upload is empty", ErrInvalid)
	}
	return &agentapi.BackupUpload{ID: id, Size: n}, nil
}

// Store keeps an encrypted backup made elsewhere (a subscriber backup the
// API made) under info.Name.
func (e *Engine) Store(info agentapi.BackupInfo, r io.Reader, max int64) (*agentapi.BackupInfo, error) {
	if !backupfmt.ValidName(info.Name) || backupfmt.KindOfName(info.Name) != backupfmt.KindSubscribers {
		return nil, fmt.Errorf("%w: only subscriber backups are stored this way", ErrInvalid)
	}
	if err := os.MkdirAll(e.Dir, 0o700); err != nil {
		return nil, err
	}
	final := filepath.Join(e.Dir, info.Name)
	if _, err := os.Stat(final); err == nil {
		return nil, fmt.Errorf("%w: %s exists", ErrInvalid, info.Name)
	}
	part := final + ".partial"
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	var h hash.Hash = sha256.New()
	head := make([]byte, 0, 32)
	n, err := io.Copy(io.MultiWriter(f, h, &prefix{b: &head}), &limitReader{r: r, max: max})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && !strings.HasPrefix(string(head), "age-encryption.org/") {
		err = fmt.Errorf("%w: not an encrypted backup", ErrInvalid)
	}
	if err != nil {
		_ = os.Remove(part)
		return nil, err
	}
	info.Kind, info.Size, info.SHA256 = backupfmt.KindSubscribers, n, hex.EncodeToString(h.Sum(nil))
	if info.Counts == nil {
		info.Counts = map[string]int{}
	}
	if err := e.writeSidecar(&info); err != nil {
		_ = os.Remove(part)
		return nil, err
	}
	if err := os.Rename(part, final); err != nil {
		return nil, err
	}
	return &info, nil
}

// prefix keeps the first bytes written.
type prefix struct{ b *[]byte }

func (p *prefix) Write(x []byte) (int, error) {
	if room := cap(*p.b) - len(*p.b); room > 0 {
		*p.b = append(*p.b, x[:min(room, len(x))]...)
	}
	return len(x), nil
}
