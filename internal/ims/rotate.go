package ims

import (
	"context"
	"errors"
	"sort"

	"github.com/paulmataruso/easyims/internal/configengine"
)

// Secret rotation: a secret EasyIMS generated for the deployed site gets a
// new random value, and the site in force is deployed again. The deployment
// sets the new password on database accounts, rewrites every file that
// holds the secret or a copy of it (a file whose placeholders look the same
// is written again when a value changed), and the restart planner restarts
// or reloads only the services whose files changed. The saved draft is left
// alone. Values never leave the secret store and the job log masks them.

// ErrNotRotatable is returned for a secret the deployed site doesn't
// generate (a carrier password, a value found in a sample file).
var ErrNotRotatable = errors.New("not a secret EasyIMS generates for the deployed site")

// RotatableSecret is a generated secret of the deployed site, with what
// rotating it touches.
type RotatableSecret struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Kind is "deploy" (a redeployment writes it) or "smpp" (EasyIMS's
	// SMPP account on the SMSC, set over the SMSC's API).
	Kind string `json:"kind" enum:"deploy,smpp"`
	// Copies are other names holding the same value (they follow it).
	Copies []string `json:"copies"`
	// Files are the files that hold the secret or a copy.
	Files []string `json:"files"`
	// Units are the services that may be restarted or reloaded.
	Units []string `json:"units"`
	// Database is the MariaDB account whose password changes, if any.
	Database string `json:"database,omitempty" required:"false"`
	// Impact explains what a restart of each affected component interrupts.
	Impact []string `json:"impact"`
}

// secretTitles names the generated secrets.
var secretTitles = map[string][2]string{
	"conference.ari.password":       {"Conference focus ARI password", "easyims-mmtel controls the conference focus (Asterisk) over ARI with it."},
	"pyhss.config.provisioning_key": {"pyHSS provisioning API key", "EasyIMS (subscribers) and easyims-mmtel (Ut) read and write pyHSS with it."},
	"pyhss.config.password":         {"pyHSS database password", "pyHSS's account on MariaDB."},
	"mmtel.mmtel.password":          {"MMTel database password", "easyims-mmtel's account on MariaDB (supplementary-service settings)."},
	"pcscf.pcscf.url_pcscf":         {"P-CSCF database password", "The P-CSCF's account on MariaDB (location, dialogs)."},
	"icscf.icscf.url_icscf":         {"I-CSCF database password", "The I-CSCF's account on MariaDB."},
	"scscf.scscf.url_scscf":         {"S-CSCF database password", "The S-CSCF's account on MariaDB (location, dialogs, accounting)."},
	VoicemailHookSecret():           {"Voicemail hook token", "The voicemail instance reports message counts and checks PINs at easyims-mmtel with it."},
	mmtelSMPPSecret():               {"Voicemail SMPP password", "easyims-mmtel's SMPP account on the built-in SMSC, for the SMS message-waiting indication."},
}

// RotatableSecrets lists the secrets EasyIMS generates for the deployed
// site (none before the first deployment).
func (p *Provisioner) RotatableSecrets(ctx context.Context) ([]RotatableSecret, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Deployed {
		return []RotatableSecret{}, nil
	}
	var comps []configengine.Component
	if p.engine != nil {
		comps = p.engine.Components()
	}
	return rotatableFor(st.Live(), comps)
}

// rotatableFor lists the generated secrets site s's files use.
func rotatableFor(s Site, components []configengine.Component) ([]RotatableSecret, error) {
	s.Normalize()
	files, err := Render(s)
	if err != nil {
		return nil, err
	}
	copies := secretCopies()
	type ref struct {
		files, comps map[string]bool
		copies       map[string]bool
	}
	refs := map[string]*ref{}
	for _, f := range files {
		if f.Delete {
			continue
		}
		for _, n := range configengine.Placeholders(f.Content) {
			src := n
			if c, ok := copies[n]; ok {
				src = c
			}
			if userSecret(src) {
				continue
			}
			r := refs[src]
			if r == nil {
				r = &ref{files: map[string]bool{}, comps: map[string]bool{}, copies: map[string]bool{}}
				refs[src] = r
			}
			r.files[f.Path], r.comps[f.Component] = true, true
			if src != n {
				r.copies[n] = true
			}
		}
	}
	dbs := map[string]string{}
	for _, d := range databases(s) {
		dbs[configengine.SecretName(d.component, d.secretPath, d.secretKey)] = d.req.Database
	}
	comps := map[string]configengine.Component{}
	for _, c := range components {
		comps[c.Name] = c
	}
	out := make([]RotatableSecret, 0, len(refs))
	for name, r := range refs {
		rs := RotatableSecret{Name: name, Kind: "deploy", Title: name, Database: dbs[name],
			Copies: sortedKeys(r.copies), Files: sortedKeys(r.files), Units: []string{}, Impact: []string{}}
		if t, ok := secretTitles[name]; ok {
			rs.Title, rs.Description = t[0], t[1]
		}
		units := map[string]bool{}
		for _, cn := range sortedKeys(r.comps) {
			c, ok := comps[cn]
			if !ok {
				continue
			}
			for _, u := range c.Units {
				units[u] = true
			}
			if c.Disruptive != "" {
				rs.Impact = append(rs.Impact, c.Disruptive)
			}
		}
		rs.Units = sortedKeys(units)
		out = append(out, rs)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RotateSecret gives a generated secret a new random value and deploys the
// site in force again (see the comment at the top of this file). It
// returns the deployment's job.
func (p *Provisioner) RotateSecret(ctx context.Context, name string, actorID uint64, actorName, actorIP string) (uint64, error) {
	list, err := p.RotatableSecrets(ctx)
	if err != nil {
		return 0, err
	}
	found := false
	for _, r := range list {
		found = found || (r.Name == name && r.Kind == "deploy")
	}
	if !found {
		return 0, ErrNotRotatable
	}
	st, err := p.Load(ctx)
	if err != nil {
		return 0, err
	}
	return p.Deploy(ctx, DeployRequest{Site: st.Live(), ActorID: actorID, ActorName: actorName, ActorIP: actorIP,
		Source: VersionIMSDeploy, Title: "Rotate «secret:" + name + "»", Trigger: "Rotate on the Secrets page",
		rotate: []string{name}, keepDraft: true})
}

// RedeployRestored deploys the site in force after a full restore: the
// restored configuration goes through the normal render, validate and
// apply path, which also recreates the database accounts and starts the
// services. It returns the deployment's job, or 0 when no site was ever
// deployed.
func (p *Provisioner) RedeployRestored(ctx context.Context, actorName, actorIP string) (uint64, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return 0, err
	}
	if !st.Deployed {
		return 0, nil
	}
	return p.Deploy(ctx, DeployRequest{Site: st.Live(), ActorName: actorName, ActorIP: actorIP, Source: VersionIMSDeploy,
		Title: "Deploy the restored IMS configuration", Trigger: "Full restore (System, Backup & restore)", keepDraft: true, restored: true})
}
