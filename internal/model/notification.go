// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package model

// Kinds of notifications (FR-125).
const (
	NotificationAssigned = "assigned" // the user was assigned to the item
	NotificationStatus   = "status"   // the item's status changed
	NotificationComment  = "comment"  // someone commented on the item
)

// NotificationKinds lists all kinds, in the order settings show them.
var NotificationKinds = []string{NotificationAssigned, NotificationStatus, NotificationComment}

// Notification tells a user what happened to one or, after a bulk operation,
// several items of one type.
type Notification struct {
	ID         string
	UserID     string // recipient
	ProductID  string
	ActorID    string // who did it; "" once that account is deleted
	Kind       string // one of the Notification* constants
	EntityType string // one of the OwnerType* constants
	Detail     string // NotificationStatus: the name of the new status, "" for none
	CreatedAt  string // RFC 3339
	ReadAt     string // RFC 3339, "" while unread
	// ItemIDs are the first items it is about, ItemCount is how many there are.
	ItemIDs   []string
	ItemCount int
}
