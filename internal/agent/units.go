package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	sd "github.com/coreos/go-systemd/v22/dbus"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

type unitManager struct {
	log  *slog.Logger
	mu   sync.Mutex
	conn *sd.Conn
}

func newUnitManager(log *slog.Logger) *unitManager { return &unitManager{log: log} }

func (m *unitManager) get(ctx context.Context) (*sd.Conn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn != nil && m.conn.Connected() {
		return m.conn, nil
	}
	c, err := sd.NewSystemConnectionContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("systemd D-Bus: %w", err)
	}
	m.conn = c
	return c, nil
}

func (m *unitManager) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn != nil {
		m.conn.Close()
		m.conn = nil
	}
}

func propString(p map[string]any, k string) string {
	if v, ok := p[k].(string); ok {
		return v
	}
	return ""
}

func propUint32(p map[string]any, k string) uint32 {
	switch v := p[k].(type) {
	case uint32:
		return v
	case int32:
		return uint32(v)
	}
	return 0
}

func propUint64(p map[string]any, k string) uint64 {
	if v, ok := p[k].(uint64); ok && v != ^uint64(0) {
		return v
	}
	return 0
}

func (m *unitManager) status(ctx context.Context, name string) (agentapi.UnitStatus, error) {
	c, err := m.get(ctx)
	if err != nil {
		return agentapi.UnitStatus{}, err
	}
	p, err := c.GetUnitPropertiesContext(ctx, name)
	if err != nil {
		return agentapi.UnitStatus{}, err
	}
	st := agentapi.UnitStatus{
		Name:          name,
		Description:   propString(p, "Description"),
		LoadState:     propString(p, "LoadState"),
		ActiveState:   propString(p, "ActiveState"),
		SubState:      propString(p, "SubState"),
		UnitFileState: propString(p, "UnitFileState"),
		FragmentPath:  propString(p, "FragmentPath"),
	}
	if v, ok := p["CanReload"].(bool); ok {
		st.CanReload = v
	}
	if ts, ok := p["ActiveEnterTimestamp"].(uint64); ok && ts > 0 && st.ActiveState == "active" {
		st.ActiveSince = time.UnixMicro(int64(ts)).UTC()
	}
	if strings.HasSuffix(name, ".service") {
		if sp, err := c.GetUnitTypePropertiesContext(ctx, name, "Service"); err == nil {
			st.MainPID = propUint32(sp, "MainPID")
			st.NRestarts = propUint32(sp, "NRestarts")
			st.MemoryCurrent = propUint64(sp, "MemoryCurrent")
		}
	}
	return st, nil
}

func (s *Server) handleUnits(w http.ResponseWriter, r *http.Request) {
	var req agentapi.UnitsRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	ctx := r.Context()
	names := req.Units
	if len(names) == 0 {
		c, err := s.units.get(ctx)
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, "failed", err)
			return
		}
		files, err := c.ListUnitFilesByPatternsContext(ctx, nil, allowedUnitPatterns)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", err)
			return
		}
		seen := map[string]bool{}
		for _, f := range files {
			n := f.Path[strings.LastIndex(f.Path, "/")+1:]
			if strings.HasSuffix(n, "@.service") || seen[n] {
				continue
			}
			seen[n] = true
			names = append(names, n)
		}
		loaded, err := c.ListUnitsByPatternsContext(ctx, nil, allowedUnitPatterns)
		if err == nil {
			for _, u := range loaded {
				if !seen[u.Name] {
					seen[u.Name] = true
					names = append(names, u.Name)
				}
			}
		}
		sort.Strings(names)
	}
	out := agentapi.UnitsResponse{Units: []agentapi.UnitStatus{}}
	for _, n := range names {
		if !unitAllowed(n) {
			writeErr(w, http.StatusForbidden, "forbidden", fmt.Errorf("unit %q is not on the allow-list", n))
			return
		}
		st, err := s.units.status(ctx, n)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", err)
			return
		}
		out.Units = append(out.Units, st)
	}
	writeJSON(w, out)
}

func (s *Server) handleUnitAction(w http.ResponseWriter, r *http.Request) {
	var req agentapi.UnitActionRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	if !unitAllowed(req.Unit) {
		writeErr(w, http.StatusForbidden, "forbidden", fmt.Errorf("unit %q is not on the allow-list", req.Unit))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	c, err := s.units.get(ctx)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "failed", err)
		return
	}
	result := "done"
	ch := make(chan string, 1)
	switch req.Action {
	case "start":
		_, err = c.StartUnitContext(ctx, req.Unit, "replace", ch)
	case "stop":
		_, err = c.StopUnitContext(ctx, req.Unit, "replace", ch)
	case "restart":
		_, err = c.RestartUnitContext(ctx, req.Unit, "replace", ch)
	case "reload":
		_, err = c.ReloadUnitContext(ctx, req.Unit, "replace", ch)
	case "enable":
		_, _, err = c.EnableUnitFilesContext(ctx, []string{req.Unit}, false, true)
		if err == nil {
			err = c.ReloadContext(ctx)
		}
		ch <- "done"
	case "disable":
		_, err = c.DisableUnitFilesContext(ctx, []string{req.Unit}, false)
		if err == nil {
			err = c.ReloadContext(ctx)
		}
		ch <- "done"
	case "daemon-reload":
		err = c.ReloadContext(ctx)
		ch <- "done"
	default:
		writeErr(w, http.StatusBadRequest, "invalid", fmt.Errorf("unknown action %q", req.Action))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	select {
	case result = <-ch:
	case <-ctx.Done():
		result = "timeout"
	}
	st, err := s.units.status(r.Context(), req.Unit)
	if err != nil && !errors.Is(err, context.Canceled) {
		s.log.Warn("agent: unit status after action failed", "unit", req.Unit, "err", err)
	}
	s.log.Info("agent: unit action", "unit", req.Unit, "action", req.Action, "result", result)
	writeJSON(w, agentapi.UnitActionResponse{Unit: req.Unit, Action: req.Action, Result: result, Status: st})
}
