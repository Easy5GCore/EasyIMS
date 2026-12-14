package backup

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"filippo.io/age"
)

// spool holds the files a backup is assembled from, or a verified backup
// waiting to be restored, on disk but encrypted to a key that exists only
// in this process's memory: database dumps, the SIM keys inside them and
// private keys never touch the disk in the clear, and a spool left behind
// by a crash is unreadable.
type spool struct {
	dir string
	id  *age.HybridIdentity

	mu    sync.Mutex
	files map[string]spoolFile
	n     int
}

type spoolFile struct {
	path string
	size int64 // plaintext bytes
}

func newSpool(dir string) (*spool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		return nil, err
	}
	return &spool{dir: dir, id: id, files: map[string]spoolFile{}}, nil
}

// spoolWriter encrypts what is written into a spool file and counts the
// plaintext bytes.
type spoolWriter struct {
	sp   *spool
	name string
	f    *os.File
	enc  io.WriteCloser
	n    int64
}

func (w *spoolWriter) Write(p []byte) (int, error) {
	n, err := w.enc.Write(p)
	w.n += int64(n)
	return n, err
}

// Close finishes the file and records it in the spool.
func (w *spoolWriter) Close() error {
	err := w.enc.Close()
	if serr := w.f.Sync(); err == nil {
		err = serr
	}
	if cerr := w.f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(w.f.Name())
		return err
	}
	w.sp.mu.Lock()
	w.sp.files[w.name] = spoolFile{path: w.f.Name(), size: w.n}
	w.sp.mu.Unlock()
	return nil
}

// Abort drops a file being written.
func (w *spoolWriter) Abort() {
	_ = w.f.Close()
	_ = os.Remove(w.f.Name())
}

// create starts the spool file name (an archive entry name).
func (s *spool) create(name string) (*spoolWriter, error) {
	s.mu.Lock()
	s.n++
	p := filepath.Join(s.dir, fmt.Sprintf("%06d.age", s.n))
	s.mu.Unlock()
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	enc, err := age.Encrypt(f, s.id.Recipient())
	if err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		return nil, err
	}
	return &spoolWriter{sp: s, name: name, f: f, enc: enc}, nil
}

// put stores r as the spool file name.
func (s *spool) put(name string, r io.Reader) (int64, error) {
	w, err := s.create(name)
	if err != nil {
		return 0, err
	}
	if _, err := io.Copy(w, r); err != nil {
		w.Abort()
		return 0, err
	}
	return w.n, w.Close()
}

// open reads a spool file's plaintext.
func (s *spool) open(name string) (io.ReadCloser, int64, error) {
	s.mu.Lock()
	sf, ok := s.files[name]
	s.mu.Unlock()
	if !ok {
		return nil, 0, fmt.Errorf("%s: %w", name, os.ErrNotExist)
	}
	f, err := os.Open(sf.path)
	if err != nil {
		return nil, 0, err
	}
	r, err := age.Decrypt(f, s.id)
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return struct {
		io.Reader
		io.Closer
	}{r, f}, sf.size, nil
}

// has reports whether the spool holds name.
func (s *spool) has(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.files[name]
	return ok
}

// remove deletes the spool and forgets its key.
func (s *spool) remove() error {
	s.mu.Lock()
	s.files = map[string]spoolFile{}
	s.id = nil
	s.mu.Unlock()
	return os.RemoveAll(s.dir)
}

func randomID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// ErrBusy: one backup or restore runs at a time.
var ErrBusy = errors.New("a backup or restore is already running")
