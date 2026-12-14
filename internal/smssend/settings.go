package smssend

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/paulmataruso/easyims/internal/sms"
)

// SettingName is the app_settings row.
const SettingName = "sms.send"

// SendSettings are the limits and allowed senders of sending from EasyIMS.
type SendSettings struct {
	// AllowedSenders are the numbers or short codes a send may use besides
	// the SMSC's own address, which is always allowed.
	AllowedSenders []string `json:"allowed_senders" doc:"Numbers or short codes a send may show as the sender, besides the service centre address"`
	// DefaultSender is used when a send names none; blank is the service
	// centre address.
	DefaultSender string `json:"default_sender" doc:"Sender used when a send names none; blank: the service centre address"`
	// RatePerMinute limits how fast messages are handed to the SMSC.
	RatePerMinute int `json:"rate_per_minute" minimum:"1" maximum:"6000" doc:"Messages handed to the SMSC per minute (each part counts)"`
	// MaxRecipients limits one send.
	MaxRecipients int `json:"max_recipients" minimum:"1" maximum:"100000" doc:"Most recipients in one send"`
	// MaxParts limits the parts one message may take (1 to 10).
	MaxParts int `json:"max_parts" minimum:"1" maximum:"10" doc:"Most concatenated parts one text may take"`
	// AllowFlash allows flash messages (class 0, shown without storing).
	AllowFlash bool `json:"allow_flash" doc:"Allow flash messages (shown on the screen, not stored by the phone)"`
	// FollowMinutes is how long a send waits for delivery before it ends;
	// recipients still waiting stay tracked in the history.
	FollowMinutes int `json:"follow_minutes" minimum:"1" maximum:"240" doc:"How long a send job follows delivery before it finishes (the history keeps following)"`
	// TextDays is how long a finished send keeps its text (0 keeps it).
	TextDays int `json:"text_days" minimum:"0" maximum:"3650" doc:"Days a finished send keeps its text; 0 keeps it"`
	// HistoryDays is how long finished sends stay in the history (0 keeps them).
	HistoryDays int `json:"history_days" minimum:"0" maximum:"3650" doc:"Days finished sends stay in the history; 0 keeps them"`
}

// DefaultSettings are used until the operator saves others.
func DefaultSettings() SendSettings {
	return SendSettings{AllowedSenders: []string{}, RatePerMinute: 60, MaxRecipients: 1000, MaxParts: 10,
		AllowFlash: false, FollowMinutes: 10, TextDays: 30, HistoryDays: 90}
}

// Normalize fills blanks and cleans the senders. It returns problems.
func (s *SendSettings) Normalize() []string {
	var out []string
	d := DefaultSettings()
	if s.RatePerMinute == 0 {
		s.RatePerMinute = d.RatePerMinute
	}
	if s.MaxRecipients == 0 {
		s.MaxRecipients = d.MaxRecipients
	}
	if s.MaxParts == 0 {
		s.MaxParts = d.MaxParts
	}
	if s.FollowMinutes == 0 {
		s.FollowMinutes = d.FollowMinutes
	}
	senders, bad, _ := NormaliseList(s.AllowedSenders)
	for _, b := range bad {
		out = append(out, fmt.Sprintf("allowed sender %q is not a number or short code", b))
	}
	s.AllowedSenders = senders
	if s.DefaultSender != "" {
		n, err := NormaliseNumber(s.DefaultSender)
		if err != nil {
			out = append(out, "default sender: "+err.Error())
		} else {
			s.DefaultSender = n
		}
	}
	for _, c := range []struct {
		name     string
		v, lo, h int
	}{{"rate per minute", s.RatePerMinute, 1, 6000}, {"most recipients", s.MaxRecipients, 1, 100000},
		{"most parts", s.MaxParts, 1, sms.MaxParts}, {"follow minutes", s.FollowMinutes, 1, 240},
		{"text days", s.TextDays, 0, 3650}, {"history days", s.HistoryDays, 0, 3650}} {
		if c.v < c.lo || c.v > c.h {
			out = append(out, fmt.Sprintf("%s must be %d to %d", c.name, c.lo, c.h))
		}
	}
	return out
}

// SenderAllowed says whether n may be shown as the sender, given the
// service centre address.
func (s SendSettings) SenderAllowed(n, sc string) bool {
	if digitsOf(n) == digitsOf(sc) && sc != "" {
		return true
	}
	for _, a := range s.AllowedSenders {
		if digitsOf(a) == digitsOf(n) {
			return true
		}
	}
	return false
}

// LoadSettings reads the settings (the defaults when never saved).
func LoadSettings(ctx context.Context, db *sql.DB) (SendSettings, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, SettingName).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultSettings(), nil
	}
	if err != nil {
		return SendSettings{}, err
	}
	s := DefaultSettings()
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return SendSettings{}, err
	}
	s.Normalize()
	return s, nil
}

// SaveSettings stores the settings.
func SaveSettings(ctx context.Context, db *sql.DB, s SendSettings) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, SettingName, string(b))
	return err
}
