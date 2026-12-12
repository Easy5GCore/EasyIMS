package network

// Every network change runs as a job of kind network.apply
// (l3-routing-plan §6.1 step 5): its log records the validation, FRR's
// check and delta, the apply, the re-check and, while the change waits for
// confirmation, routing neighbor state changes, until it is kept or
// reverted.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/jobs"
)

// SetJobs makes each change run as a job.
func (s *Service) SetJobs(r *jobs.Runner) { s.jobs = r }

type applied struct {
	t   *agentapi.NetTx
	err error
}

func (s *Service) applyJob(ctx context.Context, req ApplyRequest, p *Preview, ra *routingApply, meta txMeta, summary string,
	send func(context.Context, txMeta) (*agentapi.NetTx, error)) (*agentapi.NetTx, uint64, error) {
	done := make(chan applied, 1)
	var tx *agentapi.NetTx
	steps := []jobs.Step{
		{Name: "Validate", Do: func(sc *jobs.StepContext) error {
			if ra != nil {
				sc.Log.Secrets(ra.secrets)
			}
			for _, w := range p.Warnings {
				sc.Log.Warn("acknowledged: " + w)
			}
			sc.Detail(fmt.Sprintf("valid; %d warning(s) acknowledged; %s", len(p.Warnings), summary))
			return nil
		}},
	}
	if ra != nil && ra.req.Enabled && p.Routing != nil {
		rp := p.Routing
		steps = append(steps, jobs.Step{Name: "Check the FRR configuration", Do: func(sc *jobs.StepContext) error {
			for _, i := range rp.Impact {
				for _, l := range i.Lines {
					sc.Log.Info(fmt.Sprintf("[%s] %s: %s", i.Class, i.Target, l))
				}
				if len(i.Lines) == 0 {
					sc.Log.Info(fmt.Sprintf("[%s] %s: %s", i.Class, i.Target, i.Text))
				}
			}
			switch {
			case !rp.Checked:
				sc.Detail("FRR could not check the file")
			case !rp.DeltaComputed:
				sc.Detail("vtysh -C: syntax OK; FRR is not running, so it starts with this file")
			default:
				sc.Detail(fmt.Sprintf("vtysh -C: syntax OK; delta: %d line(s) added, %d removed", len(rp.Delta.Add), len(rp.Delta.Delete)))
			}
			return nil
		}})
	}
	steps = append(steps,
		jobs.Step{Name: "Apply networkd, nftables and FRR", Do: func(sc *jobs.StepContext) error {
			meta.JobID = sc.JobID
			t, err := send(sc.Context, meta)
			done <- applied{t, err}
			if err != nil {
				return err
			}
			tx = t
			d := "transaction " + t.ID
			if t.Routing != "" {
				d += "; FRR " + t.Routing
			}
			sc.Detail(d)
			return nil
		}},
		jobs.Step{Name: "Re-check", Do: func(sc *jobs.StepContext) error {
			for _, e := range tx.Errors {
				sc.Log.Warn(e)
			}
			for _, r := range tx.RoutingResidual {
				sc.Log.Warn("Advanced line FRR did not take as written: " + r)
			}
			msg := "the running configuration matches"
			if len(tx.RoutingResidual) > 0 {
				msg = fmt.Sprintf("%d Advanced line(s) differ in FRR's running configuration", len(tx.RoutingResidual))
			}
			if len(tx.Errors) > 0 {
				msg += fmt.Sprintf("; %d warning(s) from networkd or FRR", len(tx.Errors))
			}
			sc.Detail(msg)
			return nil
		}},
		jobs.Step{Name: "Await confirmation", Do: func(sc *jobs.StepContext) error {
			return s.awaitConfirmation(sc, tx)
		}},
	)
	title := "Network change"
	if ra != nil {
		title = "Network change (with dynamic routing)"
	}
	var by uint64
	if req.Actor.Type == "user" {
		by = req.Actor.ID
	}
	id, err := s.jobs.Start(ctx, jobs.Spec{Kind: "network.apply", Title: title, CreatedBy: by, Trigger: "Network page", Input: map[string]any{"summary": summary}, Steps: steps})
	if err != nil {
		return nil, 0, err
	}
	select {
	case a := <-done:
		return a.t, id, a.err
	case <-time.After(5 * time.Minute):
		return nil, id, errors.New("the network change did not start in time (see the job log)")
	}
}

// awaitConfirmation follows a pending change until it is kept or reverted,
// logging routing neighbor changes meanwhile.
func (s *Service) awaitConfirmation(sc *jobs.StepContext, t *agentapi.NetTx) error {
	sc.Detail(fmt.Sprintf("waiting until %s for Keep or Revert", t.Deadline.UTC().Format("15:04:05 UTC")))
	s.rt.mu.Lock()
	s.rt.pendingLog = func(msg string) { sc.Log.Info(msg) }
	s.rt.mu.Unlock()
	defer func() {
		s.rt.mu.Lock()
		s.rt.pendingLog = nil
		s.rt.mu.Unlock()
	}()
	ctx := sc.Context
	start := time.Now()
	limit := time.Until(t.Deadline) + 3*time.Minute
	for time.Since(start) < limit {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
		st, err := s.agent.NetState(ctx)
		if err != nil {
			continue
		}
		if st.Pending != nil && st.Pending.ID == t.ID {
			if st.Routing.Active {
				_, _ = s.RoutingStatus(ctx)
			}
			continue
		}
		txs, err := s.agent.NetTransactions(ctx)
		if err != nil {
			return err
		}
		for _, x := range txs {
			if x.ID != t.ID {
				continue
			}
			switch x.Status {
			case "committed":
				sc.Detail("kept")
				return nil
			default:
				return fmt.Errorf("reverted: %s", strings.TrimSpace(x.Reason))
			}
		}
		return errors.New("the change is no longer listed")
	}
	return errors.New("the change was neither kept nor reverted in time")
}
