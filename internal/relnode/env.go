// Package relnode is this node's half of the release-push upgrade: the
// root job kinds that stage, install, roll back and delete a release
// (release.stage, release.install, release.rollback, release.delete), and the
// API-side Manager that receives an upload and queues those jobs.
//
// The shared mechanics are in the EasyCore-HA module: package release (the
// manifest, the signature, the sha256 checks, the store of staged versions) and
// package hostjob (the job envelope, the state machine, the detached runner).
// This package only ties them to this product: its paths, its installer
// (install.sh --yes --upgrade --offline --job ID), its safety backup and its
// health gate. The same file exists in EasyOpen5GS, EasyIMS and EasyDNS; only
// the Env a product builds differs.
package relnode

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// Job kinds (the closed registry of this feature).
const (
	KindStage    = "release.stage"
	KindInstall  = "release.install"
	KindRollback = "release.rollback"
	KindDelete   = "release.delete"
)

// ProgressPrefix starts the lines the installer prints for --job: for example
// "EASYJOB progress=40 step=Installing the core". Every other line is log.
const ProgressPrefix = "EASYJOB "

// Env is what differs between the products.
type Env struct {
	// Product is the product's short name: the manifest's product field and the
	// unit prefix (easyopen5gs, easyims, easydns).
	Product string
	// Ctl is the product's ctl binary; the detached units run "<ctl> hostjob run <id>".
	Ctl string
	// StateDir is /var/lib/<product>.
	StateDir string
	// KeysDir is /etc/<product>/release-keys.d: the trusted release public keys.
	KeysDir string
	// MaxUpload caps an uploaded tarball (release.DefaultMaxUpload when zero).
	MaxUpload int64
	// InstalledVersion reports the version of the installed binaries (not of the
	// running process: the process is replaced by the install).
	InstalledVersion func(ctx context.Context) (string, error)
	// SafetyBackup makes the local backup taken before an install and returns
	// its name; nil: the host has none (the job then needs safety_backup=false).
	SafetyBackup func(ctx context.Context, c *hostjob.Call) (string, error)
	// Health waits until the new software answers (nil: no gate).
	Health func(ctx context.Context) error
	// Exec runs the installer; nil runs it with os/exec. It calls onLine for every
	// line of output and returns when the installer has exited.
	Exec func(ctx context.Context, dir string, argv, env []string, onLine func(string)) error
}

// ReleasesDir holds the staged releases (<version>/) and state.json. Root owns
// it; it is world-readable so the API lists it without help.
func (e Env) ReleasesDir() string { return filepath.Join(e.StateDir, "releases") }

// IncomingDir is where the API leaves an upload for release.stage to take
// (owned by the API user, 0700).
func (e Env) IncomingDir() string { return filepath.Join(e.StateDir, "releases-incoming") }

// JobsDir is the hostjob directory (0770 root:<group>).
func (e Env) JobsDir() string { return filepath.Join(e.StateDir, "hostjobs") }

// RcvDir is root's private copy of an upload while it is checked and unpacked.
func (e Env) RcvDir() string { return filepath.Join(e.StateDir, "release-rcv") }

// AuditPath is the root-only hostjob audit file.
func (e Env) AuditPath() string { return filepath.Join(e.StateDir, "hostjobs.jsonl") }

func (e Env) maxUpload() int64 {
	if e.MaxUpload > 0 {
		return e.MaxUpload
	}
	return 2 << 30
}

// Error codes: the text of a failed job starts with one, so the API can map it
// to a status without a second channel.
const (
	CodeSHAMismatch  = "release.sha256_mismatch"
	CodeBadSignature = "release.bad_signature"
	CodeUnsigned     = "release.unsigned"
	CodeTooLarge     = "release.too_large"
	CodeBadArchive   = "release.bad_archive"
	CodeExists       = "release.exists"
	CodeNotFound     = "release.not_found"
	CodeInUse        = "release.in_use"
	CodeNotInstall   = "release.not_installable"
	CodeNoPrevious   = "release.no_previous"
	CodeBackup       = "release.backup_failed"
	CodeInstall      = "release.install_failed"
	CodeHealth       = "release.health_failed"
)

// CodedError is an error with a stable code in front of its text.
type CodedError struct {
	Code string
	Err  error
}

func (c *CodedError) Error() string { return c.Code + ": " + c.Err.Error() }
func (c *CodedError) Unwrap() error { return c.Err }

func coded(code string, err error) error { return &CodedError{Code: code, Err: err} }

// CodeOf extracts the code from a job's error text ("" when it has none).
func CodeOf(msg string) string {
	i := strings.Index(msg, ": ")
	if i <= 0 {
		return ""
	}
	c := msg[:i]
	if !strings.HasPrefix(c, "release.") || strings.ContainsAny(c, " \t") {
		return ""
	}
	return c
}

var errNoSafety = errors.New("this host cannot take a safety backup; set safety_backup to false to go on without one")
