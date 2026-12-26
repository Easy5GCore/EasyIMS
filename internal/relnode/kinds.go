package relnode

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/release"
)

// Store is this node's bookkeeping of staged, installed and previous releases.
func (e Env) Store() *release.Store { return &release.Store{Root: e.ReleasesDir()} }

var (
	reFile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	reHex  = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

// StageArgs are the arguments of release.stage.
type StageArgs struct {
	// Incoming is the name of the upload in the incoming directory.
	Incoming string `json:"incoming"`
	// SHA256 is the sha256 the API computed while it received the file.
	SHA256 string `json:"sha256"`
	// Pin is the sha256 the caller said the file has (X-Release-SHA256).
	Pin string `json:"pin,omitempty"`
	// Signature overrides the release.sig inside the tarball (base64 or hex).
	Signature string `json:"signature,omitempty"`
	// AllowPinned lets an unsigned release in on its pinned sha256 alone: only the owner token.
	AllowPinned bool `json:"allow_pinned,omitempty"`
}

// Validate implements hostjob.Validator.
func (a *StageArgs) Validate() error {
	if !reFile.MatchString(a.Incoming) {
		return errors.New("incoming must be a plain file name")
	}
	if !reHex.MatchString(a.SHA256) {
		return errors.New("sha256 must be 64 hex digits")
	}
	if a.Pin != "" && !reHex.MatchString(a.Pin) {
		return errors.New("pin must be 64 hex digits")
	}
	if len(a.Signature) > 512 {
		return errors.New("signature is too long")
	}
	if a.Signature != "" {
		if _, err := release.ParseSignature([]byte(a.Signature)); err != nil {
			return fmt.Errorf("signature: %w", err)
		}
	}
	return nil
}

// InstallArgs are the arguments of release.install.
type InstallArgs struct {
	Version        string `json:"version"`
	ExpectCurrent  string `json:"expect_current,omitempty"`
	SafetyBackup   bool   `json:"safety_backup"`
	AllowDowngrade bool   `json:"allow_downgrade,omitempty"`
}

// Validate implements hostjob.Validator.
func (a *InstallArgs) Validate() error {
	if err := release.ValidVersion(a.Version); err != nil {
		return err
	}
	if a.ExpectCurrent != "" {
		if err := release.ValidVersion(a.ExpectCurrent); err != nil {
			return fmt.Errorf("expect_current: %w", err)
		}
	}
	return nil
}

// RollbackArgs are the arguments of release.rollback.
type RollbackArgs struct {
	// ToVersion, when given, must be the previous release.
	ToVersion string `json:"to_version,omitempty"`
}

// Validate implements hostjob.Validator.
func (a *RollbackArgs) Validate() error {
	if a.ToVersion != "" {
		return release.ValidVersion(a.ToVersion)
	}
	return nil
}

// DeleteArgs are the arguments of release.delete.
type DeleteArgs struct {
	Version string `json:"version"`
}

// Validate implements hostjob.Validator.
func (a *DeleteArgs) Validate() error { return release.ValidVersion(a.Version) }

// StageResult is the result of release.stage.
type StageResult struct {
	Version  string            `json:"version"`
	SHA256   string            `json:"sha256"`
	SignedBy string            `json:"signed_by,omitempty"`
	Pinned   bool              `json:"pinned,omitempty"`
	Manifest *release.Manifest `json:"manifest"`
}

// InstallResult is the result of release.install and release.rollback.
type InstallResult struct {
	From         string `json:"from,omitempty"`
	To           string `json:"to"`
	SafetyBackup string `json:"safety_backup,omitempty"`
	RolledBack   bool   `json:"rolled_back,omitempty"`
}

// Register adds the four kinds to reg.
func (e Env) Register(reg *hostjob.Registry) error {
	for _, k := range []hostjob.Kind{
		{Name: KindStage, Validate: hostjob.Typed[StageArgs](), Run: e.runStage, Timeout: 45 * time.Minute},
		{Name: KindDelete, Validate: hostjob.Typed[DeleteArgs](), Run: e.runDelete, Timeout: 2 * time.Minute},
		{Name: KindInstall, Validate: hostjob.Typed[InstallArgs](), Run: e.runInstall, Settle: e.settleInstall,
			Timeout: 3 * time.Hour, Detach: true, Lock: hostjob.LockAll},
		{Name: KindRollback, Validate: hostjob.Typed[RollbackArgs](), Run: e.runRollback, Settle: e.settleRollback,
			Timeout: 3 * time.Hour, Detach: true, Lock: hostjob.LockAll},
	} {
		if err := reg.Register(k); err != nil {
			return err
		}
	}
	return nil
}

// NewRegistry returns a registry holding this feature's kinds.
func (e Env) NewRegistry() *hostjob.Registry {
	reg := hostjob.NewRegistry()
	if err := e.Register(reg); err != nil {
		panic(err) // a programming error: the kinds are static
	}
	return reg
}

// Executor is the root side: the agent and the ctl build it the same way.
// uids are the users whose request files are accepted (the API's), besides root.
func (e Env) Executor(reg *hostjob.Registry, uids []int) *hostjob.Executor {
	return &hostjob.Executor{
		Product:     e.Product,
		Store:       &hostjob.Store{FS: hostjob.OSFS{}, Dir: e.JobsDir()},
		Registry:    reg,
		Systemd:     hostjob.ExecSystemd{},
		Clock:       hostjob.SystemClock{},
		Command:     []string{e.Ctl, "hostjob"},
		AllowedUIDs: uids,
		AuditPath:   e.AuditPath(),
	}
}

// ---------------------------------------------------------------- release.stage

func (e Env) runStage(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[StageArgs](c.Args)
	if err != nil {
		return nil, err
	}
	src := filepath.Join(e.IncomingDir(), a.Incoming)
	defer os.Remove(src)
	c.Report("Checking the upload", 5)
	rcv, err := e.takeIncoming(src)
	if err != nil {
		return nil, err
	}
	defer os.Remove(rcv.Path)
	if !strings.EqualFold(rcv.SHA256, a.SHA256) {
		return nil, coded(CodeSHAMismatch, errors.New("the file changed after it was received"))
	}
	signed := a.Signature != ""
	if !signed {
		if signed, err = tarHasSignature(rcv.Path); err != nil {
			return nil, coded(CodeBadArchive, err)
		}
	}
	if !signed && !a.AllowPinned {
		return nil, coded(CodeUnsigned, errors.New("the release is unsigned: only the owner (EasyManager) may push an unsigned release, pinned by its sha256"))
	}
	keys, err := release.LoadDir(e.KeysDir)
	if err != nil {
		return nil, err
	}
	c.Report("Verifying and unpacking", 30)
	pol := release.Policy{Keys: keys, PinnedSHA256: a.Pin}
	if a.Signature != "" {
		pol.Signature = []byte(a.Signature)
	}
	st, err := release.Stage(rcv, e.ReleasesDir(), pol, release.Limits{})
	if err != nil {
		return nil, stageErr(err)
	}
	if err := e.Store().RecordStaged(st); err != nil {
		return nil, err
	}
	c.Logf("staged %s (%s)", st.Manifest.Version, st.SHA256)
	return json.Marshal(StageResult{Version: st.Manifest.Version, SHA256: st.SHA256, SignedBy: st.SignedBy, Pinned: st.Pinned, Manifest: st.Manifest})
}

// takeIncoming copies the upload into root's private directory while hashing
// it, so what is verified is what is unpacked (the API user cannot change the
// copy).
func (e Env) takeIncoming(src string) (*release.Received, error) {
	f, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("the upload is gone: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, errors.New("the upload is not a regular file")
	}
	if err := os.MkdirAll(e.RcvDir(), 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(e.RcvDir(), 0o700); err != nil {
		return nil, err
	}
	dst, err := os.CreateTemp(e.RcvDir(), "rcv-*.tar.gz")
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	max := e.maxUpload()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(f, max+1))
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > max {
		err = coded(CodeTooLarge, release.ErrTooLarge)
	}
	if err != nil {
		os.Remove(dst.Name())
		return nil, err
	}
	return &release.Received{Path: dst.Name(), SHA256: release.SumHex(h.Sum(nil)), Size: n}, nil
}

func stageErr(err error) error {
	switch {
	case errors.Is(err, release.ErrSHAMismatch):
		return coded(CodeSHAMismatch, err)
	case errors.Is(err, release.ErrBadSignature):
		return coded(CodeBadSignature, err)
	case errors.Is(err, release.ErrUnsigned):
		return coded(CodeUnsigned, err)
	case errors.Is(err, release.ErrExists):
		return coded(CodeExists, err)
	case errors.Is(err, release.ErrTooLarge):
		return coded(CodeTooLarge, err)
	case errors.Is(err, release.ErrBadArchive):
		return coded(CodeBadArchive, err)
	}
	return coded(CodeBadArchive, err)
}

// tarHasSignature reports whether the tarball carries a release.sig at its
// root (or one directory down). It reads headers only.
func tarHasSignature(p string) (bool, error) {
	f, err := os.Open(p)
	if err != nil {
		return false, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return false, fmt.Errorf("not a gzip file: %w", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for i := 0; i < 1<<20; i++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("not a tar archive: %w", err)
		}
		n := strings.TrimPrefix(path.Clean(h.Name), "./")
		if n == release.SignatureName || (path.Base(n) == release.SignatureName && strings.Count(n, "/") == 1) {
			return true, nil
		}
	}
	return false, errors.New("too many entries")
}

// ---------------------------------------------------------------- release.delete

func (e Env) runDelete(_ context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[DeleteArgs](c.Args)
	if err != nil {
		return nil, err
	}
	switch err := e.Store().Delete(a.Version); {
	case err == nil:
		return nil, nil
	case errors.Is(err, release.ErrInUse):
		return nil, coded(CodeInUse, err)
	case errors.Is(err, release.ErrNotFound):
		return nil, coded(CodeNotFound, err)
	default:
		return nil, err
	}
}
