package backup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/backupfmt"
)

// A mock restore: what restoring a staged backup would change, item by
// item, with both sides rendered as the same stable text. Nothing is
// restored and nothing is loaded into a database: the backup side comes
// from the dump files in the stage, the current side from a fresh
// read-only dump of the live database (made the way a backup makes it and
// parsed as it streams, never written down) and from the live files.

// Item statuses.
const (
	StatusAdded     = "added"
	StatusRemoved   = "removed"
	StatusChanged   = "changed"
	StatusUnchanged = "unchanged"
	StatusKept      = "kept"
)

// Item groups.
const (
	GroupFiles    = "files"
	GroupDatabase = "database"
	GroupSecrets  = "secrets"
)

const (
	// ItemTextCap is the most text one side of an item returns.
	ItemTextCap = 1 << 20
	// tableRetainCap is the most rendered row text kept per table; a larger
	// table is compared by a hash and shown cut.
	tableRetainCap = 64 << 20
	// itemCacheBudget is the rendered text kept per stage; items beyond it
	// are rendered again when asked for.
	itemCacheBudget = 48 << 20
	// maxFileItems bounds the per-file items of one stage.
	maxFileItems = 1500
	// longCell is the length from which a text value shows as a size and hash.
	longCell = 4096
)

// item is a listed item and, once rendered, its text.
type item struct {
	meta agentapi.MockItem
	lang string
	// For database items: where to render it again from.
	db, table string
	cfg       string // component\x00path of a configuration file

	rendered  bool
	cur, bak  string
	masked    bool
	truncated bool
	note      string
}

// stageItems is what Items found for a stage.
type stageItems struct {
	mu    sync.Mutex
	items map[string]*item
	order []string
}

// maskKey makes the random key of a stage's masker.
func newMaskKey() []byte {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		panic(err)
	}
	return k
}

func statusRank(s string) int {
	switch s {
	case StatusChanged, StatusAdded, StatusRemoved:
		return 0
	case StatusKept:
		return 1
	}
	return 2
}

func groupRank(g string) int {
	switch g {
	case GroupFiles:
		return 0
	case GroupDatabase:
		return 1
	}
	return 2
}

// Items lists what restoring the staged backup would change.
func (e *Engine) Items(ctx context.Context, stageID string) (*agentapi.MockItems, error) {
	st, err := e.getStage(stageID)
	if err != nil {
		return nil, err
	}
	b := &itemBuilder{e: e, st: st, mk: st.mask, out: map[string]*item{}, budget: itemCacheBudget}
	if err := b.files(); err != nil {
		return nil, err
	}
	if err := b.sqlite(); err != nil {
		return nil, err
	}
	if err := b.kek(ctx); err != nil {
		return nil, err
	}
	if err := b.databases(ctx); err != nil {
		return nil, err
	}
	list := make([]*item, 0, len(b.out))
	for _, it := range b.out {
		list = append(list, it)
	}
	sort.Slice(list, func(i, j int) bool {
		a, c := list[i].meta, list[j].meta
		if ra, rc := statusRank(a.Status), statusRank(c.Status); ra != rc {
			return ra < rc
		}
		if ga, gc := groupRank(a.Group), groupRank(c.Group); ga != gc {
			return ga < gc
		}
		return a.Name < c.Name
	})
	res := &agentapi.MockItems{Stage: stageID, Items: make([]agentapi.MockItem, 0, len(list))}
	si := &stageItems{items: map[string]*item{}}
	for _, it := range list {
		res.Items = append(res.Items, it.meta)
		si.items[it.meta.ID] = it
		si.order = append(si.order, it.meta.ID)
	}
	st.itemsMu.Lock()
	st.items = si
	st.itemsMu.Unlock()
	return res, nil
}

// Item renders one item of the staged backup on both sides. Items must
// have been listed first.
func (e *Engine) Item(ctx context.Context, stageID, id string) (*agentapi.MockItemDiff, error) {
	st, err := e.getStage(stageID)
	if err != nil {
		return nil, err
	}
	st.itemsMu.Lock()
	si := st.items
	st.itemsMu.Unlock()
	if si == nil {
		if _, err := e.Items(ctx, stageID); err != nil {
			return nil, err
		}
		st.itemsMu.Lock()
		si = st.items
		st.itemsMu.Unlock()
	}
	si.mu.Lock()
	it, ok := si.items[id]
	si.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: no item %q in this backup", ErrNotFound, id)
	}
	if !it.rendered {
		b := &itemBuilder{e: e, st: st, mk: st.mask, out: map[string]*item{}, budget: 1 << 62}
		if err := b.rerender(ctx, it); err != nil {
			return nil, err
		}
	}
	return &agentapi.MockItemDiff{ID: it.meta.ID, Name: it.meta.Name, Language: it.lang, Current: it.cur, Backup: it.bak,
		Masked: it.masked, Truncated: it.truncated, Note: it.note}, nil
}

type itemBuilder struct {
	e      *Engine
	st     *stage
	mk     *masker
	out    map[string]*item
	budget int64
	nfiles int
}

func (b *itemBuilder) add(it *item) {
	b.out[it.meta.ID] = it
	if it.rendered && it.db != "" {
		n := int64(len(it.cur) + len(it.bak))
		if n > b.budget {
			it.cur, it.bak, it.rendered = "", "", false
		} else {
			b.budget -= n
		}
	}
}

// --- text helpers ---

// languageOf is the Monaco language for a file path.
func languageOf(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".yaml", ".yml":
		return "yaml"
	case ".json":
		return "json"
	case ".conf", ".ini", ".cnf", ".cfg", ".network", ".netdev", ".service", ".env", ".list":
		return "ini"
	case ".sh":
		return "shell"
	case ".xml":
		return "xml"
	case ".sql":
		return "sql"
	}
	if strings.HasPrefix(p, "/etc/default/") {
		return "shell"
	}
	return "text"
}

// side is one side of a file read for the mock restore.
type side struct {
	exists bool
	size   int64
	sha    string
	head   []byte // up to ItemTextCap+1 bytes
}

func readSide(r io.Reader) (side, error) {
	h := sha256.New()
	head, err := io.ReadAll(io.TeeReader(io.LimitReader(r, ItemTextCap+1), h))
	if err != nil {
		return side{}, err
	}
	rest, err := io.Copy(h, r)
	if err != nil {
		return side{}, err
	}
	return side{exists: true, size: int64(len(head)) + rest, sha: hex.EncodeToString(h.Sum(nil)), head: head}, nil
}

func readLive(p string) (side, error) {
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return side{}, nil
	}
	if err != nil {
		return side{}, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return side{}, nil
	}
	return readSide(f)
}

func isBinary(head []byte, more bool) bool {
	if slices.Contains(head, 0) {
		return true
	}
	if more { // a cut multi-byte character at the end isn't binary
		for i := 0; i < 3 && len(head) > 0; i++ {
			if utf8.Valid(head) {
				return false
			}
			head = head[:len(head)-1]
		}
	}
	return !utf8.Valid(head)
}

// capText cuts s to ItemTextCap on a line boundary.
func capText(s string) (string, bool) {
	if len(s) <= ItemTextCap {
		return s, false
	}
	s = s[:ItemTextCap]
	if i := strings.LastIndexByte(s, '\n'); i > 0 {
		s = s[:i+1]
	}
	for !utf8.ValidString(s) && len(s) > 0 {
		s = s[:len(s)-1]
	}
	return s, true
}

// lineDelta counts the lines of a that b lacks plus those of b that a lacks.
func lineDelta(a, b string) int {
	count := map[string]int{}
	for _, l := range strings.Split(a, "\n") {
		count[l]++
	}
	for _, l := range strings.Split(b, "\n") {
		count[l]--
	}
	n := 0
	for _, c := range count {
		if c < 0 {
			c = -c
		}
		n += c
	}
	return n
}

func sizeOf(n int64) string { return fmtBytes(n) }

// renderFile masks and caps the text of a file's head.
func (b *itemBuilder) renderFile(s side) (text string, masked, private, truncated bool) {
	raw := string(s.head)
	text, private = b.mk.maskPEM(raw)
	text = b.mk.maskText(text)
	masked = text != raw
	if int64(len(raw)) > ItemTextCap {
		text, truncated = capText(text)
	}
	return
}

// fileItem compares a file in the backup with the same path on this host.
func (b *itemBuilder) fileItem(id, name string, bak, cur side, kept bool, keptWhy string) *item {
	it := &item{meta: agentapi.MockItem{ID: id, Group: GroupFiles, Kind: "file", Name: name}, lang: languageOf(name), rendered: true}
	switch {
	case bak.exists && cur.exists && bak.sha == cur.sha:
		it.meta.Status = StatusUnchanged
	case bak.exists && cur.exists:
		it.meta.Status = StatusChanged
	case bak.exists:
		it.meta.Status = StatusAdded
	default:
		it.meta.Status = StatusKept
	}
	binary := (bak.exists && isBinary(bak.head, bak.size > ItemTextCap)) || (cur.exists && isBinary(cur.head, cur.size > ItemTextCap))
	if binary {
		it.meta.Diffable = false
		it.lang = "text"
		it.bak = binarySummary(bak)
		it.cur = binarySummary(cur)
		it.note = "Binary file: compared by size and sha256."
		it.meta.Summary = fmt.Sprintf("Binary. Backup: %s. Now: %s", sideSize(bak), sideSize(cur))
		if kept {
			it.meta.Summary = "Kept: " + keptWhy + "; " + it.meta.Summary
		}
	} else {
		it.meta.Diffable = true
		var priv1, priv2, tr1, tr2, m1, m2 bool
		it.bak, m1, priv1, tr1 = b.renderFile(bak)
		it.cur, m2, priv2, tr2 = b.renderFile(cur)
		it.masked, it.truncated = m1 || m2, tr1 || tr2
		if priv1 || priv2 || strings.Contains(name, "/credentials/") || strings.HasSuffix(name, ".key") {
			it.meta.Group, it.meta.Kind = GroupSecrets, "secret-file"
		}
		it.meta.Summary = fileSummary(it, bak, cur)
		var notes []string
		if it.masked {
			notes = append(notes, "Secrets are shown as «secret xxxxxxxx» placeholders: equal text means an equal secret.")
		}
		if it.truncated {
			notes = append(notes, "Cut at 1 MiB per side.")
		}
		it.note = strings.Join(notes, " ")
	}
	if kept {
		if it.meta.Status != StatusKept {
			it.meta.Status = StatusKept
		}
		it.note = strings.TrimSpace("A restore keeps this host's own: " + keptWhy + ". " + it.note)
	}
	return it
}

func fileSummary(it *item, bak, cur side) string {
	switch {
	case bak.exists && !cur.exists:
		return fmt.Sprintf("new on this host, %s", sizeOf(bak.size))
	case !bak.exists:
		return fmt.Sprintf("only on this host, %s: a restore leaves it", sizeOf(cur.size))
	case bak.sha == cur.sha:
		return "identical, " + sizeOf(bak.size)
	}
	return fmt.Sprintf("%d lines differ", lineDelta(it.cur, it.bak))
}

func sideSize(s side) string {
	if !s.exists {
		return "absent"
	}
	return sizeOf(s.size)
}

func binarySummary(s side) string {
	if !s.exists {
		return "absent"
	}
	return fmt.Sprintf("size: %d bytes\nsha256: %s", s.size, s.sha)
}

// --- files ---

// aggregated directories hold many files (pictures, voicemail, charging
// records): they are one item each.
func aggregated(src *dirSource) bool {
	return src.MMSContent || src.Path == "/var/lib/asterisk-voicemail/spool" || src.Path == "/var/lib/easyims-chfgw"
}

func (b *itemBuilder) files() error {
	e, st := b.e, b.st
	seen := map[string]bool{}
	type agg struct {
		src                                  *dirSource
		added, changed, same, hostOnly, size int
	}
	aggs := map[string]*agg{}
	for _, en := range st.entries {
		hostPath, ok := strings.CutPrefix(en.name, "files")
		if !ok || !strings.HasPrefix(hostPath, "/") || en.dir {
			continue
		}
		src, rel, ok := sourceOf(hostPath)
		if !ok || (rel != "" && skipped(rel, src.Skip)) {
			continue
		}
		seen[hostPath] = true
		root := e.path(src.Path)
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			real = root
		}
		dst := filepath.Join(real, filepath.FromSlash(rel))
		r, _, err := st.sp.open(en.name)
		if err != nil {
			return err
		}
		bak, err := readSide(r)
		_ = r.Close()
		if err != nil {
			return err
		}
		cur, err := readLive(dst)
		if err != nil {
			return err
		}
		if aggregated(src) {
			a := aggs[src.Path]
			if a == nil {
				a = &agg{src: src}
				aggs[src.Path] = a
			}
			switch {
			case !cur.exists:
				a.added++
			case cur.sha != bak.sha:
				a.changed++
			default:
				a.same++
			}
			a.size += int(bak.size)
			continue
		}
		if b.nfiles >= maxFileItems {
			continue
		}
		b.nfiles++
		kept := rel != "" && skipped(rel, src.KeepHost)
		b.add(b.fileItem("f:"+hostPath, hostPath, bak, cur, kept, keepHostWhy[hostPath]))
	}
	// Files only this host has (a restore leaves them), in the directories
	// that hold configuration and state.
	for i := range dirSources {
		src := &dirSources[i]
		if aggregated(src) {
			a := aggs[src.Path]
			if a == nil {
				a = &agg{src: src}
			}
			real, err := filepath.EvalSymlinks(e.path(src.Path))
			if err == nil {
				_ = filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
					if err != nil || !d.Type().IsRegular() {
						return nil
					}
					rel, _ := filepath.Rel(real, p)
					hp := src.Path + "/" + filepath.ToSlash(rel)
					if !seen[hp] && !skipped(filepath.ToSlash(rel), src.Skip) {
						a.hostOnly++
					}
					return nil
				})
			}
			aggs[src.Path] = a
			continue
		}
		real, err := filepath.EvalSymlinks(e.path(src.Path))
		if err != nil {
			continue
		}
		_ = filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
			if err != nil || b.nfiles >= maxFileItems {
				return nil
			}
			rel, _ := filepath.Rel(real, p)
			rel = filepath.ToSlash(rel)
			if rel != "." && skipped(rel, src.Skip) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			hp := src.Path + "/" + rel
			if seen[hp] {
				return nil
			}
			cur, err := readLive(p)
			if err != nil || !cur.exists {
				return nil
			}
			b.nfiles++
			b.add(b.fileItem("f:"+hp, hp, side{}, cur, false, ""))
			return nil
		})
	}
	for _, a := range aggs {
		it := &item{meta: agentapi.MockItem{ID: "dir:" + a.src.Path, Group: GroupFiles, Kind: "directory", Name: a.src.Path + "/ (all files)"}, lang: "text", rendered: true}
		total := a.added + a.changed + a.same
		if total == 0 && a.hostOnly == 0 {
			continue
		}
		switch {
		case a.added+a.changed > 0:
			it.meta.Status = StatusChanged
			if a.changed == 0 && a.same == 0 {
				it.meta.Status = StatusAdded
			}
		case a.hostOnly > 0:
			it.meta.Status = StatusKept
		default:
			it.meta.Status = StatusUnchanged
		}
		it.meta.Summary = fmt.Sprintf("Backup: %d files (%d not on this host, %d changed, %d identical); %d only on this host (a restore leaves them)", total, a.added, a.changed, a.same, a.hostOnly)
		it.bak = it.meta.Summary
		it.cur = fmt.Sprintf("%d files here that the backup also holds, %d only here", a.changed+a.same, a.hostOnly)
		it.note = "Many files: summarised, not shown one by one."
		b.add(it)
	}
	return nil
}

// --- sqlite databases and the key ---

func (b *itemBuilder) sqlite() error {
	e, st := b.e, b.st
	for _, en := range st.entries {
		hostPath, ok := strings.CutPrefix(en.name, "sqlite")
		if !ok || en.dir || strings.HasSuffix(hostPath, "-wal") || !strings.HasPrefix(hostPath, "/") {
			continue
		}
		r, _, err := st.sp.open(en.name)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(h, r)
		_ = r.Close()
		if err != nil {
			return err
		}
		bak := side{exists: true, size: n, sha: hex.EncodeToString(h.Sum(nil))}
		cur := side{}
		if f, err := os.Open(e.path(hostPath)); err == nil {
			hh := sha256.New()
			if n, err := io.Copy(hh, f); err == nil {
				cur = side{exists: true, size: n, sha: hex.EncodeToString(hh.Sum(nil))}
			}
			_ = f.Close()
		}
		it := &item{meta: agentapi.MockItem{ID: "sq:" + hostPath, Group: GroupDatabase, Kind: "sqlite", Name: hostPath}, lang: "text", rendered: true,
			bak: binarySummary(bak), cur: binarySummary(cur),
			note: "A SQLite database, compared as a file by size and sha256. A running service changes it all the time, so \"changed\" is common."}
		switch {
		case !cur.exists:
			it.meta.Status = StatusAdded
		case cur.sha == bak.sha:
			it.meta.Status = StatusUnchanged
		default:
			it.meta.Status = StatusChanged
		}
		it.meta.Summary = fmt.Sprintf("Backup: %s. Now: %s", sideSize(bak), sideSize(cur))
		b.add(it)
	}
	return nil
}

func (b *itemBuilder) kek(ctx context.Context) error {
	r, _, err := b.st.sp.open(kekEntry)
	if err != nil {
		return nil // an old backup without one
	}
	bak, err := io.ReadAll(io.LimitReader(r, 4096))
	_ = r.Close()
	if err != nil {
		return err
	}
	defer clear(bak)
	it := &item{meta: agentapi.MockItem{ID: "secret:kek", Group: GroupSecrets, Kind: "kek", Name: "EasyIMS key-encryption key (KEK)", Diffable: true}, lang: "text", rendered: true, masked: true}
	cur, cerr := b.e.KEK.Read(ctx)
	defer clear(cur)
	norm := func(x []byte) string { return b.mk.secret(strings.TrimSpace(string(x))) }
	it.bak = norm(bak)
	if cerr == nil {
		it.cur = norm(cur)
	}
	switch {
	case cerr != nil:
		it.meta.Status = StatusAdded
	case it.cur == it.bak:
		it.meta.Status = StatusUnchanged
	default:
		it.meta.Status = StatusChanged
	}
	it.meta.Summary = "the key that decrypts the secrets in the easyims database; a restore seals the backup's key for this host"
	it.note = "Never shown: only a masked fingerprint, equal when the keys are equal."
	b.add(it)
	return nil
}

// --- databases ---

// friendly names and kinds of the tables people look for.
var tableNames = map[string][2]string{
	"ims_hss_db.subscriber":        {"hss_subscribers", "HSS Subscribers (IMSI, MSISDN)"},
	"ims_hss_db.ims_subscriber":    {"ims_subscribers", "IMS Subscribers (IMPI, IMPU, MSISDN)"},
	"ims_hss_db.auc":               {"auc", "AUC (Authentication Keys, masked)"},
	"ims_hss_db.apn":               {"apn", "HSS APNs"},
	"ims_hss_db.tft":               {"tft", "HSS TFTs"},
	"easyims.users":                {"users", "Users"},
	"easyims.roles":                {"roles", "Roles"},
	"easyims.role_permissions":     {"roles", "Role Permissions"},
	"easyims.user_roles":           {"users", "User Roles"},
	"easyims.api_tokens":           {"api_tokens", "API Tokens (no token values)"},
	"easyims.app_settings":         {"settings", "App Settings (trunks, DIDs, voicemail, SMSC, ...)"},
	"easyims.settings_versions":    {"settings_versions", "Settings Versions"},
	"easyims.site_versions":        {"plan_versions", "Plan Versions"},
	"easyims.config_revisions":     {"config_revisions", "Configuration Revisions"},
	"easyims.config_drafts":        {"config_drafts", "Configuration Drafts"},
	"easyims.secrets":              {"secrets", "Sealed Secrets (masked)"},
	"easyims.audit_log":            {"audit", "Audit Log"},
	"easyims.core_subscriber_sync": {"core_subscribers", "Core Subscriber Sync"},
	"mmtel.services":               {"mmtel", "MMTel Services"},
}

func (b *itemBuilder) tableLabel(db, table string) (kind, name string) {
	if v, ok := tableNames[db+"."+table]; ok {
		return v[0], v[1]
	}
	return "table", db + "." + table
}

// renderedTable is a table rendered as sorted lines.
type renderedTable struct {
	name     string
	cols     []string
	rows     []renderedRow
	n        int // rows seen
	bytes    int64
	overflow bool
	order    string // sha256 over the lines in dump order
	masked   bool
	sorted   bool
}

type renderedRow struct{ key, line string }

type renderedDB struct {
	tables map[string]*renderedTable
	names  []string
	// cfg holds the latest revision of each configuration file:
	// component\x00path -> content.
	cfg map[string]string
}

// renderDump parses a dump into rendered tables.
func (b *itemBuilder) renderDump(db string, r io.Reader) (*renderedDB, error) {
	out := &renderedDB{tables: map[string]*renderedTable{}, cfg: map[string]string{}}
	cfgID := map[string]int64{}
	type tinfo struct {
		secret []bool
		pk     []int
	}
	infos := map[string]*tinfo{}
	hashes := map[string]interface {
		Write([]byte) (int, error)
		Sum([]byte) []byte
	}{}
	err := parseDump(r, dumpHandler{
		Row: func(t *tableDef, cols []string, row []cell) error {
			if len(cols) == 0 {
				cols = make([]string, len(row))
				for i := range cols {
					cols[i] = "c" + strconv.Itoa(i+1)
				}
			}
			rt := out.tables[t.Name]
			if rt == nil {
				rt = &renderedTable{name: t.Name, cols: cols}
				out.tables[t.Name] = rt
				out.names = append(out.names, t.Name)
				hashes[t.Name] = sha256.New()
				ti := &tinfo{secret: make([]bool, len(cols))}
				for i, c := range cols {
					ti.secret[i] = secretName(c)
				}
				for _, p := range t.PK {
					if i := slices.Index(cols, p); i >= 0 {
						ti.pk = append(ti.pk, i)
					}
				}
				infos[t.Name] = ti
			}
			ti := infos[t.Name]
			if db == b.e.appDB() && t.Name == "app_settings" {
				if i := slices.Index(cols, "name"); i >= 0 && (row[i].S == networkModelSetting || row[i].S == networkRestoredSetting) {
					return nil
				}
			}
			if t.Name == "config_revisions" && db == b.e.appDB() {
				b.noteRevision(out, cfgID, cols, row)
			}
			key, line := b.renderRow(db, t.Name, cols, ti.secret, ti.pk, row, rt)
			rt.n++
			hashes[t.Name].Write([]byte(line))
			hashes[t.Name].Write([]byte{'\n'})
			if rt.overflow || rt.bytes+int64(len(line)) > tableRetainCap {
				rt.overflow = true
				return nil
			}
			rt.bytes += int64(len(line))
			rt.rows = append(rt.rows, renderedRow{key: key, line: line})
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	for name, rt := range out.tables {
		rt.order = hex.EncodeToString(hashes[name].Sum(nil))
		if !rt.overflow {
			sort.SliceStable(rt.rows, func(i, j int) bool { return keyLess(rt.rows[i].key, rt.rows[j].key) })
			rt.sorted = true
		}
	}
	sort.Strings(out.names)
	return out, nil
}

// noteRevision keeps the newest non-deleted revision of each file.
func (b *itemBuilder) noteRevision(out *renderedDB, ids map[string]int64, cols []string, row []cell) {
	get := func(c string) (cell, bool) {
		i := slices.Index(cols, c)
		if i < 0 {
			return cell{}, false
		}
		return row[i], true
	}
	idc, ok1 := get("id")
	comp, ok2 := get("component")
	p, ok3 := get("path")
	content, ok4 := get("content")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return
	}
	id, _ := strconv.ParseInt(idc.S, 10, 64)
	k := comp.S + "\x00" + p.S
	if old, seen := ids[k]; seen && old > id {
		return
	}
	ids[k] = id
	if d, ok := get("deleted"); ok && d.S == "1" {
		delete(out.cfg, k)
		return
	}
	out.cfg[k] = content.S
}

// keyLess orders primary keys: numbers by value, text by bytes.
func keyLess(a, b string) bool {
	pa, pb := strings.Split(a, "\x00"), strings.Split(b, "\x00")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] == pb[i] {
			continue
		}
		x, e1 := strconv.ParseFloat(pa[i], 64)
		y, e2 := strconv.ParseFloat(pb[i], 64)
		if e1 == nil && e2 == nil && x != y {
			return x < y
		}
		return pa[i] < pb[i]
	}
	return len(pa) < len(pb)
}

// renderRow renders a row as "col=value" pairs and its sort key.
func (b *itemBuilder) renderRow(db, table string, cols []string, secret []bool, pk []int, row []cell, rt *renderedTable) (string, string) {
	before := b.mk.n
	defer func() {
		if b.mk.n != before {
			rt.masked = true
		}
	}()
	keyParts := make([]string, 0, len(pk))
	for _, i := range pk {
		keyParts = append(keyParts, row[i].S)
	}
	if table == "app_settings" && db == b.e.appDB() {
		return b.settingBlock(cols, row, rt, keyParts)
	}
	parts := make([]string, len(row))
	for i, c := range row {
		parts[i] = cols[i] + "=" + b.renderCell(c, secret[i], rt)
	}
	line := strings.Join(parts, " ")
	if len(pk) == 0 {
		keyParts = []string{line}
	}
	return strings.Join(keyParts, "\x00"), line
}

// settingBlock renders an app_settings row as its name and pretty JSON.
func (b *itemBuilder) settingBlock(cols []string, row []cell, rt *renderedTable, keyParts []string) (string, string) {
	var name, val string
	var rest []string
	for i, c := range cols {
		switch c {
		case "name":
			name = row[i].S
		case "value":
			val = row[i].S
		case "updated_at":
		default:
			rest = append(rest, c+"="+b.renderCell(row[i], secretName(c), rt))
		}
	}
	body := val
	var v any
	if json.Unmarshal([]byte(val), &v) == nil {
		v = b.mk.maskValue("", v)
		if pretty, err := json.MarshalIndent(v, "", "  "); err == nil {
			body = string(pretty)
		}
	} else {
		body = b.mk.maskText(val)
	}
	if secretName(name) {
		body = b.mk.secret(val)
	}
	line := "## " + name + "\n" + body
	if len(rest) > 0 {
		line += "\n" + strings.Join(rest, " ")
	}
	return name, line
}

func (b *itemBuilder) renderCell(c cell, secret bool, rt *renderedTable) string {
	mk := b.mk
	switch c.Kind {
	case cellNull:
		return "NULL"
	case cellNumber:
		if secret {
			return mk.secret(c.S)
		}
		return c.S
	case cellBit:
		return "b'" + c.S + "'"
	case cellHex:
		if secret {
			return mk.secret(c.S)
		}
		if len(c.S) == 0 {
			return "''"
		}
		if len(c.S) <= 32 {
			return "0x" + hex.EncodeToString([]byte(c.S))
		}
		sum := sha256.Sum256([]byte(c.S))
		return fmt.Sprintf("0x%s…[%d bytes sha256:%s]", hex.EncodeToString([]byte(c.S[:16])), len(c.S), hex.EncodeToString(sum[:4]))
	}
	s := c.S
	if secret {
		return quoteIfNeeded(mk.secret(s))
	}
	if j, ok := mk.maskJSON(s); ok {
		return capLong(j)
	}
	return quoteIfNeeded(capLong(mk.maskText(s)))
}

func capLong(s string) string {
	if len(s) <= longCell {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return fmt.Sprintf("<%d bytes sha256:%s>", len(s), hex.EncodeToString(sum[:6]))
}

func quoteIfNeeded(s string) string {
	if s == "" {
		return `""`
	}
	if strings.HasPrefix(s, "«secret ") && strings.HasSuffix(s, "»") && !strings.ContainsAny(s[len("«secret "):], " \n") {
		return s
	}
	for _, r := range s {
		if r <= ' ' || r == '"' || r == '\\' || r == '=' || r == 0x7f {
			return strconv.Quote(s)
		}
	}
	return s
}

// dumpOf renders the database's dump in the stage (the backup side).
func (b *itemBuilder) backupDB(it backupfmt.Item) (*renderedDB, error) {
	r, _, err := b.st.sp.open(it.Path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return b.renderDump(it.Name, r)
}

// currentDB renders a fresh read-only dump of the live database, made as
// the backup makes it and parsed while it streams: it is never written
// down and never loaded anywhere.
func (b *itemBuilder) currentDB(ctx context.Context, it backupfmt.Item) (*renderedDB, error) {
	have, err := b.e.DB.Databases(ctx)
	if err != nil {
		return nil, fmt.Errorf("list databases: %w", err)
	}
	if !slices.Contains(have, it.Name) {
		return &renderedDB{tables: map[string]*renderedTable{}, cfg: map[string]string{}}, nil
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := b.e.DB.Dump(ctx, it.Name, it.SchemaOnly, pw)
		_ = pw.CloseWithError(err)
		done <- err
	}()
	out, perr := b.renderDump(it.Name, pr)
	_ = pr.CloseWithError(errors.New("closed"))
	derr := <-done
	if derr != nil {
		return nil, fmt.Errorf("read database %s: %w", it.Name, derr)
	}
	return out, perr
}

func (b *itemBuilder) databases(ctx context.Context) error {
	inBackup := map[string]bool{}
	for _, ci := range b.st.m.Contents {
		if ci.Type != "database" {
			continue
		}
		inBackup[ci.Name] = true
		bak, err := b.backupDB(ci)
		if err != nil {
			return err
		}
		cur, err := b.currentDB(ctx, ci)
		if err != nil {
			return err
		}
		b.dbItems(ci.Name, cur, bak)
	}
	if have, err := b.e.DB.Databases(ctx); err == nil {
		for _, d := range Databases {
			if slices.Contains(have, d) && !inBackup[d] {
				b.add(&item{meta: agentapi.MockItem{ID: "db:" + d, Group: GroupDatabase, Kind: "database", Name: d, Status: StatusKept,
					Summary: "on this host, not in the backup: a restore leaves it as it is"}, lang: "text", rendered: true,
					note: "Not in the backup, so a restore does not touch it."})
			}
		}
	}
	return nil
}

func tableStatus(cur, bak *renderedTable) string {
	switch {
	case cur == nil && bak == nil:
		return ""
	case cur == nil || cur.n == 0:
		if bak == nil || bak.n == 0 {
			return ""
		}
		return StatusAdded
	case bak == nil || bak.n == 0:
		return StatusRemoved
	}
	if cur.sorted && bak.sorted {
		if len(cur.rows) == len(bak.rows) {
			same := true
			for i := range cur.rows {
				if cur.rows[i].line != bak.rows[i].line {
					same = false
					break
				}
			}
			if same {
				return StatusUnchanged
			}
		}
		return StatusChanged
	}
	if cur.order == bak.order && cur.n == bak.n {
		return StatusUnchanged
	}
	return StatusChanged
}

func tableSummary(cur, bak *renderedTable) string {
	n := func(t *renderedTable) int {
		if t == nil {
			return 0
		}
		return t.n
	}
	s := fmt.Sprintf("Backup: %d, now: %d", n(bak), n(cur))
	if cur == nil || bak == nil || !cur.sorted || !bak.sorted {
		if (cur != nil && cur.overflow) || (bak != nil && bak.overflow) {
			s += " rows (too many to list in full)"
		}
		return s
	}
	cm := make(map[string]string, len(cur.rows))
	for _, r := range cur.rows {
		cm[r.key] = r.line
	}
	added, changed := 0, 0
	seen := map[string]bool{}
	for _, r := range bak.rows {
		seen[r.key] = true
		if l, ok := cm[r.key]; !ok {
			added++
		} else if l != r.line {
			changed++
		}
	}
	removed := 0
	for _, r := range cur.rows {
		if !seen[r.key] {
			removed++
		}
	}
	return fmt.Sprintf("%s (%d only in the backup, %d only now, %d changed)", s, added, removed, changed)
}

// tableText is the text of a table: its columns, then one line per row.
func tableText(db string, t *renderedTable) (string, bool, bool) {
	if t == nil {
		return "", false, false
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s.%s: %d rows, columns %s", db, t.name, t.n, strings.Join(t.cols, ", "))
	if !t.sorted {
		sb.WriteString("\n# too many rows to sort: in the order the database returns them")
	}
	sb.WriteByte('\n')
	truncated := t.overflow
	for _, r := range t.rows {
		if sb.Len()+len(r.line) > ItemTextCap {
			truncated = true
			break
		}
		sb.WriteString(r.line)
		sb.WriteByte('\n')
	}
	return sb.String(), t.masked, truncated
}

func (b *itemBuilder) dbItems(db string, cur, bak *renderedDB) {
	names := slices.Clone(bak.names)
	for _, n := range cur.names {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, t := range names {
		c, k := cur.tables[t], bak.tables[t]
		status := tableStatus(c, k)
		if status == "" {
			continue
		}
		kind, label := b.tableLabel(db, t)
		it := &item{meta: agentapi.MockItem{ID: "db:" + db + "." + t, Group: GroupDatabase, Kind: kind, Name: label, Status: status, Diffable: true,
			Summary: tableSummary(c, k)}, lang: "text", db: db, table: t, rendered: true}
		var m1, m2, t1, t2 bool
		it.cur, m1, t1 = tableText(db, c)
		it.bak, m2, t2 = tableText(db, k)
		it.masked, it.truncated = m1 || m2, t1 || t2
		it.note = dbNote(db, t, it.masked, it.truncated)
		b.add(it)
	}
	// Configuration files the restored plan would deploy.
	keys := map[string]bool{}
	for k := range cur.cfg {
		keys[k] = true
	}
	for k := range bak.cfg {
		keys[k] = true
	}
	for k := range keys {
		comp, p, _ := strings.Cut(k, "\x00")
		cv, cok := cur.cfg[k]
		bv, bok := bak.cfg[k]
		it := &item{meta: agentapi.MockItem{ID: "cfg:" + comp + ":" + p, Group: GroupFiles, Kind: "ims-config", Name: p + " (" + comp + ")", Diffable: true},
			lang: languageOf(p), cfg: k, rendered: true}
		var s1, s2 side
		s1.head, s2.head = []byte(bv), []byte(cv)
		var tr1, tr2, m1, m2 bool
		it.bak, m1, _, tr1 = b.renderFile(s1)
		it.cur, m2, _, tr2 = b.renderFile(s2)
		it.masked, it.truncated = m1 || m2, tr1 || tr2
		switch {
		case bok && cok && bv == cv:
			it.meta.Status = StatusUnchanged
			it.meta.Summary = "identical"
		case bok && cok:
			it.meta.Status = StatusChanged
			it.meta.Summary = fmt.Sprintf("%d lines differ", lineDelta(it.cur, it.bak))
		case bok:
			it.meta.Status = StatusAdded
			it.meta.Summary = "new: the restored plan deploys this file"
		default:
			it.meta.Status = StatusRemoved
			it.meta.Summary = "this host has it, the backup's plan does not: a restore's deployment removes it"
		}
		it.note = "The latest saved revision of this configuration file, which a restore deploys when easyims-api starts. Secrets are placeholders."
		b.add(it)
	}
}

func dbNote(db, table string, masked, truncated bool) string {
	var n []string
	if masked {
		n = append(n, "Secrets are shown as «secret xxxxxxxx» placeholders: equal text means an equal secret.")
	}
	if truncated {
		n = append(n, "Cut at 1 MiB per side.")
	}
	if table == "app_settings" {
		n = append(n, "network.model and network.restored are left out: a restore keeps this host's network settings.")
	}
	return strings.Join(n, " ")
}

// rerender renders an item that was not kept in the cache.
func (b *itemBuilder) rerender(ctx context.Context, it *item) error {
	if it.db == "" {
		return fmt.Errorf("%w: item %s cannot be rendered", ErrNotFound, it.meta.ID)
	}
	for _, ci := range b.st.m.Contents {
		if ci.Type != "database" || ci.Name != it.db {
			continue
		}
		bak, err := b.backupDB(ci)
		if err != nil {
			return err
		}
		cur, err := b.currentDB(ctx, ci)
		if err != nil {
			return err
		}
		var m1, m2, t1, t2 bool
		it.cur, m1, t1 = tableText(it.db, cur.tables[it.table])
		it.bak, m2, t2 = tableText(it.db, bak.tables[it.table])
		it.masked, it.truncated, it.rendered = m1 || m2, t1 || t2, true
		return nil
	}
	return fmt.Errorf("%w: item %s cannot be rendered", ErrNotFound, it.meta.ID)
}
