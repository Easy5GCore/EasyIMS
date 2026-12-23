package easydns

import (
	"context"
	"database/sql"
	"errors"
)

// SQLKV keeps the state in the settings table.
type SQLKV struct{ DB *sql.DB }

// Get reads a setting.
func (k SQLKV) Get(ctx context.Context, name string) (string, bool, error) {
	var v string
	err := k.DB.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, name).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

// Put writes a setting; the value is JSON.
func (k SQLKV) Put(ctx context.Context, name, v string) error {
	_, err := k.DB.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, name, v)
	return err
}
