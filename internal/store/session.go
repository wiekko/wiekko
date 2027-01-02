// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"wiekko.net/internal/model"
)

// SessionStore defines data access operations for sessions.
//
// Callers always pass the session token as the browser holds it. The table
// only ever sees its SHA-256 (like access tokens, invitations and login
// challenges), so a copy of the database — a backup, a dump — does not contain
// anything that could be used as a session cookie.
type SessionStore interface {
	Create(ctx context.Context, session *model.Session) error
	GetByID(ctx context.Context, id string) (*model.Session, error)
	Delete(ctx context.Context, id string) error
	DeleteByUserID(ctx context.Context, userID string) error
	// DeleteByUserIDExcept deletes the user's sessions except keepID.
	DeleteByUserIDExcept(ctx context.Context, userID, keepID string) error
	DeleteExpired(ctx context.Context) error
	// SetConfirmed records that the user of a live session confirmed who they
	// are; key is the stored session key (SessionKey). It reports whether there
	// was such a session.
	SetConfirmed(ctx context.Context, key, userID, at string) (bool, error)
	// IsLive reports whether key is an unexpired session of the user.
	IsLive(ctx context.Context, key, userID string) (bool, error)
}

type sessionStore struct {
	db *DB
}

// sessionKey is what the sessions table stores in place of a session token.
// Tokens are 256 random bits, so a plain hash is enough: there is nothing to
// guess.
func sessionKey(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// SessionKey returns what identifies a session in the database, for records
// that refer to it.
func SessionKey(token string) string { return sessionKey(token) }

func (s *sessionStore) Create(ctx context.Context, session *model.Session) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id, user_id, csrf_token, created_at, expires_at, ip_address, user_agent, via_provider, confirmed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionKey(session.ID), session.UserID, session.CSRFToken, session.CreatedAt, session.ExpiresAt,
		session.IPAddress, session.UserAgent, session.ViaProvider, nullableText(session.ConfirmedAt),
	)
	return err
}

func (s *sessionStore) GetByID(ctx context.Context, id string) (*model.Session, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT user_id, csrf_token, created_at, expires_at, ip_address, user_agent, via_provider, confirmed_at FROM sessions WHERE id = ?`,
		sessionKey(id))

	sess := model.Session{ID: id}
	var confirmedAt sql.NullString
	err := row.Scan(&sess.UserID, &sess.CSRFToken, &sess.CreatedAt, &sess.ExpiresAt,
		&sess.IPAddress, &sess.UserAgent, &sess.ViaProvider, &confirmedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("session not found: %w", err)
	}
	if err != nil {
		return nil, err
	}
	sess.ConfirmedAt = confirmedAt.String
	return &sess, nil
}

func (s *sessionStore) SetConfirmed(ctx context.Context, key, userID, at string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET confirmed_at = ? WHERE id = ? AND user_id = ? AND expires_at > ?`, at, key, userID, Now())
	if err != nil {
		return false, fmt.Errorf("session confirm: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("session confirm: %w", err)
	}
	return n == 1, nil
}

func (s *sessionStore) IsLive(ctx context.Context, key, userID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sessions WHERE id = ? AND user_id = ? AND expires_at > ?`, key, userID, Now()).Scan(&n)
	return n > 0, err
}

func (s *sessionStore) Delete(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sessionKey(id))
	return err
}

func (s *sessionStore) DeleteByUserID(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

func (s *sessionStore) DeleteByUserIDExcept(ctx context.Context, userID, keepID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id <> ?`,
		userID, sessionKey(keepID))
	return err
}

func (s *sessionStore) DeleteExpired(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, Now())
	return err
}
