// Package agentapi defines the protocol between easyims-api (unprivileged)
// and easyims-agent (root, allow-listed operations), and a client for it.
//
// The transport is HTTP/1.1 over a Unix socket. The agent checks the peer's
// credentials (SO_PEERCRED) on every connection.
package agentapi

import "time"

// FileReadRequest reads one file.
type FileReadRequest struct {
	Path string `json:"path"`
}

// FileInfo describes a file on disk.
type FileInfo struct {
	Path    string    `json:"path"`
	Exists  bool      `json:"exists"`
	Content string    `json:"content,omitempty"`
	SHA256  string    `json:"sha256,omitempty"`
	Mode    uint32    `json:"mode,omitempty"`
	Owner   string    `json:"owner,omitempty"`
	Group   string    `json:"group,omitempty"`
	Size    int64     `json:"size,omitempty"`
	ModTime time.Time `json:"mod_time,omitzero"`
}

// FileStatRequest returns metadata and hashes (no content) for paths.
type FileStatRequest struct {
	Paths []string `json:"paths"`
}

// FileStatResponse lists file metadata.
type FileStatResponse struct {
	Files []FileInfo `json:"files"`
}

// FileListRequest lists regular files below a directory (recursively).
type FileListRequest struct {
	Dir      string `json:"dir"`
	MaxFiles int    `json:"max_files,omitempty"`
}

// FileListResponse lists files found.
type FileListResponse struct {
	Files []FileInfo `json:"files"`
}

// FileWrite is one file to write.
type FileWrite struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	// Delete removes the file instead of writing it.
	Delete bool `json:"delete,omitempty"`
	// Mode, Owner, Group: zero values keep the existing file's attributes
	// (or 0644 root:root for new files).
	Mode  uint32 `json:"mode,omitempty"`
	Owner string `json:"owner,omitempty"`
	Group string `json:"group,omitempty"`
	// ExpectSHA256, if set, must match the current content ("" with
	// ExpectAbsent for a new file). It protects against overwriting
	// concurrent external edits.
	ExpectSHA256 string `json:"expect_sha256,omitempty"`
	ExpectAbsent bool   `json:"expect_absent,omitempty"`
}

// FileWriteBatchRequest writes several files atomically as a group: either
// all are replaced or none are.
type FileWriteBatchRequest struct {
	Files []FileWrite `json:"files"`
	// Secrets maps placeholder names to values substituted at write time.
	// Placeholders look like «secret:NAME».
	Secrets map[string]string `json:"secrets,omitempty"`
}

// FileWriteBatchResponse returns the resulting file hashes.
type FileWriteBatchResponse struct {
	Files []FileInfo `json:"files"`
}

// ValidateRequest runs an allow-listed native validator against a staged
// copy of a component's files with draft overlays applied.
type ValidateRequest struct {
	// Validator is one of: kamailio, named-checkconf, named-checkzone, nft, promtool, systemd-analyze, yaml, chrony.
	Validator string `json:"validator"`
	// Root is the component's config directory (copied into the stage).
	Root string `json:"root"`
	// Entry is the main file relative to Root (e.g. "kamailio_pcscf.cfg").
	Entry string `json:"entry"`
	// Overlay maps paths relative to Root to draft content.
	Overlay map[string]string `json:"overlay,omitempty"`
	// Remove lists paths relative to Root the change deletes: they are left
	// out of the staged copy.
	Remove []string `json:"remove,omitempty"`
	// Args are validator-specific extra arguments (validated per validator).
	Args []string `json:"args,omitempty"`
	// Secrets are substituted into the staged copy, like FileWriteBatchRequest.
	Secrets map[string]string `json:"secrets,omitempty"`
}

// ValidateResponse reports the validator's outcome.
type ValidateResponse struct {
	OK       bool          `json:"ok"`
	Command  string        `json:"command"`
	Output   string        `json:"output"`
	ExitCode int           `json:"exit_code"`
	Duration time.Duration `json:"duration"`
	Issues   []Issue       `json:"issues,omitempty"`
}

// Issue is a validator finding mapped to a file and line.
type Issue struct {
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	Severity string `json:"severity"` // error | warning
	Message  string `json:"message"`
}

// UnitsRequest names units.
type UnitsRequest struct {
	Units []string `json:"units"`
}

// UnitStatus is a systemd unit's state.
type UnitStatus struct {
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	LoadState     string    `json:"load_state"`
	ActiveState   string    `json:"active_state"`
	SubState      string    `json:"sub_state"`
	UnitFileState string    `json:"unit_file_state"`
	MainPID       uint32    `json:"main_pid"`
	ActiveSince   time.Time `json:"active_since,omitzero"`
	NRestarts     uint32    `json:"n_restarts"`
	MemoryCurrent uint64    `json:"memory_current"`
	// CPUUsageNSec is the CPU time the unit used since it started, in
	// nanoseconds (0 when systemd doesn't account for it).
	CPUUsageNSec uint64 `json:"cpu_usage_nsec,omitempty"`
	FragmentPath string `json:"fragment_path"`
	CanReload    bool   `json:"can_reload"`
	// ReplacedModules are modules the service's main process runs an
	// outdated copy of until it restarts: files under EasyIMS's own build
	// directory (OwnBuildDir) replaced or removed since it loaded them, and
	// packaged Kamailio modules EasyIMS builds itself now (its build comes
	// first in the CSCFs' mpath). File names only, sorted.
	ReplacedModules []string `json:"replaced_modules,omitempty"`
}

// OwnBuildDir holds what EasyIMS builds on the host at install time (the
// Kamailio modules of packaging/kamailio, the SMSC binary).
const OwnBuildDir = "/usr/lib/easyims/"

// UnitsResponse lists unit states.
type UnitsResponse struct {
	Units []UnitStatus `json:"units"`
}

// UnitActionRequest controls a unit.
type UnitActionRequest struct {
	Unit   string `json:"unit"`
	Action string `json:"action"` // start | stop | restart | reload | enable | disable
}

// UnitActionResponse reports the job result from systemd.
type UnitActionResponse struct {
	Unit   string     `json:"unit"`
	Action string     `json:"action"`
	Result string     `json:"result"` // done | failed | timeout | ...
	Status UnitStatus `json:"status"`
	// NoOp is set when the unit was already in the state the action asks
	// for (a start of a running unit, a stop of a stopped one, an enable
	// of an enabled one): systemd reported done, but nothing changed.
	NoOp bool `json:"no_op,omitempty"`
}

// JournalEntry is one log line (already redacted by the agent).
type JournalEntry struct {
	TS       time.Time `json:"ts"`
	Unit     string    `json:"unit"`
	Priority int       `json:"priority"`
	PID      string    `json:"pid,omitempty"`
	Message  string    `json:"message"`
	Cursor   string    `json:"cursor,omitempty"`
}

// HostInfo is basic host information.
type HostInfo struct {
	Hostname      string  `json:"hostname"`
	OS            string  `json:"os"`
	Kernel        string  `json:"kernel"`
	UptimeSeconds float64 `json:"uptime_seconds"`
	Load1         float64 `json:"load1"`
	Load5         float64 `json:"load5"`
	Load15        float64 `json:"load15"`
	MemTotal      uint64  `json:"mem_total"`
	MemAvailable  uint64  `json:"mem_available"`
	CPUs          int     `json:"cpus"`
	AgentVersion  string  `json:"agent_version"`
	// Interfaces are the host's network interfaces and their addresses.
	Interfaces []HostInterface `json:"interfaces"`
	// Disks are the file systems holding /, /var/lib and /var/log (each
	// file system once).
	Disks []HostDisk `json:"disks"`
}

// HostDisk is a mounted file system's size.
type HostDisk struct {
	Mount string `json:"mount"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free" doc:"Bytes available to unprivileged writers"`
}

// Listener is a socket a unit's processes listen on (TCP) or are bound to
// (UDP).
type Listener struct {
	Proto string `json:"proto" enum:"tcp,udp"`
	Addr  string `json:"addr"`
	Port  uint16 `json:"port"`
}

// UnitListeners is the sockets of one unit.
type UnitListeners struct {
	Unit      string     `json:"unit"`
	Listeners []Listener `json:"listeners"`
}

// ListenersResponse is the answer of POST /v1/listeners.
type ListenersResponse struct {
	Units []UnitListeners `json:"units"`
}

// HostInterface is a network interface.
type HostInterface struct {
	Name      string   `json:"name"`
	Up        bool     `json:"up"`
	Loopback  bool     `json:"loopback"`
	MAC       string   `json:"mac,omitempty"`
	MTU       int      `json:"mtu"`
	Addresses []string `json:"addresses"` // CIDR notation
}

// Error is the agent's error body.
type Error struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"` // forbidden | not_found | conflict | invalid | failed
}

// DBProvisionRequest creates a MariaDB database and an account for a
// component and loads allow-listed schemas. It is idempotent.
type DBProvisionRequest struct {
	Database string `json:"database"`
	User     string `json:"user"`
	Password string `json:"password"`
	// Schemas are Kamailio schema names (e.g. "standard", "ims_usrloc_pcscf")
	// loaded from /usr/share/kamailio/mysql/<name>-create.sql when their
	// tables don't exist yet.
	Schemas []string `json:"schemas,omitempty"`
	// Seed rows for allow-listed tables, inserted when the table is empty.
	Seed []DBSeed `json:"seed,omitempty"`
	// Fixups name fixed repairs built into the agent (see agent/dbfixups.go),
	// run after the schemas load; unknown names are refused.
	Fixups []string `json:"fixups,omitempty"`
	// MaxConnections raises MariaDB's live connection limit to at least
	// this (the setting file makes it stick across restarts).
	MaxConnections int `json:"max_connections,omitempty"`
}

// DBSeed is rows for one table.
type DBSeed struct {
	Table   string     `json:"table"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

// DBProvisionResponse reports what was done.
type DBProvisionResponse struct {
	Created       bool     `json:"created"`
	LoadedSchemas []string `json:"loaded_schemas"`
	SeededTables  []string `json:"seeded_tables"`
}

// Prerequisite is one installed-software check.
type Prerequisite struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Detail    string `json:"detail,omitempty"`
	// Group is set for optional parts: "monitoring" (needed only with
	// monitoring on).
	Group string `json:"group,omitempty" required:"false"`
}

// Crash is a crash of one of the services EasyIMS runs, from
// systemd-coredump's journal entry.
type Crash struct {
	Unit   string    `json:"unit"`
	At     time.Time `json:"at"`
	Signal string    `json:"signal,omitempty" required:"false"`
	Exe    string    `json:"exe,omitempty" required:"false"`
	PID    int       `json:"pid,omitempty" required:"false"`
	// Stored is true when the core file was kept (within the size caps).
	Stored bool `json:"stored"`
	// Cause is read from the core file's siginfo (NT_SIGINFO); empty when
	// the core was not kept or could not be read.
	Cause string `json:"cause,omitempty" required:"false" enum:"fault,signal,self" doc:"Why it crashed, from the core file's siginfo: fault (the kernel raised the signal: a bad memory access or similar, a real fault), signal (another process sent it, e.g. kill), self (the process sent it to itself: abort or an assertion). Absent when the core file was not kept or could not be read"`
	// SenderPID and SenderUser name the process that sent the signal
	// (Cause signal).
	SenderPID  int    `json:"sender_pid,omitempty" required:"false" doc:"PID of the process that sent the signal (cause signal)"`
	SenderUser string `json:"sender_user,omitempty" required:"false" doc:"User the sending process ran as (cause signal)"`
}

// Crash causes (Crash.Cause).
const (
	CrashFault  = "fault"
	CrashSignal = "signal"
	CrashSelf   = "self"
)

// PrereqMonitoring marks the monitoring stack's prerequisites.
const PrereqMonitoring = "monitoring"

// PrereqPSTN marks the PSTN gateway's prerequisites.
const PrereqPSTN = "pstn"

// PrereqSMSC marks the built-in SMSC's prerequisites.
const PrereqSMSC = "smsc"

// PrereqMMTel marks the MMTel application server's prerequisites.
const PrereqMMTel = "mmtel"

// PrereqMMS marks the MMS service's prerequisites (the MMSC and easyims-mm1).
const PrereqMMS = "mms"

// AsteriskRequest is a read-only query of the PSTN gateway: one of the
// agent's fixed commands, with an optional object name.
type AsteriskRequest struct {
	Command string `json:"command"`
	Arg     string `json:"arg,omitempty"`
}

// AsteriskResponse is the CLI output, with password lines removed.
type AsteriskResponse struct {
	Output string `json:"output"`
}

// NetAddr is one address on a link.
type NetAddr struct {
	CIDR    string `json:"cidr"`
	Family  int    `json:"family"`  // 4 or 6
	Scope   string `json:"scope"`   // global, link, host
	Dynamic bool   `json:"dynamic"` // from DHCP or SLAAC (has a lifetime)
}

// NetStats are a link's counters.
type NetStats struct {
	RxBytes   uint64 `json:"rx_bytes"`
	TxBytes   uint64 `json:"tx_bytes"`
	RxPackets uint64 `json:"rx_packets"`
	TxPackets uint64 `json:"tx_packets"`
	RxErrors  uint64 `json:"rx_errors"`
	TxErrors  uint64 `json:"tx_errors"`
	RxDropped uint64 `json:"rx_dropped"`
	TxDropped uint64 `json:"tx_dropped"`
}

// NetLink is a live link.
type NetLink struct {
	Index     int       `json:"index"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"` // netlink type: device, dummy, vlan, bridge, bond, veth, ...
	MAC       string    `json:"mac"`
	PermMAC   string    `json:"perm_mac"`
	MTU       int       `json:"mtu"`
	Up        bool      `json:"up"`         // administratively up
	OperState string    `json:"oper_state"` // kernel operstate
	Master    string    `json:"master"`
	Parent    string    `json:"parent"`
	VLANID    int       `json:"vlan_id"`
	Speed     int       `json:"speed_mbps"`
	Setup     string    `json:"setup"` // networkd setup state: configured, unmanaged, failed, ...
	Addresses []NetAddr `json:"addresses"`
	Stats     NetStats  `json:"stats"`
}

// NetRoute is a live route.
type NetRoute struct {
	Destination string `json:"destination"`
	Gateway     string `json:"gateway"`
	Interface   string `json:"interface"`
	Source      string `json:"source"`
	Metric      int    `json:"metric"`
	Table       int    `json:"table"`
	Protocol    string `json:"protocol"`
	Scope       string `json:"scope"`
	Family      int    `json:"family"`
}

// NetState is the host's live network state.
type NetState struct {
	Links  []NetLink  `json:"links"`
	Routes []NetRoute `json:"routes"`
	// Netplan is `netplan get all` output while netplan is still in charge.
	Netplan      string   `json:"netplan"`
	NetplanFiles []string `json:"netplan_files"`
	// Owned is true once EasyIMS has taken over the network configuration.
	Owned bool `json:"owned"`
	// ManagedFiles are the 05-easyims-* files present now.
	ManagedFiles []NetFile `json:"managed_files"`
	Pending      *NetTx    `json:"pending,omitempty"`
	// Firewall is the EasyIMS ruleset file's content ("" if none).
	Firewall       string        `json:"firewall"`
	FirewallActive bool          `json:"firewall_active"`
	OtherFirewalls []string      `json:"other_firewalls"`
	Listeners      []NetListener `json:"listeners"`
	// Routing is FRR's state (ADR-0023).
	Routing NetRoutingState `json:"routing"`
}

// NetListener is a listening socket.
type NetListener struct {
	Proto   string `json:"proto"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	Process string `json:"process"`
}

// NetFile is one networkd file, by base name.
type NetFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// NetApplyRequest applies a network change with automatic rollback.
type NetApplyRequest struct {
	Files       []NetFile `json:"files"`       // the complete new set of 05-easyims-* files
	Delete      []string  `json:"delete"`      // virtual links to delete first
	Reconfigure []string  `json:"reconfigure"` // links to reconfigure
	Takeover    bool      `json:"takeover"`    // move netplan aside on commit
	TimeoutSec  int       `json:"timeout_sec"` // rollback deadline
	Meta        string    `json:"meta"`        // opaque, kept with the transaction (the model)
	Summary     string    `json:"summary"`
	// Firewall is the new nftables ruleset: nil leaves it alone, "" removes it.
	Firewall *string `json:"firewall,omitempty"`
	// Routing is the new FRR configuration: nil leaves FRR alone.
	Routing *NetRouting `json:"routing,omitempty"`
	// ListenFollow moves the API's listen address in the same transaction:
	// the agent writes http.listen and the listener state, and puts both back
	// when the change is reverted.
	ListenFollow *ListenFollow `json:"listen_follow,omitempty"`
}

// ListenFollow is a change of the address the API listens on.
type ListenFollow struct {
	// From and To are host:port.
	From string `json:"from"`
	To   string `json:"to"`
}

// NetTx is a network transaction.
type NetTx struct {
	ID       string    `json:"id"`
	Status   string    `json:"status"` // pending, committed, rolled_back, failed
	Reason   string    `json:"reason,omitempty"`
	Summary  string    `json:"summary"`
	Takeover bool      `json:"takeover"`
	Created  time.Time `json:"created"`
	Deadline time.Time `json:"deadline"`
	Finished time.Time `json:"finished,omitzero"`
	Meta     string    `json:"meta,omitempty"`
	// Links are link states right after apply; Errors are networkd journal errors since apply.
	Links  []NetLink `json:"links,omitempty"`
	Errors []string  `json:"errors,omitempty"`
	// Routing is what happened to FRR: "started", "reloaded", "restarted
	// daemons", "stopped" or "" (untouched).
	Routing string `json:"routing,omitempty"`
	// RoutingResidual are lines frr-reload.py still wanted to change after
	// the apply (from the Advanced snippet only; anything else rolls back).
	RoutingResidual []string `json:"routing_residual,omitempty"`
	// ListenFollow is the API address change this transaction carries: the
	// confirm must arrive on To.
	ListenFollow *ListenFollow `json:"listen_follow,omitempty"`
}

// TimeSetRequest sets the host's clock by hand (for a host without a
// usable time source).
type TimeSetRequest struct {
	// Unix is the new time, in seconds since 1970-01-01 UTC.
	Unix int64 `json:"unix"`
}

// KamailioRPCRequest calls a read-only RPC method of one Kamailio role.
type KamailioRPCRequest struct {
	Role   string `json:"role"` // pcscf | icscf | scscf
	Method string `json:"method"`
	Params []any  `json:"params,omitempty"`
}

// RtpengineRequest sends a read-only ng command (ping, statistics, list).
type RtpengineRequest struct {
	Command string `json:"command"`
}

// IPsecRequest asks for the P-CSCF's IPsec security associations: those
// whose selector has one of Addresses on a port of Ports.
type IPsecRequest struct {
	Addresses []string `json:"addresses"` // the P-CSCF's addresses towards UEs
	// Ports are its protected client and server ports. ims_ipsec_pcscf
	// gives each UE its own pair, from the configured port up to
	// ipsec_max_connections of them.
	Ports []PortSpan `json:"ports"`
}

// PortSpan is a range of ports, both ends included.
type PortSpan struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// IPsecCounts counts security associations. It never carries keys,
// addresses or SPIs.
type IPsecCounts struct {
	// UEs is the number of distinct UE addresses with an SA to the P-CSCF.
	UEs int `json:"ues"`
	// SAs is Inbound + Outbound.
	SAs      int `json:"sas"`
	Inbound  int `json:"inbound"`
	Outbound int `json:"outbound"`
	// Total is every SA on the host, the P-CSCF's or not.
	Total int `json:"total"`
}

// TimeState is the host's clock: chrony's state, EasyIMS's chrony files,
// timezone and hostname.
type TimeState struct {
	Hostname     string `json:"hostname"`
	Timezone     string `json:"timezone"`
	Synchronized bool   `json:"synchronized"`
	ChronyActive bool   `json:"chrony_active"`
	UbuntuPools  bool   `json:"ubuntu_pools" doc:"Ubuntu's NTS pool file is in use"`
	// UbuntuPoolsParkedForCore: the link set Ubuntu's pool file aside
	// while the core's NTP is in use (it puts it back when that stops).
	UbuntuPoolsParkedForCore bool   `json:"ubuntu_pools_parked_for_core" doc:"Ubuntu's NTS pools are set aside while this host takes its time from EasyOpen5GS"`
	EasyIMSSources           string `json:"easyims_sources"`
	EasyIMSConf              string `json:"easyims_conf"`
	// CoreSources is the link's chrony source file (the linked core's NTP
	// service), as written; "" when there is none.
	CoreSources string        `json:"core_sources"`
	Tracking    *TimeTracking `json:"tracking,omitempty"`
	Sources     []TimeSource  `json:"sources"`
}

// TimeTracking is chronyc tracking.
type TimeTracking struct {
	RefID          string    `json:"ref_id"`
	Reference      string    `json:"reference"`
	Stratum        int       `json:"stratum"`
	RefTime        time.Time `json:"ref_time,omitzero"`
	Offset         float64   `json:"offset" doc:"Seconds the system clock is off (positive: fast)"`
	RMSOffset      float64   `json:"rms_offset"`
	Frequency      float64   `json:"frequency" doc:"ppm"`
	Skew           float64   `json:"skew" doc:"ppm"`
	RootDelay      float64   `json:"root_delay"`
	RootDispersion float64   `json:"root_dispersion"`
	UpdateInterval float64   `json:"update_interval"`
	Leap           string    `json:"leap"`
}

// TimeSource is one chronyc sources line.
type TimeSource struct {
	Name    string  `json:"name"`
	Address string  `json:"address"`
	Mode    string  `json:"mode"`  // ^ server, = peer, # local clock
	State   string  `json:"state"` // * selected, + combined, - not combined, ? unusable, x falseticker, ~ too variable
	Stratum int     `json:"stratum"`
	Poll    int     `json:"poll"`
	Reach   string  `json:"reach"`
	LastRx  int64   `json:"last_rx"`
	Offset  float64 `json:"offset"`
	Error   float64 `json:"error"`
	NTS     bool    `json:"nts"`
}

// TimeApplyRequest replaces EasyIMS's chrony files.
type TimeApplyRequest struct {
	Sources     string `json:"sources"` // sources.d/easyims.sources
	Conf        string `json:"conf"`    // conf.d/easyims.conf
	UbuntuPools bool   `json:"ubuntu_pools"`
}

// TimeCoreRequest sets the linked core's NTP servers as this host's
// preferred time sources (empty: none).
type TimeCoreRequest struct {
	Servers []string `json:"servers"`
}

// HostSettingsRequest changes the timezone and/or hostname.
type HostSettingsRequest struct {
	Timezone string `json:"timezone,omitempty"`
	Hostname string `json:"hostname,omitempty"`
}

// RingbackFile is the ringback tone rtpengine plays to a caller (the
// S-CSCF's play_media names it). It is a WAV, so the agent writes it rather
// than the text file writer.
const RingbackFile = "/usr/share/easyims/ringback.wav"

// RingbackRequest asks the agent to generate the ringback file for a tone
// zone (a key of tones.Ring).
type RingbackRequest struct {
	Zone string `json:"zone"`
}

// RingbackResponse says what the agent did.
type RingbackResponse struct {
	Path    string `json:"path"`
	Bytes   int    `json:"bytes"`
	Changed bool   `json:"changed"`
	// NoEncoder lists the phone codecs (AMR, AMR-WB) the host's rtpengine
	// can decode but not encode: a call that negotiated one of them cannot
	// be played the ringback, and its caller's phone keeps its own tone.
	NoEncoder []string `json:"no_encoder,omitempty"`
	// RtpengineStale: the running rtpengine still uses a libavcodec a package
	// has replaced since it started (restart it to get the new codecs).
	RtpengineStale bool `json:"rtpengine_stale,omitempty"`
}

// RebootResponse answers POST /v1/host/reboot.
type RebootResponse struct {
	// Scheduled is true when this call created the pending reboot; false
	// when one was already pending (nothing was scheduled twice).
	Scheduled bool `json:"scheduled"`
	// InSeconds is the delay before the host reboots.
	InSeconds int `json:"in_seconds"`
	// RebootRequired is whether /var/run/reboot-required existed when asked.
	RebootRequired bool `json:"reboot_required"`
}
