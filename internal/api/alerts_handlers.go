package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/alerts"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
)

// Alerts (ADR-0042): notification channels, rules, the active alerts and
// the history of what was sent. Reading needs system.read, changing and
// testing need system.write. A channel's secret is write-only.

// AlertChannelInput is a channel to create or change. The secret is
// write-only: empty keeps what is stored.
type AlertChannelInput struct {
	alerts.Channel
	Secret string `json:"secret,omitempty" maxLength:"2048" doc:"Write-only. email: the SMTP password. webhook and slack: the webhook URL. ntfy: an access token (optional). telegram: the bot token"`
}

// AlertChannel is a channel as the page shows it; its secret is never returned.
type AlertChannel struct {
	alerts.Channel
	SecretSet bool `json:"secret_set" doc:"A secret is stored (read only)"`
}

// AlertRule is a rule's settings with what it watches.
type AlertRule struct {
	alerts.Rule
	Title          string `json:"title"`
	Description    string `json:"description"`
	Event          bool   `json:"event" doc:"One message per occurrence: no hold-down, repeat or resolved message"`
	ThresholdLabel string `json:"threshold_label,omitempty" required:"false"`
	WindowLabel    string `json:"window_label,omitempty" required:"false"`
}

// AlertRulesBody holds the rules.
type AlertRulesBody struct {
	Rules []AlertRule `json:"rules"`
}

// AlertRulesInput is the rules to save.
type AlertRulesInput struct {
	Rules []alerts.Rule `json:"rules" maxItems:"50"`
}

// AlertHistory is a page of delivery records.
type AlertHistory struct {
	Items []alerts.Delivery `json:"items"`
	Total int               `json:"total"`
}

// ActiveAlert is a condition the evaluator is tracking.
type ActiveAlert struct {
	alerts.Tracked
	RuleTitle string `json:"rule_title"`
}

type alertChannelPath struct {
	ID string `path:"id" maxLength:"16" pattern:"^c[0-9a-f]{8}$"`
}

func randomChannelID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "c" + hex.EncodeToString(b)
}

func (s *Server) alertChannels(ctx context.Context) ([]AlertChannel, error) {
	cs, err := s.alerts.svc.Store.Channels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AlertChannel, 0, len(cs))
	for _, c := range cs {
		_, e := s.d.Secrets.Get(ctx, alerts.SecretName(c.ID))
		out = append(out, AlertChannel{Channel: c, SecretSet: e == nil})
	}
	return out, nil
}

func (s *Server) alertRules(ctx context.Context) ([]AlertRule, error) {
	rs, err := s.alerts.svc.Store.Rules(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AlertRule, len(rs))
	for i, r := range rs {
		out[i] = AlertRule{Rule: r}
		for _, c := range alerts.Catalog {
			if c.Info.ID == r.ID {
				inf := c.Info
				out[i].Title, out[i].Description, out[i].Event, out[i].ThresholdLabel, out[i].WindowLabel = inf.Title, inf.Description, inf.Event, inf.ThresholdLabel, inf.WindowLabel
			}
		}
	}
	return out, nil
}

func normalizeChannel(c *alerts.Channel) {
	c.Name = strings.TrimSpace(c.Name)
	c.Host = strings.TrimSpace(c.Host)
	c.Username = strings.TrimSpace(c.Username)
	c.From = strings.TrimSpace(c.From)
	c.Server = strings.TrimSpace(c.Server)
	c.Topic = strings.TrimSpace(c.Topic)
	c.ChatID = strings.TrimSpace(c.ChatID)
	to := []string{}
	for _, t := range c.To {
		if t = strings.TrimSpace(t); t != "" {
			to = append(to, t)
		}
	}
	c.To = to
	// Fields of other types are not kept.
	if c.Type != alerts.KindEmail {
		c.Host, c.Port, c.Security, c.Username, c.From, c.To, c.SkipVerify = "", 0, "", "", "", nil, false
	}
	if c.Type != alerts.KindNtfy {
		c.Server, c.Topic = "", ""
	}
	if c.Type != alerts.KindTelegram {
		c.ChatID = ""
	}
}

func (s *Server) alertsReady() error {
	if s.alerts.svc == nil || s.d.Secrets == nil {
		return huma.Error503ServiceUnavailable("alerts are not available")
	}
	return nil
}

func (s *Server) registerAlerts() {
	tags := []string{"alerts"}
	type chBody struct{ Body AlertChannel }

	huma.Register(s.api, huma.Operation{OperationID: "listAlertChannels", Method: http.MethodGet, Path: "/alerts/channels",
		Summary: "The notification channels (email, webhook, Slack, ntfy, Telegram); secrets are never returned", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []AlertChannel }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			cs, err := s.alertChannels(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []AlertChannel }{Body: cs}, nil
		})

	save := func(ctx context.Context, id string, in AlertChannelInput, create bool) (*chBody, error) {
		if _, err := require(ctx, auth.PermSystemWrite); err != nil {
			return nil, err
		}
		if err := s.alertsReady(); err != nil {
			return nil, err
		}
		st := s.alerts.svc.Store
		cs, err := st.Channels(ctx)
		if err != nil {
			return nil, s.internal(err)
		}
		idx := slices.IndexFunc(cs, func(c alerts.Channel) bool { return c.ID == id })
		if create {
			id, idx = randomChannelID(), -1
		} else if idx < 0 {
			return nil, huma.Error404NotFound("no such channel")
		}
		c := in.Channel
		c.ID = id
		if !create && cs[idx].Type != c.Type {
			return nil, huma.Error422UnprocessableEntity("a channel's type can't be changed: add a new channel")
		}
		normalizeChannel(&c)
		secret := strings.TrimSpace(in.Secret)
		had := false
		if !create {
			_, e := s.d.Secrets.Get(ctx, alerts.SecretName(id))
			had = e == nil
		}
		if err := c.Validate(secret, had); err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		if secret != "" {
			if _, err := s.d.Secrets.Put(ctx, alerts.SecretName(id), secret, "Alert channel "+c.Name); err != nil {
				return nil, s.internal(err)
			}
		}
		if create {
			cs = append(cs, c)
		} else {
			cs[idx] = c
		}
		if err := st.SaveChannels(ctx, cs); err != nil {
			return nil, s.internal(err)
		}
		action := "alerts.channel.update"
		if create {
			action = "alerts.channel.create"
		}
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "alert_channel", TargetID: id,
			Details: map[string]any{"name": c.Name, "type": c.Type, "enabled": c.Enabled, "secret_changed": secret != ""}})
		all, err := s.alertChannels(ctx)
		if err != nil {
			return nil, s.internal(err)
		}
		for _, a := range all {
			if a.ID == id {
				return &chBody{Body: a}, nil
			}
		}
		return nil, s.internal(errors.New("saved channel not found"))
	}

	huma.Register(s.api, huma.Operation{OperationID: "createAlertChannel", Method: http.MethodPost, Path: "/alerts/channels",
		Summary: "Add a notification channel. The secret (password, webhook URL, bot token) is write-only", Tags: tags},
		func(ctx context.Context, in *struct{ Body AlertChannelInput }) (*chBody, error) {
			return save(ctx, "", in.Body, true)
		})

	huma.Register(s.api, huma.Operation{OperationID: "updateAlertChannel", Method: http.MethodPut, Path: "/alerts/channels/{id}",
		Summary: "Change a channel. An empty secret keeps the stored one", Tags: tags},
		func(ctx context.Context, in *struct {
			ID   string `path:"id" maxLength:"16" pattern:"^c[0-9a-f]{8}$"`
			Body AlertChannelInput
		}) (*chBody, error) {
			return save(ctx, in.ID, in.Body, false)
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteAlertChannel", Method: http.MethodDelete, Path: "/alerts/channels/{id}",
		Summary: "Delete a channel and its stored secret; rules that named it fall back to every enabled channel when no other is named", Tags: tags},
		func(ctx context.Context, in *alertChannelPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			st := s.alerts.svc.Store
			cs, err := st.Channels(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			idx := slices.IndexFunc(cs, func(c alerts.Channel) bool { return c.ID == in.ID })
			if idx < 0 {
				return nil, huma.Error404NotFound("no such channel")
			}
			name := cs[idx].Name
			if err := st.SaveChannels(ctx, slices.Delete(cs, idx, idx+1)); err != nil {
				return nil, s.internal(err)
			}
			if err := s.d.Secrets.Delete(ctx, alerts.SecretName(in.ID)); err != nil {
				return nil, s.internal(err)
			}
			// Rules drop the channel from their lists.
			if rules, err := st.Rules(ctx); err == nil {
				for i := range rules {
					rules[i].Channels = slices.DeleteFunc(rules[i].Channels, func(c string) bool { return c == in.ID })
				}
				_ = st.SaveRules(ctx, rules)
			}
			s.auditWrite(ctx, audit.Entry{Action: "alerts.channel.delete", TargetType: "alert_channel", TargetID: in.ID, Details: map[string]any{"name": name}})
			return &struct{}{}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "testAlertChannel", Method: http.MethodPost, Path: "/alerts/channels/{id}/test",
		Summary: "Send a test message through a saved channel and return what happened. The attempt is added to the history", Tags: tags},
		func(ctx context.Context, in *alertChannelPath) (*struct{ Body alerts.Delivery }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			cs, err := s.alerts.svc.Store.Channels(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			idx := slices.IndexFunc(cs, func(c alerts.Channel) bool { return c.ID == in.ID })
			if idx < 0 {
				return nil, huma.Error404NotFound("no such channel")
			}
			e := s.alerts.svc.SendTest(ctx, cs[idx])
			res := audit.ResultSuccess
			if !e.OK {
				res = audit.ResultFailure
			}
			s.auditWrite(ctx, audit.Entry{Action: "alerts.channel.test", TargetType: "alert_channel", TargetID: in.ID, Result: res, Error: e.Error,
				Details: map[string]any{"name": cs[idx].Name, "type": cs[idx].Type}})
			return &struct{ Body alerts.Delivery }{Body: e}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getAlertRules", Method: http.MethodGet, Path: "/alerts/rules",
		Summary: "The alert rules: what each watches and its settings (enabled, severity, hold-down, repeat, resolved message, channels)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body AlertRulesBody }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			rs, err := s.alertRules(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body AlertRulesBody }{Body: AlertRulesBody{Rules: rs}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putAlertRules", Method: http.MethodPut, Path: "/alerts/rules",
		Summary: "Save the alert rules' settings", Tags: tags},
		func(ctx context.Context, in *struct{ Body AlertRulesInput }) (*struct{ Body AlertRulesBody }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			st := s.alerts.svc.Store
			chans, err := st.Channels(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			before, err := st.Rules(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			seen := map[string]bool{}
			for i := range in.Body.Rules {
				r := &in.Body.Rules[i]
				if seen[r.ID] {
					return nil, huma.Error422UnprocessableEntity("rule " + r.ID + " is listed twice")
				}
				seen[r.ID] = true
				if err := alerts.ValidateRule(*r); err != nil {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				keep := []string{}
				for _, id := range r.Channels {
					if !slices.ContainsFunc(chans, func(c alerts.Channel) bool { return c.ID == id }) {
						return nil, huma.Error422UnprocessableEntity("rule " + r.ID + " names a channel that does not exist")
					}
					if !slices.Contains(keep, id) {
						keep = append(keep, id)
					}
				}
				r.Channels = keep
			}
			// Rules not sent keep their settings.
			merged := before
			for _, r := range in.Body.Rules {
				if i := slices.IndexFunc(merged, func(x alerts.Rule) bool { return x.ID == r.ID }); i >= 0 {
					merged[i] = r
				}
			}
			if err := st.SaveRules(ctx, merged); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "alerts.rules", TargetType: "alert_rules", TargetID: "rules", Details: map[string]any{"rules": in.Body.Rules}})
			rs, err := s.alertRules(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body AlertRulesBody }{Body: AlertRulesBody{Rules: rs}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getActiveAlerts", Method: http.MethodGet, Path: "/alerts/active",
		Summary: "What the evaluator is tracking now: alerts that fired, and conditions waiting out their hold-down", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []ActiveAlert }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if s.standby {
				return &struct{ Body []ActiveAlert }{Body: s.standbyActiveAlerts(ctx)}, nil
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			ts, err := s.alerts.svc.Active(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			out := make([]ActiveAlert, len(ts))
			for i, t := range ts {
				out[i] = ActiveAlert{Tracked: t, RuleTitle: t.Rule}
				for _, c := range alerts.Catalog {
					if c.Info.ID == t.Rule {
						out[i].RuleTitle = c.Info.Title
					}
				}
			}
			return &struct{ Body []ActiveAlert }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listAlertHistory", Method: http.MethodGet, Path: "/alerts/history",
		Summary: "The alerts sent: what, when, to which channel and whether the channel accepted it (newest first)", Tags: tags},
		func(ctx context.Context, in *struct {
			Offset int    `query:"offset" minimum:"0" maximum:"1000000" default:"0"`
			Limit  int    `query:"limit" minimum:"1" maximum:"200" default:"50"`
			State  string `query:"state" enum:"firing,reminder,resolved,event,test," doc:"Only this kind of message"`
			Failed bool   `query:"failed" doc:"Only deliveries that failed"`
		}) (*struct{ Body AlertHistory }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			items, total, err := s.alerts.svc.Store.History(ctx, in.Limit, in.Offset, in.State, in.Failed)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body AlertHistory }{Body: AlertHistory{Items: items, Total: total}}, nil
		})
}
