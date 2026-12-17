package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/backupfmt"
)

// Local and mounted-path backup targets (ADR-0034). easyims-api runs
// sandboxed and can't write outside its state directory, so the agent
// copies backups into the target directory (a mounted NFS or USB disk, for
// example). It only ever writes, lists and deletes files named like
// backups EasyIMS makes.

// LocalFile is a backup file in a target directory.
type LocalFile struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

// forbiddenTargets are system directories that can't be a target (nor
// anything below them), apart from the mount points under /mnt and /media.
var forbiddenTargets = []string{"/", "/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/root", "/run", "/sbin", "/sys", "/usr", "/var/lib/mysql",
	"/var/lib/easyims", "/var/lib/dpkg", "/var/log"}

// CheckTargetDir validates a target directory: absolute, clean, not a
// system directory and not the backup store itself.
func (e *Engine) CheckTargetDir(dir string) error { return CheckTargetPath(dir, e.Dir) }

// CheckTargetPath is CheckTargetDir for a given backup store directory
// (DefaultDir on a host).
func CheckTargetPath(dir, store string) error {
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || strings.ContainsAny(dir, "\x00\n\r") {
		return fmt.Errorf("%w: the directory must be an absolute path without . or .. parts or a trailing slash", ErrInvalid)
	}
	for _, f := range forbiddenTargets {
		if dir == f || (f != "/" && strings.HasPrefix(dir, f+"/")) {
			return fmt.Errorf("%w: %s is a system directory and can't hold backups", ErrInvalid, dir)
		}
	}
	if store != "" && (dir == store || strings.HasPrefix(dir, store+"/")) {
		return fmt.Errorf("%w: that is this host's own backup store; pick another directory", ErrInvalid)
	}
	return nil
}

func (e *Engine) targetFile(dir, name string) (string, error) {
	if err := e.CheckTargetDir(dir); err != nil {
		return "", err
	}
	if !backupfmt.ValidName(name) {
		return "", fmt.Errorf("%w: %q is not a backup file name", ErrInvalid, name)
	}
	return filepath.Join(dir, name), nil
}

// TargetTest checks that dir can be created and written to.
func (e *Engine) TargetTest(dir string) error {
	if err := e.CheckTargetDir(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".easyims-test-*")
	if err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}
	name := f.Name()
	_, werr := f.WriteString("easyims backup target test\n")
	cerr := f.Close()
	rerr := os.Remove(name)
	return errors.Join(werr, cerr, rerr)
}

// TargetPut writes r to dir/name (through a hidden temporary file renamed
// into place), checking that it holds size bytes with the SHA-256 given
// (when not empty), then reads the stored file back and checks it again.
// It returns the SHA-256 of what was stored.
func (e *Engine) TargetPut(dir, name string, size int64, wantSum string, r io.Reader) (string, error) {
	final, err := e.targetFile(dir, name)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if free, err := freeBytes(dir); err == nil && size > 0 && free < size+16<<20 {
		return "", fmt.Errorf("not enough free space in %s: %s needed, %s free", dir, fmtBytes(size), fmtBytes(free))
	}
	part := filepath.Join(dir, "."+name+".part")
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(part)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), r)
	if err != nil {
		return "", fmt.Errorf("write %s: %w", part, err)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if size > 0 && n != size {
		return "", fmt.Errorf("the copy has %d bytes, expected %d", n, size)
	}
	if wantSum != "" && sum != wantSum {
		return "", errors.New("the copy's SHA-256 differs from the backup's")
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(part, final); err != nil {
		return "", err
	}
	ok = true
	// Verify what is on the target, not what was sent.
	back, err := os.Open(final)
	if err != nil {
		return "", err
	}
	defer back.Close()
	h2 := sha256.New()
	n2, err := io.Copy(h2, back)
	if err != nil {
		return "", fmt.Errorf("read back %s: %w", final, err)
	}
	if n2 != n || hex.EncodeToString(h2.Sum(nil)) != sum {
		_ = os.Remove(final)
		return "", fmt.Errorf("%s doesn't read back as written (the target is faulty); the copy was removed", final)
	}
	return sum, nil
}

// TargetList lists the backup files in dir, newest first by name.
func (e *Engine) TargetList(dir string) ([]LocalFile, error) {
	if err := e.CheckTargetDir(dir); err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []LocalFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []LocalFile{}
	for _, de := range ents {
		if de.IsDir() || !backupfmt.ValidName(de.Name()) {
			continue
		}
		fi, err := de.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		out = append(out, LocalFile{Name: de.Name(), Size: fi.Size(), ModTime: fi.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

// TargetOpen opens one backup file in dir for streaming and returns its
// size. Only regular files named like backups are opened.
func (e *Engine) TargetOpen(dir, name string) (*os.File, int64, error) {
	p, err := e.targetFile(dir, name)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, 0, ErrNotFound
	}
	return f, fi.Size(), nil
}

// TargetDelete removes one backup file from dir.
func (e *Engine) TargetDelete(dir, name string) error {
	p, err := e.targetFile(dir, name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ParseSize parses a size query parameter (0 when empty).
func ParseSize(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	return strconv.ParseInt(s, 10, 64)
}
