package coreimport

import (
	"context"
	"database/sql"
)

// DBSync keeps the imported subscribers' digests in core_subscriber_sync.
type DBSync struct{ DB *sql.DB }

// Digests returns imsi -> digest for the link.
func (d DBSync) Digests(ctx context.Context, linkID string) (map[string]string, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT imsi, digest FROM core_subscriber_sync WHERE link_id = ?`, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var i, g string
		if err := rows.Scan(&i, &g); err != nil {
			return nil, err
		}
		out[i] = g
	}
	return out, rows.Err()
}

// Put records the digest of a subscriber written from the core.
func (d DBSync) Put(ctx context.Context, linkID, imsi, digest, action string) error {
	_, err := d.DB.ExecContext(ctx, `INSERT INTO core_subscriber_sync (imsi, link_id, digest, action) VALUES (?,?,?,?)
		ON DUPLICATE KEY UPDATE link_id = VALUES(link_id), digest = VALUES(digest), action = VALUES(action), imported_at = CURRENT_TIMESTAMP(3)`,
		imsi, linkID, digest, action)
	return err
}
