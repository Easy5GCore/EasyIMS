// Package osupdate is EasyIMS's policy for Ubuntu's automatic updates:
// security updates install by themselves, but nothing restarts a managed
// service or reboots the host unless the operator says so.
//
// It holds the pure parts: the policy files the installer drops, the parsers
// for `needrestart -b` and /var/run/reboot-required, and the order in which
// the operator's "restart affected services" action restarts units.
package osupdate

import (
	"bufio"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Files the policy owns. They sit next to the distribution's files and never
// edit them.
const (
	NeedrestartConfPath = "/etc/needrestart/conf.d/50-easyims.conf"
	UnattendedConfPath  = "/etc/apt/apt.conf.d/52easyims-os-updates"
	RebootRequiredPath  = "/var/run/reboot-required"
	RebootPackagesPath  = "/var/run/reboot-required.pkgs"
)

// ManagedUnitPatterns are the unit-name patterns (Perl regular expressions
// matched against the start of a unit name) of everything EasyIMS owns or
// depends on. needrestart must never restart these by itself.
var ManagedUnitPatterns = []string{
	`kamailio`, `rtpengine`, `asterisk`, `pyhss`, `vectorcore-`, `mariadb`,
	`mysql`, `redis`, `chrony`, `named`, `bind9`, `frr`, `prometheus`,
	`grafana`, `nftables`, `systemd-networkd`, `systemd-resolved`, `easyims`,
}

// RenderNeedrestartConf renders the needrestart drop-in: list-only mode, and
// an override that keeps the managed units out of any restart even if an
// operator later sets $nrconf{restart} to 'a'.
func RenderNeedrestartConf(patterns []string) string {
	var b strings.Builder
	b.WriteString("# Managed by EasyIMS (install.sh rewrites this file; edit nothing here).\n")
	b.WriteString("# Security updates install by themselves, but needrestart only LISTS the\n")
	b.WriteString("# services that run on outdated libraries. Restarting them ends calls and drops registrations;\n")
	b.WriteString("# the operator does it from System > Host > Operating system updates.\n")
	b.WriteString("$nrconf{restart} = 'l';\n")
	b.WriteString("# Belt and braces: even in automatic mode these units are never restarted.\n")
	b.WriteString("$nrconf{override_rc} = {\n")
	b.WriteString("    %{$nrconf{override_rc} || {}},\n")
	for _, p := range patterns {
		fmt.Fprintf(&b, "    qr(^%s) => 0,\n", p)
	}
	b.WriteString("};\n")
	return b.String()
}

// RenderUnattendedConf renders the apt drop-in that stops unattended-upgrades
// from rebooting the host. It sorts after Ubuntu's 50unattended-upgrades, so
// it wins.
func RenderUnattendedConf() string {
	return `// Managed by EasyIMS (install.sh rewrites this file; edit nothing here).
// Updates install automatically; the host is never rebooted by them.
// Reboot from the web UI or the console when the System page says one is due.
Unattended-Upgrade::Automatic-Reboot "false";
Unattended-Upgrade::Automatic-Reboot-WithUsers "false";
`
}

// Kernel states in needrestart's NEEDRESTART-KSTA line.
const (
	KernelUnknown        = "unknown"
	KernelCurrent        = "current"
	KernelABIUpdate      = "abi-update"
	KernelVersionPending = "version-update"
)

// Report is what the host says about pending restarts.
type Report struct {
	CheckedAt time.Time `json:"checked_at"`
	// NeedrestartMissing is set when needrestart is not installed.
	NeedrestartMissing bool `json:"needrestart_missing,omitempty"`
	// Error is why the check failed (empty when it worked).
	Error string `json:"error,omitempty"`

	// Services are the units still running on libraries or binaries an
	// update replaced since they started, sorted.
	Services []string `json:"services"`
	// Sessions are logged-in user sessions that run outdated code.
	Sessions []string `json:"sessions"`
	// Containers are containers that run outdated code.
	Containers []string `json:"containers"`

	KernelRunning  string `json:"kernel_running,omitempty"`
	KernelExpected string `json:"kernel_expected,omitempty"`
	KernelState    string `json:"kernel_state"`
	// MicrocodePending is set when a CPU microcode update waits for a boot.
	MicrocodePending bool `json:"microcode_pending"`

	// RebootRequired is set when /var/run/reboot-required exists.
	RebootRequired bool `json:"reboot_required"`
	// RebootPackages are the packages that asked for the reboot.
	RebootPackages []string `json:"reboot_packages"`

	// PolicyOK is set when both policy files are in place and unchanged.
	PolicyOK bool `json:"policy_ok"`
	// PolicyProblems say which policy file is missing or was changed.
	PolicyProblems []string `json:"policy_problems"`
}

// Pending reports whether anything needs the operator's attention.
func (r Report) Pending() bool {
	return len(r.Services) > 0 || r.RebootRequired || r.KernelState == KernelVersionPending || r.KernelState == KernelABIUpdate || r.MicrocodePending
}

// ParseBatch reads the output of `needrestart -b`. Unknown lines are ignored,
// so newer needrestart versions keep working.
func ParseBatch(out string) Report {
	r := Report{Services: []string{}, Sessions: []string{}, Containers: []string{}, RebootPackages: []string{},
		PolicyProblems: []string{}, KernelState: KernelUnknown}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), ":")
		if !ok || !strings.HasPrefix(k, "NEEDRESTART-") {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimPrefix(k, "NEEDRESTART-") {
		case "KCUR":
			r.KernelRunning = v
		case "KEXP":
			r.KernelExpected = v
		case "KSTA":
			r.KernelState = kernelState(v)
		case "UCSTA":
			// 1 is current; 2 and above mean a microcode update waits.
			if n, err := strconv.Atoi(v); err == nil && n >= 2 {
				r.MicrocodePending = true
			}
		case "SVC":
			if v != "" {
				r.Services = append(r.Services, v)
			}
		case "SESS":
			if v != "" {
				r.Sessions = append(r.Sessions, v)
			}
		case "CONT":
			if v != "" {
				r.Containers = append(r.Containers, v)
			}
		}
	}
	sort.Strings(r.Services)
	return r
}

func kernelState(v string) string {
	switch v {
	case "1":
		return KernelCurrent
	case "2":
		return KernelABIUpdate
	case "3":
		return KernelVersionPending
	}
	return KernelUnknown
}

// ApplyRebootRequired adds /var/run/reboot-required and its .pkgs list to r.
// exists is whether the first file is there; pkgs is the second's content.
func (r *Report) ApplyRebootRequired(exists bool, pkgs string) {
	r.RebootRequired = exists
	r.RebootPackages = []string{}
	if !exists {
		return
	}
	seen := map[string]bool{}
	for _, l := range strings.Split(pkgs, "\n") {
		if l = strings.TrimSpace(l); l != "" && !seen[l] {
			seen[l] = true
			r.RebootPackages = append(r.RebootPackages, l)
		}
	}
	sort.Strings(r.RebootPackages)
}

// CheckPolicy compares the policy files found on the host ("" when missing)
// with what the installer writes, and records the differences.
func (r *Report) CheckPolicy(needrestartConf, unattendedConf string) {
	r.PolicyProblems = []string{}
	check := func(path, have, want string) {
		switch have {
		case want:
		case "":
			r.PolicyProblems = append(r.PolicyProblems, path+" is missing")
		default:
			r.PolicyProblems = append(r.PolicyProblems, path+" was changed")
		}
	}
	check(NeedrestartConfPath, needrestartConf, RenderNeedrestartConf(ManagedUnitPatterns))
	check(UnattendedConfPath, unattendedConf, RenderUnattendedConf())
	r.PolicyOK = len(r.PolicyProblems) == 0
}

// restartTiers order the restart: stores first, then the shared plumbing, the
// HSS, the S-CSCF and I-CSCF the P-CSCF registers through, the media and
// telephony services last.
// Units that match no tier restart after the last tier, alphabetically.
var restartTiers = [][]*regexp.Regexp{
	{re(`^mariadb`), re(`^mysql`), re(`^redis`)},
	{re(`^(named|bind9)`), re(`^chrony`), re(`^systemd-resolved`)},
	{re(`^pyhss`)},
	{re(`^kamailio-(scscf|icscf)`)},
	{re(`^kamailio-(pcscf|tas)`), re(`^easyims-mmtel`)},
	{re(`^rtpengine`)},
	{re(`^(asterisk|vectorcore-)`)},
	{re(`^(prometheus|grafana)`)},
}

func re(s string) *regexp.Regexp { return regexp.MustCompile(s) }

func tierOf(unit string) int {
	for i, t := range restartTiers {
		for _, r := range t {
			if r.MatchString(unit) {
				return i
			}
		}
	}
	return len(restartTiers)
}

// OrderRestart returns units in the order they should be restarted, without
// duplicates. The input is not changed.
func OrderRestart(units []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, u := range units {
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ti, tj := tierOf(out[i]), tierOf(out[j])
		if ti != tj {
			return ti < tj
		}
		return out[i] < out[j]
	})
	return out
}

// NeverBatch are units the "restart affected services" action leaves alone:
// restarting them cuts the operator's own access (the appliance's API and
// agent are replaced by install.sh), or drops routes or the host's network.
func NeverBatch(unit string) string {
	switch {
	case strings.HasPrefix(unit, "easyims"):
		return "EasyIMS restarts its own services when it is upgraded"
	case strings.HasPrefix(unit, "frr"):
		return "restarting FRR drops the OSPF/BGP adjacencies; restart it yourself on Services when that is acceptable"
	case strings.HasPrefix(unit, "systemd-networkd"), strings.HasPrefix(unit, "nftables"):
		return "restarting it changes the host's network or firewall; the reboot picks the update up"
	}
	return ""
}
