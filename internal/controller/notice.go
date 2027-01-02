// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"net/http"
	"net/url"

	"wiekko.net/web/templates"
)

// Notices explain on the page a user lands on why they were sent there. They
// travel as a code in the query string (?notice=needs-owner); only the codes
// below are shown, so a link can never make a page display text of its own.
const (
	noticeNeedsOwner         = "needs-owner"
	noticeNeedsDeveloper     = "needs-developer"
	noticeNeedsTester        = "needs-tester"
	noticeProductCreationOff = "product-creation-off"
	noticeNotificationGone   = "notification-gone"
	noticeProviderConnected  = "provider-connected"
	noticeProviderConfirmed  = "provider-confirmed"
	noticePasswordSet        = "password-set"
)

var noticeMessages = map[string]string{
	noticeNeedsOwner:         "You need the owner role in this product to create or edit that.",
	noticeNeedsDeveloper:     "You need at least the developer role in this product to create or edit that.",
	noticeNeedsTester:        "You need at least the tester role in this product to create that.",
	noticeProductCreationOff: "Creating products is turned off. Ask an administrator.",
	noticeNotificationGone:   "That notification is no longer available.",
	noticeProviderConnected:  "Your account is connected. You can use it to sign in from now on.",
	noticeProviderConfirmed:  "Thank you for confirming. You can continue now.",
	noticePasswordSet:        "Your password is set. You were signed out on all other devices.",
}

// goodNews are the notices that confirm something; the others are warnings.
var goodNews = map[string]bool{
	noticeProviderConnected: true,
	noticeProviderConfirmed: true,
	noticePasswordSet:       true,
}

// redirectWithNotice sends the user to target (a path without a query) and
// has the page there show the notice with the given code. Create and edit
// forms use it for users whose role cannot save them: create forms send them
// to the list, edit forms to the item's detail page, both of which they can
// read.
func redirectWithNotice(w http.ResponseWriter, r *http.Request, target, code string) {
	http.Redirect(w, r, target+"?"+url.Values{"notice": {code}}.Encode(), http.StatusSeeOther)
}

// WithNotice hands the notice named in a page request's query string to the
// templates (templates.WithNotice), which show it as a toast. htmx requests
// are skipped: they render fragments without the toast container. Unknown
// codes are ignored.
func WithNotice(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.Header.Get("HX-Request") != "true" {
			code := r.URL.Query().Get("notice")
			if message, ok := noticeMessages[code]; ok {
				r = r.WithContext(templates.WithNotice(r.Context(), message, goodNews[code]))
			}
		}
		next.ServeHTTP(w, r)
	})
}
