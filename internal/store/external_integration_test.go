// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"wiekko.net/internal/crypto"
	"wiekko.net/internal/model"
)

// TestExternalIdentityStore: a person is found by issuer and subject, also
// after a key rotation; the database holds neither in the clear (SC-45), and
// nothing is left when the connection or the account goes.
func TestExternalIdentityStore(t *testing.T) {
	forEachDB(t, func(t *testing.T, db *DB) {
		ctx := context.Background()
		key := func(id, fill string) string {
			return `{"id":"` + id + `","key":"` + base64.StdEncoding.EncodeToString([]byte(strings.Repeat(fill, 32))) + `"}`
		}
		ring := func(keys ...string) *crypto.KeyRing {
			t.Helper()
			k, err := crypto.NewKeyRing("[" + strings.Join(keys, ",") + "]")
			if err != nil {
				t.Fatal(err)
			}
			return k
		}
		before := ring(key("old", "a"))
		users := &userStore{db: db, keys: before}
		s := &externalStore{db: db, keys: before}
		ada, bob := makeUser(t, users, "ada", false), makeUser(t, users, "bob", false)

		const issuer = "https://id.example.com"
		add := func(s *externalStore, userID, issuer, subject string) error {
			return s.CreateIdentity(ctx, &model.ExternalIdentity{ID: uuid.NewString(), UserID: userID, Issuer: issuer, Subject: subject, CreatedAt: ts(0)})
		}
		if err := add(s, ada.ID, issuer, "subject-ada"); err != nil {
			t.Fatal(err)
		}
		if err := add(s, bob.ID, issuer, "subject-ada"); err == nil {
			t.Error("one person connected to two users")
		}
		if err := add(s, ada.ID, issuer, "subject-other"); err == nil {
			t.Error("one user connected to two people")
		}
		if _, err := s.GetIdentity(ctx, "https://other.example.com", "subject-ada"); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("same subject at another provider: %v", err)
		}

		rotated := &externalStore{db: db, keys: ring(key("new", "b"), key("old", "a"))}
		got, err := rotated.GetIdentity(ctx, issuer, "subject-ada")
		if err != nil || got.UserID != ada.ID || got.Subject != "subject-ada" {
			t.Fatalf("after a key rotation: %+v, %v", got, err)
		}

		count := func(where string, args ...any) (n int) {
			t.Helper()
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM personal_data WHERE owner_table = 'external_identities' AND `+where, args...).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		if count("1 = 1") != 1 || count("ciphertext LIKE '%subject-ada%' OR blind_index LIKE '%subject-ada%'") != 0 {
			t.Error("the subject is not stored encrypted, once")
		}
		if err := s.DeleteIdentity(ctx, got.ID); err != nil || count("1 = 1") != 0 {
			t.Errorf("disconnect leaves personal data behind (err %v)", err)
		}
		if err := add(s, bob.ID, issuer, "subject-ada"); err != nil {
			t.Errorf("connect again: %v", err)
		}
		if err := users.Delete(ctx, bob.ID); err != nil || count("1 = 1") != 0 {
			t.Errorf("deleting the account leaves personal data behind (err %v)", err)
		}
	})
}

func TestExternalFlowStore(t *testing.T) {
	forEachDB(t, func(t *testing.T, db *DB) {
		ctx := context.Background()
		keys := crypto.TestKeyRing()
		ada := makeUser(t, &userStore{db: db, keys: keys}, "ada", false)
		sessions, s := &sessionStore{db: db}, &externalStore{db: db, keys: keys}
		if err := sessions.Create(ctx, &model.Session{ID: "session-1", UserID: ada.ID, CSRFToken: "c", CreatedAt: ts(0), ExpiresAt: ts(time.Hour), ViaProvider: true}); err != nil {
			t.Fatal(err)
		}
		for _, f := range []*model.ExternalFlow{
			{ID: "bound", Purpose: model.ExternalFlowConfirm, UserID: ada.ID, SessionKey: SessionKey("session-1"), ReturnTo: "/user/tokens", CreatedAt: ts(0), ExpiresAt: ts(time.Minute)},
			{ID: "register", Purpose: model.ExternalFlowRegister, InvitationHash: "h", Payload: "ada@example.com", CreatedAt: ts(0), ExpiresAt: ts(time.Minute)},
			{ID: "expired", Purpose: model.ExternalFlowLogin, CreatedAt: ts(-time.Hour), ExpiresAt: ts(-time.Minute)},
		} {
			if err := s.CreateFlow(ctx, f); err != nil {
				t.Fatal(err)
			}
			got, err := s.GetFlow(ctx, f.ID)
			if f.ID == "expired" {
				if !errors.Is(err, sql.ErrNoRows) {
					t.Errorf("expired flow: %v", err)
				}
			} else if err != nil || *got != *f {
				t.Errorf("flow = %+v, %v; want %+v", got, err, f)
			}
		}
		var payload string
		if err := db.QueryRowContext(ctx, `SELECT payload FROM external_flows WHERE id = 'register'`).Scan(&payload); err != nil || payload == "" || strings.Contains(payload, "ada@") {
			t.Errorf("payload not encrypted: %q, %v", payload, err)
		}
		if err := s.DeleteExpiredFlows(ctx); err != nil {
			t.Fatal(err)
		}
		if ok, _ := s.DeleteFlow(ctx, "expired"); ok {
			t.Error("expired flow survived the cleanup")
		}
		first, err := s.DeleteFlow(ctx, "register")
		again, err2 := s.DeleteFlow(ctx, "register")
		if !first || again || err != nil || err2 != nil {
			t.Errorf("delete twice = %v, %v (%v, %v); want true, false", first, again, err, err2)
		}

		at := ts(0)
		if ok, err := sessions.SetConfirmed(ctx, SessionKey("session-1"), ada.ID, at); !ok || err != nil {
			t.Errorf("confirm: %v, %v", ok, err)
		}
		if ok, _ := sessions.SetConfirmed(ctx, SessionKey("session-1"), uuid.NewString(), at); ok {
			t.Error("confirmed somebody else's session")
		}
		if got, err := sessions.GetByID(ctx, "session-1"); err != nil || got.ConfirmedAt != at || !got.ViaProvider {
			t.Errorf("session = %+v, %v", got, err)
		}
		// Signing out ends the trips that began in the session.
		if err := sessions.Delete(ctx, "session-1"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.GetFlow(ctx, "bound"); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("trip outlives its session: %v", err)
		}
	})
}
