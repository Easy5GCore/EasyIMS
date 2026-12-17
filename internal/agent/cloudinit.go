package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// cloud-init and the host EasyIMS runs on (ADR-0043).
//
// On Proxmox, cloud-init's user-data sets manage_etc_hosts: true and
// package_upgrade: true. Cloud-init (checked against its source, 26.2):
//   - the configuration of its modules is merged from, in order of priority:
//     the instance's cloud-config (the user-data and vendor-data), then
//     /etc/cloud/cloud.cfg.d/*.cfg (later files win), then /etc/cloud/cloud.cfg.
//     A key that the user-data sets therefore cannot be overridden from
//     cloud.cfg.d, so manage_etc_hosts: false written there would not help;
//   - the module lists (cloud_init_modules, cloud_config_modules,
//     cloud_final_modules) are ordinary keys the user-data does not set:
//     a list in cloud.cfg.d replaces cloud.cfg's whole list. A module that
//     is not in its list never runs, whatever the user-data says;
//   - update_etc_hosts has frequency "always" (every boot);
//     package_update_upgrade_install has frequency "once-per-instance", which
//     is why a rename (a new instance id) triggers the upgrade.
//
// So the agent writes a cloud.cfg.d file that copies the effective module
// lists without those two modules (and sets the three keys false for good
// measure). The rest of cloud-init (users, SSH keys, host name) keeps working.

// cloudCfgName is the file the agent writes; it sorts last, so it wins over other cloud.cfg.d files.
const cloudCfgName = "99-easyims-host.cfg"

// cloudUnwanted are the modules switched off, by canonical name (underscores).
var cloudUnwanted = map[string]bool{"update_etc_hosts": true, "package_update_upgrade_install": true}

var cloudModuleKeys = []string{"cloud_init_modules", "cloud_config_modules", "cloud_final_modules"}

func canonModule(name string) string { return strings.ReplaceAll(strings.TrimSpace(name), "-", "_") }

// moduleName returns the module an entry of a module list names: a string,
// or a list or map whose first item or "mod" is the name.
func moduleName(e any) string {
	switch v := e.(type) {
	case string:
		return canonModule(v)
	case []any:
		if len(v) > 0 {
			if s, ok := v[0].(string); ok {
				return canonModule(s)
			}
		}
	case map[string]any:
		if s, ok := v["mod"].(string); ok {
			return canonModule(s)
		}
	}
	return ""
}

// effectiveModuleLists reads the three lists as cloud-init's base
// configuration has them: cloud.cfg, overridden by cloud.cfg.d/*.cfg in order
// (leaving out the agent's own file).
func effectiveModuleLists(dir string) (map[string][]any, string, error) {
	var h strings.Builder
	read := func(p string, into map[string][]any) error {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		h.Write(b)
		var m map[string]any
		if err := yaml.Unmarshal(b, &m); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		for _, k := range cloudModuleKeys {
			if l, ok := m[k].([]any); ok {
				into[k] = l
			}
		}
		return nil
	}
	out := map[string][]any{}
	if err := read(filepath.Join(dir, "cloud.cfg"), out); err != nil {
		return nil, "", err
	}
	files, _ := filepath.Glob(filepath.Join(dir, "cloud.cfg.d", "*.cfg"))
	sort.Strings(files)
	for _, f := range files {
		if filepath.Base(f) == cloudCfgName {
			continue
		}
		if err := read(f, out); err != nil {
			// A broken drop-in is cloud-init's problem; ours is built from what parses.
			continue
		}
	}
	sum := sha256.Sum256([]byte(h.String()))
	return out, hex.EncodeToString(sum[:8]), nil
}

// cloudCfgContent renders the file; removed names the modules dropped.
func cloudCfgContent(lists map[string][]any, source string) (string, []string, error) {
	out := map[string]any{}
	var removed []string
	for _, k := range cloudModuleKeys {
		l, ok := lists[k]
		if !ok {
			continue
		}
		kept := make([]any, 0, len(l))
		for _, e := range l {
			if n := moduleName(e); cloudUnwanted[n] {
				removed = append(removed, n)
				continue
			}
			kept = append(kept, e)
		}
		out[k] = kept
	}
	sort.Strings(removed)
	var b strings.Builder
	b.WriteString("# Written by EasyIMS (easyims-agent). Do not edit: it is rewritten when /etc/cloud/cloud.cfg changes.\n")
	b.WriteString("# Why: a VM rename makes cloud-init run as a new instance. Its package upgrade and its rewrite of\n")
	b.WriteString("# /etc/hosts (every boot) would change the software and the host names EasyIMS manages.\n")
	b.WriteString("# The user-data can override keys set here, but not the module lists, so the two modules are\n")
	b.WriteString("# left out of the lists: update_etc_hosts and package_update_upgrade_install.\n")
	b.WriteString("# source: " + source + "\n")
	b.WriteString("manage_etc_hosts: false\npackage_update: false\npackage_upgrade: false\n")
	if len(out) > 0 {
		y, err := yaml.Marshal(out)
		if err != nil {
			return "", nil, err
		}
		b.Write(y)
	}
	return b.String(), removed, nil
}

// neutralizeCloudInit makes cloud-init leave the packages and /etc/hosts
// alone, if cloud-init is on the host. Idempotent.
func neutralizeCloudInit(dir string, log *slog.Logger) agentapi.HostGuardCloudInit {
	if _, err := os.Stat(filepath.Join(dir, "cloud.cfg")); err != nil {
		return agentapi.HostGuardCloudInit{Detail: "cloud-init is not installed"}
	}
	res := agentapi.HostGuardCloudInit{Present: true}
	if _, err := os.Stat(filepath.Join(dir, "cloud-init.disabled")); err == nil {
		res.Neutralized, res.Detail = true, "cloud-init is disabled"
		return res
	}
	lists, source, err := effectiveModuleLists(dir)
	if err != nil {
		res.Detail = "cannot read cloud-init's configuration: " + err.Error()
		return res
	}
	content, removed, err := cloudCfgContent(lists, source)
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	target := filepath.Join(dir, "cloud.cfg.d", cloudCfgName)
	if b, err := os.ReadFile(target); err != nil || string(b) != content {
		if err := atomicWrite(target, []byte(content), 0o644); err != nil {
			res.Detail = "cannot write " + target + ": " + err.Error()
			log.Warn("agent: cloud-init not neutralized", "err", err)
			return res
		}
		log.Info("agent: cloud-init's package upgrade and /etc/hosts modules switched off", "file", target)
	}
	res.Neutralized = true
	if len(removed) == 0 {
		res.Detail = "its package upgrade and /etc/hosts modules are not in its module lists"
	} else {
		res.Detail = "left out of its module lists: " + strings.Join(dedupe(removed), ", ")
	}
	return res
}

func dedupe(in []string) []string {
	var out []string
	for i, s := range in {
		if i == 0 || s != in[i-1] {
			out = append(out, s)
		}
	}
	return out
}
