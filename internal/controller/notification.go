// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"net/http"
	"strconv"

	"wiekko.net/internal/httputil"
	"wiekko.net/internal/middleware"
	"wiekko.net/internal/service"
	"wiekko.net/internal/store"
)

// notificationPageSize is the default number of notifications per page.
const notificationPageSize = 50

// NotificationController handles the notifications of the current user
// (FR-125).
type NotificationController struct {
	notifications *service.NotificationService
}

// NewNotification creates a NotificationController.
func NewNotification(notifications *service.NotificationService) *NotificationController {
	return &NotificationController{notifications: notifications}
}

// List handles GET /user/me/notifications: newest first, paged by limit
// (default 50, at most 500) and offset, with ?unread=true only unread ones.
func (c *NotificationController) List(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = notificationPageSize
	}
	limit = min(limit, 500)
	offset, _ := strconv.Atoi(q.Get("offset"))
	offset = max(offset, 0)

	list, total, err := c.notifications.List(r.Context(), user, q.Get("unread") == "true",
		store.ListParams{Limit: limit, Offset: offset})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	unread, _, err := c.notifications.Unread(r.Context(), user)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	items := make([]map[string]any, 0, len(list))
	for _, n := range list {
		items = append(items, notificationToJSON(n))
	}
	httputil.JSON(w, http.StatusOK, map[string]any{
		"notifications": items, "total": total, "unread": unread, "limit": limit, "offset": offset,
	})
}

// Get handles GET /user/me/notifications/{id}, which names all items.
func (c *NotificationController) Get(w http.ResponseWriter, r *http.Request) {
	n, err := c.notifications.Get(r.Context(), middleware.UserFromContext(r.Context()), r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, notificationToJSON(n))
}

// MarkRead handles POST /user/me/notifications/{id}/read.
func (c *NotificationController) MarkRead(w http.ResponseWriter, r *http.Request) {
	n, err := c.notifications.MarkRead(r.Context(), middleware.UserFromContext(r.Context()), r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, notificationToJSON(n))
}

// MarkAllRead handles POST /user/me/notifications/read.
func (c *NotificationController) MarkAllRead(w http.ResponseWriter, r *http.Request) {
	n, err := c.notifications.MarkAllRead(r.Context(), middleware.UserFromContext(r.Context()))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]any{"marked": n})
}

// Settings handles GET /user/me/notification-settings (FR-126).
func (c *NotificationController) Settings(w http.ResponseWriter, r *http.Request) {
	settings, err := c.notifications.Settings(r.Context(), middleware.UserFromContext(r.Context()))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, settings)
}

// UpdateSettings handles PATCH /user/me/notification-settings. Kinds the body
// does not name stay as they are.
func (c *NotificationController) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]*bool
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	changes := make(map[string]bool, len(req))
	for kind, on := range req {
		if on == nil {
			httputil.Error(w, http.StatusBadRequest, "REQUEST_FAILED", "each setting must be true or false")
			return
		}
		changes[kind] = *on
	}
	settings, err := c.notifications.UpdateSettings(r.Context(), middleware.UserFromContext(r.Context()), changes)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, settings)
}

func notificationToJSON(n *service.NotificationView) map[string]any {
	items := make([]map[string]any, 0, len(n.Items))
	for _, i := range n.Items {
		items = append(items, map[string]any{"id": i.ID, "identifier": i.Identifier, "title": i.Title})
	}
	out := map[string]any{
		"id":          n.ID,
		"kind":        n.Kind,
		"product":     map[string]any{"id": n.ProductID, "name": n.ProductName},
		"actor":       nil,
		"entity_type": n.EntityType,
		"items":       items,
		"item_count":  n.ItemCount,
		"status":      n.Detail,
		"created_at":  n.CreatedAt,
		"read_at":     nil,
	}
	if n.ActorID != "" {
		out["actor"] = map[string]any{"id": n.ActorID, "display_name": n.ActorName}
	}
	if n.ReadAt != "" {
		out["read_at"] = n.ReadAt
	}
	return out
}
