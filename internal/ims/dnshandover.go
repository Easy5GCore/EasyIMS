package ims

import (
	"context"
	"slices"

	"github.com/paulmataruso/easyims/internal/jobs"
)

// DeployDNSMode deploys the site in force with its DNS mode changed (local:
// BIND; easydns: handed over to the EasyDNS name servers) through the
// regular deployment, so every file is rendered and checked as for any
// other change. The saved draft takes the same DNS mode (and puts the old
// one back on a rollback), the draft's other settings are left alone. req
// supplies the actor, the job's title and the Before, After and Done hooks.
func (p *Provisioner) DeployDNSMode(ctx context.Context, mode string, servers []string, req DeployRequest) (uint64, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return 0, err
	}
	live := st.Live()
	live.DNS.Mode, live.DNS.Servers = mode, slices.Clone(servers)
	req.Site, req.keepDraft = live, true
	set := jobs.Step{
		Name: "Record the DNS mode in the saved settings",
	}
	var oldMode string
	var oldServers []string
	set.Do = func(sc *jobs.StepContext) error {
		cur, err := p.Load(sc)
		if err != nil {
			return err
		}
		oldMode, oldServers = cur.Site.DNS.Mode, slices.Clone(cur.Site.DNS.Servers)
		if cur.Deployed && cur.Applied == nil {
			prev := cur.Site
			cur.Applied = &prev
		}
		cur.Site.DNS.Mode, cur.Site.DNS.Servers = mode, slices.Clone(servers)
		return p.save(sc, cur)
	}
	set.Undo = func(sc *jobs.StepContext) error {
		cur, err := p.Load(sc)
		if err != nil {
			return err
		}
		cur.Site.DNS.Mode, cur.Site.DNS.Servers = oldMode, oldServers
		return p.save(sc, cur)
	}
	req.Before = append(slices.Clone(req.Before), set)
	return p.Deploy(ctx, req)
}
