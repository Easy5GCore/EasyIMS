package agentapi

import (
	"context"
	"net/http"
	"time"
)

// The watchdog (self-recovery) and the host guard (changes made to the host
// underneath EasyIMS) live in the agent: it runs as root, outlives the API
// and starts at boot. The API reads their state, and sets the watchdog's
// switches.

// WatchdogConfig is the watchdog's switches.
type WatchdogConfig struct {
	// Enabled is the global switch: off, nothing is recovered.
	Enabled bool `json:"enabled" doc:"Recover failed or stuck services automatically"`
	// Off lists the services (systemd units) automatic recovery is off for.
	Off []string `json:"off" doc:"Services automatic recovery is turned off for"`
}

// Watchdog states of a component.
const (
	WatchOK         = "ok"         // healthy
	WatchSettling   = "settling"   // starting, or just recovered: not judged yet
	WatchProblem    = "problem"    // a fault is being confirmed or retried
	WatchGaveUp     = "gave_up"    // attempts used up: needs an operator
	WatchHeld       = "held"       // an operator stopped it on purpose
	WatchOff        = "off"        // recovery is off for it
	WatchNotInUse   = "not_in_use" // not enabled on this host
	WatchRecovering = "recovering" // an attempt is running
)

// WatchdogComponent is one watched service.
type WatchdogComponent struct {
	Unit     string `json:"unit" doc:"The systemd service"`
	State    string `json:"state" enum:"ok,settling,problem,gave_up,held,off,not_in_use,recovering"`
	Recovery bool   `json:"recovery" doc:"Automatic recovery is on for it (global switch and its own)"`
	// Reason is the fault now seen (State problem or gave_up).
	Reason string `json:"reason,omitempty" required:"false" doc:"What is wrong now"`
	// Check names the liveness check the service has besides its systemd state.
	Check string `json:"check,omitempty" required:"false" doc:"The service's own liveness check, if it has one"`
	// CheckOK is the latest result of the check (absent when it has none or hasn't run).
	CheckOK     *bool      `json:"check_ok,omitempty" required:"false"`
	Attempts    int        `json:"attempts" doc:"Recovery attempts in the last hour"`
	MaxAttempts int        `json:"max_attempts" doc:"Attempts allowed per hour before the watchdog gives up"`
	LastAt      *time.Time `json:"last_at,omitempty" required:"false" doc:"When it was last recovered or tried"`
	LastReason  string     `json:"last_reason,omitempty" required:"false" doc:"Why it was last recovered or tried"`
	LastOK      *bool      `json:"last_ok,omitempty" required:"false" doc:"Whether the last attempt left the service running"`
}

// WatchdogEvent is one entry of the watchdog's log.
type WatchdogEvent struct {
	At      time.Time `json:"at"`
	Unit    string    `json:"unit"`
	Kind    string    `json:"kind" enum:"recovered,failed,gave_up,config"`
	Action  string    `json:"action,omitempty" required:"false" doc:"What it did (restart, reset-failed and start)"`
	Reason  string    `json:"reason" doc:"Why"`
	Attempt int       `json:"attempt,omitempty" required:"false" doc:"Which attempt in the hour"`
}

// WatchdogState is GET /v1/watchdog.
type WatchdogState struct {
	Config     WatchdogConfig      `json:"config"`
	Components []WatchdogComponent `json:"components"`
	Events     []WatchdogEvent     `json:"events" doc:"Newest first"`
	// Running is false when the watchdog loop has not sampled yet.
	Running   bool      `json:"running"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
}

// Host guard finding kinds.
const (
	GuardHostname    = "hostname"
	GuardNewInstance = "new_instance"
	GuardSSHKeys     = "ssh_keys"
	GuardPackages    = "packages"
	GuardHostsBlock  = "hosts_block"
)

// HostGuardFinding is one change made to the host that EasyIMS did not make.
type HostGuardFinding struct {
	Kind    string    `json:"kind" enum:"hostname,new_instance,ssh_keys,packages,hosts_block"`
	At      time.Time `json:"at" doc:"When the agent noticed it"`
	Summary string    `json:"summary"`
	Detail  string    `json:"detail,omitempty" required:"false"`
	// Restored is true when EasyIMS put it right again (the hosts block).
	Restored bool `json:"restored" doc:"EasyIMS undid it"`
}

// HostGuardPackage is the version of a package EasyIMS owns.
type HostGuardPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// HostGuardCloudInit is what the agent did about cloud-init.
type HostGuardCloudInit struct {
	Present bool `json:"present" doc:"cloud-init is installed on this host"`
	// Neutralized is true while cloud-init's package upgrades and /etc/hosts management are switched off.
	Neutralized bool   `json:"neutralized"`
	Detail      string `json:"detail,omitempty" required:"false"`
}

// HostGuardState is GET /v1/host/guard.
type HostGuardState struct {
	Hostname  string             `json:"hostname"`
	Baseline  time.Time          `json:"baseline" doc:"When the reference state was taken (install, or the last time an operator accepted the changes)"`
	CloudInit HostGuardCloudInit `json:"cloud_init"`
	// HostsBlockKnown is true when the agent holds a copy of the managed block to restore.
	HostsBlockKnown bool               `json:"hosts_block_known"`
	Packages        []HostGuardPackage `json:"packages" doc:"The packages EasyIMS owns, as installed now"`
	Findings        []HostGuardFinding `json:"findings" doc:"Changes not accepted yet, newest first"`
	CheckedAt       time.Time          `json:"checked_at,omitzero"`
}

// Watchdog returns the self-recovery state: switches, each service's state and the log.
func (c *Client) Watchdog(ctx context.Context) (*WatchdogState, error) {
	var out WatchdogState
	return &out, c.do(ctx, http.MethodGet, "/v1/watchdog", nil, &out)
}

// SetWatchdog sets the self-recovery switches.
func (c *Client) SetWatchdog(ctx context.Context, cfg WatchdogConfig) (*WatchdogState, error) {
	var out WatchdogState
	return &out, c.do(ctx, http.MethodPost, "/v1/watchdog/config", cfg, &out)
}

// HostGuard returns the changes found on the host that EasyIMS did not make.
func (c *Client) HostGuard(ctx context.Context) (*HostGuardState, error) {
	var out HostGuardState
	return &out, c.do(ctx, http.MethodGet, "/v1/host/guard", nil, &out)
}

// HostGuardAccept takes the host as it is now as the reference state and clears the findings.
func (c *Client) HostGuardAccept(ctx context.Context) (*HostGuardState, error) {
	var out HostGuardState
	return &out, c.do(ctx, http.MethodPost, "/v1/host/guard/accept", struct{}{}, &out)
}
