package configengine

import (
	"context"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/cfgformat"
)

func cfgLanguage(p string) string { return cfgformat.LanguageFor(p) }

// Watch records external changes to managed files until ctx is done. A
// change made outside EasyIMS (for example over SSH) becomes an "external"
// revision with an event; it is never reverted automatically.
func (e *Engine) Watch(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 20 * time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	e.scanOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.scanOnce(ctx)
		}
	}
}

func (e *Engine) scanOnce(ctx context.Context) {
	for _, c := range e.components {
		if e.IsBusy(c.Name) {
			continue
		}
		files, err := e.listPaths(ctx, c)
		if err != nil {
			e.log.Debug("config watch: list failed", "component", c.Name, "err", err)
			continue
		}
		for _, f := range files {
			e.mu.Lock()
			seen := e.rawSHA[f.Path]
			e.mu.Unlock()
			if seen == f.SHA256 {
				continue
			}
			if err := e.recordIfChanged(ctx, c, f.Path, f.SHA256); err != nil {
				if !notText(err) {
					e.log.Warn("config watch: record failed", "path", f.Path, "err", err)
					continue
				}
				// A file that isn't UTF-8 text (a packaged sample such as
				// Asterisk's minivm.conf) can't be kept in the history. Say so
				// once per content, not on every scan.
				e.log.Info("config watch: not keeping history of a file that isn't UTF-8 text", "path", f.Path)
			}
			e.mu.Lock()
			e.rawSHA[f.Path] = f.SHA256
			e.mu.Unlock()
		}
		if err := e.recordRemovals(ctx, c, files); err != nil {
			e.log.Warn("config watch: removals", "component", c.Name, "err", err)
		}
	}
}

// recordRemovals records the files whose last recorded state exists but
// that are gone, removed outside EasyIMS.
func (e *Engine) recordRemovals(ctx context.Context, c Component, live []agentapi.FileInfo) error {
	present := map[string]bool{}
	for _, f := range live {
		present[f.Path] = true
	}
	rows, err := e.db.QueryContext(ctx, `SELECT r.path FROM config_revisions r
		JOIN (SELECT MAX(id) AS id FROM config_revisions WHERE component = ? AND `+liveState+` GROUP BY path) m ON m.id = r.id
		WHERE NOT r.deleted`, c.Name)
	if err != nil {
		return err
	}
	var gone []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return err
		}
		if ok, _ := e.managed(ctx, c, p); ok && !present[p] {
			gone = append(gone, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(gone) == 0 {
		return err
	}
	st, err := e.agent.StatFiles(ctx, gone)
	if err != nil {
		return err
	}
	for _, f := range st {
		if f.Exists || e.IsBusy(c.Name) {
			continue
		}
		id, err := insertRevision(ctx, e.db, revisionInsert{component: c.Name, path: f.Path, deleted: true, source: SourceExternal, reason: "removed outside EasyIMS"})
		if err != nil {
			return err
		}
		e.mu.Lock()
		e.rawSHA[f.Path] = ""
		e.mu.Unlock()
		e.publish(c.Name, "external_change", map[string]any{"path": f.Path, "revision": id})
		_ = e.audit.Write(ctx, audit.Entry{Actor: audit.SystemActor, Action: "config.external_change", TargetType: "file", TargetID: f.Path,
			Result: audit.ResultSuccess, Details: map[string]any{"component": c.Name, "revision": id, "removed": true}})
		e.log.Info("config: external removal recorded", "component", c.Name, "path", f.Path, "revision", id)
	}
	return nil
}

func (e *Engine) recordIfChanged(ctx context.Context, c Component, path, rawSHA string) error {
	last, err := e.latestRevision(ctx, c.Name, path)
	if err != nil {
		return err
	}
	if last != nil && last.RawSHA == rawSHA {
		return nil
	}
	if e.IsBusy(c.Name) {
		return nil
	}
	masked, fi, err := e.readMasked(ctx, c, path)
	if err != nil || !fi.Exists {
		return err
	}
	src := SourceExternal
	reason := "changed outside EasyIMS"
	if last == nil {
		src = SourceInitial
		reason = "first seen by EasyIMS"
	}
	id, err := insertRevision(ctx, e.db, revisionInsert{component: c.Name, path: path, content: masked, rawSHA: fi.SHA256, source: src, reason: reason})
	if err != nil {
		return err
	}
	if src == SourceExternal {
		e.publish(c.Name, "external_change", map[string]any{"path": path, "revision": id})
		_ = e.audit.Write(ctx, audit.Entry{Actor: audit.SystemActor, Action: "config.external_change", TargetType: "file", TargetID: path,
			Result: audit.ResultSuccess, Details: map[string]any{"component": c.Name, "revision": id}})
		e.log.Info("config: external change recorded", "component", c.Name, "path", path, "revision", id)
	}
	return nil
}

// notText reports whether the agent refused to read a file because it isn't
// UTF-8 text (internal/agent/files.go); that won't change until the file does.
func notText(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not a UTF-8 text file")
}
