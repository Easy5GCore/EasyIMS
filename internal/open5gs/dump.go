package open5gs

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// A MongoDB dump of the Open5GS database can be uploaded instead of giving
// a live connection. Accepted, told apart by their first bytes:
//
//   - mongodump --archive, plain or with --gzip (the whole stream gzipped):
//     the mongo-tools archive format;
//   - one collection file from a directory dump, subscribers.bson or
//     subscribers.bson.gz (mongodump --out DIR [--gzip]);
//   - a .tar, .tar.gz/.tgz or .zip of a dump directory: every
//     <db>/subscribers.bson[.gz] in it is read.
//
// Only the subscribers collections are kept; the rest of the dump is read
// past and discarded. Nothing is written to disk.

// ErrDump means the upload isn't a dump EasyIMS can read.
var ErrDump = errors.New("not a MongoDB dump EasyIMS can read")

// The mongo-tools archive format (mongo-tools common/archive): a magic
// number, a prelude (a header document and the collections' metadata
// documents, then a terminator), then blocks: a namespace header document
// {db, collection, EOF, CRC} followed by that collection's documents and a
// terminator.
const (
	archiveMagic = 0x8199e26d
	terminator   = 0xffffffff
	maxDocSize   = 48 << 20 // BSON documents are at most 16 MiB; leave room
)

// Dump is the Open5GS subscribers read from an uploaded dump, by database.
type Dump struct {
	// Format says what the upload was.
	Format string
	// Size is the number of bytes uploaded.
	Size int64

	max  int64
	mu   sync.Mutex
	dbs  map[string][]subDoc
	read time.Time
}

// Databases lists the databases with a subscribers collection.
func (d *Dump) Databases() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.dbs))
	for n := range d.dbs {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Default is the database to show first: open5gs when the dump has it,
// else the one with the most subscribers.
func (d *Dump) Default() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.dbs["open5gs"]; ok {
		return "open5gs"
	}
	best, n := "", -1
	for name, docs := range d.dbs {
		if len(docs) > n || (len(docs) == n && name < best) {
			best, n = name, len(docs)
		}
	}
	return best
}

// Count returns how many subscriber documents db holds.
func (d *Dump) Count(db string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.dbs[db])
}

// Scan lists db's subscribers (without keys) and marks those in the HSS.
func (d *Dump) Scan(ctx context.Context, db string, hss HSS) (*Scan, error) {
	d.mu.Lock()
	docs, ok := d.dbs[db]
	cands := make([]Candidate, 0, len(docs))
	for _, x := range docs {
		cands = append(cands, x.candidate())
	}
	d.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: the dump has no subscribers collection in database %q", ErrDump, db)
	}
	return markInHSS(ctx, db, cands, hss)
}

// Import creates the chosen subscribers of db in the HSS, with the keys
// the dump holds.
func (d *Dump) Import(ctx context.Context, db string, imsis []string, hss HSS) ([]Result, error) {
	d.mu.Lock()
	docs, ok := d.dbs[db]
	byIMSI := make(map[string]subDoc, len(docs))
	for _, x := range docs {
		byIMSI[x.IMSI] = x
	}
	d.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: the dump has no subscribers collection in database %q", ErrDump, db)
	}
	res := importDocs(ctx, imsis, func(imsi string) (subDoc, error) {
		x, ok := byIMSI[imsi]
		if !ok {
			return x, errNotInSource
		}
		return x, nil
	}, hss)
	clear(byIMSI)
	return res, nil
}

// Clear drops the dump's documents (and so the keys they hold).
func (d *Dump) Clear() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, docs := range d.dbs {
		for i := range docs {
			docs[i] = subDoc{}
		}
		delete(d.dbs, k)
	}
}

func (d *Dump) add(db string, raw []byte) error {
	var s subDoc
	if err := bson.Unmarshal(raw, &s); err != nil {
		return fmt.Errorf("%w: a subscriber document in %s isn't valid BSON (%v)", ErrDump, db, err)
	}
	if s.IMSI == "" {
		return nil // not an Open5GS subscriber
	}
	if d.dbs[db] == nil {
		d.dbs[db] = []subDoc{}
	}
	if len(d.dbs[db]) >= maxSubscribers {
		return fmt.Errorf("%w: more than %d subscribers", ErrDump, maxSubscribers)
	}
	d.dbs[db] = append(d.dbs[db], s)
	return nil
}

// countingReader counts and bounds what is read.
type countingReader struct {
	r   io.Reader
	n   int64
	max int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.max > 0 && c.n > c.max {
		return n, fmt.Errorf("%w: larger than %d MB uncompressed", ErrDump, c.max>>20)
	}
	return n, err
}

// ParseDump reads an uploaded dump. name is the uploaded file's name (it
// names the database of a lone subscribers.bson); max bounds the bytes read,
// as uploaded and after each decompression.
func ParseDump(r io.Reader, name string, max int64) (*Dump, error) {
	d := &Dump{dbs: map[string][]subDoc{}, read: time.Now(), max: max}
	cr := &countingReader{r: r, max: max}
	if err := d.parse(cr, name, 0); err != nil {
		d.Clear()
		return nil, err
	}
	d.Size = cr.n
	if len(d.dbs) == 0 {
		return nil, fmt.Errorf("%w: it holds no Open5GS subscribers collection (looked for a collection named subscribers)", ErrDump)
	}
	return d, nil
}

func (d *Dump) parse(r io.Reader, name string, depth int) error {
	if depth > 2 {
		return fmt.Errorf("%w: compressed too many times", ErrDump)
	}
	br := bufio.NewReaderSize(r, 64<<10)
	head, _ := br.Peek(512)
	switch {
	case len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b:
		gz, err := gzip.NewReader(br)
		if err != nil {
			return fmt.Errorf("%w: broken gzip (%v)", ErrDump, err)
		}
		gz.Multistream(true)
		inner := strings.TrimSuffix(strings.TrimSuffix(name, ".gz"), ".tgz")
		if strings.HasSuffix(name, ".tgz") {
			inner += ".tar"
		}
		return d.parse(&countingReader{r: gz, max: d.max}, inner, depth+1)
	case len(head) >= 4 && binary.LittleEndian.Uint32(head) == archiveMagic:
		d.setFormat("mongodump archive (--archive)", depth)
		return d.readArchive(br)
	case len(head) >= 4 && string(head[:4]) == "PK\x03\x04":
		d.setFormat("zip of a dump directory", depth)
		return d.readZip(br)
	case len(head) >= 262 && string(head[257:262]) == "ustar":
		d.setFormat("tar of a dump directory", depth)
		return d.readTar(br)
	case looksLikeBSON(head):
		d.setFormat("collection file (subscribers.bson)", depth)
		return d.readCollection(br, dbFromName(name))
	}
	return fmt.Errorf("%w: expected a mongodump archive, a subscribers.bson file, or a tar/zip of a dump directory", ErrDump)
}

func (d *Dump) setFormat(f string, depth int) {
	if depth > 0 {
		f += ", gzip-compressed"
	}
	d.Format = f
}

// looksLikeBSON checks a BSON document header: a plausible length and a
// known element type (or an empty document).
func looksLikeBSON(head []byte) bool {
	if len(head) < 5 {
		return false
	}
	n := binary.LittleEndian.Uint32(head)
	if n < 5 || n > maxDocSize {
		return false
	}
	t := head[4]
	return (t >= 0x01 && t <= 0x13) || t == 0x7f || t == 0xff || (t == 0 && n == 5)
}

// dbFromName names the database of a lone collection file: "open5gs"
// unless the name says otherwise (open5gs/subscribers.bson).
func dbFromName(name string) string {
	dir := path.Base(path.Dir(strings.ReplaceAll(name, "\\", "/")))
	if dir != "." && dir != "/" && dir != "" {
		return dir
	}
	return "open5gs"
}

// readDoc reads one BSON document, or the archive terminator (term), or
// io.EOF at a clean boundary.
func readDoc(r io.Reader) (doc []byte, term bool, err error) {
	var l [4]byte
	if _, err := io.ReadFull(r, l[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, false, io.EOF
		}
		return nil, false, fmt.Errorf("%w: truncated (%v)", ErrDump, err)
	}
	n := binary.LittleEndian.Uint32(l[:])
	if n == terminator {
		return nil, true, nil
	}
	if n < 5 || n > maxDocSize {
		return nil, false, fmt.Errorf("%w: bad document length %d", ErrDump, n)
	}
	doc = make([]byte, n)
	copy(doc, l[:])
	if _, err := io.ReadFull(r, doc[4:]); err != nil {
		return nil, false, fmt.Errorf("%w: truncated document (%v)", ErrDump, err)
	}
	if doc[n-1] != 0 {
		return nil, false, fmt.Errorf("%w: a document isn't terminated", ErrDump)
	}
	return doc, false, nil
}

// readArchive reads a mongodump archive, keeping the subscribers
// collections' documents.
func (d *Dump) readArchive(r io.Reader) error {
	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return fmt.Errorf("%w: %v", ErrDump, err)
	}
	// Prelude: the header, then the collections' metadata, then a terminator.
	if _, term, err := readDoc(r); err != nil || term {
		return fmt.Errorf("%w: the archive has no prelude header", ErrDump)
	}
	for {
		_, term, err := readDoc(r)
		if err != nil {
			return fmt.Errorf("%w: unreadable prelude (%v)", ErrDump, err)
		}
		if term {
			break
		}
	}
	// Blocks of one collection's documents each.
	for {
		hdr, term, err := readDoc(r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if term {
			return fmt.Errorf("%w: a block without a namespace header", ErrDump)
		}
		var ns struct {
			DB         string `bson:"db"`
			Collection string `bson:"collection"`
			EOF        bool   `bson:"EOF"`
		}
		if err := bson.Unmarshal(hdr, &ns); err != nil {
			return fmt.Errorf("%w: unreadable namespace header (%v)", ErrDump, err)
		}
		keep := ns.Collection == "subscribers"
		for {
			doc, term, err := readDoc(r)
			if err != nil {
				if errors.Is(err, io.EOF) {
					return fmt.Errorf("%w: the archive ends inside a block", ErrDump)
				}
				return err
			}
			if term {
				break
			}
			if keep {
				if err := d.add(ns.DB, doc); err != nil {
					return err
				}
			}
		}
	}
}

// readCollection reads a .bson collection file: documents back to back.
func (d *Dump) readCollection(r io.Reader, db string) error {
	for {
		doc, term, err := readDoc(r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if term {
			return fmt.Errorf("%w: unexpected terminator in a collection file", ErrDump)
		}
		if err := d.add(db, doc); err != nil {
			return err
		}
	}
}

// collectionFile reports whether an archive member is a subscribers
// collection file, and its database (the directory it is in).
func collectionFile(name string) (db string, gz bool, ok bool) {
	name = strings.ReplaceAll(name, "\\", "/")
	base := path.Base(name)
	switch base {
	case "subscribers.bson":
	case "subscribers.bson.gz":
		gz = true
	default:
		return "", false, false
	}
	return dbFromName(name), gz, true
}

func (d *Dump) readMember(r io.Reader, db string, gz bool) error {
	if gz {
		z, err := gzip.NewReader(r)
		if err != nil {
			return fmt.Errorf("%w: broken gzip in %s (%v)", ErrDump, db, err)
		}
		defer z.Close()
		r = &countingReader{r: z, max: d.max}
	}
	return d.readCollection(bufio.NewReader(r), db)
}

func (d *Dump) readTar(r io.Reader) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: broken tar (%v)", ErrDump, err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if db, gz, ok := collectionFile(h.Name); ok {
			if err := d.readMember(tr, db, gz); err != nil {
				return err
			}
		}
	}
}

func (d *Dump) readZip(r io.Reader) error {
	// zip needs random access; the reader is already bounded.
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return fmt.Errorf("%w: broken zip (%v)", ErrDump, err)
	}
	for _, f := range zr.File {
		db, gz, ok := collectionFile(f.Name)
		if !ok || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("%w: %s (%v)", ErrDump, f.Name, err)
		}
		err = d.readMember(&countingReader{r: rc, max: d.max}, db, gz)
		_ = rc.Close()
		if err != nil {
			return err
		}
	}
	clear(b)
	return nil
}
