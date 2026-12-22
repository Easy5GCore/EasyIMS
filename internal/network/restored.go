package network

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// restoredSetting holds a restored backup's network configuration when
// it differs from this host's. A full restore never applies network
// settings by itself (they could cut the host off): it keeps the host's
// own and leaves the backup's here, for the Network page to offer as a
// change, reviewed and confirmed like any other (see internal/backup).
const restoredSetting = "network.restored"

// RestoredModel is the network configuration of a restored backup.
type RestoredModel struct {
	Model    Model     `json:"model"`
	Hostname string    `json:"hostname" doc:"The host the backup was made on"`
	Created  time.Time `json:"created" doc:"When the backup was made"`
}

// Restored returns the restored backup's network configuration waiting
// on the Network page, or nil.
func (s *Service) Restored(ctx context.Context) (*RestoredModel, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, restoredSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r RestoredModel
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return nil, err
	}
	r.Model.Normalize()
	// A backup made on the peer node carries the peer's addresses.
	h, err := s.ha()
	if err != nil {
		return nil, err
	}
	if h != nil {
		r.Model = h.identity(r.Model)
	}
	return &r, nil
}

// DismissRestored forgets the restored backup's network configuration.
func (s *Service) DismissRestored(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM app_settings WHERE name = ?`, restoredSetting)
	return err
}

// restoredFor is the waiting restored configuration unless the host's
// model m already matches it (it was applied): then it is forgotten.
func (s *Service) restoredFor(ctx context.Context, m Model) *RestoredModel {
	r, err := s.Restored(ctx)
	if err != nil || r == nil {
		return nil
	}
	a, _ := json.Marshal(r.Model)
	b, _ := json.Marshal(m)
	if string(a) == string(b) {
		_ = s.DismissRestored(ctx)
		return nil
	}
	return r
}
