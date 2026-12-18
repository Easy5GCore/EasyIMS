package devices

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/ims"
)

// Device is the last device seen behind one subscriber identity.
type Device struct {
	// Identity is the IMPU's user part: an IMSI, or an MSISDN without "+".
	Identity  string    `json:"identity" doc:"The identity it registered as: an IMSI or an MSISDN without +"`
	UserAgent string    `json:"user_agent" doc:"The User-Agent of its last REGISTER, as sent"`
	IMEITAC   string    `json:"imei_tac,omitempty" required:"false" doc:"The IMEI's TAC (first 8 digits) from the REGISTER's +sip.instance; empty when the phone sent none"`
	Info                // vendor, model, OS and the one-line label
	FirstSeen time.Time `json:"first_seen" doc:"When this device was first seen for the identity"`
	LastSeen  time.Time `json:"last_seen" doc:"When it was last seen registering"`
	// Registered is true while the identity has a registration on the P-CSCF.
	Registered bool `json:"registered" doc:"True while the identity is registered now"`
}

// Service keeps the last device of each identity.
type Service struct {
	db  *sql.DB
	log *slog.Logger
	// Read gives the P-CSCF's view of the registered UEs.
	Read     func(ctx context.Context) (*ims.AccessState, error)
	Interval time.Duration
}

// New makes the service; set Read before Run.
func New(db *sql.DB, log *slog.Logger) *Service {
	return &Service{db: db, log: log, Interval: time.Minute}
}

// identities of a UE: the user part of its IMPU.
func identity(u ims.UEAccess) string { return ims.IMPUUser(u.IMPU) }

// Observe stores the User-Agent of every registered UE that sent one.
func (s *Service) Observe(ctx context.Context, st *ims.AccessState, now time.Time) error {
	if st == nil || !st.Available {
		return nil
	}
	for _, u := range st.UEs {
		id, ua := identity(u), strings.TrimSpace(u.UserAgent)
		if id == "" || ua == "" || len(id) > 64 {
			continue
		}
		if len(ua) > 512 {
			ua = ua[:512]
		}
		// first_seen restarts when the device (User-Agent) changes.
		if _, err := s.db.ExecContext(ctx, `INSERT INTO ue_devices (identity, user_agent, impu, tac, first_seen, last_seen) VALUES (?,?,?,?,?,?)
ON DUPLICATE KEY UPDATE first_seen = IF(user_agent = VALUES(user_agent), first_seen, VALUES(first_seen)),
 tac = IF(VALUES(tac) <> '', VALUES(tac), IF(user_agent = VALUES(user_agent), tac, '')),
 user_agent = VALUES(user_agent), impu = VALUES(impu), last_seen = VALUES(last_seen)`,
			id, ua, clip(u.IMPU, 255), u.IMEITAC, now.UTC(), now.UTC()); err != nil {
			return err
		}
	}
	return nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// List is the last device of every identity seen, newest first. live is the
// P-CSCF's current state, used to say who is registered now (nil: unknown,
// all false).
func (s *Service) List(ctx context.Context, live *ims.AccessState) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT identity, user_agent, tac, first_seen, last_seen FROM ue_devices ORDER BY last_seen DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reg := map[string]bool{}
	if live != nil {
		for _, u := range live.UEs {
			reg[identity(u)] = true
		}
	}
	out := []Device{}
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.Identity, &d.UserAgent, &d.IMEITAC, &d.FirstSeen, &d.LastSeen); err != nil {
			return nil, err
		}
		d.Info = Parse(d.UserAgent)
		d.Registered = reg[d.Identity]
		out = append(out, d)
	}
	return out, rows.Err()
}

// Run reads the P-CSCF every Interval and stores the devices seen.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	for {
		if s.Read != nil {
			if st, err := s.Read(ctx); err != nil {
				s.log.Debug("devices: P-CSCF not read", "err", err)
			} else if err := s.Observe(ctx, st, time.Now()); err != nil {
				s.log.Warn("devices: not stored", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
