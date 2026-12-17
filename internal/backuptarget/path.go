package backuptarget

import (
	"context"
	"fmt"
	"io"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// LocalAgent is what writes to a local or mounted directory: the root
// agent (easyims-api itself can't write outside its state directory).
type LocalAgent interface {
	TargetTest(ctx context.Context, dir string) error
	TargetList(ctx context.Context, dir string) ([]agentapi.TargetFile, error)
	TargetOpen(ctx context.Context, dir, name string) (io.ReadCloser, int64, error)
	TargetDelete(ctx context.Context, dir, name string) error
	TargetPut(ctx context.Context, dir, name string, size int64, sha256 string, body io.Reader) (*agentapi.TargetPutResult, error)
}

type pathTarget struct {
	ag  LocalAgent
	dir string
}

// NewPath returns a target for a local or mounted directory.
func NewPath(ag LocalAgent, dir string) Target { return &pathTarget{ag: ag, dir: dir} }

func (t *pathTarget) Close() {}

func (t *pathTarget) Test(ctx context.Context) (string, error) {
	if err := t.ag.TargetTest(ctx, t.dir); err != nil {
		return "", err
	}
	files, err := t.ag.TargetList(ctx, t.dir)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s is writable (%d backup file(s) there)", t.dir, len(files)), nil
}

func (t *pathTarget) Put(ctx context.Context, name string, r io.Reader, size int64, sum string) (Stored, error) {
	res, err := t.ag.TargetPut(ctx, t.dir, name, size, sum, r)
	if err != nil {
		return Stored{}, err
	}
	return Stored{Size: size, SHA256: res.SHA256, Method: "size, and SHA-256 of the file read back from the directory"}, nil
}

func (t *pathTarget) List(ctx context.Context) ([]Object, error) {
	files, err := t.ag.TargetList(ctx, t.dir)
	if err != nil {
		return nil, err
	}
	out := make([]Object, 0, len(files))
	for _, f := range files {
		out = append(out, Object{Name: f.Name, Size: f.Size, ModTime: f.ModTime})
	}
	return out, nil
}

func (t *pathTarget) Open(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	return t.ag.TargetOpen(ctx, t.dir, name)
}

func (t *pathTarget) Delete(ctx context.Context, name string) error {
	return t.ag.TargetDelete(ctx, t.dir, name)
}
