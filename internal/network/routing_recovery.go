package network

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// RoutingOffResult is what `easyimsctl routing disable` changed in the
// saved model.
type RoutingOffResult struct {
	Before, After *Model
	// Pools are UE pools whose learned route became a static route.
	Pools []string
}

// TurnRoutingOffInModel is the database half of `easyimsctl routing
// disable` (the agent half stops FRR and removes its firewall rules): the
// saved model gets routing off, and UE pools that were learned keep their
// packet core gateway as a static route, so the next network change
// doesn't bring FRR back. The stored keys and passwords are kept. Nothing
// changes when routing was already off.
func TurnRoutingOffInModel(ctx context.Context, d *sql.DB) (*RoutingOffResult, error) {
	var raw string
	err := d.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, modelSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return &RoutingOffResult{}, nil
	}
	if err != nil {
		return nil, err
	}
	var before Model
	if err := json.Unmarshal([]byte(raw), &before); err != nil {
		return nil, err
	}
	before.Normalize()
	if before.Routing == nil {
		return &RoutingOffResult{Before: &before, After: &before}, nil
	}
	after := before
	after.Routing = nil
	after.Routes = append([]Route(nil), before.Routes...)
	out := &RoutingOffResult{Before: &before, After: &after}
	for i, r := range after.Routes {
		if r.Source == SourceLearned || r.Source == SourceLearnedFallback {
			after.Routes[i].Source = ""
			out.Pools = append(out.Pools, r.Destination)
		}
	}
	after.Normalize()
	b, _ := json.Marshal(after)
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE app_settings SET value = ? WHERE name = ?`, string(b), modelSetting); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM app_settings WHERE name = ?`, routingConfSetting); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}
