// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"wiekko.net/internal/access"
	"wiekko.net/internal/buildinfo"
	"wiekko.net/internal/httputil"
	"wiekko.net/internal/middleware"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
	"wiekko.net/web/templates"
	login "wiekko.net/web/templates/pages/login"
	userpage "wiekko.net/web/templates/pages/user"
)

// PageUserController handles user profile and token pages.
type PageUserController struct {
	user      *service.UserService
	pat       *service.PATService
	twoFactor *service.TwoFactorService
	product   *service.ProductService
	// notifications holds the settings the profile page shows (FR-126).
	notifications *service.NotificationService
	// publicURL is the configured address of the server; empty: the one the
	// request used.
	publicURL string
	// external is the external sign-in provider, if any (FR-184).
	external     *service.ExternalAuthService
	cookieSecure bool
}

// NewPageUser creates a PageUserController.
func NewPageUser(user *service.UserService, pat *service.PATService, twoFactor *service.TwoFactorService, product *service.ProductService, notifications *service.NotificationService) *PageUserController {
	return &PageUserController{user: user, pat: pat, twoFactor: twoFactor, product: product, notifications: notifications}
}

// WithPublicURL sets the server address the API Tokens page tells the CLI to
// sign in to (UR-172).
func (c *PageUserController) WithPublicURL(u string) *PageUserController {
	c.publicURL = u
	return c
}

// serverURL is the address the CLI should use for this server.
func (c *PageUserController) serverURL(r *http.Request) string {
	if c.publicURL != "" {
		return c.publicURL
	}
	return httputil.RequestBaseURL(r)
}

// Profile renders GET /user/profile.
func (c *PageUserController) Profile(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	csrfToken := middleware.CSRFTokenFromContext(r.Context())

	soleOwnerOf, err := c.user.SoleOwnerProducts(r.Context(), user.ID)
	if err != nil {
		http.Error(w, errorText(err), http.StatusInternalServerError)
		return
	}
	notifications, err := c.notifications.Settings(r.Context(), user)
	if err != nil {
		http.Error(w, errorText(err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = userpage.ProfilePage(userpage.ProfileProps{
		Meta: templates.PageMeta{
			Title:     "Profile",
			CSRFToken: csrfToken,
		},
		DisplayName: user.DisplayName,
		IsAdmin:     user.IsAdmin,
		User:        user,
		TwoFactor:   c.twoFactorCard(r, user, false),
		SoleOwnerOf: soleOwnerOf,
		Provider:    c.providerCard(r, user),

		Notifications: notifications,
	}).Render(r.Context(), w)
}

// UpdateProfile handles POST /user/profile.
func (c *PageUserController) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())

	displayName := r.FormValue("display_name")
	email := r.FormValue("email")

	updated, err := c.user.UpdateProfile(r.Context(), user.ID, service.UpdateProfileInput{
		Email:       &email,
		DisplayName: &displayName,
	})
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = userpage.ProfileCard(user, errorText(err)).Render(r.Context(), w)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = userpage.ProfileCard(updated, "Profile updated successfully.").Render(r.Context(), w)
	// OOB swap to update the header display name.
	_ = userpage.HeaderUserInfoOOB(updated.DisplayName).Render(r.Context(), w)
}

// UpdateNotifications handles PATCH /user/profile/notifications: it switches
// one kind of notification on or off (auto-save, UC-65) and renders its switch.
func (c *PageUserController) UpdateNotifications(w http.ResponseWriter, r *http.Request) {
	kind := r.FormValue("kind")
	settings, err := c.notifications.UpdateSettings(r.Context(), middleware.UserFromContext(r.Context()),
		map[string]bool{kind: r.FormValue("value") == "true"})
	if err != nil {
		http.Error(w, errorText(err), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = userpage.NotificationSwitch(kind, settings[kind]).Render(r.Context(), w)
}

// ChangePassword handles POST /user/profile/password.
func (c *PageUserController) ChangePassword(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())

	oldPassword := r.FormValue("old_password")
	newPassword := r.FormValue("new_password")
	confirmPassword := r.FormValue("confirm_password")

	card := userpage.PasswordCardProps{Confirm: c.confirmProps(r, user), IsError: true}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	if oldPassword == "" && user.HasPassword() || newPassword == "" {
		card.Feedback = "All password fields are required."
		_ = userpage.PasswordCard(card).Render(r.Context(), w)
		return
	}
	if newPassword != confirmPassword {
		card.Feedback = "New passwords do not match."
		_ = userpage.PasswordCard(card).Render(r.Context(), w)
		return
	}

	if err := c.user.ChangePassword(r.Context(), user.ID, oldPassword, newPassword, currentSessionID(r)); err != nil {
		card.Feedback = errorText(err)
		_ = userpage.PasswordCard(card).Render(r.Context(), w)
		return
	}
	if !user.HasPassword() {
		// Their first one: every form on the page asks for it from now on.
		w.Header().Set("HX-Redirect", "/user/profile?notice="+noticePasswordSet)
		w.WriteHeader(http.StatusOK)
		return
	}

	card.Feedback, card.IsError = "Password changed successfully. You were signed out on all other devices.", false
	_ = userpage.PasswordCard(card).Render(r.Context(), w)
}

// ReplacePasswordPage renders GET /user/password: users who signed in with a
// password an administrator chose land here (FR-182).
func (c *PageUserController) ReplacePasswordPage(w http.ResponseWriter, r *http.Request) {
	if !middleware.UserFromContext(r.Context()).MustChangePassword {
		http.Redirect(w, r, "/user/profile", http.StatusSeeOther)
		return
	}
	renderReplacePassword(w, r, http.StatusOK, "")
}

// ReplacePassword handles POST /user/password. The session it is made from
// stays; a pending two-factor setup follows on the next page.
func (c *PageUserController) ReplacePassword(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	if !user.MustChangePassword {
		http.Redirect(w, r, "/user/profile", http.StatusSeeOther)
		return
	}
	newPassword := r.FormValue("new_password")
	if newPassword != r.FormValue("confirm_password") {
		renderReplacePassword(w, r, http.StatusUnprocessableEntity, "The new passwords do not match.")
		return
	}
	if err := c.user.ChangePassword(r.Context(), user.ID, r.FormValue("old_password"), newPassword, currentSessionID(r)); err != nil {
		renderReplacePassword(w, r, http.StatusUnprocessableEntity, errorText(err))
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func renderReplacePassword(w http.ResponseWriter, r *http.Request, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = login.ReplacePasswordPage(middleware.CSRFTokenFromContext(r.Context()), message).Render(r.Context(), w)
}

// RequestDeletion handles POST /user/profile/delete.
func (c *PageUserController) RequestDeletion(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())

	if err := c.user.RequestDeletion(r.Context(), user.ID, r.FormValue("password")); err != nil {
		// Plain text with 422: htmx-errors.js shows it as a toast.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(errorText(err)))
		return
	}

	w.Header().Set("HX-Redirect", "/login")
	w.WriteHeader(http.StatusOK)
}

// Tokens renders GET /user/tokens.
func (c *PageUserController) Tokens(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	csrfToken := middleware.CSRFTokenFromContext(r.Context())

	form := c.tokenForm(r, user)
	form.Grants = access.FullAccess()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = userpage.TokensPage(userpage.TokensProps{
		Meta: templates.PageMeta{
			Title:     "API Tokens",
			CSRFToken: csrfToken,
		},
		DisplayName: user.DisplayName,
		IsAdmin:     user.IsAdmin,
		Tokens:      c.tokenViews(r, user),
		Form:        form,
		CLI: userpage.CLIProps{
			ServerURL: c.serverURL(r),
			Release:   buildinfo.Release(),
			Version:   buildinfo.String(),
		},
	}).Render(r.Context(), w)
}

// tokenViews lists the user's tokens for display.
func (c *PageUserController) tokenViews(r *http.Request, user *model.User) []userpage.TokenView {
	pats, err := c.pat.List(r.Context(), user.ID)
	if err != nil {
		pats = nil
	}
	now := time.Now().UTC()
	views := make([]userpage.TokenView, 0, len(pats))
	for _, p := range pats {
		expired := false
		if p.ExpiresAt != "" {
			if t, err := time.Parse(time.RFC3339, p.ExpiresAt); err == nil {
				expired = now.After(t)
			}
		}
		views = append(views, userpage.TokenView{Token: p, IsExpired: expired})
	}
	return views
}

// tokenForm prepares the create token form: the products the user can
// restrict a token to and the instance's lifetime limit.
func (c *PageUserController) tokenForm(r *http.Request, user *model.User) userpage.CreateTokenFormProps {
	form := userpage.CreateTokenFormProps{IsAdmin: user.IsAdmin, Grants: access.Grants{}, Confirm: c.confirmProps(r, user)}
	if products, err := c.product.ListWithRoles(r.Context(), user); err == nil {
		for _, p := range products {
			form.Products = append(form.Products, userpage.ProductOption{ID: p.Product.ID, Name: p.Product.Name})
		}
	}
	if days := c.pat.MaxLifetimeDays(r.Context()); days > 0 {
		form.MaxLifetimeDays = days
		form.MaxExpiry = time.Now().UTC().AddDate(0, 0, days).Format(time.DateOnly)
	}
	return form
}

// CreateToken handles POST /user/tokens.
func (c *PageUserController) CreateToken(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}

	form := c.tokenForm(r, user)
	form.Name = r.FormValue("name")
	form.ExpiresAt = r.FormValue("expires_at")
	form.RoleCap = r.FormValue("role_cap")
	form.RestrictProducts = r.FormValue("products_mode") == "selected"
	selected := r.Form["product_ids"]
	for i := range form.Products {
		form.Products[i].Selected = slices.Contains(selected, form.Products[i].ID)
	}

	in := service.CreatePATInput{Name: form.Name, RoleCap: form.RoleCap, Grants: access.Grants{},
		Password: r.FormValue("password")}
	var formErr string
	for _, sc := range access.AllScopes {
		level, err := access.ParseLevel(r.FormValue("scope_" + string(sc)))
		if err != nil {
			formErr = errorText(err)
			continue
		}
		if level > access.None {
			in.Grants[sc] = level
		}
	}
	form.Grants = in.Grants
	if form.ExpiresAt != "" {
		in.ExpiresAt = form.ExpiresAt + "T23:59:59Z"
	}
	if form.RestrictProducts {
		in.ProductsRestricted = true
		in.ProductIDs = selected
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	switch {
	case form.Name == "":
		formErr = "Token name is required."
	case formErr == "" && len(in.Grants) == 0:
		formErr = "Grant the token at least one scope."
	}
	if formErr != "" {
		form.Error = formErr
		_ = userpage.CreateTokenForm(form).Render(r.Context(), w)
		return
	}

	result, err := c.pat.Create(r.Context(), user, in)
	if err != nil {
		msg := strings.TrimPrefix(errorText(err), service.ErrForbidden.Error()+": ")
		if msg != "" {
			msg = strings.ToUpper(msg[:1]) + msg[1:] + "."
		}
		form.Error = msg
		_ = userpage.CreateTokenForm(form).Render(r.Context(), w)
		return
	}

	_ = userpage.TokenCreated(result.RawToken).Render(r.Context(), w)
}

// RevokeToken handles DELETE /user/tokens/{id}.
func (c *PageUserController) RevokeToken(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	tokenID := r.PathValue("id")

	if err := c.pat.Revoke(r.Context(), user.ID, tokenID); err != nil {
		http.Error(w, errorText(err), http.StatusBadRequest)
		return
	}

	// Return updated token table.
	views := c.tokenViews(r, user)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = userpage.TokenTableBody(views).Render(r.Context(), w)
}
