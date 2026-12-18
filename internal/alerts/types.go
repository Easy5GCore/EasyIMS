// Package alerts sends notifications when something EasyIMS watches goes
// wrong and when it recovers (ADR-0042). Channels (email, webhook, Slack,
// ntfy, Telegram) and rules are settings; a background evaluator in the API
// server turns what the health checks, backups, test phone and jobs report
// into alerts, with a hold-down, repeat reminders and a resolved message.
package alerts

import (
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Channel kinds.
const (
	KindEmail    = "email"
	KindWebhook  = "webhook"
	KindSlack    = "slack"
	KindNtfy     = "ntfy"
	KindTelegram = "telegram"
)

// Email transport security.
const (
	SecSTARTTLS = "starttls"
	SecTLS      = "tls"
	SecNone     = "none"
)

// Severities.
const (
	SevInfo     = "info"
	SevWarning  = "warning"
	SevCritical = "critical"
)

// Alert states: what a message says about the condition.
const (
	StateFiring   = "firing"
	StateReminder = "reminder"
	StateResolved = "resolved"
	StateTest     = "test"
	// StateEvent is a one-off notice (a job failed): it has no resolved
	// message.
	StateEvent = "event"
)

// Channel is a place alerts are delivered to. Its secret (SMTP password,
// webhook or Slack URL, ntfy token, Telegram bot token) is in the secret
// store and never part of this value.
type Channel struct {
	ID      string `json:"id" doc:"Assigned when created"`
	Name    string `json:"name" minLength:"1" maxLength:"64"`
	Type    string `json:"type" enum:"email,webhook,slack,ntfy,telegram"`
	Enabled bool   `json:"enabled" doc:"Disabled channels receive nothing (a test can still be sent)"`

	// Email.
	Host       string   `json:"host,omitempty" maxLength:"255" doc:"Email: the SMTP server"`
	Port       int      `json:"port,omitempty" minimum:"0" maximum:"65535" doc:"Email: the SMTP port (587 for starttls, 465 for tls, 25 for none when 0)"`
	Security   string   `json:"security,omitempty" enum:"starttls,tls,none," doc:"Email: starttls (upgrade the connection), tls (TLS from the start) or none"`
	Username   string   `json:"username,omitempty" maxLength:"256" doc:"Email: the SMTP account (empty: no sign-in); its password is the channel's secret"`
	From       string   `json:"from,omitempty" maxLength:"256" doc:"Email: the sender address"`
	To         []string `json:"to,omitempty" doc:"Email: the recipients"`
	SkipVerify bool     `json:"skip_verify,omitempty" doc:"Email: don't check the server's certificate (self-signed servers)"`

	// ntfy.
	Server string `json:"server,omitempty" maxLength:"255" doc:"ntfy: the server URL (https://ntfy.sh when empty); an access token, if any, is the channel's secret"`
	Topic  string `json:"topic,omitempty" maxLength:"64" doc:"ntfy: the topic"`

	// Telegram.
	ChatID string `json:"chat_id,omitempty" maxLength:"64" doc:"Telegram: the chat ID (or @channelname); the bot token is the channel's secret"`
}

var (
	topicRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	chatRe  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{3,64})$`)
	tokenRe = regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{20,128}$`)
)

// SecretName is the secret-store name of a channel's secret.
func SecretName(channelID string) string { return "alerts.channel." + channelID + ".secret" }

// ValidateURL checks an http(s) URL.
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("must be an http:// or https:// URL")
	}
	return nil
}

// Validate checks a channel's settings. secret is the new secret ("" when
// it is kept); hadSecret says one is stored already.
func (c Channel) Validate(secret string, hadSecret bool) error {
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("the channel needs a name")
	}
	have := secret != "" || hadSecret
	switch c.Type {
	case KindEmail:
		if strings.TrimSpace(c.Host) == "" {
			return fmt.Errorf("enter the SMTP server")
		}
		switch c.Security {
		case SecSTARTTLS, SecTLS, SecNone:
		default:
			return fmt.Errorf("choose starttls, tls or none for the connection security")
		}
		if _, err := mail.ParseAddress(c.From); err != nil {
			return fmt.Errorf("the sender address is not valid")
		}
		if len(c.To) == 0 {
			return fmt.Errorf("enter at least one recipient")
		}
		for _, t := range c.To {
			if _, err := mail.ParseAddress(t); err != nil {
				return fmt.Errorf("recipient %q is not a valid address", t)
			}
		}
		if c.Username != "" && !have {
			return fmt.Errorf("enter the SMTP password")
		}
	case KindWebhook, KindSlack:
		if !have {
			return fmt.Errorf("enter the webhook URL")
		}
		if secret != "" {
			if err := ValidateURL(secret); err != nil {
				return fmt.Errorf("the webhook URL %w", err)
			}
		}
	case KindNtfy:
		if c.Server != "" {
			if err := ValidateURL(c.Server); err != nil {
				return fmt.Errorf("the ntfy server %w", err)
			}
		}
		if !topicRe.MatchString(c.Topic) {
			return fmt.Errorf("the ntfy topic may contain letters, digits, - and _ (up to 64)")
		}
	case KindTelegram:
		if !chatRe.MatchString(c.ChatID) {
			return fmt.Errorf("the chat ID is a number (negative for groups) or @channelname")
		}
		if !have {
			return fmt.Errorf("enter the bot token")
		}
		if secret != "" && !tokenRe.MatchString(secret) {
			return fmt.Errorf("the bot token looks like 123456789:AA... (from @BotFather)")
		}
	default:
		return fmt.Errorf("unknown channel type %q", c.Type)
	}
	return nil
}

// Message is what a channel delivers.
type Message struct {
	Title    string
	Detail   string
	Severity string
	State    string
	Rule     string
	Key      string
	At       time.Time
}

// Heading is the one-line form: "[CRITICAL] title", "[RESOLVED] title".
func (m Message) Heading() string {
	switch m.State {
	case StateResolved:
		return "[RESOLVED] " + m.Title
	case StateTest:
		return "[TEST] " + m.Title
	case StateReminder:
		return "[" + strings.ToUpper(m.Severity) + ", still active] " + m.Title
	}
	return "[" + strings.ToUpper(m.Severity) + "] " + m.Title
}

// Text is the plain-text body.
func (m Message) Text() string {
	s := m.Heading()
	if m.Detail != "" {
		s += "\n" + m.Detail
	}
	return s + "\nEasyIMS, " + m.At.UTC().Format("2006-01-02 15:04:05 UTC")
}

// Rule is one rule's settings. The Catalog says what each rule watches.
type Rule struct {
	ID             string   `json:"id"`
	Enabled        bool     `json:"enabled"`
	Severity       string   `json:"severity" enum:"info,warning,critical"`
	HoldMinutes    int      `json:"hold_minutes" minimum:"0" maximum:"1440" doc:"The condition must last this long before an alert is sent (0: at once)"`
	RepeatMinutes  int      `json:"repeat_minutes" minimum:"0" maximum:"10080" doc:"Send a reminder this often while the condition lasts (0: never)"`
	NotifyResolved bool     `json:"notify_resolved" doc:"Send a message when the condition clears"`
	Channels       []string `json:"channels" doc:"IDs of the channels that receive this rule's alerts (none listed: every enabled channel)"`
	Threshold      int      `json:"threshold,omitempty" minimum:"0" maximum:"100000" doc:"Only some rules. registered_drop: percent fewer phones than the recent peak; crash_loop: crashes"`
	WindowMinutes  int      `json:"window_minutes,omitempty" minimum:"0" maximum:"1440" doc:"Only some rules: the time the peak or the crashes are counted over"`
}

// RuleInfo describes a rule for the page.
type RuleInfo struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Event rules send one message per occurrence: no hold-down, repeat or resolved message.
	Event          bool   `json:"event"`
	ThresholdLabel string `json:"threshold_label,omitempty" required:"false"`
	WindowLabel    string `json:"window_label,omitempty" required:"false"`
}

// Catalog is every rule, in display order, with its default settings.
var Catalog = []struct {
	Info    RuleInfo
	Default Rule
}{
	{RuleInfo{ID: "function_down", Title: "IMS function down", Description: "An IMS function (P-CSCF, S-CSCF, HSS, media, DNS, SMSC, PSTN, ...) is down on the Health page."},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 2, RepeatMinutes: 60, NotifyResolved: true}},
	{RuleInfo{ID: "function_warn", Title: "IMS function degraded", Description: "An IMS function shows a warning on the Health page (scheduled backups and the test phone have their own rules)."},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 10, RepeatMinutes: 240, NotifyResolved: true}},
	{RuleInfo{ID: "diameter_peer_down", Title: "Diameter or N5 peer down", Description: "A Diameter connection (Cx, Rx, Ro, ...) or N5 peer is not up."},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 2, RepeatMinutes: 60, NotifyResolved: true}},
	{RuleInfo{ID: "epdg_check", Title: "ePDG check failing", Description: "The Wi-Fi calling ePDG check (Wi-Fi Calling page) reports a failure."},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 5, RepeatMinutes: 240, NotifyResolved: true}},
	{RuleInfo{ID: "backup_failed", Title: "Backup failed", Description: "A scheduled backup failed, an upload to a target failed (one alert per target), or no good backup was made for twice the interval."},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 0, RepeatMinutes: 720, NotifyResolved: true}},
	{RuleInfo{ID: "testphone_failing", Title: "Test call failing", Description: "The scheduled test call (Test phone page) failed or has not run for three intervals."},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 5, RepeatMinutes: 120, NotifyResolved: true}},
	{RuleInfo{ID: "registered_drop", Title: "Registered phones dropped", Description: "The number of registered phones fell sharply, or to zero, compared with the highest count in the window.", ThresholdLabel: "Drop (percent)", WindowLabel: "Compare with the peak of the last (minutes)"},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 3, RepeatMinutes: 60, NotifyResolved: true, Threshold: 50, WindowMinutes: 60}},
	{RuleInfo{ID: "crash_loop", Title: "Component crashing repeatedly", Description: "A component crashed several times in a short time (crashes nobody acknowledged on the Health page).", ThresholdLabel: "Crashes", WindowLabel: "Within (minutes)"},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 0, RepeatMinutes: 120, NotifyResolved: true, Threshold: 3, WindowMinutes: 60}},
	{RuleInfo{ID: "os_restart_pending", Title: "OS update waiting for a restart or reboot", Description: "Ubuntu installed updates, but EasyIMS holds back every restart: services still run on outdated libraries, or a reboot is pending. Restart them from System, Host, Operating system updates when calls may end."},
		Rule{Enabled: true, Severity: SevInfo, HoldMinutes: 0, RepeatMinutes: 1440, NotifyResolved: true}},
	{RuleInfo{ID: "job_failed", Title: "Job failed", Description: "A job (deploy, restore, import, ...) failed. Scheduled and manual backups are covered by the backup rule.", Event: true},
		Rule{Enabled: true, Severity: SevWarning}},
}

// DefaultRules returns the rules with their default settings.
func DefaultRules() []Rule {
	out := make([]Rule, len(Catalog))
	for i, c := range Catalog {
		r := c.Default
		r.ID = c.Info.ID
		r.Channels = []string{}
		out[i] = r
	}
	return out
}

// ValidateRule checks one rule's settings.
func ValidateRule(r Rule) error {
	known := false
	for _, c := range Catalog {
		if c.Info.ID == r.ID {
			known = true
		}
	}
	if !known {
		return fmt.Errorf("unknown rule %q", r.ID)
	}
	switch r.Severity {
	case SevInfo, SevWarning, SevCritical:
	default:
		return fmt.Errorf("rule %s: the severity must be info, warning or critical", r.ID)
	}
	if r.HoldMinutes < 0 || r.RepeatMinutes < 0 {
		return fmt.Errorf("rule %s: minutes can't be negative", r.ID)
	}
	if r.ID == "registered_drop" && (r.Threshold < 1 || r.Threshold > 100 || r.WindowMinutes < 5) {
		return fmt.Errorf("rule %s: the drop is 1 to 100 percent over at least 5 minutes", r.ID)
	}
	if r.ID == "crash_loop" && (r.Threshold < 1 || r.WindowMinutes < 1) {
		return fmt.Errorf("rule %s: enter the number of crashes and the minutes", r.ID)
	}
	return nil
}
