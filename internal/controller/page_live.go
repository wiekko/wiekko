// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"wiekko.net/internal/live"
	"wiekko.net/internal/middleware"
	"wiekko.net/internal/service"
)

const (
	// liveHeartbeat keeps proxies from closing an idle stream (a minute is a
	// common limit) and is how soon a stream notices that its user signed out
	// or lost access while nothing changes.
	liveHeartbeat = 25 * time.Second
	// liveWriteTimeout ends a stream whose client has stopped reading.
	liveWriteTimeout = 30 * time.Second
	// liveRetry is how long a browser waits before it reconnects.
	liveRetry = 3 * time.Second
)

// PageLiveController serves the live event stream: changes of a product
// (FR-178) and of the user's notifications (FR-125).
type PageLiveController struct {
	auth      *service.AuthService
	product   *service.ProductService
	changes   *live.Hub
	heartbeat time.Duration
}

// NewPageLive creates a PageLiveController.
func NewPageLive(auth *service.AuthService, product *service.ProductService, changes *live.Hub) *PageLiveController {
	return &PageLiveController{auth: auth, product: product, changes: changes, heartbeat: liveHeartbeat}
}

// Events handles GET /events[?product=<ID>], a stream of server-sent events:
//
//   - "change" with {"types":["defect"],"resync":false}: items of these kinds
//     changed in the product, or with "notification" the user's
//     notifications. With resync, anything may have.
//   - "denied": the user cannot see the product (any more). The stream closes;
//     the client may open one without a product.
//   - "end": the user signed out. The client must not reconnect.
//
// Changes made while a client is not connected are not replayed, so it has to
// refresh whenever the stream opens.
func (c *PageLiveController) Events(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	productID := r.URL.Query().Get("product")

	// Subscribe before the first byte: a client that refreshes when the
	// stream opens then misses nothing in between.
	sub := c.changes.Subscribe(middleware.UserFromContext(ctx).ID, productID)
	defer sub.Close()

	// The server's timeouts are meant for ordinary requests. When the read
	// timeout passes, net/http cancels the request, and the write timeout
	// fails every later write. Each write below gets a deadline of its own.
	rc := http.NewResponseController(w)
	if err := rc.SetReadDeadline(time.Time{}); err != nil {
		http.Error(w, "streaming is not supported", http.StatusInternalServerError)
		return
	}

	send := func(format string, args ...any) bool {
		if err := rc.SetWriteDeadline(time.Now().Add(liveWriteTimeout)); err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx would hold the events back
	if !send("retry: %d\n\n", liveRetry.Milliseconds()) {
		return
	}
	// goOn sends why the stream has to end, if it has to.
	goOn := func() bool {
		refusal := c.refusal(r, productID)
		if refusal != "" && ctx.Err() == nil {
			send("event: %s\ndata: {}\n\n", refusal)
		}
		return refusal == ""
	}
	if !goOn() {
		return
	}

	ticker := time.NewTicker(c.heartbeat)
	defer ticker.Stop()
	for {
		changed := false
		select {
		case <-ctx.Done():
			return
		case <-sub.Done(): // the server is shutting down
			return
		case <-sub.Ready():
			changed = true
		case <-ticker.C:
		}

		// Rights may have changed since the stream opened.
		if !goOn() {
			return
		}
		if !changed {
			if !send(": keep-alive\n\n") {
				return
			}
			continue
		}
		sig := sub.Take()
		data, err := json.Marshal(struct {
			Types  []string `json:"types"`
			Resync bool     `json:"resync"`
		}{append([]string{}, sig.Types...), sig.Resync})
		if err != nil || !send("event: change\ndata: %s\n\n", data) {
			return
		}
	}
}

// refusal returns the event to end the stream with: "end" if the request's
// session is no longer valid, "denied" if its user may not see the product,
// and "" if all is well.
func (c *PageLiveController) refusal(r *http.Request, productID string) string {
	cookie, err := r.Cookie("wiekko_session")
	if err != nil {
		return "end"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	user, _, err := c.auth.ValidateSession(ctx, cookie.Value)
	if err != nil {
		return "end"
	}
	if productID != "" {
		if _, err := c.product.GetByID(ctx, user, productID); err != nil {
			return "denied"
		}
	}
	return ""
}
