// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

// Package live tells open pages that something in a product changed (FR-178).
//
// A signal says what kind of item changed, never what it contains: whoever
// receives one loads the content through the normal, permission-checked pages.
// Signals are hints, not a queue. They are merged while a subscriber is busy
// and lost while it is not connected, so a subscriber has to catch up by
// itself whenever it (re)connects.
package live

import (
	"slices"
	"sync"
)

// Event says that an item of one kind changed in a product. EntityType is the
// entity type of the audit trail, e.g. "requirement" or "status".
//
// With a UserID instead of a ProductID it concerns that user alone, and
// EntityType is Notification.
type Event struct {
	ProductID  string
	UserID     string
	EntityType string
}

// Notification is the entity type of a change to a user's notifications
// (FR-125).
const Notification = "notification"

// Signal is what a subscriber receives: the kinds of items that changed since
// the last one, sorted. Resync means changes may have been missed, so anything
// may have changed.
type Signal struct {
	Types  []string
	Resync bool
}

// Hub passes events to the subscribers of this process. A nil Hub is valid and
// drops everything.
type Hub struct {
	mu     sync.Mutex
	subs   map[*Subscription]struct{}
	closed bool
}

// NewHub returns an empty hub.
func NewHub() *Hub {
	return &Hub{subs: map[*Subscription]struct{}{}}
}

// Subscription receives the signals of a user and, if it has one, of a
// product until it is closed.
type Subscription struct {
	hub       *Hub
	userID    string
	productID string
	ready     chan struct{} // holds a token while there is something to take
	done      chan struct{} // closed with the hub

	// Guarded by hub.mu.
	types  map[string]struct{}
	resync bool
}

// wants reports whether e is for the subscriber.
func (s *Subscription) wants(e Event) bool {
	if e.UserID != "" {
		return e.UserID == s.userID
	}
	return e.ProductID != "" && e.ProductID == s.productID
}

// Subscribe starts receiving the signals of a user and of a product, "" for
// none. On a closed hub the subscription is done from the start.
func (h *Hub) Subscribe(userID, productID string) *Subscription {
	s := &Subscription{
		hub:       h,
		userID:    userID,
		productID: productID,
		ready:     make(chan struct{}, 1),
		done:      make(chan struct{}),
		types:     map[string]struct{}{},
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		close(s.done)
		return s
	}
	h.subs[s] = struct{}{}
	return s
}

// Ready delivers a value when Take has something to return.
func (s *Subscription) Ready() <-chan struct{} { return s.ready }

// Done is closed when the hub shuts down.
func (s *Subscription) Done() <-chan struct{} { return s.done }

// Take returns what has changed since the last call.
func (s *Subscription) Take() Signal {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	sig := Signal{Resync: s.resync}
	for t := range s.types {
		sig.Types = append(sig.Types, t)
	}
	slices.Sort(sig.Types)
	clear(s.types)
	s.resync = false
	return sig
}

// Close ends the subscription.
func (s *Subscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	delete(s.hub.subs, s)
}

// wake marks that there is something to take. It never blocks: a subscriber
// that is behind finds everything merged into one signal.
func (s *Subscription) wake() {
	select {
	case s.ready <- struct{}{}:
	default:
	}
}

// Publish signals an event to the subscribers of its product or user.
func (h *Hub) Publish(e Event) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if s.wants(e) {
			s.types[e.EntityType] = struct{}{}
			s.wake()
		}
	}
}

// Resync tells every subscriber that it may have missed changes.
func (h *Hub) Resync() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		s.resync = true
		s.wake()
	}
}

// Close ends all subscriptions, present and future, so that open streams do
// not hold up a shutdown (AC-93).
func (h *Hub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for s := range h.subs {
		close(s.done)
	}
	clear(h.subs)
}
