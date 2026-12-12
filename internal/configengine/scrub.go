package configengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/paulmataruso/easyims/internal/audit"
)

// The history scrub re-masks secret values already stored in EasyIMS's
// history with the current rules: configuration revisions, the per-job
// file diffs, drafts, deployed-configuration versions, settings versions
// and job logs. Two passes per stored text:
//
//   - by key: configuration content is masked again with Mask, so a value
//     under a key an older rule did not recognise becomes a placeholder;
//   - by value: every value the secret store holds (that is distinctive
//     enough to search for) is replaced by its placeholder wherever it
//     appears, in any table, whatever surrounds it.
//
// A value found by key that the store doesn't hold (an older generated
// password, say) is kept in the store under the placeholder's name, so a
// restore of that revision still writes a working file. The audit log is
// append-only and hash-chained: it is searched and the count reported,
// never changed. The current settings (app_settings) are counted too.
// Reports hold counts only, never values.

// scrubSetting is the app_settings row with the last scrub's report.
const scrubSetting = "secret_scrub"

// ScrubCount is what the scrub did to one table column.
type ScrubCount struct {
	Table   string `json:"table"`
	Rows    int    `json:"rows"`
	Changed int    `json:"changed"`
	Masked  int    `json:"masked"`
}

// ScrubReport is the outcome of a history scrub (counts only).
type ScrubReport struct {
	RulesVersion int          `json:"rules_version"`
	RanAt        time.Time    `json:"ran_at"`
	DryRun       bool         `json:"dry_run"`
	Trigger      string       `json:"trigger"`
	Tables       []ScrubCount `json:"tables"`
	RowsChanged  int          `json:"rows_changed"`
	ValuesMasked int          `json:"values_masked"`
	// Kept counts values found under a newly recognised key that the
	// secret store did not hold: they are stored under the placeholder's
	// name so restoring that revision still works.
	Kept int `json:"kept"`
	// KnownValues is how many distinct stored secret values were searched for.
	KnownValues int `json:"known_values"`
	// AuditRecords is how many audit records hold a known secret value
	// (the audit log is append-only: counted, never changed).
	AuditRecords int `json:"audit_records"`
	// SettingsRows is how many current settings rows hold one (counted only).
	SettingsRows int `json:"settings_rows"`
	// Remaining counts known values left in the scrubbed history after
	// the scrub (a dry run: before it).
	Remaining int `json:"remaining"`
	// Current reports whether the rules this report ran with are the
	// current ones (set when the report is read back).
	Current bool `json:"current"`
}

// knownSecrets are the secret store's values, for the by-value pass.
type knownSecrets struct {
	names   map[string]string // name -> value
	byValue map[string]string // value -> canonical name
	forms   []valueForm       // longest first
	repl    *strings.Replacer // forms -> placeholders
}

type valueForm struct{ text, name string }

// searchable reports whether a value is distinctive enough to replace
// wherever it appears: long enough and of mixed characters, so that a
// sample config's "password" never rewrites prose.
func searchable(v string) bool {
	if len(v) < 10 || strings.Contains(v, "«secret:") {
		return false
	}
	var lower, upper, digit, other bool
	for _, r := range v {
		switch {
		case unicode.IsLower(r):
			lower = true
		case unicode.IsUpper(r):
			upper = true
		case unicode.IsDigit(r):
			digit = true
		default:
			other = true
		}
	}
	n := 0
	for _, b := range []bool{lower, upper, digit, other} {
		if b {
			n++
		}
	}
	return n >= 2
}

// betterName orders candidate names for one value: a name of the
// configuration over a restore record (site-version.*), then the shorter.
func betterName(a, b string) bool {
	av, bv := strings.HasPrefix(a, "site-version."), strings.HasPrefix(b, "site-version.")
	if av != bv {
		return bv
	}
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

func (e *Engine) loadKnownSecrets(ctx context.Context) (*knownSecrets, error) {
	ks := &knownSecrets{names: map[string]string{}, byValue: map[string]string{}}
	if e.secrets == nil {
		return ks, nil
	}
	metas, err := e.secrets.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range metas {
		v, err := e.secrets.Get(ctx, m.Name)
		if err != nil {
			continue // unreadable entries can't be searched for
		}
		if strings.HasPrefix(m.Name, "site-version.") {
			// Secret values a deployed-configuration version needs: a JSON
			// object of placeholder name -> value.
			var extra map[string]string
			if json.Unmarshal([]byte(v), &extra) == nil {
				for n, x := range extra {
					ks.addValue(n, x)
				}
			}
			continue
		}
		ks.names[m.Name] = v
		ks.addValue(m.Name, v)
	}
	ks.rebuild()
	return ks, nil
}

func (ks *knownSecrets) addValue(name, v string) {
	if v == "" {
		return
	}
	if cur, ok := ks.byValue[v]; !ok || betterName(name, cur) {
		ks.byValue[v] = name
	}
}

// rebuild lists the searchable values in the forms they take in text and
// in JSON, longest first.
func (ks *knownSecrets) rebuild() {
	seen := map[string]bool{}
	ks.forms = ks.forms[:0]
	for v, n := range ks.byValue {
		if !searchable(v) {
			continue
		}
		for _, f := range jsonForms(v) {
			if !seen[f] {
				seen[f] = true
				ks.forms = append(ks.forms, valueForm{text: f, name: n})
			}
		}
	}
	sort.Slice(ks.forms, func(i, j int) bool {
		if len(ks.forms[i].text) != len(ks.forms[j].text) {
			return len(ks.forms[i].text) > len(ks.forms[j].text)
		}
		return ks.forms[i].text < ks.forms[j].text
	})
	pairs := make([]string, 0, 2*len(ks.forms))
	for _, f := range ks.forms {
		pairs = append(pairs, f.text, "«secret:"+f.name+"»")
	}
	ks.repl = strings.NewReplacer(pairs...)
}

// jsonForms are v as it appears in text and inside JSON strings (Go's
// encoder escapes <, > and & too; other writers don't).
func jsonForms(v string) []string {
	out := []string{v}
	b, _ := json.Marshal(v)
	if s := string(b[1 : len(b)-1]); s != v {
		out = append(out, s)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	if s := strings.TrimSuffix(buf.String(), "\n"); len(s) >= 2 {
		if s = s[1 : len(s)-1]; s != v && s != string(b[1:len(b)-1]) {
			out = append(out, s)
		}
	}
	return out
}

// replaceValues replaces known values in s outside existing placeholders
// and returns how many it replaced.
func (ks *knownSecrets) replaceValues(s string) (string, int) {
	if len(ks.forms) == 0 || s == "" {
		return s, 0
	}
	r := ks.repl
	n := 0
	rep := func(seg string) string {
		if seg == "" {
			return seg
		}
		out := r.Replace(seg)
		if out != seg {
			n += strings.Count(out, "«secret:") - strings.Count(seg, "«secret:")
		}
		return out
	}
	locs := placeholderRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return rep(s), n
	}
	var b strings.Builder
	prev := 0
	for _, loc := range locs {
		b.WriteString(rep(s[prev:loc[0]]))
		b.WriteString(s[loc[0]:loc[1]])
		prev = loc[1]
	}
	b.WriteString(rep(s[prev:]))
	return b.String(), n
}

// count returns how many known values s holds outside placeholders.
func (ks *knownSecrets) count(s string) int {
	_, n := ks.replaceValues(s)
	return n
}

// scrubber carries one scrub run.
type scrubber struct {
	e      *Engine
	ks     *knownSecrets
	dryRun bool
	kept   int
}

// resolve names a value found by key. History refers to a secret by name
// and the store holds its current value, as everywhere else: when the store
// has a secret of the placeholder's name, that name is used (an older value
// of it is not kept, so restoring the revision writes the current one);
// else the name that holds this very value; else the value is kept in the
// store under the placeholder's name, so restoring the revision still
// writes it.
func (s *scrubber) resolve(ctx context.Context, name, val, path string) (string, error) {
	if _, ok := s.ks.names[name]; ok {
		return name, nil
	}
	if n, ok := s.ks.byValue[val]; ok && (searchable(val) || s.ks.names[n] == val) {
		return n, nil
	}
	n := name
	if !s.dryRun && s.e.secrets != nil {
		if _, err := s.e.secrets.Put(ctx, n, val, "kept by the history scrub: found in an earlier version of "+path); err != nil {
			return "", err
		}
	}
	s.ks.names[n] = val
	s.ks.addValue(n, val)
	s.ks.rebuild()
	s.kept++
	return n, nil
}

// content re-masks a configuration file's stored content: by key, then by
// value. It returns the new content and how many values it masked.
func (s *scrubber) content(ctx context.Context, component, path, c string) (string, int, error) {
	if c == "" {
		return c, 0, nil
	}
	masked, found := Mask(component, path, c)
	n := len(found)
	if len(found) > 0 {
		rename := map[string]string{}
		for name, val := range found {
			to, err := s.resolve(ctx, name, val, path)
			if err != nil {
				return "", 0, err
			}
			if to != name {
				rename[name] = to
			}
		}
		if len(rename) > 0 {
			masked = placeholderRe.ReplaceAllStringFunc(masked, func(m string) string {
				if to, ok := rename[placeholderRe.FindStringSubmatch(m)[1]]; ok {
					return "«secret:" + to + "»"
				}
				return m
			})
		}
		// Mask counts names; count the occurrences replaced instead.
		n = strings.Count(masked, "«secret:") - strings.Count(c, "«secret:")
	}
	out, m := s.ks.replaceValues(masked)
	return out, n + m, nil
}

func shaOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// ScrubHistory re-masks secrets in the stored history (see the comment at
// the top of this file). A dry run changes nothing and reports what it
// would do. The report is saved and the run audited (counts only) unless
// dryRun.
func (e *Engine) ScrubHistory(ctx context.Context, dryRun bool, trigger string, actor audit.Actor) (*ScrubReport, error) {
	ks, err := e.loadKnownSecrets(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the secret store: %w", err)
	}
	s := &scrubber{e: e, ks: ks, dryRun: dryRun}
	rep := &ScrubReport{RulesVersion: MaskRulesVersion, RanAt: time.Now().UTC(), DryRun: dryRun, Trigger: trigger}
	// First find every value stored under a key, so that the by-value
	// pass knows the values kept in the store from the first row on.
	if err := s.discover(ctx); err != nil {
		return nil, err
	}
	steps := []func(context.Context, *ScrubReport) error{
		s.configRevisions, s.jobFiles, s.configDrafts, s.siteVersions, s.textColumns,
	}
	for _, st := range steps {
		if err := st(ctx, rep); err != nil {
			return nil, err
		}
	}
	rep.Kept = s.kept
	rep.KnownValues = len(s.ks.forms)
	if rep.AuditRecords, err = s.countRows(ctx, `SELECT id, CONCAT(COALESCE(error,''), ' ', COALESCE(CAST(details AS CHAR),'')) FROM audit_log WHERE id > ? ORDER BY id LIMIT 500`); err != nil {
		return nil, err
	}
	if rep.SettingsRows, err = s.countAll(ctx, `SELECT CAST(value AS CHAR) FROM app_settings WHERE name <> ?`, scrubSetting); err != nil {
		return nil, err
	}
	for _, t := range rep.Tables {
		rep.RowsChanged += t.Changed
		rep.ValuesMasked += t.Masked
	}
	if dryRun {
		rep.Remaining = rep.ValuesMasked
		return rep, nil
	}
	if rep.Remaining, err = s.verify(ctx); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(rep)
	if _, err := e.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, scrubSetting, string(b)); err != nil {
		return nil, err
	}
	if e.audit != nil {
		tables := map[string]int{}
		for _, t := range rep.Tables {
			if t.Masked > 0 {
				tables[t.Table] = t.Masked
			}
		}
		_ = e.audit.Write(ctx, audit.Entry{Actor: actor, Action: "secret.history_scrub", TargetType: "secret", TargetID: "history",
			Result: audit.ResultSuccess, Details: map[string]any{"rules_version": rep.RulesVersion, "trigger": trigger,
				"rows_changed": rep.RowsChanged, "values_masked": rep.ValuesMasked, "kept_in_store": rep.Kept,
				"known_values": rep.KnownValues, "audit_records_flagged": rep.AuditRecords,
				"settings_rows_flagged": rep.SettingsRows, "remaining": rep.Remaining, "masked_by_table": tables}})
	}
	return rep, nil
}

// ScrubStatus returns the last scrub's report (nil if none ran).
func (e *Engine) ScrubStatus(ctx context.Context) (*ScrubReport, error) {
	var raw string
	err := e.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, scrubSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r ScrubReport
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return nil, err
	}
	r.Current = r.RulesVersion >= MaskRulesVersion
	return &r, nil
}

// ScrubHistoryOnce runs the scrub at startup when it never ran under the
// current masking rules.
func (e *Engine) ScrubHistoryOnce(ctx context.Context) (*ScrubReport, error) {
	last, err := e.ScrubStatus(ctx)
	if err != nil {
		return nil, err
	}
	if last != nil && last.Current {
		return nil, nil
	}
	return e.ScrubHistory(ctx, false, "startup", audit.SystemActor)
}

// tally adds one row's outcome to the report's count for table.
func tally(rep *ScrubReport, table string, changed bool, masked int) {
	for i := range rep.Tables {
		if rep.Tables[i].Table == table {
			rep.Tables[i].Rows++
			rep.Tables[i].Masked += masked
			if changed {
				rep.Tables[i].Changed++
			}
			return
		}
	}
	c := ScrubCount{Table: table, Rows: 1, Masked: masked}
	if changed {
		c.Changed = 1
	}
	rep.Tables = append(rep.Tables, c)
}

func (s *scrubber) exec(ctx context.Context, q string, args ...any) error {
	if s.dryRun {
		return nil
	}
	_, err := s.e.db.ExecContext(ctx, q, args...)
	return err
}

// batches runs fn over rows of q (which takes the last id and returns id
// first), 500 at a time.
func (s *scrubber) batches(ctx context.Context, q string, scan func(*sql.Rows) (uint64, error)) error {
	var last uint64
	for {
		rows, err := s.e.db.QueryContext(ctx, q, last)
		if err != nil {
			return err
		}
		n := 0
		for rows.Next() {
			id, err := scan(rows)
			if err != nil {
				rows.Close()
				return err
			}
			last, n = id, n+1
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if n == 0 {
			return nil
		}
	}
}

type contentRow struct {
	id              uint64
	component, path string
	cols            []sql.NullString
}

// each reads q (which takes the last id and selects id first) a batch of
// 500 rows at a time, closing the result set before fn handles (and may
// update) the batch's rows.
func (s *scrubber) each(ctx context.Context, q string, ncols int, withFile bool, fn func(contentRow) error) error {
	var last uint64
	for {
		rows, err := s.e.db.QueryContext(ctx, q, last)
		if err != nil {
			return err
		}
		var batch []contentRow
		for rows.Next() {
			r := contentRow{cols: make([]sql.NullString, ncols)}
			dest := []any{&r.id}
			if withFile {
				dest = append(dest, &r.component, &r.path)
			}
			for i := range r.cols {
				dest = append(dest, &r.cols[i])
			}
			if err := rows.Scan(dest...); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		for _, r := range batch {
			if err := fn(r); err != nil {
				return err
			}
		}
		last = batch[len(batch)-1].id
	}
}

func (s *scrubber) configRevisions(ctx context.Context, rep *ScrubReport) error {
	return s.each(ctx, `SELECT id, component, path, content FROM config_revisions WHERE id > ? ORDER BY id LIMIT 500`, 1, true, func(r contentRow) error {
		c := r.cols[0].String
		out, n, err := s.content(ctx, r.component, r.path, c)
		if err != nil {
			return err
		}
		changed := out != c
		if changed {
			if err := s.exec(ctx, `UPDATE config_revisions SET content = ?, sha256 = ? WHERE id = ?`, out, shaOf(out), r.id); err != nil {
				return err
			}
		}
		tally(rep, "config_revisions.content", changed, n)
		return nil
	})
}

func (s *scrubber) jobFiles(ctx context.Context, rep *ScrubReport) error {
	return s.each(ctx, `SELECT id, component, path, before_content, after_content FROM job_files WHERE id > ? ORDER BY id LIMIT 500`, 2, true, func(r contentRow) error {
		var outs [2]any
		changed, total := false, 0
		for i, col := range r.cols {
			outs[i] = nil
			if !col.Valid {
				continue
			}
			out, n, err := s.content(ctx, r.component, r.path, col.String)
			if err != nil {
				return err
			}
			outs[i], total = out, total+n
			changed = changed || out != col.String
		}
		if changed {
			if err := s.exec(ctx, `UPDATE job_files SET before_content = ?, after_content = ? WHERE id = ?`, outs[0], outs[1], r.id); err != nil {
				return err
			}
		}
		tally(rep, "job_files.content", changed, total)
		return nil
	})
}

// decodeJSON decodes keeping numbers as written.
func decodeJSON(s string, v any) error {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	return d.Decode(v)
}

func (s *scrubber) configDrafts(ctx context.Context, rep *ScrubReport) error {
	type draftRow struct{ component, files string }
	var list []draftRow
	rows, err := s.e.db.QueryContext(ctx, `SELECT component, CAST(files AS CHAR) FROM config_drafts`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var d draftRow
		if err := rows.Scan(&d.component, &d.files); err != nil {
			rows.Close()
			return err
		}
		list = append(list, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range list {
		var files map[string]map[string]any
		total, changed := 0, false
		out := d.files
		if decodeJSON(d.files, &files) == nil {
			for path, f := range files {
				c, ok := f["content"].(string)
				if !ok {
					continue
				}
				nc, n, err := s.content(ctx, d.component, path, c)
				if err != nil {
					return err
				}
				if nc != c {
					f["content"], changed = nc, true
				}
				total += n
			}
			if changed {
				b, _ := json.Marshal(files)
				out = string(b)
			}
		}
		out2, n := s.ks.replaceValues(out)
		total += n
		changed = out2 != d.files
		if changed {
			if err := s.exec(ctx, `UPDATE config_drafts SET files = ? WHERE component = ?`, out2, d.component); err != nil {
				return err
			}
		}
		tally(rep, "config_drafts.files", changed, total)
	}
	return nil
}

func (s *scrubber) siteVersions(ctx context.Context, rep *ScrubReport) error {
	return s.each(ctx, `SELECT id, files, site, units, firewall FROM site_versions WHERE id > ? ORDER BY id LIMIT 500`, 4, false, func(r contentRow) error {
		// files: [{path, component, content, base, ...}]
		total, changed := 0, false
		files := r.cols[0].String
		var list []map[string]any
		if decodeJSON(files, &list) == nil {
			fc := false
			for _, f := range list {
				path, _ := f["path"].(string)
				comp, _ := f["component"].(string)
				for _, k := range []string{"content", "base"} {
					c, ok := f[k].(string)
					if !ok || c == "" {
						continue
					}
					nc, n, err := s.content(ctx, comp, path, c)
					if err != nil {
						return err
					}
					if nc != c {
						f[k], fc = nc, true
					}
					total += n
				}
			}
			if fc {
				b, _ := json.Marshal(list)
				files = string(b)
			}
		}
		outs := []any{files, nil, nil, nil}
		for i, col := range r.cols {
			if !col.Valid {
				continue
			}
			src := col.String
			if i == 0 {
				src = files
			}
			o, n := s.ks.replaceValues(src)
			outs[i], total = o, total+n
			changed = changed || o != col.String
		}
		if changed {
			if err := s.exec(ctx, `UPDATE site_versions SET files = ?, site = ?, units = ?, firewall = ? WHERE id = ?`, outs[0], outs[1], outs[2], outs[3], r.id); err != nil {
				return err
			}
		}
		tally(rep, "site_versions", changed, total)
		return nil
	})
}

// textColumns scrubs the job logs and settings versions by value.
func (s *scrubber) textColumns(ctx context.Context, rep *ScrubReport) error {
	type tc struct {
		table, sel, upd string
		ncols           int
		sha             bool // settings_versions keeps the sha256 of value
	}
	for _, t := range []tc{
		{"jobs", `SELECT id, CAST(input AS CHAR), CAST(result AS CHAR), error, summary FROM jobs WHERE id > ? ORDER BY id LIMIT 500`,
			`UPDATE jobs SET input = ?, result = ?, error = ?, summary = ? WHERE id = ?`, 4, false},
		{"job_events", `SELECT id, message, CAST(body AS CHAR) FROM job_events WHERE id > ? ORDER BY id LIMIT 500`,
			`UPDATE job_events SET message = ?, body = ? WHERE id = ?`, 2, false},
		{"settings_versions", `SELECT id, value FROM settings_versions WHERE id > ? ORDER BY id LIMIT 500`,
			`UPDATE settings_versions SET value = ?, sha256 = ? WHERE id = ?`, 1, true},
	} {
		err := s.each(ctx, t.sel, t.ncols, false, func(r contentRow) error {
			changed, total := false, 0
			args := make([]any, 0, t.ncols+2)
			for _, col := range r.cols {
				if !col.Valid {
					args = append(args, nil)
					continue
				}
				o, n := s.ks.replaceValues(col.String)
				args, total = append(args, o), total+n
				changed = changed || o != col.String
			}
			if changed {
				if t.sha {
					args = append(args, shaOf(args[0].(string)))
				}
				args = append(args, r.id)
				if err := s.exec(ctx, t.upd, args...); err != nil {
					return err
				}
			}
			tally(rep, t.table, changed, total)
			return nil
		})
		if err != nil {
			return err
		}
	}
	// job_steps has a composite key and few rows.
	type stepRow struct {
		job           uint64
		seq           int
		detail, error sql.NullString
	}
	var steps []stepRow
	rows, err := s.e.db.QueryContext(ctx, `SELECT job_id, seq, detail, error FROM job_steps`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var r stepRow
		if err := rows.Scan(&r.job, &r.seq, &r.detail, &r.error); err != nil {
			rows.Close()
			return err
		}
		steps = append(steps, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range steps {
		d, n1 := s.ks.replaceValues(r.detail.String)
		x, n2 := s.ks.replaceValues(r.error.String)
		changed := (r.detail.Valid && d != r.detail.String) || (r.error.Valid && x != r.error.String)
		if changed {
			var dv, xv any
			if r.detail.Valid {
				dv = d
			}
			if r.error.Valid {
				xv = x
			}
			if err := s.exec(ctx, `UPDATE job_steps SET detail = ?, error = ? WHERE job_id = ? AND seq = ?`, dv, xv, r.job, r.seq); err != nil {
				return err
			}
		}
		tally(rep, "job_steps", changed, n1+n2)
	}
	return nil
}

// discover resolves the values the key pass will find in stored
// configuration content, keeping the ones the store lacks.
func (s *scrubber) discover(ctx context.Context) error {
	see := func(component, path, c string) error {
		if c == "" {
			return nil
		}
		_, found := Mask(component, path, c)
		for name, val := range found {
			if _, err := s.resolve(ctx, name, val, path); err != nil {
				return err
			}
		}
		return nil
	}
	seeRow := func(r contentRow) error {
		for _, c := range r.cols {
			if err := see(r.component, r.path, c.String); err != nil {
				return err
			}
		}
		return nil
	}
	if err := s.each(ctx, `SELECT id, component, path, content FROM config_revisions WHERE id > ? ORDER BY id LIMIT 500`, 1, true, seeRow); err != nil {
		return err
	}
	if err := s.each(ctx, `SELECT id, component, path, before_content, after_content FROM job_files WHERE id > ? ORDER BY id LIMIT 500`, 2, true, seeRow); err != nil {
		return err
	}
	err := s.each(ctx, `SELECT id, files FROM site_versions WHERE id > ? ORDER BY id LIMIT 500`, 1, false, func(r contentRow) error {
		var list []map[string]any
		if decodeJSON(r.cols[0].String, &list) != nil {
			return nil
		}
		for _, f := range list {
			path, _ := f["path"].(string)
			comp, _ := f["component"].(string)
			for _, k := range []string{"content", "base"} {
				if c, ok := f[k].(string); ok {
					if err := see(comp, path, c); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	dr, err := s.e.db.QueryContext(ctx, `SELECT component, CAST(files AS CHAR) FROM config_drafts`)
	if err != nil {
		return err
	}
	type draft struct{ comp, files string }
	var drafts []draft
	for dr.Next() {
		var d draft
		if err := dr.Scan(&d.comp, &d.files); err != nil {
			dr.Close()
			return err
		}
		drafts = append(drafts, d)
	}
	dr.Close()
	for _, d := range drafts {
		var files map[string]map[string]any
		if decodeJSON(d.files, &files) != nil {
			continue
		}
		for path, f := range files {
			if c, ok := f["content"].(string); ok {
				if err := see(d.comp, path, c); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// verify re-reads every scrubbed column and counts the known values still
// in it (0 after a successful scrub).
func (s *scrubber) verify(ctx context.Context) (int, error) {
	total := 0
	for _, q := range []string{
		`SELECT id, content FROM config_revisions WHERE id > ? ORDER BY id LIMIT 500`,
		`SELECT id, CONCAT_WS(' ', before_content, after_content) FROM job_files WHERE id > ? ORDER BY id LIMIT 500`,
		`SELECT id, CONCAT_WS(' ', files, site, units, firewall) FROM site_versions WHERE id > ? ORDER BY id LIMIT 500`,
		`SELECT id, CONCAT_WS(' ', CAST(input AS CHAR), CAST(result AS CHAR), error, summary) FROM jobs WHERE id > ? ORDER BY id LIMIT 500`,
		`SELECT id, CONCAT_WS(' ', message, CAST(body AS CHAR)) FROM job_events WHERE id > ? ORDER BY id LIMIT 500`,
		`SELECT id, value FROM settings_versions WHERE id > ? ORDER BY id LIMIT 500`,
	} {
		err := s.batches(ctx, q, func(rows *sql.Rows) (uint64, error) {
			var id uint64
			var t sql.NullString
			if err := rows.Scan(&id, &t); err != nil {
				return 0, err
			}
			total += s.ks.count(t.String)
			return id, nil
		})
		if err != nil {
			return 0, err
		}
	}
	for _, q := range []string{`SELECT CAST(files AS CHAR) FROM config_drafts`, `SELECT CONCAT_WS(' ', detail, error) FROM job_steps`} {
		rows, err := s.e.db.QueryContext(ctx, q)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var t sql.NullString
			if err := rows.Scan(&t); err != nil {
				rows.Close()
				return 0, err
			}
			total += s.ks.count(t.String)
		}
		rows.Close()
	}
	return total, nil
}

// countRows counts rows of an id-batched query (id, text) whose text
// holds a known value.
func (s *scrubber) countRows(ctx context.Context, q string) (int, error) {
	n := 0
	err := s.batches(ctx, q, func(rows *sql.Rows) (uint64, error) {
		var id uint64
		var t sql.NullString
		if err := rows.Scan(&id, &t); err != nil {
			return 0, err
		}
		if s.ks.count(t.String) > 0 {
			n++
		}
		return id, nil
	})
	return n, err
}

// countAll counts rows of q (one text column) that hold a known value.
func (s *scrubber) countAll(ctx context.Context, q string, args ...any) (int, error) {
	rows, err := s.e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var t sql.NullString
		if err := rows.Scan(&t); err != nil {
			return 0, err
		}
		if s.ks.count(t.String) > 0 {
			n++
		}
	}
	return n, rows.Err()
}
