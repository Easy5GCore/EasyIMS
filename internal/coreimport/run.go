package coreimport

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/subscribers"
)

// Errors of an import.
var (
	// ErrKeysScope: the link was paired without "Let EasyIMS copy SIM keys".
	ErrKeysScope = errors.New("the link may not copy SIM keys: on EasyOpen5GS make a new pairing link with \"Let EasyIMS copy SIM keys\" ticked, unlink here and pair again")
	// ErrRunning: another import is running.
	ErrRunning = errors.New("a subscriber import is already running")
	// ErrNeedIMSIs: a force overwrite names the subscribers it overwrites.
	ErrNeedIMSIs = errors.New("a force overwrite needs the list of subscribers to overwrite")
)

// Request is an import.
type Request struct {
	LinkID string
	// IMSIs limits the import; empty: every new subscriber.
	IMSIs []string
	// Overwrite replaces the SIM keys and numbers of the listed subscribers
	// that already exist (IMSIs is then required).
	Overwrite bool
	// IMSAccess also gives the imported subscribers the ims sessions on the core.
	IMSAccess bool
	KeysScope bool
}

// Actions of a result row.
const (
	ActionCreated     = "created"
	ActionOverwritten = "overwritten"
	ActionSkipped     = "skipped"
	ActionFailed      = "failed"
)

// ImportRow is one subscriber's outcome. It never carries keys.
type ImportRow struct {
	IMSI   string `json:"imsi"`
	Action string `json:"action" enum:"created,overwritten,skipped,failed"`
	Reason string `json:"reason,omitempty" required:"false" doc:"Why it was skipped or failed"`
}

// ImportResult is the summary of an import (no keys).
type ImportResult struct {
	Created        int         `json:"created"`
	Overwritten    int         `json:"overwritten"`
	Skipped        int         `json:"skipped" doc:"Already in EasyIMS (not overwritten), not eligible, or not asked for"`
	Failed         int         `json:"failed"`
	IMSAccessAdded int         `json:"ims_access_added" doc:"Subscribers given the ims session on the core"`
	IMSAccessFail  int         `json:"ims_access_failed"`
	RestartNeeded  bool        `json:"core_restart_needed" doc:"The core's MME/AMF cache subscriber profiles: phones re-attach (airplane mode) to get the new session"`
	Rows           []ImportRow `json:"rows" doc:"Created, overwritten and failed subscribers, and those not eligible, with reasons; subscribers skipped because they already exist are only counted"`
}

// Runner imports.
type Runner struct {
	Core  Core
	HSS   HSS
	Sync  Sync
	Hooks Hooks
}

// Gate lets one import run at a time.
type Gate struct {
	mu      sync.Mutex
	running bool
}

// Acquire marks an import as running; call the returned func when it ends.
func (g *Gate) Acquire() (release func(), err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running {
		return nil, ErrRunning
	}
	g.running = true
	return func() { g.mu.Lock(); g.running = false; g.mu.Unlock() }, nil
}

// Running reports whether an import runs.
func (g *Gate) Running() bool { g.mu.Lock(); defer g.mu.Unlock(); return g.running }

// Plan is what an import will write, decided from a fresh preview.
type Plan struct {
	Preview *CorePreview
	Create  []CoreEntry
	Over    []CoreEntry
	Result  *ImportResult
}

// Prepare reads the core again (the user's preview may be stale) and decides
// what to write. It validates the request.
func (r *Runner) Prepare(ctx context.Context, req Request) (*Plan, error) {
	if req.Overwrite && len(req.IMSIs) == 0 {
		return nil, ErrNeedIMSIs
	}
	pv, err := Build(ctx, r.Core, r.HSS, r.Sync, req.LinkID, req.KeysScope)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	limited := len(req.IMSIs) > 0
	for _, i := range req.IMSIs {
		want[i] = true
	}
	pl := &Plan{Preview: pv, Result: &ImportResult{Rows: []ImportRow{}}}
	for _, e := range pv.Entries {
		if limited && !want[e.IMSI] {
			continue
		}
		delete(want, e.IMSI)
		switch e.Status {
		case StatusNew:
			pl.Create = append(pl.Create, e)
		case StatusExisting:
			if req.Overwrite {
				pl.Over = append(pl.Over, e)
			} else {
				pl.Result.Skipped++
			}
		case StatusNotEligible:
			pl.Result.Skipped++
			pl.Result.Rows = append(pl.Result.Rows, ImportRow{IMSI: e.IMSI, Action: ActionSkipped, Reason: e.Reason})
		case StatusConflict:
			pl.Result.Failed++
			pl.Result.Rows = append(pl.Result.Rows, ImportRow{IMSI: e.IMSI, Action: ActionFailed,
				Reason: fmt.Sprintf("%s: a phone number belongs to subscriber %s", e.Reason, e.Holder)})
		}
	}
	for i := range want { // asked for, but not on the core
		pl.Result.Failed++
		pl.Result.Rows = append(pl.Result.Rows, ImportRow{IMSI: i, Action: ActionFailed, Reason: "not on the core"})
	}
	if (len(pl.Create) > 0 || len(pl.Over) > 0) && !req.KeysScope {
		return nil, ErrKeysScope
	}
	return pl, nil
}

// GrantAccess gives the planned subscribers that lack it the ims sessions on
// the core, 500 per call. A failing call counts its subscribers as failed.
func (r *Runner) GrantAccess(ctx context.Context, pl *Plan, progress func(string)) {
	var need []string
	for _, e := range append(append([]CoreEntry{}, pl.Create...), pl.Over...) {
		if e.NeedsIMSAccess {
			need = append(need, e.IMSI)
		}
	}
	res := pl.Result
	for chunk := range slices.Chunk(need, corelink.IMSAccessBatch) {
		out, err := r.Core.IMSAccess(ctx, chunk)
		if err != nil {
			res.IMSAccessFail += len(chunk)
			progress("IMS access failed for " + fmt.Sprint(len(chunk)) + " subscribers: " + err.Error())
			if corelink.Code(err) == "link.scope_missing" {
				return
			}
			continue
		}
		res.IMSAccessAdded += out.Added
		res.IMSAccessFail += out.Failed
		res.RestartNeeded = res.RestartNeeded || out.RestartRequired
	}
}

// Write fetches the keys of the planned subscribers (corelink.KeysBatch at a
// time) and creates or overwrites them. One subscriber's failure never stops
// the rest; a missing scope or a revoked token does.
func (r *Runner) Write(ctx context.Context, pl *Plan, progress func(done, total int)) error {
	type job struct {
		e    CoreEntry
		over bool
	}
	var todo []job
	for _, e := range pl.Create {
		todo = append(todo, job{e: e})
	}
	for _, e := range pl.Over {
		todo = append(todo, job{e: e, over: true})
	}
	byIMSI := map[string]job{}
	for _, j := range todo {
		byIMSI[j.e.IMSI] = j
	}
	res := pl.Result
	fail := func(imsi, why string) {
		res.Failed++
		res.Rows = append(res.Rows, ImportRow{IMSI: imsi, Action: ActionFailed, Reason: why})
	}
	done := 0
	for chunk := range slices.Chunk(todo, corelink.KeysBatch) {
		ids := make([]string, len(chunk))
		for i, j := range chunk {
			ids[i] = j.e.IMSI
		}
		kr, err := r.Core.Keys(ctx, ids)
		if err != nil {
			switch corelink.Code(err) {
			case "link.scope_missing":
				return ErrKeysScope
			case "link.token_revoked", "link.unlinked":
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			for _, id := range ids {
				fail(id, "the core did not give the keys: "+err.Error())
			}
			done += len(ids)
			progress(done, len(todo))
			continue
		}
		got := map[string]bool{}
		for i := range kr.Items {
			k := &kr.Items[i]
			got[k.IMSI] = true
			j, ok := byIMSI[k.IMSI]
			if !ok {
				k.Wipe()
				continue
			}
			r.writeOne(ctx, pl, j.e, j.over, k, fail)
			k.Wipe()
			done++
			progress(done, len(todo))
		}
		kr.Wipe()
		for _, id := range ids {
			if !got[id] {
				fail(id, "removed on the core meanwhile")
				done++
			}
		}
		progress(done, len(todo))
	}
	return nil
}

func (r *Runner) writeOne(ctx context.Context, pl *Plan, e CoreEntry, over bool, k *corelink.KeyItem, fail func(imsi, why string)) {
	res := pl.Result
	keys := subscribers.Keys{Ki: k.K, OPc: k.OPc, OP: k.OP, AMF: k.AMF}
	defer func() { keys.Ki, keys.OPc, keys.OP = "", "", "" }()
	if keys.OPc != "" {
		keys.OP = ""
	}
	link := pl.Preview.LinkID
	if over {
		_, _, err := r.HSS.Overwrite(ctx, subscribers.OverwriteInput{IMSI: e.IMSI, MSISDN: e.MSISDNs[0], ExtraMSISDNs: e.MSISDNs[1:], Keys: keys})
		if err != nil {
			fail(e.IMSI, safe(err))
			return
		}
		res.Overwritten++
		res.Rows = append(res.Rows, ImportRow{IMSI: e.IMSI, Action: ActionOverwritten})
		if r.Hooks != nil {
			r.Hooks.Overwritten(ctx, e.IMSI, e.MSISDNs[0])
		}
		_ = r.Sync.Put(ctx, link, e.IMSI, e.Digest, ActionOverwritten)
		return
	}
	_, err := r.HSS.Create(ctx, subscribers.Input{IMSI: e.IMSI, MSISDN: e.MSISDNs[0], ExtraMSISDNs: e.MSISDNs[1:], Keys: keys})
	switch {
	case errors.Is(err, subscribers.ErrExists):
		// Created by someone else since the preview: it is "already there".
		res.Skipped++
	case err != nil:
		fail(e.IMSI, safe(err))
	default:
		res.Created++
		res.Rows = append(res.Rows, ImportRow{IMSI: e.IMSI, Action: ActionCreated})
		if r.Hooks != nil {
			r.Hooks.Created(ctx, e.IMSI, e.MSISDNs[0])
		}
		_ = r.Sync.Put(ctx, link, e.IMSI, e.Digest, ActionCreated)
	}
}

// safe keeps one line of an error for a result row.
func safe(err error) string {
	s := strings.ReplaceAll(err.Error(), "\n", " ")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
