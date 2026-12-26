// Package osnode is the node's operating-system settings beyond what oscfg of
// EasyCore-HA renders (host name, time, resolvers, management NIC, update
// policy): swap, the operator's sysctl overrides, SSH access, disk growth,
// the OS update run and shutdown.
//
// Like oscfg every renderer here is a pure function: it validates, then
// returns the files (or the command lines) and touches nothing, so the tests
// compare the output with golden files and need no root. The kinds in kinds.go
// run them as root through the hostjob runner of EasyCore-HA; the API's
// manager in manager.go queues them. The renderers belong in oscfg
// (EasyCore-HA) and move there at its next release: they are the same in
// EasyOpen5GS, EasyIMS and EasyDNS, and only the product constants differ.
package osnode

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/oscfg"
)

// Header is the first line of every file written here (the one oscfg uses).
const Header = oscfg.Header

// ---------------------------------------------------------------------- swap

// Swap file and unit. The unit name is the systemd escaping of the path.
const (
	SwapPath     = "/easycore.swapfile"
	SwapUnit     = "easycore.swapfile.swap"
	PathSwapUnit = "/etc/systemd/system/" + SwapUnit
)

// Swap is the node's swap file. SizeMB 0 means no swap (the default).
type Swap struct {
	SizeMB int `json:"size_mb" minimum:"0" maximum:"131072" doc:"Size of the swap file in MiB; 0 removes it. Off by default: swapping hurts the database and the user plane."`
}

// Validate checks the size.
func (s Swap) Validate() error {
	if s.SizeMB != 0 && (s.SizeMB < 128 || s.SizeMB > 131072) {
		return errors.New("size_mb is 0 (no swap) or 128 to 131072")
	}
	return nil
}

// Render returns the systemd swap unit; nothing when swap is off.
func (s Swap) Render() ([]oscfg.File, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if s.SizeMB == 0 {
		return nil, nil
	}
	return []oscfg.File{{Path: PathSwapUnit, Mode: 0o644, Content: Header +
		"[Unit]\nDescription=Swap file managed by the node API\n\n[Swap]\nWhat=" + SwapPath + "\nPriority=10\n\n[Install]\nWantedBy=swap.target\n"}}, nil
}

// ---------------------------------------------------------------------- sysctl

// SysctlAllowed are the key prefixes an operator may override.
var SysctlAllowed = []string{"net.core.", "net.ipv4.", "net.ipv6.", "net.netfilter.", "net.nf_conntrack_max", "vm.", "fs.file-max", "fs.nr_open", "fs.inotify.", "kernel.pid_max", "kernel.threads-max"}

// SysctlDenied are keys the product's own plan owns: an override would be
// undone at the next deployment or would turn the node into something else.
var SysctlDenied = map[string]string{
	"net.ipv4.ip_forward":                "forwarding is part of the network plan",
	"net.ipv6.conf.all.forwarding":       "forwarding is part of the network plan",
	"net.ipv6.conf.default.forwarding":   "forwarding is part of the network plan",
	"net.ipv4.conf.all.forwarding":       "forwarding is part of the network plan",
	"net.ipv4.conf.default.forwarding":   "forwarding is part of the network plan",
	"net.ipv4.conf.all.rp_filter":        "reverse-path filtering is part of the network plan",
	"net.ipv4.conf.default.rp_filter":    "reverse-path filtering is part of the network plan",
	"vm.overcommit_memory":               "set by the database packages",
	"net.ipv4.conf.all.route_localnet":   "part of the network plan",
	"net.ipv6.conf.all.disable_ipv6":     "IPv6 is part of the network plan",
	"net.ipv6.conf.default.disable_ipv6": "IPv6 is part of the network plan",
}

var (
	sysctlKeyRe = regexp.MustCompile(`^[a-z0-9_]+(\.[A-Za-z0-9_-]+)+$`)
	sysctlValRe = regexp.MustCompile(`^[A-Za-z0-9_.:/ \t-]{1,80}$`)
)

// Sysctl is the operator's kernel parameter overrides.
type Sysctl struct {
	Values map[string]string `json:"values" required:"false" doc:"Kernel parameters to set, for example {\"net.core.rmem_max\":\"26214400\"}. Only networking, memory and file limit keys are accepted; the kernel command line and isolcpus are not settable here."`
}

// Validate checks every key and value.
func (s Sysctl) Validate() error {
	if len(s.Values) > 64 {
		return errors.New("at most 64 parameters")
	}
	for k, v := range s.Values {
		if !sysctlKeyRe.MatchString(k) {
			return fmt.Errorf("%q is not a sysctl key (dotted, lower case)", k)
		}
		if why, bad := SysctlDenied[k]; bad {
			return fmt.Errorf("%s is not settable here: %s", k, why)
		}
		ok := false
		for _, p := range SysctlAllowed {
			if k == p || strings.HasSuffix(p, ".") && strings.HasPrefix(k, p) {
				ok = true
			}
		}
		if !ok {
			return fmt.Errorf("%s is outside the parameters an operator may set (net.*, vm.*, fs.file-max, fs.nr_open, fs.inotify.*, kernel.pid_max, kernel.threads-max)", k)
		}
		if !sysctlValRe.MatchString(v) {
			return fmt.Errorf("%s: %q is not a plain value", k, v)
		}
	}
	return nil
}

// Render returns the operator's sysctl file (keys sorted). path is the
// product's operator file, for example /etc/sysctl.d/95-easyims-operator.conf.
// No parameters: no file (the job removes an old one).
func (s Sysctl) Render(path string) ([]oscfg.File, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if len(s.Values) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(s.Values))
	for k := range s.Values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(Header)
	for _, k := range keys {
		fmt.Fprintf(&b, "%s = %s\n", k, strings.TrimSpace(s.Values[k]))
	}
	return []oscfg.File{{Path: path, Mode: 0o644, Content: b.String()}}, nil
}

// ---------------------------------------------------------------------- access

// SSH paths.
const (
	PathSSHD       = "/etc/ssh/sshd_config.d/10-easycore-access.conf"
	PathSSHSocket  = "/etc/systemd/system/ssh.socket.d/10-easycore.conf"
	DirAuthorized  = "/etc/ssh/easycore-authorized"
	sshPort        = 22
	MaxBreakGlass  = 16
	maxKeyLen      = 2048
	maxAllowSource = 32
)

// Access is the node's SSH access: the only way into the shell, kept as small
// as the operator wants. Root never logs in.
type Access struct {
	SSH            SSHAccess       `json:"ssh"`
	BreakGlassKeys []BreakGlassKey `json:"break_glass_keys" required:"false" doc:"Public keys of local users, for emergencies. Each may expire; an expired key is removed by the node itself."`
}

// SSHAccess is the SSH daemon's exposure.
type SSHAccess struct {
	Enabled      bool     `json:"enabled" doc:"false stops and disables the SSH daemon: the hypervisor console is then the only shell."`
	Listen       string   `json:"listen" required:"false" default:"mgmt" doc:"mgmt (the management address only), all, or one address of this node."`
	PasswordAuth bool     `json:"password_auth" required:"false" doc:"Allow password logins (default off: keys only)."`
	AllowFrom    []string `json:"allow_from" required:"false" doc:"Source networks (CIDR) that may log in; empty: every source."`
}

// BreakGlassKey is one authorised public key.
type BreakGlassKey struct {
	User    string     `json:"user" doc:"An existing local user other than root."`
	Key     string     `json:"key" doc:"The public key line: type, base64 key and an optional comment."`
	Expires *time.Time `json:"expires,omitempty" doc:"After this time (UTC) the key is removed."`
}

var (
	userRe    = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	keyTypeRe = regexp.MustCompile(`^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com)$`)
)

// Validate checks the access settings.
func (a Access) Validate() error {
	switch l := a.SSH.Listen; l {
	case "mgmt", "all":
	default:
		if _, err := netip.ParseAddr(l); err != nil {
			return fmt.Errorf("listen is mgmt, all or an address of this node, not %q", l)
		}
	}
	if len(a.SSH.AllowFrom) > maxAllowSource {
		return fmt.Errorf("at most %d allowed sources", maxAllowSource)
	}
	for _, c := range a.SSH.AllowFrom {
		if _, err := netip.ParsePrefix(c); err != nil {
			return fmt.Errorf("allow_from: %q is not a network in CIDR form", c)
		}
	}
	if len(a.BreakGlassKeys) > MaxBreakGlass {
		return fmt.Errorf("at most %d break-glass keys", MaxBreakGlass)
	}
	seen := map[string]bool{}
	for i, k := range a.BreakGlassKeys {
		if err := k.Validate(); err != nil {
			return fmt.Errorf("break_glass_keys[%d]: %w", i, err)
		}
		id := k.User + " " + strings.Fields(k.Key)[1]
		if seen[id] {
			return fmt.Errorf("break_glass_keys[%d]: the same key is listed twice for %s", i, k.User)
		}
		seen[id] = true
	}
	return nil
}

// Validate checks one key.
func (k BreakGlassKey) Validate() error {
	if !userRe.MatchString(k.User) || k.User == "root" {
		return errors.New("user must be a local user name other than root")
	}
	if len(k.Key) > maxKeyLen || strings.ContainsAny(k.Key, "\r\n\x00") {
		return errors.New("the key must be one line")
	}
	f := strings.Fields(k.Key)
	if len(f) < 2 || !keyTypeRe.MatchString(f[0]) {
		return errors.New("the key must start with a supported type (ssh-ed25519, ecdsa-sha2-nistp256/384/521, ssh-rsa, sk-*) followed by the base64 key; options are not accepted")
	}
	if _, err := base64.StdEncoding.DecodeString(f[1]); err != nil {
		return errors.New("the key's second field is not base64")
	}
	return nil
}

// Live returns the keys that have not expired at now.
func (a Access) Live(now time.Time) []BreakGlassKey {
	var out []BreakGlassKey
	for _, k := range a.BreakGlassKeys {
		if k.Expires == nil || k.Expires.After(now) {
			out = append(out, k)
		}
	}
	return out
}

// NextExpiry is the earliest expiry among the keys, or the zero time.
func (a Access) NextExpiry() time.Time {
	var first time.Time
	for _, k := range a.BreakGlassKeys {
		if k.Expires != nil && (first.IsZero() || k.Expires.Before(first)) {
			first = *k.Expires
		}
	}
	return first
}

// Render returns the files of the access settings at now, for a node whose
// management address is mgmt. The returned list also names the per-user key
// files; a user that had keys before and has none now is removed by the job
// (it knows the old state), not here. Keys past their expiry are left out.
func (a Access) Render(mgmt netip.Addr, now time.Time) ([]oscfg.File, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	var listen string
	switch a.SSH.Listen {
	case "mgmt":
		if !mgmt.IsValid() {
			return nil, errors.New("listen is mgmt but the node's management address is not known")
		}
		listen = mgmt.String()
	case "all":
	default:
		listen = a.SSH.Listen
	}
	var d strings.Builder
	d.WriteString(Header)
	d.WriteString("PermitRootLogin no\nPubkeyAuthentication yes\n")
	if a.SSH.PasswordAuth {
		d.WriteString("PasswordAuthentication yes\nKbdInteractiveAuthentication yes\n")
	} else {
		d.WriteString("PasswordAuthentication no\nKbdInteractiveAuthentication no\n")
	}
	fmt.Fprintf(&d, "AuthorizedKeysFile .ssh/authorized_keys %s/%%u\n", DirAuthorized)
	if listen != "" {
		fmt.Fprintf(&d, "ListenAddress %s\n", listen)
	}
	if len(a.SSH.AllowFrom) > 0 {
		pat := []string{"*"}
		for _, c := range a.SSH.AllowFrom {
			pat = append(pat, "!"+c)
		}
		fmt.Fprintf(&d, "Match Address %s\n    DenyUsers *\n", strings.Join(pat, ","))
	}
	files := []oscfg.File{{Path: PathSSHD, Mode: 0o644, Content: d.String()}}

	// Ubuntu starts sshd from ssh.socket, which ignores ListenAddress: the
	// socket gets the same address.
	var sock strings.Builder
	sock.WriteString(Header + "[Socket]\nListenStream=\n")
	if listen != "" {
		l := listen
		if strings.Contains(l, ":") {
			l = "[" + l + "]"
		}
		fmt.Fprintf(&sock, "ListenStream=%s:%d\n", l, sshPort)
	} else {
		fmt.Fprintf(&sock, "ListenStream=%d\n", sshPort)
	}
	files = append(files, oscfg.File{Path: PathSSHSocket, Mode: 0o644, Content: sock.String()})

	byUser := map[string][]string{}
	for _, k := range a.Live(now) {
		line := strings.Join(strings.Fields(k.Key), " ")
		if k.Expires != nil {
			line += " easycore-expires=" + k.Expires.UTC().Format("20060102T150405Z")
		}
		byUser[k.User] = append(byUser[k.User], line)
	}
	users := make([]string, 0, len(byUser))
	for u := range byUser {
		users = append(users, u)
	}
	sort.Strings(users)
	for _, u := range users {
		files = append(files, oscfg.File{Path: DirAuthorized + "/" + u, Mode: 0o644, Content: Header + strings.Join(byUser[u], "\n") + "\n"})
	}
	return files, nil
}

// ---------------------------------------------------------------------- commands

// Cmd is one command line: argv for exec, never a shell string.
type Cmd struct {
	Argv []string `json:"argv"`
	// Env are extra environment entries (NAME=value).
	Env []string `json:"env,omitempty"`
	// Soft: a failure is logged and the plan goes on.
	Soft bool `json:"soft,omitempty"`
}

// ---------------------------------------------------------------------- storage

// Block is a device of `lsblk --json --bytes` (the fields the plan needs).
type Block struct {
	Name       string  `json:"name"`
	Path       string  `json:"path"`
	Type       string  `json:"type"`
	Size       int64   `json:"size"`
	FSType     string  `json:"fstype"`
	Mountpoint string  `json:"mountpoint"`
	PKName     string  `json:"pkname"`
	PartN      int     `json:"partn"`
	Children   []Block `json:"children,omitempty"`
}

// GrowPlan returns the commands that make the root file system use all the
// space of its disk: growpart on the partition, then (LVM) pvresize and
// lvextend, then the file system's own resize. It errors on a layout it does
// not know (a RAID or encrypted root) instead of guessing.
func GrowPlan(tree []Block) ([]Cmd, error) {
	chain := rootChain(tree, nil)
	if len(chain) == 0 {
		return nil, errors.New("no block device holds /")
	}
	// chain[0] is the disk, the last element holds the mount.
	var plan []Cmd
	leaf := chain[len(chain)-1]
	for i, b := range chain {
		switch b.Type {
		case "disk":
		case "part":
			if i == 0 || chain[i-1].Type != "disk" {
				return nil, fmt.Errorf("%s: a partition that is not directly on a disk is not supported", b.Path)
			}
			if b.PartN < 1 {
				return nil, fmt.Errorf("%s: no partition number", b.Path)
			}
			plan = append(plan, Cmd{Argv: []string{"growpart", chain[i-1].Path, fmt.Sprint(b.PartN)}})
		case "lvm":
		default:
			return nil, fmt.Errorf("%s is a %s device: growing it is not supported", b.Path, b.Type)
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		if chain[i].Type == "lvm" {
			pv := chain[i-1]
			plan = append(plan, Cmd{Argv: []string{"pvresize", pv.Path}},
				Cmd{Argv: []string{"lvextend", "-l", "+100%FREE", chain[i].Path}, Soft: true}) // exit 5 when already full
			break
		}
	}
	switch leaf.FSType {
	case "ext4", "ext3", "ext2":
		plan = append(plan, Cmd{Argv: []string{"resize2fs", leaf.Path}})
	case "xfs":
		plan = append(plan, Cmd{Argv: []string{"xfs_growfs", "/"}})
	case "btrfs":
		plan = append(plan, Cmd{Argv: []string{"btrfs", "filesystem", "resize", "max", "/"}})
	default:
		return nil, fmt.Errorf("the root file system is %q: growing it is not supported", leaf.FSType)
	}
	return plan, nil
}

// rootChain returns the devices from the disk down to the one mounted on /.
func rootChain(level []Block, above []Block) []Block {
	for _, b := range level {
		cur := append(append([]Block{}, above...), b)
		if b.Mountpoint == "/" {
			return cur
		}
		if r := rootChain(b.Children, cur); r != nil {
			return r
		}
	}
	return nil
}

// ---------------------------------------------------------------------- OS updates

// Update scopes.
const (
	ScopeSecurity = "security"
	ScopeAll      = "all"
)

// UpdatePlan returns the commands of an OS update run. held are the installed
// packages the product pins (apt-mark hold keeps them where they are, so an
// update cannot break their module or data format). It never reboots and
// never restarts a service (needrestart only lists).
func UpdatePlan(scope string, held []string) ([]Cmd, error) {
	env := []string{"DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=l", "NEEDRESTART_SUSPEND=1"}
	opts := []string{"-y", "-o", "Dpkg::Options::=--force-confold", "-o", "Dpkg::Options::=--force-confdef"}
	var plan []Cmd
	if len(held) > 0 {
		h := append([]string{"apt-mark", "hold"}, held...)
		plan = append(plan, Cmd{Argv: h})
	}
	plan = append(plan, Cmd{Argv: []string{"apt-get", "update", "-q"}, Env: env})
	switch scope {
	case ScopeSecurity:
		plan = append(plan, Cmd{Argv: []string{"unattended-upgrade", "-v"}, Env: env})
	case ScopeAll:
		plan = append(plan, Cmd{Argv: append(append([]string{"apt-get"}, opts...), "dist-upgrade"), Env: env})
	default:
		return nil, fmt.Errorf("scope is %s or %s", ScopeSecurity, ScopeAll)
	}
	return plan, nil
}

// PowerCommand is the command a shutdown or reboot job schedules (a transient
// timer, so the API answers first).
func PowerCommand(action, unit string, delaySec int) []string {
	verb := "poweroff"
	if action == oscfg.Reboot {
		verb = "reboot"
	}
	return []string{"systemd-run", "--unit=" + unit, "--description=Operator " + verb, fmt.Sprintf("--on-active=%ds", delaySec), "/usr/bin/systemctl", verb}
}
