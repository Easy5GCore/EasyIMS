package agentapi

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// TargetFile is a backup file in a local (or mounted) target directory.
type TargetFile struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

// TargetDirRequest names a local target directory, and a file in it for a
// delete.
type TargetDirRequest struct {
	Dir  string `json:"dir"`
	Name string `json:"name,omitempty"`
}

// TargetPutResult is what the agent stored in a local target directory.
type TargetPutResult struct {
	// SHA256 of the stored file, read back after it was written.
	SHA256 string `json:"sha256"`
}

// TargetTest checks that a local target directory can be written.
func (c *Client) TargetTest(ctx context.Context, dir string) error {
	return c.do(ctx, http.MethodPost, "/v1/backup/target/test", TargetDirRequest{Dir: dir}, nil)
}

// TargetList lists the backup files in a local target directory.
func (c *Client) TargetList(ctx context.Context, dir string) ([]TargetFile, error) {
	var out []TargetFile
	return out, c.do(ctx, http.MethodPost, "/v1/backup/target/list", TargetDirRequest{Dir: dir}, &out)
}

// TargetOpen streams one backup file from a local target directory, as
// stored, with its size.
func (c *Client) TargetOpen(ctx context.Context, dir, name string) (io.ReadCloser, int64, error) {
	q := url.Values{"dir": {dir}, "name": {name}}
	resp, err := c.get(ctx, "/v1/backup/target/get?"+q.Encode())
	if err != nil {
		return nil, 0, err
	}
	return resp.Body, resp.ContentLength, nil
}

// TargetDelete deletes one backup file from a local target directory.
func (c *Client) TargetDelete(ctx context.Context, dir, name string) error {
	return c.do(ctx, http.MethodPost, "/v1/backup/target/delete", TargetDirRequest{Dir: dir, Name: name}, nil)
}

// TargetPut stores body as dir/name on the host: the agent checks the size
// and SHA-256 (when given) as it is written and again from the stored file.
func (c *Client) TargetPut(ctx context.Context, dir, name string, size int64, sha256 string, body io.Reader) (*TargetPutResult, error) {
	q := url.Values{"dir": {dir}, "name": {name}, "size": {strconv.FormatInt(size, 10)}, "sha256": {sha256}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent/v1/backup/target/put?"+q.Encode(), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	var out TargetPutResult
	return &out, c.send(req, &out)
}
