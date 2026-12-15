// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"

	"wiekko.net/internal/live"
)

// Change signals (FR-178). Every audit entry raises one, because the trail
// already records each change of a product in the transaction that makes it.
// New notifications raise one for their recipient (FR-125).
// Subscribers of this process get it from the hub once that transaction has
// committed. On Postgres it also goes out as a NOTIFY, for the subscribers of
// other server instances on the same database.

// changesChannel is the Postgres notification channel.
const changesChannel = "wiekko_changes"

const (
	// listenPing is how long the listener waits in silence before it checks
	// that its connection is still alive.
	listenPing     = time.Minute
	listenRetryMin = time.Second
	listenRetryMax = 30 * time.Second
)

// signalChange raises e: at the commit if ctx carries a transaction, else now.
func (d *DB) signalChange(ctx context.Context, e live.Event) error {
	if d.hub == nil || (e.ProductID == "" && e.UserID == "") {
		return nil
	}
	tx := txFrom(ctx)
	if tx != nil {
		if _, ok := tx.changes[e]; ok {
			return nil
		}
		if tx.changes == nil {
			tx.changes = map[live.Event]struct{}{}
		}
		tx.changes[e] = struct{}{}
	}
	if d.dialect == Postgres {
		// Postgres delivers it when the transaction commits, and drops it
		// when that rolls back.
		payload := strings.Join([]string{d.instance, e.ProductID, e.UserID, e.EntityType}, " ")
		if _, err := d.ExecContext(ctx, `SELECT pg_notify(?, ?)`, changesChannel, payload); err != nil {
			return fmt.Errorf("signal change: %w", err)
		}
	}
	if tx == nil {
		d.hub.Publish(e)
	}
	return nil
}

// receive publishes a notification unless it is one of our own, which the hub
// has had since the commit.
func (d *DB) receive(payload string) {
	parts := strings.Split(payload, " ")
	if len(parts) != 4 || parts[0] == d.instance {
		return
	}
	d.hub.Publish(live.Event{ProductID: parts[1], UserID: parts[2], EntityType: parts[3]})
}

// newInstanceID identifies this process in the notifications it sends.
func newInstanceID() string { return uuid.New().String() }

// ListenForChanges receives the change signals of other server instances until
// ctx ends. It returns at once on SQLite, which has a single instance. It
// holds one connection of the pool and reconnects when that fails.
func (s *Store) ListenForChanges(ctx context.Context) {
	if s.db.dialect != Postgres {
		return
	}
	retry := listenRetryMin
	for {
		listening, err := s.db.listen(ctx)
		if ctx.Err() != nil {
			return
		}
		if listening {
			retry = listenRetryMin
		}
		slog.Warn("lost the change notifications of other server instances, reconnecting", "err", err, "retry_in", retry)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
		retry = min(2*retry, listenRetryMax)
	}
}

// listen receives notifications on one connection until that fails or ctx
// ends. listening reports whether it got as far as receiving.
func (d *DB) listen(ctx context.Context) (listening bool, err error) {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()

	var cause error
	err = conn.Raw(func(dc any) error {
		// ErrBadConn makes the pool discard the connection: one that listens
		// must not be handed to a query.
		pgConn := dc.(*stdlib.Conn).Conn()
		if _, cause = pgConn.Exec(ctx, "LISTEN "+changesChannel); cause != nil {
			return driver.ErrBadConn
		}
		listening = true
		// Whatever happened before LISTEN, or since the last connection
		// failed, was missed.
		d.hub.Resync()
		for {
			waitCtx, cancel := context.WithTimeout(ctx, listenPing)
			n, err := pgConn.WaitForNotification(waitCtx)
			timedOut := errors.Is(waitCtx.Err(), context.DeadlineExceeded)
			cancel()
			switch {
			case err == nil:
				d.receive(n.Payload)
			case ctx.Err() == nil && timedOut && !pgConn.IsClosed():
				pingCtx, cancel := context.WithTimeout(ctx, listenPing)
				cause = pgConn.Ping(pingCtx)
				cancel()
				if cause != nil {
					return driver.ErrBadConn
				}
			default:
				cause = err
				return driver.ErrBadConn
			}
		}
	})
	if cause != nil {
		err = cause
	}
	return listening, err
}
