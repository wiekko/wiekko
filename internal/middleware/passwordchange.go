// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package middleware

import (
	"net/http"
	"strings"

	"wiekko.net/internal/httputil"
)

// PasswordChangePath is where page requests are sent while the user still has
// to replace a password an administrator chose.
const PasswordChangePath = "/user/password"

// RequirePasswordChange keeps session users with a password an administrator
// chose for them away from everything but replacing it (FR-182). Page requests
// are redirected to PasswordChangePath; API requests get 403
// PASSWORD_CHANGE_REQUIRED.
//
// PAT-authenticated requests are not affected, as with the two-factor rules: a
// token is a separate credential, and changing a password never touches it. A
// new account has none, and cannot create one before the change.
func RequirePasswordChange(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := UserFromContext(r.Context())
		if user == nil || !user.MustChangePassword || AuthMethodFromContext(r.Context()) != "session" ||
			passwordChangeExempt(r) {
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			httputil.Error(w, http.StatusForbidden, "PASSWORD_CHANGE_REQUIRED",
				"Your password was set by an administrator; replace it via /api/v1/user/me/password first")
			return
		}
		redirectToSetup(w, r, PasswordChangePath)
	})
}

// passwordChangeExempt lists what a user must still reach to replace the
// password or leave. The reset pages work without a session, too, and a reset
// link replaces the password as well.
func passwordChangeExempt(r *http.Request) bool {
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/static/"),
		strings.HasPrefix(p, "/reset-password/"),
		p == "/forgot-password",
		p == PasswordChangePath,
		p == "/logout",
		p == "/login",
		p == "/login/totp",
		strings.HasPrefix(p, "/login/oidc"),
		p == "/api/v1/user/me/password",
		p == "/api/v1/auth/login",
		p == "/api/v1/auth/login/totp",
		p == "/api/v1/auth/logout",
		p == "/api/v1/health",
		p == "/api/v1/version",
		p == "/api/v1/user/me" && r.Method == http.MethodGet:
		return true
	}
	return false
}
