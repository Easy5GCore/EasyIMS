package backuptarget

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/paulmataruso/easyims/internal/backupfmt"
)

// S3Config is an S3-compatible target (AWS S3, MinIO, Ceph, Backblaze B2,
// Wasabi...).
type S3Config struct {
	// Endpoint is a host[:port], or a URL whose scheme says http or https
	// (https when none is given).
	Endpoint  string
	Region    string
	Bucket    string
	Prefix    string
	PathStyle bool
	AccessKey string
	SecretKey string
	// VerifyDownload reads the object back and hashes it, as the other
	// targets do (costs the download's traffic). Without it the upload is
	// verified by its size and the checksum the server checked on receipt.
	VerifyDownload bool
}

// ParseEndpoint splits an endpoint into the host[:port] minio-go wants and
// whether TLS is used.
func ParseEndpoint(ep string) (host string, secure bool, err error) {
	ep = strings.TrimSpace(ep)
	if ep == "" {
		return "", false, errors.New("the endpoint is empty")
	}
	if !strings.Contains(ep, "://") {
		ep = "https://" + ep
	}
	u, err := url.Parse(ep)
	if err != nil || u.Host == "" {
		return "", false, fmt.Errorf("the endpoint %q is not a host name or URL", ep)
	}
	if u.Path != "" && u.Path != "/" {
		return "", false, errors.New("the endpoint can't have a path: put the folder in the prefix field")
	}
	switch u.Scheme {
	case "https":
		return u.Host, true, nil
	case "http":
		return u.Host, false, nil
	}
	return "", false, fmt.Errorf("the endpoint scheme must be http or https, not %q", u.Scheme)
}

// NormalizePrefix returns a prefix without a leading slash and with a
// trailing one (or "").
func NormalizePrefix(p string) string {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" {
		return ""
	}
	return p + "/"
}

type s3Target struct {
	cfg    S3Config
	cl     *minio.Client
	prefix string
}

// DialS3 prepares a client (nothing is sent until it is used).
func DialS3(cfg S3Config) (Target, error) {
	host, secure, err := ParseEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	if cfg.Bucket == "" {
		return nil, errors.New("the bucket is empty")
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, errors.New("the access key and secret key are both needed")
	}
	lookup := minio.BucketLookupAuto
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	cl, err := minio.New(host, &minio.Options{Creds: credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""), Secure: secure,
		Region: cfg.Region, BucketLookup: lookup})
	if err != nil {
		return nil, err
	}
	return &s3Target{cfg: cfg, cl: cl, prefix: NormalizePrefix(cfg.Prefix)}, nil
}

func (t *s3Target) Close() {}

// explainS3 turns the server's error codes into something an operator can act on.
func explainS3(err error) error {
	var er minio.ErrorResponse
	if !errors.As(err, &er) {
		return err
	}
	switch er.Code {
	case "InvalidAccessKeyId", "SignatureDoesNotMatch", "AccessDenied", "InvalidAccessKey":
		return fmt.Errorf("the server refused the credentials or the access key may not use this bucket (%s): check the access key, the secret key and the bucket's policy", er.Code)
	case "NoSuchBucket":
		return fmt.Errorf("the bucket %q doesn't exist (create it first)", er.BucketName)
	case "AuthorizationHeaderMalformed", "InvalidRegion":
		return fmt.Errorf("the region is wrong for this endpoint (%s): %s", er.Code, er.Message)
	}
	return err
}

func (t *s3Target) key(name string) string { return t.prefix + name }

func (t *s3Target) Test(ctx context.Context) (string, error) {
	ok, err := t.cl.BucketExists(ctx, t.cfg.Bucket)
	if err != nil {
		return "", explainS3(err)
	}
	if !ok {
		return "", fmt.Errorf("the bucket %q doesn't exist (create it first)", t.cfg.Bucket)
	}
	key := t.key(".easyims-test-" + strconv.FormatInt(time.Now().UnixNano(), 36))
	body := "easyims backup target test\n"
	if _, err := t.cl.PutObject(ctx, t.cfg.Bucket, key, strings.NewReader(body), int64(len(body)), minio.PutObjectOptions{ContentType: "text/plain"}); err != nil {
		return "", fmt.Errorf("write to the bucket: %w", explainS3(err))
	}
	if err := t.cl.RemoveObject(ctx, t.cfg.Bucket, key, minio.RemoveObjectOptions{}); err != nil {
		return "", fmt.Errorf("the test file was written but can't be deleted (retention needs delete permission): %w", explainS3(err))
	}
	objs, err := t.List(ctx)
	if err != nil {
		return "", err
	}
	where := t.cfg.Bucket
	if t.prefix != "" {
		where += "/" + t.prefix
	}
	return fmt.Sprintf("Connected to %s; bucket %s is writable (%d backup file(s) there)", t.cfg.Endpoint, where, len(objs)), nil
}

func (t *s3Target) Put(ctx context.Context, name string, r io.Reader, size int64, sum string) (Stored, error) {
	if !backupfmt.ValidName(name) {
		return Stored{}, fmt.Errorf("%q is not a backup file name", name)
	}
	h := sha256.New()
	meta := map[string]string{}
	if sum != "" {
		meta["easyims-sha256"] = sum
	}
	_, err := t.cl.PutObject(ctx, t.cfg.Bucket, t.key(name), io.TeeReader(r, h), size, minio.PutObjectOptions{
		ContentType: "application/octet-stream", UserMetadata: meta, PartSize: 64 << 20,
	})
	if err != nil {
		return Stored{}, fmt.Errorf("upload %s: %w", name, explainS3(err))
	}
	sent := hex.EncodeToString(h.Sum(nil))
	if sum != "" && sent != sum {
		_ = t.cl.RemoveObject(ctx, t.cfg.Bucket, t.key(name), minio.RemoveObjectOptions{})
		return Stored{}, errors.New("the backup read from this host changed while it was sent")
	}
	st, err := t.cl.StatObject(ctx, t.cfg.Bucket, t.key(name), minio.StatObjectOptions{})
	if err != nil {
		return Stored{}, fmt.Errorf("check %s after the upload: %w", name, explainS3(err))
	}
	got := Stored{Size: st.Size, Method: "size, and the checksum the server verified on receipt (no download)"}
	if t.cfg.VerifyDownload && st.Size == size {
		o, err := t.cl.GetObject(ctx, t.cfg.Bucket, t.key(name), minio.GetObjectOptions{})
		if err != nil {
			return Stored{}, fmt.Errorf("read back %s: %w", name, explainS3(err))
		}
		defer o.Close()
		h2 := sha256.New()
		if _, err := io.Copy(h2, o); err != nil {
			return Stored{}, fmt.Errorf("read back %s: %w", name, explainS3(err))
		}
		got.SHA256 = hex.EncodeToString(h2.Sum(nil))
		got.Method = "size, and SHA-256 of the object downloaded again"
	}
	if err := verifyStored(name, size, sent, got); err != nil {
		_ = t.cl.RemoveObject(ctx, t.cfg.Bucket, t.key(name), minio.RemoveObjectOptions{})
		return Stored{}, err
	}
	if got.SHA256 == "" {
		got.SHA256 = sent
	}
	return got, nil
}

func (t *s3Target) List(ctx context.Context) ([]Object, error) {
	out := []Object{}
	for o := range t.cl.ListObjects(ctx, t.cfg.Bucket, minio.ListObjectsOptions{Prefix: t.prefix}) {
		if o.Err != nil {
			return nil, fmt.Errorf("list the bucket: %w", explainS3(o.Err))
		}
		name := strings.TrimPrefix(o.Key, t.prefix)
		if strings.Contains(name, "/") || !backupfmt.ValidName(name) {
			continue
		}
		out = append(out, Object{Name: name, Size: o.Size, ModTime: o.LastModified})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

func (t *s3Target) Open(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	if !backupfmt.ValidName(name) {
		return nil, 0, fmt.Errorf("%q is not a backup file name", name)
	}
	st, err := t.cl.StatObject(ctx, t.cfg.Bucket, t.key(name), minio.StatObjectOptions{})
	if err != nil {
		return nil, 0, fmt.Errorf("open %s: %w", name, explainS3(err))
	}
	o, err := t.cl.GetObject(ctx, t.cfg.Bucket, t.key(name), minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, fmt.Errorf("open %s: %w", name, explainS3(err))
	}
	return o, st.Size, nil
}

func (t *s3Target) Delete(ctx context.Context, name string) error {
	if !backupfmt.ValidName(name) {
		return fmt.Errorf("%q is not a backup file name", name)
	}
	return explainS3(t.cl.RemoveObject(ctx, t.cfg.Bucket, t.key(name), minio.RemoveObjectOptions{}))
}
