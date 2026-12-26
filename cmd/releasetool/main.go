// Command releasetool is the release engineer's tool, run by "make dist": it
// writes release.json (the manifest with every file's sha256) into a dist
// directory, signs it with an ed25519 release key, and makes the key pair.
//
//	releasetool manifest -dir D -product P -version V [-commit C] [-offline]
//	                     [-migrations DIR] [-min-upgrade-from V] [-pair-order standby-first]
//	                     [-requires key=value]...
//	releasetool sign     -in D/release.json -out D/release.sig [-key-file F | $RELEASE_SIGNING_KEY]
//	releasetool keygen   -private FILE -public FILE
//	releasetool verify   -dir D -pub FILE
//
// The private key never enters the repository: it is a file (-key-file, or
// $RELEASE_SIGNING_KEY_FILE) or the key's text in $RELEASE_SIGNING_KEY (CI).
// The public key goes to every node's /etc/<product>/release-keys.d/<name>.pub.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/release"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: releasetool manifest|sign|keygen|verify ...")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "manifest":
		err = manifestCmd(os.Args[2:])
	case "sign":
		err = signCmd(os.Args[2:])
	case "keygen":
		err = keygenCmd(os.Args[2:])
	case "verify":
		err = verifyCmd(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "releasetool:", err)
		os.Exit(1)
	}
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func manifestCmd(args []string) error {
	fl := flag.NewFlagSet("manifest", flag.ContinueOnError)
	dir := fl.String("dir", "", "the dist directory (the release root)")
	product := fl.String("product", "", "product name")
	ver := fl.String("version", "", "release version")
	commit := fl.String("commit", "", "source commit")
	offline := fl.Bool("offline", false, "the release needs no GitHub or other third-party download")
	migrations := fl.String("migrations", "", "directory of numbered migrations: the highest number is schema.max_migration")
	minFrom := fl.String("min-upgrade-from", "", "oldest version that may upgrade to this one")
	order := fl.String("pair-order", release.StandbyFirst, "standby-first or active-first")
	built := fl.String("built-at", "", "RFC 3339 build time (default now; SOURCE_DATE_EPOCH honoured)")
	var req multi
	fl.Var(&req, "requires", "key=value the host must provide (repeatable)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *product == "" || *ver == "" {
		return errors.New("-dir, -product and -version are required")
	}
	m := release.Manifest{Product: *product, Version: *ver, Commit: *commit, Offline: *offline, MinUpgradeFrom: *minFrom, PairOrder: *order,
		BuiltAt: time.Now().UTC().Truncate(time.Second)}
	if *built != "" {
		t, err := time.Parse(time.RFC3339, *built)
		if err != nil {
			return err
		}
		m.BuiltAt = t.UTC()
	} else if sde := os.Getenv("SOURCE_DATE_EPOCH"); sde != "" {
		n, err := strconv.ParseInt(sde, 10, 64)
		if err != nil {
			return fmt.Errorf("SOURCE_DATE_EPOCH: %w", err)
		}
		m.BuiltAt = time.Unix(n, 0).UTC()
	}
	if len(req) > 0 {
		m.Requires = map[string]string{}
		for _, r := range req {
			k, v, ok := strings.Cut(r, "=")
			if !ok || k == "" {
				return fmt.Errorf("-requires %q: want key=value", r)
			}
			m.Requires[k] = v
		}
	}
	if *migrations != "" {
		n, err := maxMigration(*migrations)
		if err != nil {
			return err
		}
		m.Schema.MaxMigration = n
		m.StandbyCompatible = release.Range{MinSchema: n, MaxSchema: n}
	}
	files, err := walk(*dir)
	if err != nil {
		return err
	}
	m.Files = files
	if err := m.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if _, err := release.ParseManifest(b); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(*dir, release.ManifestName), append(b, '\n'), 0o644)
}

var reMig = regexp.MustCompile(`^(\d+)[_-]`)

func maxMigration(dir string) (int, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	max := 0
	for _, e := range ents {
		if m := reMig.FindStringSubmatch(e.Name()); m != nil {
			n, _ := strconv.Atoi(m[1])
			if n > max {
				max = n
			}
		}
	}
	return max, nil
}

// walk lists every regular file under dir (but release.json and release.sig),
// refusing links and special files: the node refuses them too.
func walk(dir string) ([]release.File, error) {
	var out []release.File
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == release.ManifestName || rel == release.SignatureName {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file (links and special files are not allowed in a release)", rel)
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		n, err := io.Copy(h, f)
		if err != nil {
			return err
		}
		out = append(out, release.File{Path: rel, SHA256: hex.EncodeToString(h.Sum(nil)), Size: n})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, err
}

// LoadPrivateKey reads an ed25519 private key: PKCS#8 PEM, or base64 or hex of
// the 64-byte key or the 32-byte seed.
func loadPrivateKey(b []byte) (ed25519.PrivateKey, error) {
	if blk, _ := pem.Decode(b); blk != nil {
		k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
		if err != nil {
			return nil, err
		}
		pk, ok := k.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("the key is not an ed25519 key")
		}
		return pk, nil
	}
	t := strings.TrimSpace(string(b))
	raw, err := base64.StdEncoding.DecodeString(t)
	if err != nil {
		if raw, err = hex.DecodeString(t); err != nil {
			return nil, errors.New("the key is neither PEM, base64 nor hex")
		}
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	}
	return nil, fmt.Errorf("a private key is %d or %d bytes, this is %d", ed25519.SeedSize, ed25519.PrivateKeySize, len(raw))
}

func signCmd(args []string) error {
	fl := flag.NewFlagSet("sign", flag.ContinueOnError)
	in := fl.String("in", "", "release.json")
	out := fl.String("out", "", "release.sig")
	keyFile := fl.String("key-file", os.Getenv("RELEASE_SIGNING_KEY_FILE"), "private key file ($RELEASE_SIGNING_KEY_FILE)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *in == "" || *out == "" {
		return errors.New("-in and -out are required")
	}
	var kb []byte
	switch {
	case *keyFile != "":
		var err error
		if kb, err = os.ReadFile(*keyFile); err != nil {
			return err
		}
	case os.Getenv("RELEASE_SIGNING_KEY") != "":
		kb = []byte(os.Getenv("RELEASE_SIGNING_KEY"))
	default:
		return errors.New("no signing key: give -key-file, $RELEASE_SIGNING_KEY_FILE or $RELEASE_SIGNING_KEY")
	}
	k, err := loadPrivateKey(kb)
	if err != nil {
		return err
	}
	msg, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(k, msg)
	fmt.Fprintf(os.Stderr, "signed %s with key %s\n", *in, release.Fingerprint(k.Public().(ed25519.PublicKey)))
	return os.WriteFile(*out, []byte(base64.StdEncoding.EncodeToString(sig)+"\n"), 0o644)
}

func keygenCmd(args []string) error {
	fl := flag.NewFlagSet("keygen", flag.ContinueOnError)
	priv := fl.String("private", "", "where to write the private key (mode 0600)")
	pub := fl.String("public", "", "where to write the public key")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *priv == "" || *pub == "" {
		return errors.New("-private and -public are required")
	}
	for _, f := range []string{*priv, *pub} {
		if _, err := os.Stat(f); err == nil {
			return fmt.Errorf("%s exists: not overwritten", f)
		}
	}
	pk, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	pb, err := x509.MarshalPKCS8PrivateKey(sk)
	if err != nil {
		return err
	}
	ub, err := x509.MarshalPKIXPublicKey(pk)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*priv, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pb}), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(*pub, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: ub}), 0o644); err != nil {
		return err
	}
	fmt.Printf("key %s\nprivate: %s (keep it out of every repository)\npublic:  %s (copy it to each node's release-keys.d)\n", release.Fingerprint(pk), *priv, *pub)
	return nil
}

// verifyCmd checks a dist directory the way a node does, before it is shipped:
// the manifest parses, every listed file is there with its sha256, and the
// signature (if any) verifies against -pub.
func verifyCmd(args []string) error {
	fl := flag.NewFlagSet("verify", flag.ContinueOnError)
	dir := fl.String("dir", "", "the dist directory")
	pub := fl.String("pub", "", "a public key file")
	if err := fl.Parse(args); err != nil {
		return err
	}
	mb, err := os.ReadFile(filepath.Join(*dir, release.ManifestName))
	if err != nil {
		return err
	}
	m, err := release.ParseManifest(mb)
	if err != nil {
		return err
	}
	got, err := walk(*dir)
	if err != nil {
		return err
	}
	if len(got) != len(m.Files) {
		return fmt.Errorf("the directory has %d files, the manifest lists %d", len(got), len(m.Files))
	}
	for i, f := range m.Files {
		if got[i].Path != f.Path || !strings.EqualFold(got[i].SHA256, f.SHA256) {
			return fmt.Errorf("%s does not match the manifest", f.Path)
		}
	}
	sb, err := os.ReadFile(filepath.Join(*dir, release.SignatureName))
	switch {
	case err == nil:
		if *pub == "" {
			return errors.New("the release is signed: give -pub to verify")
		}
		pb, err := os.ReadFile(*pub)
		if err != nil {
			return err
		}
		k, err := release.ParsePublicKey(pb)
		if err != nil {
			return err
		}
		sig, err := release.ParseSignature(sb)
		if err != nil {
			return err
		}
		if !ed25519.Verify(k, mb, sig) {
			return release.ErrBadSignature
		}
		fmt.Printf("ok: %d files, signed by key %s\n", len(got), release.Fingerprint(k))
	case errors.Is(err, fs.ErrNotExist):
		fmt.Printf("ok: %d files, unsigned\n", len(got))
	default:
		return err
	}
	return nil
}
