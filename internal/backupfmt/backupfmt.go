// Package backupfmt is the EasyIMS backup container: a gzip-compressed tar
// archive encrypted with age to a passphrase (scrypt), so a backup can also
// be opened with the standard tools:
//
//	age -d easyims-host-20261214T120000Z.easyims-backup | tar -xz
//	sha256sum -c SHA256SUMS
//
// The first entry is manifest.json (what the backup is and holds), the last
// is SHA256SUMS (the SHA-256 of every file before it, in sha256sum's
// format). A reader checks the format, refuses newer format versions and
// verifies every checksum before anything is used.
package backupfmt

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"filippo.io/age"
)

// Format identifies EasyIMS backups; Version is the newest format this
// build reads and the one it writes.
const (
	Format  = "easyims-backup"
	Version = 1
)

// Kinds of backup.
const (
	KindFull        = "full"
	KindSubscribers = "subscribers"
)

// File name extensions, per kind.
const (
	ExtFull        = ".easyims-backup"
	ExtSubscribers = ".easyims-subscribers"
)

// Entry names every backup has.
const (
	ManifestName = "manifest.json"
	SumsName     = "SHA256SUMS"
)

// MinPassphrase is the shortest passphrase accepted, in characters.
const MinPassphrase = 12

// testWorkFactor lowers scrypt's cost in tests (0: age's default).
var testWorkFactor = 0

// MaxPassphrase bounds a passphrase (scrypt hashes all of it).
const MaxPassphrase = 1024

// Errors a reader returns.
var (
	ErrPassphrase  = errors.New("wrong passphrase or age identity (or the file was encrypted to another one)")
	ErrNotBackup   = errors.New("not an EasyIMS backup: the file isn't age-encrypted with a passphrase or an age key")
	ErrNewerFormat = errors.New("this backup was made by a newer EasyIMS (backup format newer than this version reads): upgrade EasyIMS first")
	ErrChecksum    = errors.New("the backup is damaged: a checksum doesn't match")
	ErrTooLarge    = errors.New("the backup is larger than allowed")
)

// CheckPassphrase enforces the passphrase rules (length only: the
// passphrase is the user's; EasyIMS offers to generate one).
func CheckPassphrase(p string) error {
	n := utf8.RuneCountInString(p)
	switch {
	case n < MinPassphrase:
		return fmt.Errorf("the passphrase must be at least %d characters", MinPassphrase)
	case len(p) > MaxPassphrase:
		return fmt.Errorf("the passphrase must be at most %d bytes", MaxPassphrase)
	case strings.TrimSpace(p) != p:
		return errors.New("the passphrase can't start or end with spaces")
	}
	return nil
}

// Recipients are who a backup is encrypted to: a passphrase (age's scrypt
// recipient) or one or more age X25519 public keys (for backups made with
// nobody present: the host holds only the public key and can't open them).
type Recipients []age.Recipient

// identityMark is in every age identity (secret key) file.
const identityMark = "AGE-SECRET-KEY-1"

// IsIdentity reports whether secret is an age identity (the text of an
// identity file, as "age-keygen" writes it) rather than a passphrase.
func IsIdentity(secret string) bool { return strings.Contains(secret, identityMark) }

// PassphraseRecipients encrypts to a passphrase.
func PassphraseRecipients(passphrase string) (Recipients, error) {
	if err := CheckPassphrase(passphrase); err != nil {
		return nil, err
	}
	r, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return nil, err
	}
	if testWorkFactor > 0 {
		r.SetWorkFactor(testWorkFactor)
	}
	return Recipients{r}, nil
}

// ParseRecipients reads age X25519 public keys ("age1...", one per line or
// separated by spaces; blank lines and # comments are ignored).
func ParseRecipients(s string) (Recipients, error) {
	var out Recipients
	for _, line := range strings.Split(s, "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		for _, f := range strings.Fields(line) {
			//lint:ignore SA1019 X25519 is what age-keygen and every age release make; hybrid post-quantum keys are a later option (ADR-0034)
			r, err := age.ParseX25519Recipient(f)
			if err != nil {
				return nil, fmt.Errorf("not an age public key (it starts with age1): %w", err)
			}
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("give an age public key (it starts with age1)")
	}
	return out, nil
}

// GenerateIdentity makes an age key pair: the identity (the secret key, as
// the text of an identity file) and the public key that encrypts to it.
func GenerateIdentity() (identity, recipient string, err error) {
	//lint:ignore SA1019 X25519 is what age-keygen and every age release make; hybrid post-quantum keys are a later option (ADR-0034)
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return "", "", err
	}
	return "# EasyIMS backup key: keep this file safe and away from the host.\n# public key: " + id.Recipient().String() + "\n" + id.String() + "\n", id.Recipient().String(), nil
}

// parseIdentities reads the identities of an age identity file.
func parseIdentities(secret string) ([]age.Identity, error) {
	ids, err := age.ParseIdentities(strings.NewReader(secret))
	if err != nil {
		return nil, fmt.Errorf("not a valid age identity: %w", err)
	}
	if len(ids) == 0 {
		return nil, errors.New("not a valid age identity: no key found")
	}
	return ids, nil
}

// CheckSecret validates what opens a backup: a passphrase or an age
// identity.
func CheckSecret(secret string) error {
	if IsIdentity(secret) {
		_, err := parseIdentities(secret)
		return err
	}
	return CheckPassphrase(secret)
}

// RecipientsOf returns the public keys ("age1...", one per line) of an age
// identity, so that a copy can be encrypted to the same key that opens a
// backup.
func RecipientsOf(identity string) (string, error) {
	ids, err := parseIdentities(identity)
	if err != nil {
		return "", err
	}
	var out []string
	for _, id := range ids {
		x, ok := id.(*age.X25519Identity)
		if !ok {
			return "", errors.New("only age X25519 identities are supported")
		}
		out = append(out, x.Recipient().String())
	}
	return strings.Join(out, "\n"), nil
}

// RecipientsForSecret returns the recipients matching a secret that opens
// backups: the passphrase itself, or the identity's public keys.
func RecipientsForSecret(secret string) (Recipients, error) {
	if !IsIdentity(secret) {
		return PassphraseRecipients(secret)
	}
	text, err := RecipientsOf(secret)
	if err != nil {
		return nil, err
	}
	return ParseRecipients(text)
}

// Ext returns the file name extension of a kind.
func Ext(kind string) string {
	if kind == KindSubscribers {
		return ExtSubscribers
	}
	return ExtFull
}

var unsafeHost = regexp.MustCompile(`[^A-Za-z0-9.-]+`)

// FileName is the name a backup of kind made on host at t gets:
// easyims-<host>-<UTC timestamp>.easyims-backup (or .easyims-subscribers).
func FileName(kind, host string, t time.Time) string {
	h := strings.Trim(unsafeHost.ReplaceAllString(host, "-"), "-.")
	if h == "" {
		h = "host"
	}
	if len(h) > 63 {
		h = h[:63]
	}
	return "easyims-" + h + "-" + t.UTC().Format("20060102T150405Z") + Ext(kind)
}

// nameRe matches the names FileName produces (with an optional label
// before the extension), and so the names a backup directory may hold.
var nameRe = regexp.MustCompile(`^easyims-[A-Za-z0-9.-]{1,63}-[0-9]{8}T[0-9]{6}Z(-[a-z0-9-]{1,32})?\.(easyims-backup|easyims-subscribers)$`)

// ValidName reports whether name is a backup file name EasyIMS made.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// KindOfName returns the kind a backup file name says, or "".
func KindOfName(name string) string {
	switch {
	case strings.HasSuffix(name, ExtFull):
		return KindFull
	case strings.HasSuffix(name, ExtSubscribers):
		return KindSubscribers
	}
	return ""
}

// Interface is one of the source host's network interfaces.
type Interface struct {
	Name      string   `json:"name"`
	MAC       string   `json:"mac,omitempty"`
	Addresses []string `json:"addresses"`
}

// HostFacts describe the host a full backup was made on, to warn when it
// is restored on another one.
type HostFacts struct {
	Hostname string `json:"hostname"`
	// MachineID is a hash of /etc/machine-id (not the ID itself).
	MachineID  string      `json:"machine_id,omitempty"`
	Interfaces []Interface `json:"interfaces"`
	// Listen is the web UI's address on that host.
	Listen string `json:"listen,omitempty"`
}

// Item is one part of a backup's contents.
type Item struct {
	// Type is database, directory, file, sqlite, key or subscribers.
	Type string `json:"type"`
	// Name is what the item is (a database name, a path).
	Name string `json:"name"`
	// Path is where it is in the archive (a file or a directory prefix).
	Path        string `json:"path"`
	Description string `json:"description"`
	Bytes       int64  `json:"bytes"`
	Files       int    `json:"files,omitempty"`
	// SchemaOnly lists tables backed up without their rows.
	SchemaOnly []string `json:"schema_only,omitempty"`
	// Restore says what a restore does with the item: "restore" or
	// "keep_host" (kept from the host being restored, see the docs).
	Restore string `json:"restore,omitempty"`
}

// Options are the choices a backup was made with.
type Options struct {
	IncludeHistory bool `json:"include_history"`
}

// Manifest describes a backup. It is the archive's first entry.
type Manifest struct {
	Format         string         `json:"format"`
	FormatVersion  int            `json:"format_version"`
	Kind           string         `json:"kind"`
	Created        time.Time      `json:"created"`
	EasyIMSVersion string         `json:"easyims_version"`
	Hostname       string         `json:"hostname"`
	Host           *HostFacts     `json:"host,omitempty"`
	CreatedBy      string         `json:"created_by,omitempty"`
	Label          string         `json:"label,omitempty"`
	Contents       []Item         `json:"contents"`
	Counts         map[string]int `json:"counts"`
	Options        Options        `json:"options"`
	Notes          []string       `json:"notes,omitempty"`
}

// Check validates a manifest read from a backup.
func (m *Manifest) Check() error {
	if m.Format != Format {
		return ErrNotBackup
	}
	if m.FormatVersion > Version {
		return fmt.Errorf("%w (format %d, this EasyIMS reads up to %d)", ErrNewerFormat, m.FormatVersion, Version)
	}
	if m.FormatVersion < 1 {
		return fmt.Errorf("%w: format version %d", ErrNotBackup, m.FormatVersion)
	}
	if m.Kind != KindFull && m.Kind != KindSubscribers {
		return fmt.Errorf("unknown backup kind %q", m.Kind)
	}
	return nil
}

// FileMeta is the ownership and mode a file is stored with.
type FileMeta struct {
	Mode    int64
	UID     int
	GID     int
	Uname   string
	Gname   string
	ModTime time.Time
}

// Writer writes a backup: NewWriter, then AddFile/AddBytes/AddDir, then Close.
type Writer struct {
	enc  io.WriteCloser
	gz   *gzip.Writer
	tw   *tar.Writer
	sums []string
	seen map[string]bool
}

// NewWriter starts a backup on dst, encrypted to passphrase, and writes
// the manifest as its first entry.
func NewWriter(dst io.Writer, passphrase string, m Manifest) (*Writer, error) {
	rec, err := PassphraseRecipients(passphrase)
	if err != nil {
		return nil, err
	}
	return NewWriterTo(dst, rec, m)
}

// NewWriterTo starts a backup on dst, encrypted to rec, and writes the
// manifest as its first entry.
func NewWriterTo(dst io.Writer, rec Recipients, m Manifest) (*Writer, error) {
	if len(rec) == 0 {
		return nil, errors.New("no passphrase or public key to encrypt the backup to")
	}
	m.Format, m.FormatVersion = Format, Version
	if err := m.Check(); err != nil {
		return nil, err
	}
	if m.Contents == nil {
		m.Contents = []Item{}
	}
	if m.Counts == nil {
		m.Counts = map[string]int{}
	}
	enc, err := age.Encrypt(dst, rec...)
	if err != nil {
		return nil, err
	}
	gz, _ := gzip.NewWriterLevel(enc, gzip.DefaultCompression)
	w := &Writer{enc: enc, gz: gz, tw: tar.NewWriter(gz), seen: map[string]bool{}}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := w.AddBytes(ManifestName, append(b, '\n'), 0o600); err != nil {
		return nil, err
	}
	return w, nil
}

func checkEntryName(name string) error {
	if name == "" || name != path.Clean(name) || path.IsAbs(name) || name == "." || strings.HasPrefix(name, "../") || name == ".." ||
		strings.ContainsAny(name, "\\\x00\n\r") || !utf8.ValidString(name) {
		return fmt.Errorf("unsafe archive entry name %q", name)
	}
	return nil
}

// AddBytes stores b as the file name.
func (w *Writer) AddBytes(name string, b []byte, mode int64) error {
	return w.AddFile(name, FileMeta{Mode: mode, ModTime: time.Now()}, bytes.NewReader(b), int64(len(b)))
}

// AddFile stores size bytes from r as the file name. r must hold exactly size bytes.
func (w *Writer) AddFile(name string, meta FileMeta, r io.Reader, size int64) error {
	if err := checkEntryName(name); err != nil {
		return err
	}
	if name == SumsName || (name == ManifestName && len(w.seen) > 0) || w.seen[name] {
		return fmt.Errorf("duplicate or reserved archive entry %q", name)
	}
	w.seen[name] = true
	hdr := &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: size, Mode: meta.Mode & 0o7777, Uid: meta.UID, Gid: meta.GID,
		Uname: meta.Uname, Gname: meta.Gname, ModTime: meta.ModTime.UTC().Truncate(time.Second), Format: tar.FormatPAX}
	if err := w.tw.WriteHeader(hdr); err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(w.tw, io.TeeReader(r, h))
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if n != size {
		return fmt.Errorf("%s: changed while it was being read (%d bytes, expected %d)", name, n, size)
	}
	w.sums = append(w.sums, hex.EncodeToString(h.Sum(nil))+"  "+name)
	return nil
}

// AddDir stores a directory entry (so a restore recreates it with its
// owner and mode).
func (w *Writer) AddDir(name string, meta FileMeta) error {
	if err := checkEntryName(name); err != nil {
		return err
	}
	if w.seen[name+"/"] {
		return nil
	}
	w.seen[name+"/"] = true
	return w.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: meta.Mode & 0o7777, Uid: meta.UID, Gid: meta.GID,
		Uname: meta.Uname, Gname: meta.Gname, ModTime: meta.ModTime.UTC().Truncate(time.Second), Format: tar.FormatPAX})
}

// Close writes SHA256SUMS and finishes the archive and the encryption.
func (w *Writer) Close() error {
	sums := strings.Join(w.sums, "\n") + "\n"
	hdr := &tar.Header{Typeflag: tar.TypeReg, Name: SumsName, Size: int64(len(sums)), Mode: 0o600, ModTime: time.Now().UTC().Truncate(time.Second), Format: tar.FormatPAX}
	if err := w.tw.WriteHeader(hdr); err != nil {
		return err
	}
	if _, err := io.WriteString(w.tw, sums); err != nil {
		return err
	}
	if err := w.tw.Close(); err != nil {
		return err
	}
	if err := w.gz.Close(); err != nil {
		return err
	}
	return w.enc.Close()
}

// Reader reads a backup entry by entry.
type Reader struct {
	tr       *tar.Reader
	manifest Manifest
	sums     map[string]string
	order    []string
	done     bool
}

// Open decrypts src with secret (a passphrase, or the text of an age
// identity file) and reads the manifest. Wrong secrets and files that
// aren't backups are told apart.
func Open(src io.Reader, secret string) (*Reader, error) {
	var ids []age.Identity
	if IsIdentity(secret) {
		var err error
		if ids, err = parseIdentities(secret); err != nil {
			return nil, err
		}
	} else {
		id, err := age.NewScryptIdentity(secret)
		if err != nil {
			return nil, ErrPassphrase
		}
		ids = []age.Identity{id}
	}
	br := bufio.NewReader(src)
	head, _ := br.Peek(32)
	if !bytes.HasPrefix(head, []byte("age-encryption.org/")) {
		return nil, ErrNotBackup
	}
	plain, err := age.Decrypt(br, ids...)
	if err != nil {
		var nm *age.NoIdentityMatchError
		if errors.As(err, &nm) || strings.Contains(err.Error(), "incorrect") {
			return nil, ErrPassphrase
		}
		return nil, fmt.Errorf("%w (%v)", ErrNotBackup, err)
	}
	gz, err := gzip.NewReader(plain)
	if err != nil {
		return nil, fmt.Errorf("%w: not a compressed archive inside (%v)", ErrNotBackup, err)
	}
	r := &Reader{tr: tar.NewReader(gz), sums: map[string]string{}}
	hdr, err := r.tr.Next()
	if err != nil || hdr.Name != ManifestName || hdr.Typeflag != tar.TypeReg || hdr.Size > 16<<20 {
		return nil, fmt.Errorf("%w: the first entry isn't %s", ErrNotBackup, ManifestName)
	}
	h := sha256.New()
	b, err := io.ReadAll(io.TeeReader(io.LimitReader(r.tr, hdr.Size), h))
	if err != nil {
		return nil, wrapRead(err)
	}
	if err := json.Unmarshal(b, &r.manifest); err != nil {
		return nil, fmt.Errorf("%w: unreadable manifest (%v)", ErrNotBackup, err)
	}
	if err := r.manifest.Check(); err != nil {
		return nil, err
	}
	r.sums[ManifestName] = hex.EncodeToString(h.Sum(nil))
	r.order = append(r.order, ManifestName)
	return r, nil
}

// wrapRead marks a decryption or decompression error as damage.
func wrapRead(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "chunk") || strings.Contains(err.Error(), "gzip") ||
		strings.Contains(err.Error(), "flate") || strings.Contains(err.Error(), "decrypt") {
		return fmt.Errorf("the backup is damaged or incomplete: %w", err)
	}
	return err
}

// Manifest returns the backup's manifest.
func (r *Reader) Manifest() Manifest { return r.manifest }

// Entry is one archive entry.
type Entry struct {
	Header *tar.Header
	// Body reads a regular file's content; its checksum is recorded as
	// it is read (read it to the end).
	Body io.Reader
}

type hashReader struct {
	r    io.Reader
	h    interface{ Sum([]byte) []byte }
	w    io.Writer
	done func(string)
	n    int64
	size int64
}

func (x *hashReader) Read(p []byte) (int, error) {
	n, err := x.r.Read(p)
	if n > 0 {
		_, _ = x.w.Write(p[:n])
		x.n += int64(n)
	}
	if errors.Is(err, io.EOF) && x.done != nil {
		if x.n == x.size {
			x.done(hex.EncodeToString(x.h.Sum(nil)))
		}
		x.done = nil
	}
	return n, err
}

// Next returns the next entry, or io.EOF after SHA256SUMS was read and
// every file read checked against it. Files not read to their end count
// as damaged.
func (r *Reader) Next() (*Entry, error) {
	if r.done {
		return nil, io.EOF
	}
	hdr, err := r.tr.Next()
	if errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: %s is missing (the backup is incomplete)", ErrChecksum, SumsName)
	}
	if err != nil {
		return nil, wrapRead(err)
	}
	if err := checkEntryName(strings.TrimSuffix(hdr.Name, "/")); err != nil {
		return nil, err
	}
	if hdr.Name == SumsName {
		if err := r.verify(); err != nil {
			return nil, err
		}
		r.done = true
		if _, err := r.tr.Next(); !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: entries after %s", ErrChecksum, SumsName)
		}
		return nil, io.EOF
	}
	switch hdr.Typeflag {
	case tar.TypeDir:
		return &Entry{Header: hdr, Body: bytes.NewReader(nil)}, nil
	case tar.TypeReg:
	default:
		return nil, fmt.Errorf("unsupported archive entry %q (type %c)", hdr.Name, hdr.Typeflag)
	}
	if _, dup := r.sums[hdr.Name]; dup {
		return nil, fmt.Errorf("duplicate archive entry %q", hdr.Name)
	}
	name := hdr.Name
	r.sums[name] = "" // read but not finished
	r.order = append(r.order, name)
	h := sha256.New()
	return &Entry{Header: hdr, Body: &hashReader{r: r.tr, h: h, w: h, size: hdr.Size, done: func(s string) { r.sums[name] = s }}}, nil
}

func (r *Reader) verify() error {
	b, err := io.ReadAll(io.LimitReader(r.tr, 64<<20))
	if err != nil {
		return wrapRead(err)
	}
	want := map[string]string{}
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		sum, name, ok := strings.Cut(line, "  ")
		if !ok || len(sum) != 64 {
			return fmt.Errorf("%w: unreadable %s line", ErrChecksum, SumsName)
		}
		want[name] = sum
	}
	for _, name := range r.order {
		got := r.sums[name]
		if got == "" {
			return fmt.Errorf("%w: %s was not read completely", ErrChecksum, name)
		}
		if want[name] != got {
			return fmt.Errorf("%w (%s)", ErrChecksum, name)
		}
		delete(want, name)
	}
	if len(want) > 0 {
		missing := make([]string, 0, len(want))
		for n := range want {
			missing = append(missing, n)
		}
		sort.Strings(missing)
		return fmt.Errorf("%w: missing from the archive: %s", ErrChecksum, strings.Join(missing, ", "))
	}
	return nil
}

// ReadAll reads a whole (small) backup into memory and verifies it. It is
// for subscriber backups; max bounds the decompressed size.
func ReadAll(src io.Reader, passphrase string, max int64) (Manifest, map[string][]byte, error) {
	r, err := Open(src, passphrase)
	if err != nil {
		return Manifest{}, nil, err
	}
	files := map[string][]byte{}
	var total int64
	for {
		e, err := r.Next()
		if errors.Is(err, io.EOF) {
			return r.Manifest(), files, nil
		}
		if err != nil {
			return Manifest{}, nil, err
		}
		if e.Header.Typeflag != tar.TypeReg {
			continue
		}
		total += e.Header.Size
		if total > max {
			return Manifest{}, nil, ErrTooLarge
		}
		b, err := io.ReadAll(e.Body)
		if err != nil {
			return Manifest{}, nil, wrapRead(err)
		}
		files[e.Header.Name] = b
	}
}

// Verified describes a verified backup.
type Verified struct {
	Manifest Manifest
	Files    int
	Dirs     int
	Bytes    int64
}

// Verify decrypts a backup and checks every checksum without keeping
// anything: what "age -d" and sha256sum would show, in one pass.
func Verify(src io.Reader, passphrase string) (*Verified, error) {
	r, err := Open(src, passphrase)
	if err != nil {
		return nil, err
	}
	out := &Verified{Manifest: r.Manifest()}
	for {
		e, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if e.Header.Typeflag == tar.TypeDir {
			out.Dirs++
			continue
		}
		n, err := io.Copy(io.Discard, e.Body)
		if err != nil {
			return nil, wrapRead(err)
		}
		out.Files++
		out.Bytes += n
	}
}
