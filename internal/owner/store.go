package owner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
)

// The rows of owner_code and owner (one each, id 1; migration 00110).

const codeIdentity = "owner_code"

func (s *Service) loadOffer(ctx context.Context, q queryer) (*ownerclaim.Offer, string, error) {
	var (
		o        ownerclaim.Offer
		sealed   []byte
		state    string
		createBy string
	)
	err := q.QueryRowContext(ctx, `SELECT code_id, secret, address, fingerprint, created_at, expires_at, created_by, state FROM owner_code WHERE id = 1`).
		Scan(&o.ID, &sealed, &o.Address, &o.Fingerprint, &o.Created, &o.Expires, &createBy, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if err := json.Unmarshal([]byte(state), &o); err != nil {
		return nil, "", err
	}
	secret, err := s.o.Box.Open(codeIdentity+":"+o.ID, sealed)
	if err != nil {
		return nil, "", err
	}
	if o.Preseed != nil {
		// A preseed offer keeps its verifier where a code keeps its secret.
		o.Verifier = secret
	} else {
		o.Secret = secret
	}
	ownerclaim.EasyIMS.Bind(&o)
	return &o, createBy, nil
}

func (s *Service) saveOfferState(ctx context.Context, q queryer, o *ownerclaim.Offer) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE owner_code SET state = ? WHERE id = 1 AND code_id = ?`, string(b), o.ID)
	return err
}

func (s *Service) putOffer(ctx context.Context, o *ownerclaim.Offer, createdBy string) error {
	secret := o.Secret
	if o.Preseeded() {
		secret = o.Verifier
	}
	sealed, err := s.o.Box.Seal(codeIdentity+":"+o.ID, secret)
	if err != nil {
		return err
	}
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = s.o.DB.ExecContext(ctx, `REPLACE INTO owner_code (id, code_id, secret, address, fingerprint, created_at, expires_at, created_by, state)
		VALUES (1,?,?,?,?,?,?,?,?)`, o.ID, sealed, o.Address, o.Fingerprint, o.Created, o.Expires, createdBy, string(b))
	return err
}

func (s *Service) deleteOffer(ctx context.Context, q queryer) (bool, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM owner_code WHERE id = 1`)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (s *Service) loadRecord(ctx context.Context, q queryer) (*Record, error) {
	var (
		r            Record
		nodes, calls string
	)
	err := q.QueryRowContext(ctx, `SELECT o.instance_id, o.name, o.product, o.version, o.url, o.management, o.transit, o.address, o.nodes, o.caller_addresses, o.account_id, u.username,
		       o.token_prefix, o.claimed_at, o.claimed_from, o.updated_at
		  FROM owner o JOIN users u ON u.id = o.account_id WHERE o.id = 1`).
		Scan(&r.InstanceID, &r.Name, &r.Product, &r.Version, &r.URL, &r.Management, &r.Transit, &r.Address, &nodes, &calls, &r.AccountID, &r.Account, &r.TokenPrefix, &r.ClaimedAt, &r.ClaimedFrom, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(nodes), &r.Nodes); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(calls), &r.CallerAddresses); err != nil {
		return nil, err
	}
	if r.Nodes == nil {
		r.Nodes = []ManagerNode{}
	}
	if r.CallerAddresses == nil {
		r.CallerAddresses = []string{}
	}
	return &r, nil
}

func (s *Service) insertRecord(ctx context.Context, r *Record) error {
	nodes, _ := json.Marshal(r.Nodes)
	calls, _ := json.Marshal(r.CallerAddresses)
	_, err := s.o.DB.ExecContext(ctx, `INSERT INTO owner (id, instance_id, name, product, version, url, nodes, caller_addresses, account_id, token_prefix,
		claimed_at, claimed_from, updated_at) VALUES (1,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.InstanceID, r.Name, r.Product, r.Version, r.URL, string(nodes), string(calls), r.AccountID, r.TokenPrefix, r.ClaimedAt, r.ClaimedFrom, r.UpdatedAt)
	return err
}

func (s *Service) updateRecord(ctx context.Context, r *Record) error {
	nodes, _ := json.Marshal(r.Nodes)
	calls, _ := json.Marshal(r.CallerAddresses)
	_, err := s.o.DB.ExecContext(ctx, `UPDATE owner SET name = ?, product = ?, version = ?, url = ?, management = ?, transit = ?, address = ?, nodes = ?, caller_addresses = ?, token_prefix = ?,
		updated_at = ? WHERE id = 1`, r.Name, r.Product, r.Version, r.URL, r.Management, r.Transit, r.Address, string(nodes), string(calls), r.TokenPrefix, r.UpdatedAt)
	return err
}

func (s *Service) deleteRecord(ctx context.Context) error {
	_, err := s.o.DB.ExecContext(ctx, `DELETE FROM owner WHERE id = 1`)
	return err
}

func (s *Service) now() time.Time {
	if s.o.Now != nil {
		return s.o.Now().UTC()
	}
	return time.Now().UTC()
}
