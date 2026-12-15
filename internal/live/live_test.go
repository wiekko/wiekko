// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package live

import (
	"slices"
	"testing"
)

func ready(s *Subscription) bool {
	select {
	case <-s.Ready():
		return true
	default:
		return false
	}
}

func TestHubMergesSignalsPerProduct(t *testing.T) {
	h := NewHub()
	s := h.Subscribe("", "p1")
	other := h.Subscribe("", "p2")

	h.Publish(Event{ProductID: "p1", EntityType: "task"})
	h.Publish(Event{ProductID: "p1", EntityType: "defect"})
	h.Publish(Event{ProductID: "p1", EntityType: "task"})

	if !ready(s) {
		t.Fatal("no signal")
	}
	if sig := s.Take(); !slices.Equal(sig.Types, []string{"defect", "task"}) || sig.Resync {
		t.Errorf("signal = %+v", sig)
	}
	if ready(s) {
		t.Error("the burst gave more than one signal")
	}
	if ready(other) {
		t.Error("another product's subscriber was signalled")
	}

	h.Resync()
	if !ready(s) || !s.Take().Resync || !ready(other) {
		t.Error("Resync did not reach every subscriber")
	}

	s.Close()
	h.Publish(Event{ProductID: "p1", EntityType: "task"})
	if ready(s) {
		t.Error("signal after Close")
	}
}

func TestHubCloseEndsSubscriptions(t *testing.T) {
	h := NewHub()
	before := h.Subscribe("", "p")
	h.Close()
	h.Close()
	for name, s := range map[string]*Subscription{"before": before, "after": h.Subscribe("", "p")} {
		select {
		case <-s.Done():
		default:
			t.Errorf("subscription made %s Close is not done", name)
		}
		s.Close()
	}
	h.Publish(Event{ProductID: "p", EntityType: "task"})

	var none *Hub
	none.Publish(Event{})
	none.Resync()
	none.Close()
}

func TestHubSignalsUsers(t *testing.T) {
	h := NewHub()
	s := h.Subscribe("u1", "")
	other := h.Subscribe("u2", "p")
	h.Publish(Event{UserID: "u1", EntityType: Notification})
	if !ready(s) || ready(other) {
		t.Error("the user's event did not reach exactly their subscription")
	}
	s.Take()
	h.Publish(Event{EntityType: "task"})
	if ready(s) {
		t.Error("an event without a product reached a subscription without one")
	}
}
