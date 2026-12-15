// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"errors"
	"net/http"
	"strconv"

	"wiekko.net/internal/middleware"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
	"wiekko.net/internal/store"
	"wiekko.net/web/templates"
	userpage "wiekko.net/web/templates/pages/user"
	"wiekko.net/web/templates/patterns"
)

const (
	// notificationPanelSize is how many notifications the bell's panel lists.
	notificationPanelSize = 10
	// notificationToasts is how many new notifications get a toast of their
	// own; any more are summed up in another one.
	notificationToasts = 3
	// notificationListSize is the page size of the notifications page.
	notificationListSize = 25
)

// PageNotificationController renders the bell, its panel and the
// notifications page (FR-125).
type PageNotificationController struct {
	notifications *service.NotificationService
}

// NewPageNotification creates a PageNotificationController.
func NewPageNotification(notifications *service.NotificationService) *PageNotificationController {
	return &PageNotificationController{notifications: notifications}
}

// Unread handles GET /notifications/unread: the number on the bell and, with
// ?after=<ID of the newest notification known so far>, toasts for the unread
// ones that came since. An empty after means that there were none at all.
func (c *PageNotificationController) Unread(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), middleware.UserFromContext(r.Context())

	// The newest ID is read first: whatever arrives in between is shown now
	// and perhaps again, but never skipped.
	unread, latest, err := c.notifications.Unread(ctx, user)
	if err != nil {
		writePageError(w, err)
		return
	}
	props := patterns.NotificationUpdateProps{Unread: unread, Latest: latest}
	if q := r.URL.Query(); q.Has("after") && unread > 0 && q.Get("after") != latest {
		news, total, err := c.notifications.NewSince(ctx, user, q.Get("after"), notificationToasts)
		if err != nil {
			writePageError(w, err)
			return
		}
		props.New, props.More = news, total-len(news)
	}
	writeHTMLHeader(w)
	_ = patterns.NotificationUpdate(props).Render(ctx, w)
}

// Panel handles GET /notifications/panel, the list the bell opens.
func (c *PageNotificationController) Panel(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), middleware.UserFromContext(r.Context())
	list, total, err := c.notifications.List(ctx, user, false, store.ListParams{Limit: notificationPanelSize})
	if err != nil {
		writePageError(w, err)
		return
	}
	unread, _, err := c.notifications.Unread(ctx, user)
	if err != nil {
		writePageError(w, err)
		return
	}
	writeHTMLHeader(w)
	_ = patterns.NotificationPanel(list, unread, total).Render(ctx, w)
}

// Show handles GET /notifications, the page with all notifications.
func (c *PageNotificationController) Show(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), middleware.UserFromContext(r.Context())
	list, err := c.list(r, user)
	if err != nil {
		writePageError(w, err)
		return
	}
	writeHTMLHeader(w)
	_ = userpage.NotificationsPage(userpage.NotificationsProps{
		Meta:        templates.PageMeta{Title: "Notifications", CSRFToken: middleware.CSRFTokenFromContext(ctx)},
		DisplayName: user.DisplayName,
		IsAdmin:     user.IsAdmin,
		List:        list,
	}).Render(ctx, w)
}

// list loads the part of the notifications page that ?page= names.
func (c *PageNotificationController) list(r *http.Request, user *model.User) (userpage.NotificationListProps, error) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	items, total, err := c.notifications.List(r.Context(), user, false, store.ListParams{
		Limit: notificationListSize, Offset: (page - 1) * notificationListSize,
	})
	if err != nil {
		return userpage.NotificationListProps{}, err
	}
	unread, _, err := c.notifications.Unread(r.Context(), user)
	return userpage.NotificationListProps{
		Items: items, Unread: unread, Page: page,
		PageCount: (total + notificationListSize - 1) / notificationListSize,
	}, err
}

// Open handles GET /notifications/{id}: it marks the notification as read and
// leads to the item it is about, or lists the items if there are several.
func (c *PageNotificationController) Open(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), middleware.UserFromContext(r.Context())
	n, err := c.notifications.MarkRead(ctx, user, r.PathValue("id"))
	if errors.Is(err, service.ErrNotFound) {
		// Deleted with its item, expired, or the user left the product.
		redirectWithNotice(w, r, "/notifications", noticeNotificationGone)
		return
	}
	if err != nil {
		writePageError(w, err)
		return
	}
	if len(n.ItemIDs) == 1 {
		http.Redirect(w, r, patterns.NotificationItemHref(n, n.ItemIDs[0]), http.StatusSeeOther)
		return
	}
	writeHTMLHeader(w)
	_ = userpage.NotificationPage(userpage.NotificationProps{
		Meta:         templates.PageMeta{Title: "Notification", CSRFToken: middleware.CSRFTokenFromContext(ctx)},
		DisplayName:  user.DisplayName,
		IsAdmin:      user.IsAdmin,
		Notification: n,
	}).Render(ctx, w)
}

// MarkRead handles POST /notifications/{id}/read.
func (c *PageNotificationController) MarkRead(w http.ResponseWriter, r *http.Request) {
	_, err := c.notifications.MarkRead(r.Context(), middleware.UserFromContext(r.Context()), r.PathValue("id"))
	if err != nil && !errors.Is(err, service.ErrNotFound) {
		writePageError(w, err)
		return
	}
	c.again(w, r)
}

// MarkAllRead handles POST /notifications/read.
func (c *PageNotificationController) MarkAllRead(w http.ResponseWriter, r *http.Request) {
	if _, err := c.notifications.MarkAllRead(r.Context(), middleware.UserFromContext(r.Context())); err != nil {
		writePageError(w, err)
		return
	}
	c.again(w, r)
}

// again renders the list the request came from: the notifications page names
// its page number, the bell's panel does not.
func (c *PageNotificationController) again(w http.ResponseWriter, r *http.Request) {
	if !r.URL.Query().Has("page") {
		c.Panel(w, r)
		return
	}
	list, err := c.list(r, middleware.UserFromContext(r.Context()))
	if err != nil {
		writePageError(w, err)
		return
	}
	writeHTMLHeader(w)
	_ = userpage.NotificationList(list).Render(r.Context(), w)
}

func writeHTMLHeader(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
}

func writePageError(w http.ResponseWriter, err error) {
	if errors.Is(err, service.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	http.Error(w, errorText(err), http.StatusInternalServerError)
}
