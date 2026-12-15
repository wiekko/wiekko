// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/live"
	"wiekko.net/internal/model"
)

func auditEntry(productID, entityType string) *model.AuditEntry {
	return &model.AuditEntry{
		ID: uuid.New().String(), ProductID: productID, EntityType: entityType, EntityID: uuid.New().String(),
		UserID: uuid.New().String(), Action: "create", CreatedAt: Now(),
	}
}

func waitSignal(t *testing.T, s *live.Subscription) live.Signal {
	t.Helper()
	select {
	case <-s.Ready():
		return s.Take()
	case <-time.After(10 * time.Second):
		t.Fatal("no signal")
		return live.Signal{}
	}
}

func requireSilence(t *testing.T, s *live.Subscription, why string) {
	t.Helper()
	select {
	case <-s.Ready():
		t.Fatalf("%s: unexpected signal %+v", why, s.Take())
	case <-time.After(50 * time.Millisecond):
	}
}

// A change is signalled once it is committed, and only then (FR-178).
func TestAuditSignalsOnCommit(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		st := New(db, Dialect(driver), nil)
		ctx := context.Background()
		pid := uuid.New().String()
		sub := st.Changes.Subscribe("", pid)
		defer sub.Close()

		if err := st.Tx.InTx(ctx, func(ctx context.Context) error {
			if err := st.Tx.InTx(ctx, func(ctx context.Context) error {
				return st.Audit.Create(ctx, auditEntry(pid, "task"))
			}); err != nil {
				return err
			}
			requireSilence(t, sub, "before the outer commit")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if sig := waitSignal(t, sub); !slices.Equal(sig.Types, []string{"task"}) {
			t.Errorf("signal = %+v", sig)
		}

		boom := errors.New("boom")
		if err := st.Tx.InTx(ctx, func(ctx context.Context) error {
			if err := st.Audit.Create(ctx, auditEntry(pid, "task")); err != nil {
				return err
			}
			return boom
		}); !errors.Is(err, boom) {
			t.Fatal(err)
		}
		requireSilence(t, sub, "after a rollback")

		if err := st.Audit.Create(ctx, auditEntry(pid, "defect")); err != nil {
			t.Fatal(err)
		}
		if sig := waitSignal(t, sub); !slices.Equal(sig.Types, []string{"defect"}) {
			t.Errorf("signal without a transaction = %+v", sig)
		}
	})
}

// On Postgres, changes reach the subscribers of another server instance, also
// after its connection was lost. On SQLite, listening returns at once.
func TestListenForChangesOfOtherInstances(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		st, peer := New(db, Dialect(driver), nil), New(db, Dialect(driver), nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		pid := uuid.New().String()
		sub := peer.Changes.Subscribe("", pid)
		defer sub.Close()

		done := make(chan struct{})
		go func() {
			defer close(done)
			peer.ListenForChanges(ctx)
		}()
		stopped := func() {
			t.Helper()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("ListenForChanges did not return")
			}
		}
		if driver == dbtest.SQLite {
			stopped()
			return
		}

		change := func() {
			t.Helper()
			if err := st.Tx.InTx(ctx, func(ctx context.Context) error {
				return st.Audit.Create(ctx, auditEntry(pid, "requirement"))
			}); err != nil {
				t.Fatal(err)
			}
			if sig := waitSignal(t, sub); !slices.Equal(sig.Types, []string{"requirement"}) {
				t.Errorf("signal = %+v", sig)
			}
		}

		if !waitSignal(t, sub).Resync {
			t.Error("no resync when the listener connected")
		}
		change()

		// Its own change comes from the commit; the notification is ignored.
		if err := peer.Audit.Create(ctx, auditEntry(pid, "task")); err != nil {
			t.Fatal(err)
		}
		waitSignal(t, sub)
		requireSilence(t, sub, "own notification")

		if _, err := db.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity
			WHERE datname = current_database() AND query LIKE 'LISTEN%' AND pid <> pg_backend_pid()`); err != nil {
			t.Fatal(err)
		}
		if !waitSignal(t, sub).Resync {
			t.Error("no resync after reconnecting")
		}
		change()

		cancel()
		stopped()
	})
}
