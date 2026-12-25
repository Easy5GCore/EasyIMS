package hanet

import (
	"path"
	"slices"

	"github.com/Easy5GCore/EasyCore-HA/hanode"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names, before TargetPath
)

// TargetPath is the unit file of the active target.
var TargetPath = "/etc/systemd/system/" + hanode.ActiveTarget

// DropInName is the file name of the HA drop-in every HA-managed unit gets.
const DropInName = "20-easyims-ha.conf"

const header = "# Managed by EasyIMS. Edits here are overwritten: use the web UI.\n"

// TargetUnit is the active target: it exists to start and stop together the
// services that run only on the active node. The units are linked into its
// .wants directory (not into multi-user.target), and the condition keeps the
// target, and so everything it pulls in, from starting on a node that is not
// active.
func TargetUnit() string {
	return header + `[Unit]
Description=EasyIMS HA: the services of the active node
Documentation=https://github.com/Easy5GCore/EasyIMS
# The controller creates this marker when the node becomes active and removes
# it when it stops being so; it lives under /run, so a booted node is never
# active.
ConditionPathExists=` + hanode.ActiveMarker + `
`
}

// DropIn is the drop-in of one HA-managed unit: it is part of the active
// target (stopped and restarted with it) and refuses to start without the
// active marker, whoever asks (a restart=always loop, an administrator, the
// agent's watchdog, a reboot).
func DropIn(unit string) string {
	return header + "[Unit]\nPartOf=" + hanode.ActiveTarget + "\nConditionPathExists=" + hanode.ActiveMarker + "\n"
}

// DropInPath is where a unit's HA drop-in lives.
func DropInPath(unit string) string {
	return "/etc/systemd/system/" + unit + ".d/" + DropInName
}

// ManagedUnits are the IMS services that run only on the active node: they
// serve the floating service addresses (BIND serves the floating DNS
// address) or own state the pair replicates. MariaDB, Redis, FRR, chrony,
// the agent, the API, the firewall and the host's monitoring (Prometheus,
// Grafana, the exporters) run on both nodes. internal/ims checks that every
// service a deployment can start is either here or known to run on both.
var ManagedUnits = []string{
	"named.service",
	"easyims-chfgw.service",
	"rtpengine-daemon.service",
	"pyhss-hss.service", "pyhss-diameter.service", "pyhss-api.service", "pyhss-metric.service",
	"kamailio-scscf.service", "kamailio-icscf.service", "kamailio-pcscf.service",
	"asterisk.service",
	"vectorcore-smsc.service",
	"easyims-mmtel.service", "kamailio-tas.service",
	"asterisk-conference.service",
	"vectorcore-mmsc.service", "easyims-mm1.service",
	"asterisk-voicemail.service",
}

// Managed are the units of a plan that run only on the active node, in the
// plan's order.
func Managed(enable []string) []string {
	var out []string
	for _, u := range enable {
		if slices.Contains(ManagedUnits, u) && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

// File is one file of an HA node's units.
type File struct {
	Path    string
	Content string
	Mode    uint32
}

// UnitFiles are the unit files of an HA node for the given enabled units:
// the active target and one drop-in per managed unit.
func UnitFiles(enable []string) []File {
	files := []File{{Path: TargetPath, Content: TargetUnit(), Mode: 0o644}}
	for _, u := range Managed(enable) {
		files = append(files, File{Path: DropInPath(u), Content: DropIn(u), Mode: 0o644})
	}
	return files
}

// IsManaged reports whether a unit carries the HA drop-in at root's file
// system (root is "" on a host): it is then enabled through the active target
// instead of multi-user.target.
func IsManaged(root, unit string) bool {
	return exists(path.Join(root, DropInPath(unit)))
}
