// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"wiekko.net/internal/live"
	"wiekko.net/internal/model"
)

// NotificationItemsShown is how many item IDs a listed notification carries.
const NotificationItemsShown = 3

// NotificationStore defines data access operations for notifications (FR-125).
type NotificationStore interface {
	// Recipients returns the users an item concerns: its assignees, whoever
	// created it and everyone who commented on it. Left out are actorID and
	// users who are not active or cannot see the product.
	Recipients(ctx context.Context, productID, entityType, entityID, actorID string) ([]string, error)
	// Create stores a notification about the first of n.ItemIDs.
	Create(ctx context.Context, n *model.Notification) error
	// AddItem adds an item to a notification. It reports false if the
	// notification no longer exists.
	AddItem(ctx context.Context, id, entityID string, position int) (bool, error)
	// Announce signals the users' open pages that their notifications changed,
	// once the transaction has committed.
	Announce(ctx context.Context, userIDs ...string) error

	// List returns the notifications matching f, newest first.
	List(ctx context.Context, f NotificationFilter, p ListParams) ([]*model.Notification, error)
	Count(ctx context.Context, f NotificationFilter) (int, error)
	// ItemIDs returns all items of a notification.
	ItemIDs(ctx context.Context, id string) ([]string, error)
	// MarkRead marks the unread notifications matching f as read and returns
	// how many there were.
	MarkRead(ctx context.Context, f NotificationFilter) (int64, error)

	// MutedKinds returns the kinds the user has switched off (FR-126).
	MutedKinds(ctx context.Context, userID string) ([]string, error)
	// SetMuted switches a kind off or back on for the user.
	SetMuted(ctx context.Context, userID, kind string, muted bool) error

	// DeleteByItem removes an item from all notifications, and deletes those
	// that were about nothing else.
	DeleteByItem(ctx context.Context, entityID string) error
	// DeleteOlderThan deletes the notifications created before t.
	DeleteOlderThan(ctx context.Context, t time.Time) (int64, error)
}

// NotificationFilter selects notifications of one user. The zero value of
// every other field does not restrict.
type NotificationFilter struct {
	UserID string
	ID     string
	Unread bool
	// After selects those newer than the notification with this ID, and none
	// if that no longer exists.
	After string

	// MembersOnly leaves out products the user is not a member of.
	MembersOnly bool
	// NoTwoFactor leaves out products that require two-factor authentication.
	NoTwoFactor bool
	// Products and EntityTypes restrict what a token may see; nil does not
	// restrict, an empty list matches nothing.
	Products    []string
	EntityTypes []string
}

func (f NotificationFilter) where() (string, []any) {
	conds := []string{"user_id = ?"}
	args := []any{f.UserID}
	add := func(cond string, a ...any) {
		conds = append(conds, cond)
		args = append(args, a...)
	}
	if f.ID != "" {
		add("id = ?", f.ID)
	}
	if f.Unread {
		add("read_at IS NULL")
	}
	if f.After != "" {
		add(`(created_at > (SELECT a.created_at FROM notifications a WHERE a.id = ?)
			OR (created_at = (SELECT a.created_at FROM notifications a WHERE a.id = ?) AND id > ?))`,
			f.After, f.After, f.After)
	}
	if f.MembersOnly {
		add("product_id IN (SELECT pr.product_id FROM product_roles pr WHERE pr.user_id = ?)", f.UserID)
	}
	if f.NoTwoFactor {
		add("product_id NOT IN (SELECT p.id FROM products p WHERE p.two_factor_required)")
	}
	in := func(column string, values []string) {
		if values == nil {
			return
		}
		if len(values) == 0 {
			add("1 = 0")
			return
		}
		list := make([]any, len(values))
		for i, v := range values {
			list[i] = v
		}
		add(column+" IN (?"+strings.Repeat(", ?", len(values)-1)+")", list...)
	}
	in("product_id", f.Products)
	in("entity_type", f.EntityTypes)
	return " WHERE " + strings.Join(conds, " AND "), args
}

type notificationStore struct {
	db *DB
}

// notificationTime renders t with a fixed number of digits, so that SQLite,
// which compares timestamps as text, orders them correctly.
func notificationTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000Z07:00")
}

func (s *notificationStore) Recipients(ctx context.Context, productID, entityType, entityID, actorID string) ([]string, error) {
	return s.ids(ctx,
		`SELECT u.id FROM users u
		 WHERE u.status = 'active' AND u.id <> ?
		   AND (u.is_admin OR EXISTS (SELECT 1 FROM product_roles pr WHERE pr.user_id = u.id AND pr.product_id = ?))
		   AND u.id IN (
		     SELECT ra.user_id FROM requirement_assignments ra WHERE ra.requirement_id = ?
		     UNION SELECT da.user_id FROM defect_assignments da WHERE da.defect_id = ?
		     UNION SELECT c.user_id FROM comments c WHERE c.owner_type = ? AND c.owner_id = ? AND c.user_id IS NOT NULL
		     UNION SELECT a.user_id FROM audit_trail a WHERE a.entity_type = ? AND a.entity_id = ? AND a.action = 'create')
		 ORDER BY u.id`,
		actorID, productID, entityID, entityID, entityType, entityID, entityType, entityID)
}

// ids runs a query for a single column of IDs or other text.
func (s *notificationStore) ids(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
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

func (s *notificationStore) Create(ctx context.Context, n *model.Notification) error {
	n.CreatedAt = notificationTime(time.Now())
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO notifications (id, user_id, product_id, actor_id, kind, entity_type, detail, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID, n.UserID, n.ProductID, nullableText(n.ActorID), n.Kind, n.EntityType, n.Detail, n.CreatedAt,
	); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO notification_items (notification_id, entity_id, position) VALUES (?, ?, 0)`,
		n.ID, n.ItemIDs[0])
	return err
}

func (s *notificationStore) AddItem(ctx context.Context, id, entityID string, position int) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications WHERE id = ?`, id).Scan(&n); err != nil || n == 0 {
		return false, err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO notification_items (notification_id, entity_id, position) VALUES (?, ?, ?)
		 ON CONFLICT (notification_id, entity_id) DO NOTHING`,
		id, entityID, position)
	return err == nil, err
}

func (s *notificationStore) Announce(ctx context.Context, userIDs ...string) error {
	for _, id := range userIDs {
		if err := s.db.signalChange(ctx, live.Event{UserID: id, EntityType: live.Notification}); err != nil {
			return err
		}
	}
	return nil
}

func (s *notificationStore) List(ctx context.Context, f NotificationFilter, p ListParams) ([]*model.Notification, error) {
	where, args := f.where()
	limit, largs := limitClause(p)
	out, err := s.list(ctx, where+` ORDER BY created_at DESC, id DESC`+limit, append(args, largs...))
	if err != nil {
		return nil, err
	}
	// Only now: SQLite has a single connection, which list's rows held.
	for _, n := range out {
		n.ItemIDs, err = s.ids(ctx,
			`SELECT entity_id FROM notification_items WHERE notification_id = ? ORDER BY position, entity_id LIMIT ?`,
			n.ID, NotificationItemsShown)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *notificationStore) list(ctx context.Context, tail string, args []any) ([]*model.Notification, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, product_id, actor_id, kind, entity_type, detail, created_at, read_at,
		        (SELECT COUNT(*) FROM notification_items i WHERE i.notification_id = notifications.id)
		 FROM notifications`+tail, args...)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*model.Notification
	for rows.Next() {
		var n model.Notification
		var actor, read sql.NullString
		if err := rows.Scan(&n.ID, &n.UserID, &n.ProductID, &actor, &n.Kind, &n.EntityType, &n.Detail,
			&n.CreatedAt, &read, &n.ItemCount); err != nil {
			return nil, err
		}
		n.ActorID, n.ReadAt = actor.String, read.String
		out = append(out, &n)
	}
	return out, rows.Err()
}

func (s *notificationStore) ItemIDs(ctx context.Context, id string) ([]string, error) {
	return s.ids(ctx,
		`SELECT entity_id FROM notification_items WHERE notification_id = ? ORDER BY position, entity_id`, id)
}

func (s *notificationStore) Count(ctx context.Context, f NotificationFilter) (int, error) {
	where, args := f.where()
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications`+where, args...).Scan(&n)
	return n, err
}

func (s *notificationStore) MarkRead(ctx context.Context, f NotificationFilter) (int64, error) {
	f.Unread = true
	where, args := f.where()
	res, err := s.db.ExecContext(ctx, `UPDATE notifications SET read_at = ?`+where,
		append([]any{notificationTime(time.Now())}, args...)...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *notificationStore) MutedKinds(ctx context.Context, userID string) ([]string, error) {
	return s.ids(ctx, `SELECT kind FROM notification_mutes WHERE user_id = ?`, userID)
}

func (s *notificationStore) SetMuted(ctx context.Context, userID, kind string, muted bool) error {
	query := `DELETE FROM notification_mutes WHERE user_id = ? AND kind = ?`
	if muted {
		query = `INSERT INTO notification_mutes (user_id, kind) VALUES (?, ?) ON CONFLICT (user_id, kind) DO NOTHING`
	}
	_, err := s.db.ExecContext(ctx, query, userID, kind)
	return err
}

func (s *notificationStore) DeleteByItem(ctx context.Context, entityID string) error {
	users, err := s.ids(ctx,
		`SELECT DISTINCT n.user_id FROM notifications n
		 JOIN notification_items i ON i.notification_id = n.id WHERE i.entity_id = ?`, entityID)
	if err != nil || len(users) == 0 {
		return err
	}
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM notifications
		 WHERE id IN (SELECT i.notification_id FROM notification_items i WHERE i.entity_id = ?)
		   AND NOT EXISTS (SELECT 1 FROM notification_items o WHERE o.notification_id = notifications.id AND o.entity_id <> ?)`,
		entityID, entityID); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM notification_items WHERE entity_id = ?`, entityID); err != nil {
		return err
	}
	return s.Announce(ctx, users...)
}

func (s *notificationStore) DeleteOlderThan(ctx context.Context, t time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM notifications WHERE created_at < ?`, notificationTime(t))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
