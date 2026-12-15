// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/google/uuid"

	"wiekko.net/internal/model"
	"wiekko.net/internal/store"
)

// notifier writes notifications (FR-125). Services call it inside the
// transaction that makes the change, so both happen or neither. A nil
// notifier, as in unit tests, does nothing.
type notifier struct {
	notifications store.NotificationStore
}

// happening is something a user did to an item.
type happening struct {
	productID, actorID   string
	kind                 string // model.Notification*
	entityType, entityID string
	detail               string
	// recipients are the users to notify; nil stands for everyone the item
	// concerns. Never notified are the actor and those who switched the kind
	// off (FR-126).
	recipients []string
}

func (n *notifier) notify(ctx context.Context, h happening) error {
	if n == nil {
		return nil
	}
	recipients := h.recipients
	if recipients == nil {
		var err error
		recipients, err = n.notifications.Recipients(ctx, h.productID, h.entityType, h.entityID, h.actorID)
		if err != nil {
			return fmt.Errorf("find whom to notify: %w", err)
		}
	}
	for _, userID := range recipients {
		if userID == h.actorID {
			continue
		}
		muted, err := n.notifications.MutedKinds(ctx, userID)
		if err != nil {
			return fmt.Errorf("read notification settings: %w", err)
		}
		if slices.Contains(muted, h.kind) {
			continue
		}
		if err := n.notifyUser(ctx, userID, h); err != nil {
			return fmt.Errorf("notify: %w", err)
		}
	}
	return nil
}

func (n *notifier) notifyUser(ctx context.Context, userID string, h happening) error {
	batch := batchFrom(ctx)
	key := batchKey{userID, h.productID, h.kind, h.entityType, h.detail}
	if b, ok := batch.find(key); ok {
		added, err := n.notifications.AddItem(ctx, b.id, h.entityID, b.items)
		if err != nil {
			return err
		}
		if added {
			batch.staged[key] = batched{b.id, b.items + 1}
			return nil
		}
	}
	msg := &model.Notification{
		ID: uuid.New().String(), UserID: userID, ProductID: h.productID, ActorID: h.actorID,
		Kind: h.kind, EntityType: h.entityType, Detail: h.detail, ItemIDs: []string{h.entityID},
	}
	if err := n.notifications.Create(ctx, msg); err != nil {
		return err
	}
	if batch != nil {
		batch.staged[key] = batched{msg.ID, 1}
		return nil // announced when the batch is complete
	}
	return n.notifications.Announce(ctx, userID)
}

// refresh has the open pages of a user look at their notifications again.
func (n *notifier) refresh(ctx context.Context, userID string) error {
	if n == nil {
		return nil
	}
	return n.notifications.Announce(ctx, userID)
}

// forget removes a deleted item from all notifications.
func (n *notifier) forget(ctx context.Context, entityID string) error {
	if n == nil {
		return nil
	}
	return n.notifications.DeleteByItem(ctx, entityID)
}

// notifyBatch collects the notifications of a bulk operation, so that each
// recipient gets one about all items rather than one per item. Every item
// still has a transaction of its own: what it adds is staged, and kept only
// if it commits.
type notifyBatch struct {
	done, staged map[batchKey]batched
}

type batchKey struct{ userID, productID, kind, entityType, detail string }

type batched struct {
	id    string
	items int
}

type batchCtxKey struct{}

func withNotifyBatch(ctx context.Context) (context.Context, *notifyBatch) {
	b := &notifyBatch{done: map[batchKey]batched{}, staged: map[batchKey]batched{}}
	return context.WithValue(ctx, batchCtxKey{}, b), b
}

func batchFrom(ctx context.Context) *notifyBatch {
	b, _ := ctx.Value(batchCtxKey{}).(*notifyBatch)
	return b
}

func (b *notifyBatch) find(k batchKey) (batched, bool) {
	if b == nil {
		return batched{}, false
	}
	if v, ok := b.staged[k]; ok {
		return v, true
	}
	v, ok := b.done[k]
	return v, ok
}

// endItem keeps or drops what the item just handled has staged.
func (b *notifyBatch) endItem(committed bool) {
	if committed {
		for k, v := range b.staged {
			b.done[k] = v
		}
	}
	clear(b.staged)
}

// announce signals the recipients of a completed batch. The notifications are
// stored by now, so a failure only delays when an open page shows them.
func (n *notifier) announce(ctx context.Context, b *notifyBatch) {
	if n == nil {
		return
	}
	users := map[string]struct{}{}
	for k := range b.done {
		users[k.userID] = struct{}{}
	}
	for id := range users {
		if err := n.notifications.Announce(context.WithoutCancel(ctx), id); err != nil {
			slog.WarnContext(ctx, "failed to announce notifications", "err", err)
		}
	}
}
