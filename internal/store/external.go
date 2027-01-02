// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"wiekko.net/internal/crypto"
	"wiekko.net/internal/model"
)

// ExternalStore defines data access operations for sign-in through an external
// provider (FR-184): connected accounts, and trips to the provider under way.
type ExternalStore interface {
	// CreateIdentity connects a user. It fails if the person at the provider
	// is connected already, or the user is to somebody else there.
	CreateIdentity(ctx context.Context, id *model.ExternalIdentity) error
	// GetIdentity finds the connection of a person at the provider.
	GetIdentity(ctx context.Context, issuer, subject string) (*model.ExternalIdentity, error)
	// GetIdentityByUser finds a user's connection to the provider.
	GetIdentityByUser(ctx context.Context, userID, issuer string) (*model.ExternalIdentity, error)
	// ListUserIDs returns the users connected to the provider.
	ListUserIDs(ctx context.Context, issuer string) ([]string, error)
	DeleteIdentity(ctx context.Context, id string) error

	CreateFlow(ctx context.Context, f *model.ExternalFlow) error
	// GetFlow returns an unexpired flow.
	GetFlow(ctx context.Context, id string) (*model.ExternalFlow, error)
	// DeleteFlow removes a flow and reports whether it was there, so that of
	// two requests with the same one only the first gets true.
	DeleteFlow(ctx context.Context, id string) (bool, error)
	DeleteExpiredFlows(ctx context.Context) error
}

type externalStore struct {
	db   *DB
	keys *crypto.KeyRing
}

const externalIdentityTable = "external_identities"

// subjectKey is the value the lookup hash of an identity is made of. Neither
// part contains a line break.
func subjectKey(issuer, subject string) string { return issuer + "\n" + subject }

func (s *externalStore) CreateIdentity(ctx context.Context, id *model.ExternalIdentity) error {
	ct, keyID, err := s.keys.EncryptFor(id.Subject, personalDataContext(externalIdentityTable, id.ID, "subject"))
	if err != nil {
		return fmt.Errorf("external identity create: encrypt subject: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("external identity create: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO external_identities (id, user_id, issuer, created_at) VALUES (?, ?, ?, ?)`,
		id.ID, id.UserID, id.Issuer, id.CreatedAt); err != nil {
		return fmt.Errorf("external identity create: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO personal_data (id, owner_table, owner_id, field_name, ciphertext, key_id, blind_index)
		 VALUES (?, 'external_identities', ?, 'subject', ?, ?, ?)`,
		uuid.New().String(), id.ID, ct, keyID, s.keys.BlindIndex(subjectKey(id.Issuer, id.Subject))); err != nil {
		return fmt.Errorf("external identity create: insert subject pd: %w", err)
	}
	return tx.Commit()
}

const externalIdentitySelect = `SELECT e.id, e.user_id, e.issuer, e.created_at, pd.ciphertext, pd.key_id
	FROM external_identities e
	JOIN personal_data pd ON pd.owner_table = 'external_identities' AND pd.owner_id = e.id AND pd.field_name = 'subject'`

func (s *externalStore) GetIdentity(ctx context.Context, issuer, subject string) (*model.ExternalIdentity, error) {
	// Hashes made with older keys count as well: after a key rotation, people
	// without a password could otherwise not sign in any more.
	hashes := s.keys.BlindIndexes(subjectKey(issuer, subject))
	args := []any{issuer}
	for _, h := range hashes {
		args = append(args, h)
	}
	return s.getIdentity(ctx, `e.issuer = ? AND pd.blind_index IN (?`+strings.Repeat(", ?", len(hashes)-1)+`)`, args...)
}

func (s *externalStore) GetIdentityByUser(ctx context.Context, userID, issuer string) (*model.ExternalIdentity, error) {
	return s.getIdentity(ctx, `e.user_id = ? AND e.issuer = ?`, userID, issuer)
}

func (s *externalStore) getIdentity(ctx context.Context, where string, args ...any) (*model.ExternalIdentity, error) {
	var id model.ExternalIdentity
	var ct, keyID string
	err := s.db.QueryRowContext(ctx, externalIdentitySelect+` WHERE `+where, args...).
		Scan(&id.ID, &id.UserID, &id.Issuer, &id.CreatedAt, &ct, &keyID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("external identity not found: %w", err)
	}
	if err != nil {
		return nil, err
	}
	id.Subject, err = s.keys.DecryptFor(ct, keyID, personalDataContext(externalIdentityTable, id.ID, "subject"))
	if err != nil {
		return nil, fmt.Errorf("decrypt subject: %w", err)
	}
	return &id, nil
}

func (s *externalStore) ListUserIDs(ctx context.Context, issuer string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id FROM external_identities WHERE issuer = ?`, issuer)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *externalStore) DeleteIdentity(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("external identity delete: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM personal_data WHERE owner_table = 'external_identities' AND owner_id = ?`, id); err != nil {
		return fmt.Errorf("external identity delete: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM external_identities WHERE id = ?`, id); err != nil {
		return fmt.Errorf("external identity delete: %w", err)
	}
	return tx.Commit()
}

func (s *externalStore) CreateFlow(ctx context.Context, f *model.ExternalFlow) error {
	var ct, keyID string
	if f.Payload != "" {
		var err error
		if ct, keyID, err = s.keys.EncryptFor(f.Payload, personalDataContext("external_flows", f.ID, "payload")); err != nil {
			return fmt.Errorf("external flow create: encrypt: %w", err)
		}
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO external_flows (id, purpose, user_id, session_id, invitation_hash, return_to, payload, payload_key_id, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.Purpose, nullableText(f.UserID), nullableText(f.SessionKey), f.InvitationHash, f.ReturnTo,
		ct, keyID, f.CreatedAt, f.ExpiresAt)
	if err != nil {
		return fmt.Errorf("external flow create: %w", err)
	}
	return nil
}

func (s *externalStore) GetFlow(ctx context.Context, id string) (*model.ExternalFlow, error) {
	f := model.ExternalFlow{ID: id}
	var userID, sessionKey sql.NullString
	var ct, keyID string
	err := s.db.QueryRowContext(ctx,
		`SELECT purpose, user_id, session_id, invitation_hash, return_to, payload, payload_key_id, created_at, expires_at
		 FROM external_flows WHERE id = ? AND expires_at > ?`, id, Now()).
		Scan(&f.Purpose, &userID, &sessionKey, &f.InvitationHash, &f.ReturnTo, &ct, &keyID, &f.CreatedAt, &f.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("external flow not found: %w", err)
	}
	if err != nil {
		return nil, err
	}
	f.UserID, f.SessionKey = userID.String, sessionKey.String
	if ct != "" {
		if f.Payload, err = s.keys.DecryptFor(ct, keyID, personalDataContext("external_flows", id, "payload")); err != nil {
			return nil, fmt.Errorf("decrypt external flow: %w", err)
		}
	}
	return &f, nil
}

func (s *externalStore) DeleteFlow(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM external_flows WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("external flow delete: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("external flow delete: %w", err)
	}
	return n == 1, nil
}

func (s *externalStore) DeleteExpiredFlows(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM external_flows WHERE expires_at < ?`, Now())
	return err
}
