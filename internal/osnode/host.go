package osnode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Easy5GCore/EasyCore-HA/oscfg"
)

// Host is the machine the kinds act on. OSHost is the real one; the tests use
// a fake that keeps the files in memory.
type Host interface {
	ReadFile(path string) ([]byte, error)
	// WriteFile writes atomically as root with the file's mode.
	WriteFile(f oscfg.File) error
	Remove(path string) error
	// ReadDir returns the file names in dir.
	ReadDir(dir string) ([]string, error)
	// Run runs one command and returns its combined output.
	Run(ctx context.Context, c Cmd) (string, error)
	LookupUser(name string) error
	// Installed returns the installed packages that match the globs.
	Installed(ctx context.Context, globs []string) ([]string, error)
	FreeBytes(path string) (int64, error)
	Lsblk(ctx context.Context) ([]Block, error)
	Now() time.Time
}

// OSHost is the real host.
type OSHost struct{}

// ReadFile implements Host.
func (OSHost) ReadFile(p string) ([]byte, error) { return os.ReadFile(p) }

// WriteFile implements Host.
func (OSHost) WriteFile(f oscfg.File) error {
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".easycore-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.WriteString(f.Content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(fs.FileMode(f.Mode)); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, f.Path)
}

// Remove implements Host.
func (OSHost) Remove(p string) error { return os.Remove(p) }

// ReadDir implements Host.
func (OSHost) ReadDir(dir string) ([]string, error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out, nil
}

// Run implements Host.
func (OSHost) Run(ctx context.Context, c Cmd) (string, error) {
	if len(c.Argv) == 0 {
		return "", errors.New("empty command")
	}
	cmd := exec.CommandContext(ctx, c.Argv[0], c.Argv[1:]...)
	cmd.Env = append(os.Environ(), c.Env...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	return buf.String(), err
}

// LookupUser implements Host.
func (OSHost) LookupUser(name string) error {
	u, err := user.Lookup(name)
	if err != nil {
		return fmt.Errorf("there is no local user %q", name)
	}
	if u.Uid == "0" {
		return errors.New("root cannot log in over SSH")
	}
	return nil
}

// Installed implements Host.
func (OSHost) Installed(ctx context.Context, globs []string) ([]string, error) {
	if len(globs) == 0 {
		return nil, nil
	}
	args := append([]string{"dpkg-query", "-W", "-f", "${db:Status-Abbrev} ${binary:Package}\n"}, globs...)
	out, _ := OSHost{}.Run(ctx, Cmd{Argv: args})
	var pk []string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) == 2 && strings.HasPrefix(f[0], "ii") {
			pk = append(pk, f[1])
		}
	}
	sort.Strings(pk)
	return pk, nil
}

// FreeBytes implements Host.
func (OSHost) FreeBytes(p string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(p, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// LsblkArgs is the lsblk call ParseLsblk reads.
var LsblkArgs = []string{"lsblk", "--json", "--bytes", "-o", "NAME,PATH,TYPE,SIZE,FSTYPE,MOUNTPOINT,PKNAME,PARTN"}

// Lsblk implements Host.
func (OSHost) Lsblk(ctx context.Context) ([]Block, error) {
	out, err := OSHost{}.Run(ctx, Cmd{Argv: LsblkArgs})
	if err != nil {
		return nil, fmt.Errorf("lsblk: %w", err)
	}
	return ParseLsblk([]byte(out))
}

// Now implements Host.
func (OSHost) Now() time.Time { return time.Now().UTC() }

// ParseLsblk reads the output of LsblkArgs. Older lsblk prints numbers as
// strings and null where a field is empty.
func ParseLsblk(b []byte) ([]Block, error) {
	type raw struct {
		Name       string          `json:"name"`
		Path       string          `json:"path"`
		Type       string          `json:"type"`
		Size       json.RawMessage `json:"size"`
		FSType     *string         `json:"fstype"`
		Mountpoint *string         `json:"mountpoint"`
		PKName     *string         `json:"pkname"`
		PartN      json.RawMessage `json:"partn"`
		Children   []raw           `json:"children"`
	}
	var doc struct {
		Devices []raw `json:"blockdevices"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	num := func(m json.RawMessage) int64 {
		var n int64
		if json.Unmarshal(m, &n) == nil {
			return n
		}
		var s string
		if json.Unmarshal(m, &s) == nil {
			_, _ = fmt.Sscan(s, &n)
		}
		return n
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	var conv func([]raw) []Block
	conv = func(in []raw) []Block {
		var out []Block
		for _, r := range in {
			out = append(out, Block{Name: r.Name, Path: r.Path, Type: r.Type, Size: num(r.Size), FSType: str(r.FSType),
				Mountpoint: str(r.Mountpoint), PKName: str(r.PKName), PartN: int(num(r.PartN)), Children: conv(r.Children)})
		}
		return out
	}
	return conv(doc.Devices), nil
}
