// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"wiekko.net/internal/httputil"
	"wiekko.net/internal/middleware"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
	"wiekko.net/web/templates"
	admin "wiekko.net/web/templates/pages/admin"
)

// PageAdminController handles admin page routes.
type PageAdminController struct {
	user       *service.UserService
	setting    *service.SettingService
	invitation *service.InvitationService
	twoFactor  *service.TwoFactorService
	audit      *service.AuditService
	product    *service.ProductService
}

// NewPageAdmin creates a PageAdminController.
func NewPageAdmin(user *service.UserService, setting *service.SettingService, invitation *service.InvitationService, twoFactor *service.TwoFactorService, audit *service.AuditService, product *service.ProductService) *PageAdminController {
	return &PageAdminController{user: user, setting: setting, invitation: invitation, twoFactor: twoFactor, audit: audit, product: product}
}

// NewUser renders GET /admin/users/new (FR-182).
func (c *PageAdminController) NewUser(w http.ResponseWriter, r *http.Request) {
	c.renderNewUser(w, r, http.StatusOK, admin.NewUserProps{})
}

// CreateUser handles POST /admin/users: it creates an account with an initial
// password and opens the new user's page.
func (c *PageAdminController) CreateUser(w http.ResponseWriter, r *http.Request) {
	// The form comes back without the password after a mistake.
	props := admin.NewUserProps{
		Username: r.FormValue("username"), Email: r.FormValue("email"), Name: r.FormValue("display_name"),
	}
	password := r.FormValue("password")
	if password != r.FormValue("password_confirm") {
		props.Error = "The passwords do not match."
		c.renderNewUser(w, r, http.StatusUnprocessableEntity, props)
		return
	}
	user, err := c.user.AdminCreateUser(r.Context(), middleware.UserFromContext(r.Context()), service.RegisterInput{
		Username:    props.Username,
		Email:       props.Email,
		DisplayName: props.Name,
		Password:    password,
	})
	if err != nil {
		props.Error = errorText(err)
		c.renderNewUser(w, r, http.StatusUnprocessableEntity, props)
		return
	}
	logAdminAction(r, "create user", user.ID)
	http.Redirect(w, r, "/admin/users/"+user.ID, http.StatusSeeOther)
}

func (c *PageAdminController) renderNewUser(w http.ResponseWriter, r *http.Request, status int, props admin.NewUserProps) {
	user := middleware.UserFromContext(r.Context())
	props.Meta = templates.PageMeta{Title: "Create User", CSRFToken: middleware.CSRFTokenFromContext(r.Context())}
	props.DisplayName, props.IsAdmin = user.DisplayName, user.IsAdmin
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = admin.NewUserPage(props).Render(r.Context(), w)
}

// GetUser renders GET /admin/users/{id}.
func (c *PageAdminController) GetUser(w http.ResponseWriter, r *http.Request) {
	currentUser := middleware.UserFromContext(r.Context())
	csrfToken := middleware.CSRFTokenFromContext(r.Context())

	targetID := r.PathValue("id")
	target, err := c.user.GetByID(r.Context(), targetID)
	if err != nil {
		http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
		return
	}

	actions, err := c.userActions(r, target, currentUser)
	if err != nil {
		http.Error(w, errorText(err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = admin.UserDetailPage(admin.UserDetailProps{
		Meta: templates.PageMeta{
			Title:     target.Username,
			CSRFToken: csrfToken,
		},
		DisplayName: currentUser.DisplayName,
		IsAdmin:     currentUser.IsAdmin,
		Target:      target,
		Actions:     actions,
	}).Render(r.Context(), w)
}

// ApproveUser handles POST /admin/users/{id}/approve.
func (c *PageAdminController) ApproveUser(w http.ResponseWriter, r *http.Request) {
	currentUser := middleware.UserFromContext(r.Context())
	targetID := r.PathValue("id")

	if err := c.user.AdminApproveUser(r.Context(), targetID); err != nil {
		c.renderActionsCard(w, r, targetID, currentUser, errorText(err))
		return
	}
	logAdminAction(r, "approve user", targetID)

	c.renderActionsCard(w, r, targetID, currentUser, "")
}

// LockUser handles POST /admin/users/{id}/lock.
func (c *PageAdminController) LockUser(w http.ResponseWriter, r *http.Request) {
	currentUser := middleware.UserFromContext(r.Context())
	targetID := r.PathValue("id")

	if err := c.user.AdminLockUser(r.Context(), targetID); err != nil {
		c.renderActionsCard(w, r, targetID, currentUser, errorText(err))
		return
	}
	logAdminAction(r, "lock user", targetID)
	orphaned, err := c.user.SoleOwnerProducts(r.Context(), targetID)
	if err != nil {
		slog.Error("list products without an active owner", "err", err)
	}
	logOrphanedProducts(orphaned, targetID)

	c.renderActionsCard(w, r, targetID, currentUser, "")
}

// UnlockUser handles POST /admin/users/{id}/unlock.
func (c *PageAdminController) UnlockUser(w http.ResponseWriter, r *http.Request) {
	currentUser := middleware.UserFromContext(r.Context())
	targetID := r.PathValue("id")

	if err := c.user.AdminUnlockUser(r.Context(), targetID); err != nil {
		c.renderActionsCard(w, r, targetID, currentUser, errorText(err))
		return
	}
	logAdminAction(r, "unlock user", targetID)

	c.renderActionsCard(w, r, targetID, currentUser, "")
}

// GrantAdmin handles POST /admin/users/{id}/grant-admin (FR-181).
func (c *PageAdminController) GrantAdmin(w http.ResponseWriter, r *http.Request) {
	c.setAdmin(w, r, true)
}

// WithdrawAdmin handles POST /admin/users/{id}/withdraw-admin (FR-181).
func (c *PageAdminController) WithdrawAdmin(w http.ResponseWriter, r *http.Request) {
	c.setAdmin(w, r, false)
}

func (c *PageAdminController) setAdmin(w http.ResponseWriter, r *http.Request, isAdmin bool) {
	currentUser := middleware.UserFromContext(r.Context())
	targetID := r.PathValue("id")

	changed, err := c.user.AdminSetAdmin(r.Context(), currentUser, targetID, isAdmin)
	if err != nil {
		c.renderActionsCard(w, r, targetID, currentUser, errorText(err))
		return
	}
	if changed {
		logAdminAction(r, adminRoleAction(isAdmin), targetID)
	}
	if !isAdmin && targetID == currentUser.ID {
		// This page is closed to them from now on.
		w.Header().Set("HX-Redirect", "/")
	} else {
		// The badge in the page header changes along with the actions.
		w.Header().Set("HX-Refresh", "true")
	}
	w.WriteHeader(http.StatusOK)
}

// SetPassword handles POST /admin/users/{id}/password.
func (c *PageAdminController) SetPassword(w http.ResponseWriter, r *http.Request) {
	currentUser := middleware.UserFromContext(r.Context())
	targetID := r.PathValue("id")
	isSelf := targetID == currentUser.ID
	password := r.FormValue("password")

	if password == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = admin.PasswordResetForm(targetID, isSelf, "Password is required.").Render(r.Context(), w)
		return
	}

	if err := c.user.AdminSetPassword(r.Context(), currentUser, targetID, password, currentSessionID(r)); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = admin.PasswordResetForm(targetID, isSelf, errorText(err)).Render(r.Context(), w)
		return
	}
	logAdminAction(r, "set password", targetID)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = admin.PasswordResetSuccess(isSelf).Render(r.Context(), w)
}

// ResetTwoFactor handles POST /admin/users/{id}/2fa/reset: it removes the
// user's TOTP setup and recovery codes, e.g. after a lost phone.
func (c *PageAdminController) ResetTwoFactor(w http.ResponseWriter, r *http.Request) {
	currentUser := middleware.UserFromContext(r.Context())
	targetID := r.PathValue("id")

	if err := c.twoFactor.AdminReset(r.Context(), targetID); err != nil {
		c.renderActionsCard(w, r, targetID, currentUser, errorText(err))
		return
	}
	slog.Warn("two-factor authentication reset by administrator", "user_id", targetID, "admin_id", currentUser.ID)
	c.renderActionsCardWith(w, r, targetID, currentUser, "Two-factor authentication has been reset.", "")
}

// DeleteUser handles DELETE /admin/users/{id}.
func (c *PageAdminController) DeleteUser(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")

	orphaned, err := c.user.SoleOwnerProducts(r.Context(), targetID)
	if err != nil {
		http.Error(w, errorText(err), http.StatusInternalServerError)
		return
	}
	if err := c.user.AdminDeleteUser(r.Context(), targetID); err != nil {
		http.Error(w, errorText(err), http.StatusBadRequest)
		return
	}
	logAdminAction(r, "delete user", targetID)
	logOrphanedProducts(orphaned, targetID)

	w.Header().Set("HX-Redirect", "/admin/users")
	w.WriteHeader(http.StatusOK)
}

// renderActionsCard re-fetches the target user and renders the actions card
// fragment, with the error that kept an action from working, if any.
func (c *PageAdminController) renderActionsCard(w http.ResponseWriter, r *http.Request, targetID string, currentUser *model.User, errMsg string) {
	c.renderActionsCardWith(w, r, targetID, currentUser, "", errMsg)
}

func (c *PageAdminController) renderActionsCardWith(w http.ResponseWriter, r *http.Request, targetID string, currentUser *model.User, notice, errMsg string) {
	target, err := c.user.GetByID(r.Context(), targetID)
	if err != nil {
		http.Error(w, errorText(err), http.StatusInternalServerError)
		return
	}

	actions, err := c.userActions(r, target, currentUser)
	if err != nil {
		http.Error(w, errorText(err), http.StatusInternalServerError)
		return
	}
	actions.Notice, actions.Error = notice, errMsg

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = admin.ActionsCard(actions).Render(r.Context(), w)
}

// userActions collects what decides which actions the user page offers.
func (c *PageAdminController) userActions(r *http.Request, target, currentUser *model.User) (admin.ActionsProps, error) {
	props := admin.ActionsProps{Target: target, IsSelf: currentUser.ID == target.ID}
	var err error
	if props.SoleOwnerOf, err = c.user.SoleOwnerProducts(r.Context(), target.ID); err != nil {
		return props, err
	}
	props.LastAdmin, err = c.user.IsLastAdmin(r.Context(), target)
	return props, err
}

// Settings renders GET /admin/settings.
func (c *PageAdminController) Settings(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	csrfToken := middleware.CSRFTokenFromContext(r.Context())

	settings, err := c.setting.GetAll(r.Context())
	if err != nil {
		settings = make(map[string]string)
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = admin.SettingsPage(admin.SettingsProps{
		Meta: templates.PageMeta{
			Title:     "Instance Settings",
			CSRFToken: csrfToken,
		},
		DisplayName: user.DisplayName,
		IsAdmin:     user.IsAdmin,
		Settings:    settings,
	}).Render(r.Context(), w)
}

// UpdateSetting handles PATCH /admin/settings.
func (c *PageAdminController) UpdateSetting(w http.ResponseWriter, r *http.Request) {
	key := r.FormValue("key")
	value := r.FormValue("value")

	if key == "" {
		http.Error(w, "Missing key", http.StatusBadRequest)
		return
	}

	if err := c.setting.Update(r.Context(), map[string]string{key: value}); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, service.ErrInvalidSetting) {
			status = http.StatusBadRequest
		}
		http.Error(w, errorText(err), status)
		return
	}
	logAdminAction(r, "change setting", "", "setting", key, "value", value)

	// Return the updated toggle/input element.
	checked := value == "true"
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	// Determine which kind of setting this is based on value type.
	// If it's "true" or "false", it's a toggle; otherwise it's a number input.
	if value == "true" || value == "false" {
		label, description := settingMeta(key)
		_ = admin.SettingToggle(key, label, description, checked).Render(r.Context(), w)
	} else {
		label, description := settingMeta(key)
		_ = admin.SettingNumber(admin.NumberSetting(key, label, description, value)).Render(r.Context(), w)
	}
}

// CreateInvitation handles POST /admin/invitations.
func (c *PageAdminController) CreateInvitation(w http.ResponseWriter, r *http.Request) {
	currentUser := middleware.UserFromContext(r.Context())
	email := r.FormValue("email")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if email == "" {
		_ = admin.InviteResult("Email is required.", "", false).Render(r.Context(), w)
		return
	}
	delivery, ok := invitationDelivery(r.FormValue("delivery"))
	if !ok {
		_ = admin.InviteResult("Choose how to deliver the invitation.", "", false).Render(r.Context(), w)
		return
	}

	if delivery == service.InvitationDeliveryEmail {
		if _, err := c.invitation.Send(r.Context(), currentUser, email, "", ""); err != nil {
			_ = admin.InviteResult(invitationErrorText(err), "", false).Render(r.Context(), w)
			return
		}
		_ = admin.InviteSentResult(strings.TrimSpace(email)).Render(r.Context(), w)
		return
	}

	result, err := c.invitation.Create(r.Context(), currentUser, email, "", "")
	if err != nil {
		_ = admin.InviteResult(errorText(err), "", false).Render(r.Context(), w)
		return
	}
	_ = admin.InviteResult("", c.invitation.AcceptURL(result.RawToken, httputil.RequestBaseURL(r)), true).Render(r.Context(), w)
}

// DeleteInvitation handles DELETE /admin/invitations/{id}.
func (c *PageAdminController) DeleteInvitation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if err := c.invitation.Delete(r.Context(), id); err != nil {
		http.Error(w, errorText(err), http.StatusBadRequest)
		return
	}

	// Return empty response — htmx will delete the row via hx-swap="delete".
	w.WriteHeader(http.StatusOK)
}

func userStatusBadge(u *model.User) (string, string) {
	switch u.Status {
	case model.UserStatusActive:
		return "Active", "green"
	case model.UserStatusPendingApproval:
		return "Pending", "yellow"
	case model.UserStatusLocked:
		return "Locked", "red"
	case model.UserStatusDeletionRequested:
		return "Deletion Requested", "red"
	default:
		return u.Status, "gray"
	}
}

func settingMeta(key string) (label, description string) {
	switch key {
	case "self_registration_enabled":
		return "Self-Registration", "Allow users to register without an invitation link."
	case "moderation_enabled":
		return "Moderation", "Require admin approval for self-registered accounts."
	case "product_creation_enabled":
		return "Product Creation", "Allow non-admin users to create new products."
	case "2fa_enforced", "2fa_enforced_admins", "2fa_enforced_owner",
		"2fa_enforced_developer", "2fa_enforced_tester", "2fa_enforced_viewer":
		return admin.TwoFactorSettingLabel(key), admin.TwoFactorSettingDescription(key)
	case "password_min_length":
		return "Minimum Length", ""
	case "pat_max_lifetime_days":
		return "Maximum Token Lifetime (days)", "Personal access tokens must expire within this many days. 0 allows tokens without expiry."
	case "password_require_uppercase":
		return "Require Uppercase", "At least one uppercase letter."
	case "password_require_lowercase":
		return "Require Lowercase", "At least one lowercase letter."
	case "password_require_digit":
		return "Require Digit", "At least one numeric digit."
	case "password_require_special":
		return "Require Special Character", "At least one special character."
	default:
		return key, ""
	}
}
