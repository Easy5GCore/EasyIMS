// Package reltest builds release tarballs for tests: the shape make dist
// writes (one top directory, release.json, an optional release.sig).
package reltest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/release"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// Release is a built tarball.
type Release struct {
	Version string
	Tgz     []byte
	SHA256  string
	// Sig is the signature over release.json (raw), when the release was signed.
	Sig []byte
}

// SigB64 is Sig as the X-Release-Signature header carries it.
func (r Release) SigB64() string { return base64.StdEncoding.EncodeToString(r.Sig) }

// Opts say what to build.
type Opts struct {
	Product string
	Version string
	// Sign signs release.json with this key.
	Sign ed25519.PrivateKey
	// Tamper changes a payload file after the manifest was made.
	Tamper bool
	// OmitSigFile leaves release.sig out of the tarball (the signature then comes in a header).
	OmitSigFile bool
	MinFrom     string
}

// Make builds a release.
func Make(t testing.TB, o Opts) Release {
	t.Helper()
	files := map[string]string{"install.sh": "#!/bin/sh\nexit 0\n", "VERSION": o.Version + "\n", "bin/app": "binary " + o.Version}
	m := release.Manifest{Product: o.Product, Version: o.Version, BuiltAt: time.Now().UTC(), Offline: true, MinUpgradeFrom: o.MinFrom,
		StandbyCompatible: release.Range{MinSchema: 1, MaxSchema: 1}}
	order := []string{"VERSION", "bin/app", "install.sh"}
	for _, p := range order {
		s := sha256.Sum256([]byte(files[p]))
		m.Files = append(m.Files, release.File{Path: p, SHA256: hex.EncodeToString(s[:]), Size: int64(len(files[p]))})
	}
	mb, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if o.Tamper {
		files["bin/app"] = "evil"
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	top := o.Product + "-" + o.Version + "/"
	add := func(name, body string, mode int64) {
		if err := tw.WriteHeader(&tar.Header{Name: top + name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	for _, p := range order {
		mode := int64(0o644)
		if p == "install.sh" {
			mode = 0o755
		}
		add(p, files[p], mode)
	}
	add("release.json", string(mb), 0o644)
	var sig []byte
	if o.Sign != nil {
		sig = ed25519.Sign(o.Sign, mb)
		if !o.OmitSigFile {
			add("release.sig", base64.StdEncoding.EncodeToString(sig), 0o644)
		}
	}
	_ = tw.Close()
	_ = zw.Close()
	s := sha256.Sum256(buf.Bytes())
	return Release{Version: o.Version, Tgz: buf.Bytes(), SHA256: hex.EncodeToString(s[:]), Sig: sig}
}
