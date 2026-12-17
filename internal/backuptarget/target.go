// Package backuptarget copies EasyIMS backups to places off the host
// (ADR-0034): an SFTP server, an S3-compatible bucket or a local or
// mounted directory. Every upload is verified (size and SHA-256), and
// retention removes only this host's old backup files.
package backuptarget

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/backupfmt"
)

// Kinds of target.
const (
	KindSFTP = "sftp"
	KindS3   = "s3"
	KindPath = "path"
)

// Object is a backup file on a target.
type Object struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

// Stored is what an upload left on the target, as read back from it.
type Stored struct {
	Size   int64
	SHA256 string
	// Method says how the copy was verified.
	Method string
}

// Target is a place backups are copied to.
type Target interface {
	// Test checks the connection, the credentials and that backups can
	// be written and deleted, and says what it found.
	Test(ctx context.Context) (string, error)
	// Put stores size bytes from r as name. sum, when not empty, is the
	// SHA-256 r must produce. It returns only when the stored copy was
	// verified.
	Put(ctx context.Context, name string, r io.Reader, size int64, sum string) (Stored, error)
	// List returns the backup files (names EasyIMS makes) on the target.
	List(ctx context.Context) ([]Object, error)
	// Open reads one backup file back, as stored, and returns its size.
	// The caller streams and closes it; nothing is held in memory.
	Open(ctx context.Context, name string) (io.ReadCloser, int64, error)
	// Delete removes one backup file.
	Delete(ctx context.Context, name string) error
	// Close ends the connection.
	Close()
}

// ErrChecksum is returned when a stored copy doesn't match what was sent.
var ErrChecksum = errors.New("the copy on the target doesn't match the backup (size or SHA-256)")

// verifyStored compares what a target reports with what was sent.
func verifyStored(name string, size int64, sum string, got Stored) error {
	if got.Size != size {
		return fmt.Errorf("%w: %s has %d bytes on the target, expected %d", ErrChecksum, name, got.Size, size)
	}
	if got.SHA256 != "" && sum != "" && got.SHA256 != sum {
		return fmt.Errorf("%w: SHA-256 %s…, expected %s…", ErrChecksum, short(got.SHA256), short(sum))
	}
	return nil
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// hostOfName returns the host part of a backup file name made by
// backupfmt.FileName ("easyims-<host>-<UTC>.<ext>", optional label), and
// the time it was made.
func hostOfName(name string) (host string, at time.Time, ok bool) {
	if !backupfmt.ValidName(name) {
		return "", time.Time{}, false
	}
	base := name[:strings.LastIndex(name, ".easyims-")]
	rest := strings.TrimPrefix(base, "easyims-")
	// <host>-<20061214T150405Z>[-label]
	i := strings.LastIndex(rest, "Z")
	for i >= 0 {
		if i >= 16 && rest[i-16] == '-' {
			if t, err := time.Parse("20060102T150405Z", rest[i-15:i+1]); err == nil {
				return rest[:i-16], t, true
			}
		}
		i = strings.LastIndex(rest[:i], "Z")
	}
	return "", time.Time{}, false
}

// PlanPrune returns the names of the oldest backups of kind made on host
// that go beyond keep (0 keeps all). Files of other hosts, other kinds and
// safety copies (labelled) are never listed.
func PlanPrune(objs []Object, host, kind string, keep int) []string {
	if keep <= 0 {
		return nil
	}
	type item struct {
		name string
		at   time.Time
	}
	var mine []item
	h := strings.Trim(backupHost(host), "-.")
	for _, o := range objs {
		oh, at, ok := hostOfName(o.Name)
		if !ok || oh != h || backupfmt.KindOfName(o.Name) != kind {
			continue
		}
		// A label sits after the timestamp: skip those.
		if strings.Contains(o.Name, "Z-") {
			continue
		}
		mine = append(mine, item{o.Name, at})
	}
	sort.Slice(mine, func(i, j int) bool { return mine[i].at.After(mine[j].at) })
	var out []string
	for i, m := range mine {
		if i >= keep {
			out = append(out, m.name)
		}
	}
	return out
}

// backupHost is the host part backupfmt.FileName gives a host name.
func backupHost(host string) string {
	n := backupfmt.FileName(backupfmt.KindFull, host, time.Unix(0, 0))
	n = strings.TrimPrefix(n, "easyims-")
	n = n[:strings.LastIndex(n, ".easyims-")]
	return n[:strings.LastIndex(n, "-")]
}

// Prune deletes the old backups of kind on t beyond keep and returns the
// names removed. A failed delete is returned with what was removed so far.
func Prune(ctx context.Context, t Target, host, kind string, keep int) ([]string, error) {
	if keep <= 0 {
		return nil, nil
	}
	objs, err := t.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list for retention: %w", err)
	}
	var removed []string
	for _, n := range PlanPrune(objs, host, kind, keep) {
		if err := t.Delete(ctx, n); err != nil {
			return removed, fmt.Errorf("delete %s: %w", n, err)
		}
		removed = append(removed, n)
	}
	return removed, nil
}
