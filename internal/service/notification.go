// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"wiekko.net/internal/access"
	"wiekko.net/internal/model"
	"wiekko.net/internal/store"
)

// NotificationRetention is how long notifications are kept, read or not.
const NotificationRetention = 90 * 24 * time.Hour

// NotificationService gives users their own notifications (FR-125).
type NotificationService struct {
	notifications store.NotificationStore
	st            *store.Store // names the items, people and products
}

// NotificationItem is an item a notification is about.
type NotificationItem struct {
	ID         string
	Identifier string // e.g. "FR-12"; "" for items without one
	Title      string
}

// NotificationView is a notification with everything it refers to by name.
type NotificationView struct {
	*model.Notification
	ProductName string
	ActorName   string // "" once the account is deleted
	// Items are those of ItemIDs: in lists only the first few of ItemCount.
	Items []NotificationItem
}

var notificationEntityTypes = []string{
	model.OwnerTypeRequirement, model.OwnerTypeTask, model.OwnerTypeConstraint, model.OwnerTypeTestCase,
	model.OwnerTypeComponent, model.OwnerTypeCapability, model.OwnerTypeMilestone, model.OwnerTypeDefect,
	model.OwnerTypeDocument,
}

// filter selects what user may see now: rights can have changed since a
// notification was written. A token sees only the products and kinds of items
// it can read (SC-52, SC-55).
func (s *NotificationService) filter(ctx context.Context, user *model.User) store.NotificationFilter {
	f := store.NotificationFilter{
		UserID:      user.ID,
		MembersOnly: !user.IsAdmin,
		NoTwoFactor: !user.HasSecondFactor() && !access.ViaToken(ctx),
	}
	if r := access.FromContext(ctx); r != nil {
		if r.ProductsRestricted {
			f.Products = append([]string{}, r.Products...)
		}
		f.EntityTypes = []string{}
		for _, t := range notificationEntityTypes {
			if r.Allows(access.ScopeForOwnerType(t), access.Read) {
				f.EntityTypes = append(f.EntityTypes, t)
			}
		}
	}
	return f
}

// List returns one page of the user's notifications, newest first, and how
// many there are in all.
func (s *NotificationService) List(ctx context.Context, user *model.User, unread bool, p store.ListParams) ([]*NotificationView, int, error) {
	f := s.filter(ctx, user)
	f.Unread = unread
	return s.page(ctx, f, p)
}

func (s *NotificationService) page(ctx context.Context, f store.NotificationFilter, p store.ListParams) ([]*NotificationView, int, error) {
	total, err := s.notifications.Count(ctx, f)
	if err != nil || total == 0 {
		return nil, 0, err
	}
	items, err := s.notifications.List(ctx, f, p)
	if err != nil {
		return nil, 0, err
	}
	return s.views(ctx, items), total, nil
}

// Unread returns how many unread notifications the user has, and the ID of
// the newest notification, read or not, for NewSince.
func (s *NotificationService) Unread(ctx context.Context, user *model.User) (unread int, latest string, err error) {
	f := s.filter(ctx, user)
	newest, err := s.notifications.List(ctx, f, store.ListParams{Limit: 1})
	if err != nil || len(newest) == 0 {
		return 0, "", err
	}
	f.Unread = true
	unread, err = s.notifications.Count(ctx, f)
	return unread, newest[0].ID, err
}

// NewSince returns the newest unread notifications that came after the one
// with the given ID ("" for all), at most limit, and how many there are.
func (s *NotificationService) NewSince(ctx context.Context, user *model.User, after string, limit int) ([]*NotificationView, int, error) {
	if after != "" {
		if err := checkNotificationID(after); err != nil {
			return nil, 0, err
		}
	}
	f := s.filter(ctx, user)
	f.Unread = true
	f.After = after
	return s.page(ctx, f, store.ListParams{Limit: limit})
}

func checkNotificationID(id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return fmt.Errorf("%w: notification %q", ErrNotFound, id)
	}
	return nil
}

// MarkRead marks one of the user's notifications as read and returns it.
// Marking a read one again changes nothing.
func (s *NotificationService) MarkRead(ctx context.Context, user *model.User, id string) (*NotificationView, error) {
	if err := checkNotificationID(id); err != nil {
		return nil, err
	}
	f := s.filter(ctx, user)
	f.ID = id
	if _, err := s.markRead(ctx, f); err != nil {
		return nil, err
	}
	return s.Get(ctx, user, id)
}

// Get returns one of the user's notifications with all its items.
func (s *NotificationService) Get(ctx context.Context, user *model.User, id string) (*NotificationView, error) {
	if err := checkNotificationID(id); err != nil {
		return nil, err
	}
	f := s.filter(ctx, user)
	f.ID = id
	found, err := s.notifications.List(ctx, f, store.ListParams{Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("%w: notification %q", ErrNotFound, id)
	}
	if found[0].ItemIDs, err = s.notifications.ItemIDs(ctx, id); err != nil {
		return nil, err
	}
	return s.views(ctx, found)[0], nil
}

// MarkAllRead marks all of the user's notifications as read and returns how
// many were not.
func (s *NotificationService) MarkAllRead(ctx context.Context, user *model.User) (int64, error) {
	return s.markRead(ctx, s.filter(ctx, user))
}

func (s *NotificationService) markRead(ctx context.Context, f store.NotificationFilter) (int64, error) {
	n, err := s.notifications.MarkRead(ctx, f)
	if err != nil || n == 0 {
		return n, err
	}
	// The user's other pages show the count as well.
	return n, s.notifications.Announce(ctx, f.UserID)
}

// Settings returns for every kind of notification whether the user gets it
// (FR-126).
func (s *NotificationService) Settings(ctx context.Context, user *model.User) (map[string]bool, error) {
	muted, err := s.notifications.MutedKinds(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(model.NotificationKinds))
	for _, kind := range model.NotificationKinds {
		out[kind] = !slices.Contains(muted, kind)
	}
	return out, nil
}

// UpdateSettings switches the given kinds of notifications on or off, leaves
// the others alone and returns all settings. Existing notifications stay.
func (s *NotificationService) UpdateSettings(ctx context.Context, user *model.User, changes map[string]bool) (map[string]bool, error) {
	for kind := range changes {
		if !slices.Contains(model.NotificationKinds, kind) {
			return nil, fmt.Errorf("unknown kind of notification %q", kind)
		}
	}
	err := inTx(ctx, s.st.Tx, func(ctx context.Context) error {
		for kind, on := range changes {
			if err := s.notifications.SetMuted(ctx, user.ID, kind, !on); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Settings(ctx, user)
}

// DeleteExpired deletes notifications older than NotificationRetention.
func (s *NotificationService) DeleteExpired(ctx context.Context) error {
	_, err := s.notifications.DeleteOlderThan(ctx, time.Now().Add(-NotificationRetention))
	return err
}

// views names what the notifications refer to. A name that cannot be read is
// left empty rather than failing the list.
func (s *NotificationService) views(ctx context.Context, items []*model.Notification) []*NotificationView {
	products := map[string]*model.Product{}
	actors := map[string]string{}
	out := make([]*NotificationView, 0, len(items))
	for _, n := range items {
		p, ok := products[n.ProductID]
		if !ok {
			var err error
			if p, err = s.st.Product.GetByID(ctx, n.ProductID); err != nil {
				p = &model.Product{ID: n.ProductID}
			}
			products[n.ProductID] = p
		}
		actor, ok := actors[n.ActorID]
		if !ok && n.ActorID != "" {
			if u, err := s.st.User.GetByID(ctx, n.ActorID); err == nil {
				actor = u.DisplayName
			}
			actors[n.ActorID] = actor
		}
		v := &NotificationView{Notification: n, ProductName: p.Name, ActorName: actor}
		for _, id := range n.ItemIDs {
			if item, err := s.item(ctx, p, n.EntityType, id); err == nil {
				v.Items = append(v.Items, item)
			}
		}
		out = append(out, v)
	}
	return out
}

func (s *NotificationService) item(ctx context.Context, p *model.Product, entityType, id string) (NotificationItem, error) {
	named := func(prefix string, seq int, title string) (NotificationItem, error) {
		item := NotificationItem{ID: id, Title: title}
		if prefix != "" {
			item.Identifier = model.EntityIdentifier(prefix, seq)
		}
		return item, nil
	}
	categoryPrefix := func(categoryID string) string {
		if c, err := s.st.Category.GetByID(ctx, categoryID); err == nil {
			return c.Prefix
		}
		return ""
	}
	// An item transferred to another product since (FR-180) shows under the
	// identifier it had here; whoever is notified may have no access there.
	moved := func() (NotificationItem, error) {
		t, err := s.st.Transfer.Get(ctx, p.ID, id)
		if err != nil {
			return NotificationItem{}, err
		}
		return named(t.Prefix, t.SequenceNumber, "(moved to another product)")
	}
	switch entityType {
	case model.OwnerTypeRequirement, model.OwnerTypeTask:
		r, err := s.st.Requirement.GetByID(ctx, id)
		if err != nil {
			return NotificationItem{}, err
		}
		if r.ProductID != p.ID {
			return moved()
		}
		return named(categoryPrefix(r.CategoryID), r.SequenceNumber, r.Title)
	case model.OwnerTypeConstraint:
		c, err := s.st.Constraint.GetByID(ctx, id)
		if err != nil {
			return NotificationItem{}, err
		}
		return named(categoryPrefix(c.CategoryID), c.SequenceNumber, c.Title)
	case model.OwnerTypeDefect:
		d, err := s.st.Defect.GetByID(ctx, id)
		if err != nil {
			return NotificationItem{}, err
		}
		if d.ProductID != p.ID {
			return moved()
		}
		return named(p.DefectPrefix, d.SequenceNumber, d.Title)
	case model.OwnerTypeDocument:
		d, err := s.st.Document.GetByID(ctx, id)
		if err != nil {
			return NotificationItem{}, err
		}
		return named(p.DocumentPrefix, d.SequenceNumber, d.Title)
	case model.OwnerTypeTestCase:
		t, err := s.st.TestCase.GetByID(ctx, id)
		if err != nil {
			return NotificationItem{}, err
		}
		return named("", 0, t.Title)
	case model.OwnerTypeComponent:
		c, err := s.st.Component.GetByID(ctx, id)
		if err != nil {
			return NotificationItem{}, err
		}
		return named("", 0, c.Name)
	case model.OwnerTypeCapability:
		c, err := s.st.Capability.GetByID(ctx, id)
		if err != nil {
			return NotificationItem{}, err
		}
		return named("", 0, c.Name)
	case model.OwnerTypeMilestone:
		m, err := s.st.Milestone.GetByID(ctx, id)
		if err != nil {
			return NotificationItem{}, err
		}
		return named("", 0, m.Name)
	}
	return NotificationItem{}, fmt.Errorf("unknown entity type %q", entityType)
}
