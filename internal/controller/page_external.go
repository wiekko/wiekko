// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"wiekko.net/internal/auth"
	"wiekko.net/internal/middleware"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
	login "wiekko.net/web/templates/pages/login"
)

// PageExternalController serves the public side of signing in through an
// external provider (FR-184): the way there, the way back, and choosing a
// username for a new account.
type PageExternalController struct {
	external *service.ExternalAuthService
	login    *PageLoginController
	register *PageRegisterController
}

// NewPageExternal creates a PageExternalController.
func NewPageExternal(external *service.ExternalAuthService, login *PageLoginController, register *PageRegisterController) *PageExternalController {
	return &PageExternalController{external: external, login: login, register: register}
}

const (
	externalCookieName   = "wiekko_oidc"
	externalCookiePath   = "/login/oidc"
	externalRegisterPath = "/login/oidc/register"
)

// setExternalCookie ties a trip to the provider to this browser. Unlike the
// session cookie it has to be SameSite=Lax, since the browser comes back from
// another site. It opens nothing: all it does is let the trip be finished.
func setExternalCookie(w http.ResponseWriter, token string, secure bool) {
	c := &http.Cookie{
		Name:     externalCookieName,
		Value:    token,
		Path:     externalCookiePath,
		MaxAge:   int(service.ExternalFlowTTL.Seconds()),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
	if token == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

func externalToken(r *http.Request) string {
	c, err := r.Cookie(externalCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// Start handles GET /login/oidc. It is a link and not a form, because the
// content security policy lets no form lead to another site.
func (c *PageExternalController) Start(w http.ResponseWriter, r *http.Request) {
	if middleware.UserFromContext(r.Context()) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	c.start(w, r, service.ExternalStart{Purpose: model.ExternalFlowLogin})
}

// StartInvite handles GET /accept-invite/{token}/oidc.
func (c *PageExternalController) StartInvite(w http.ResponseWriter, r *http.Request) {
	c.start(w, r, service.ExternalStart{Purpose: model.ExternalFlowInvite, InvitationToken: r.PathValue("token")})
}

func (c *PageExternalController) start(w http.ResponseWriter, r *http.Request, in service.ExternalStart) {
	w.Header().Set("Cache-Control", "no-store")
	in.ClientIP = clientIP(r)
	trip, err := c.external.Begin(r.Context(), in)
	if err != nil {
		if isInvitationError(err) {
			c.register.renderInvitationError(w, r, err)
			return
		}
		if errors.Is(err, service.ErrExternalDisabled) {
			http.NotFound(w, r)
			return
		}
		message, status := externalMessage(w, r, err, c.external.Name())
		// The password form is right there as the other way in.
		c.login.renderLoginErrorStatus(w, r, message, status)
		return
	}
	setExternalCookie(w, trip.Token, c.login.cookieSecure)
	http.Redirect(w, r, trip.URL, http.StatusSeeOther)
}

// Callback handles GET /login/oidc/callback, where the provider sends the
// browser back to.
func (c *PageExternalController) Callback(w http.ResponseWriter, r *http.Request) {
	// The address of this page holds the code.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	q := r.URL.Query()
	res, err := c.external.Finish(r.Context(), externalToken(r), service.ExternalAnswer{
		State: q.Get("state"), Code: q.Get("code"), Error: q.Get("error"), Issuer: q.Get("iss"),
	}, clientIP(r), r.UserAgent())
	if res.Purpose != "" {
		setExternalCookie(w, res.RegisterToken, c.login.cookieSecure)
	}
	if err != nil {
		message, status := externalMessage(w, r, err, c.external.Name())
		title, href, label := "Sign-in failed", "/login", "Go to sign in"
		switch res.Purpose {
		case model.ExternalFlowConnect:
			title, href, label = "Your account was not connected", "/user/profile", "Back to your profile"
		case model.ExternalFlowConfirm:
			title, href, label = "Not confirmed", res.ReturnTo, "Back"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_ = login.ExternalFailedPage(title, message, href, label).Render(r.Context(), w)
		return
	}

	target := "/"
	switch {
	case res.RegisterToken != "":
		target = externalRegisterPath
	case res.Login != nil && res.Login.TOTPRequired:
		c.login.setChallengeCookie(w, res.Login.ChallengeToken)
		target = "/login/totp"
	case res.Login != nil:
		c.login.setSessionCookie(w, res.Login.SessionID)
	case res.Purpose == model.ExternalFlowConnect:
		target = "/user/profile?notice=" + noticeProviderConnected
	case res.Purpose == model.ExternalFlowConfirm:
		target = res.ReturnTo + "?notice=" + noticeProviderConfirmed
	}
	// Not a redirect: the browser would count it as part of the trip that began
	// at the provider, and not send the SameSite=Strict session cookie along. A
	// page of our own that moves on starts a new one.
	w.Header().Set("Refresh", "0; url="+target)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = login.ContinuePage(target).Render(r.Context(), w)
}

// ShowRegister handles GET /login/oidc/register.
func (c *PageExternalController) ShowRegister(w http.ResponseWriter, r *http.Request) {
	reg, err := c.external.Registration(r.Context(), externalToken(r))
	if err != nil {
		c.registerFailed(w, r, err)
		return
	}
	c.renderRegister(w, r, http.StatusOK, reg, login.RegisterFormProps{
		Username: reg.Username, Email: reg.Email, DisplayName: reg.DisplayName,
	})
}

// Register handles POST /login/oidc/register.
func (c *PageExternalController) Register(w http.ResponseWriter, r *http.Request) {
	token := externalToken(r)
	reg, err := c.external.Registration(r.Context(), token)
	if err != nil {
		c.registerFailed(w, r, err)
		return
	}
	props := formValues(r, "")
	if reg.Invitation != nil && reg.Invitation.Email != "" {
		props.Email = reg.Email
	}
	user, signedIn, err := c.external.Register(r.Context(), token, service.RegisterInput{
		Username: props.Username, Email: props.Email, DisplayName: props.DisplayName, ClientIP: clientIP(r),
	}, clientIP(r), r.UserAgent())
	switch {
	case err == nil:
	case user != nil:
		// The account is there, only the session is not.
		slog.ErrorContext(r.Context(), "sign-in after account creation failed", "err", err)
		setExternalCookie(w, "", c.login.cookieSecure)
		redirect(w, r, "/login")
		return
	case isInvitationError(err), errors.Is(err, service.ErrExternalExpired), errors.Is(err, service.ErrExternalTaken):
		c.registerFailed(w, r, err)
		return
	default:
		props.Error = publicAccountError(r, err)
		c.renderRegister(w, r, http.StatusUnprocessableEntity, reg, props)
		return
	}
	setExternalCookie(w, "", c.login.cookieSecure)
	if signedIn == nil {
		c.register.renderPendingApproval(w, r)
		return
	}
	c.login.finishLogin(w, r, signedIn.SessionID)
}

func (c *PageExternalController) renderRegister(w http.ResponseWriter, r *http.Request, status int, reg *service.ExternalRegistration, props login.RegisterFormProps) {
	props.Action = externalRegisterPath
	props.NoPassword = true
	props.EmailLocked = reg.Invitation != nil && reg.Invitation.Email != ""
	intro := "You signed in with " + c.external.Name() + ". "
	if reg.Invitation != nil && reg.Invitation.ProductName != "" {
		intro += "You have been invited to join " + reg.Invitation.ProductName + " as " + reg.Invitation.Role + ". "
	}
	intro += "Choose a username to create your account; you will not need a password."
	c.register.renderForm(w, r, status, "Create your account", intro, props)
}

// registerFailed answers when the sign-up cannot go on.
func (c *PageExternalController) registerFailed(w http.ResponseWriter, r *http.Request, err error) {
	if isInvitationError(err) {
		c.register.renderInvitationError(w, r, err)
		return
	}
	if errors.Is(err, service.ErrExternalDisabled) {
		http.NotFound(w, r)
		return
	}
	message, status := externalMessage(w, r, err, c.external.Name())
	if r.Header.Get("HX-Request") == "true" {
		// htmx drops the body of a 4xx; replace the whole page.
		w.Header().Set("HX-Retarget", "body")
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = login.ExternalFailedPage("Sign-in failed", message, "/login", "Go to sign in").Render(r.Context(), w)
}

// externalErrors are meant for the person signing in, with the status of the
// answer.
var externalErrors = []struct {
	err    error
	status int
}{
	{service.ErrExternalExpired, http.StatusBadRequest},
	{service.ErrExternalCancelled, http.StatusBadRequest},
	{service.ErrExternalUnknownUser, http.StatusForbidden},
	{service.ErrExternalInactive, http.StatusForbidden},
	{service.ErrExternalTaken, http.StatusConflict},
	{service.ErrExternalHasAccount, http.StatusConflict},
	{service.ErrExternalAlreadyConnected, http.StatusConflict},
	{service.ErrExternalNotConnected, http.StatusConflict},
	{service.ErrExternalOnlyWayIn, http.StatusConflict},
	{service.ErrExternalOtherPerson, http.StatusForbidden},
	{service.ErrExternalNotFresh, http.StatusForbidden},
	{service.ErrSessionRequired, http.StatusForbidden},
	{service.ErrConfirmationRequired, http.StatusForbidden},
	{service.ErrPasswordRequired, http.StatusBadRequest},
	{service.ErrIncorrectPassword, http.StatusBadRequest},
}

// externalMessage turns an error of the external sign-in into a message and a
// status, and logs why it failed. The reasons hold no personal data and no
// secrets (SC-47).
func externalMessage(w http.ResponseWriter, r *http.Request, err error, provider string) (string, int) {
	log := slog.With("request_id", middleware.RequestIDFromContext(r.Context()))
	if wait, blocked := attemptsBlocked(err); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())))
		return "Too many sign-ins were started from your network. Try again in " + waitMinutes(wait) + ".", http.StatusTooManyRequests
	}
	for _, e := range externalErrors {
		if errors.Is(err, e.err) {
			log.Warn("external sign-in refused", "reason", e.err.Error())
			return sentence(e.err.Error()), e.status
		}
	}
	switch {
	case errors.Is(err, auth.ErrProviderUnavailable):
		log.Error("external sign-in provider does not work", "err", err)
		return sentence(provider + " cannot be reached at the moment. If you have a password, sign in with it, or try again later"), http.StatusServiceUnavailable
	case errors.Is(err, auth.ErrProviderAnswer):
		log.Warn("external sign-in refused", "reason", err.Error())
		return "The answer from " + provider + " could not be accepted. Please start again, and tell an administrator if it keeps happening.", http.StatusBadGateway
	}
	log.Error("external sign-in failed", "err", err)
	return internalErrorMessage, http.StatusInternalServerError
}

// sentence makes a sentence of an error text.
func sentence(s string) string {
	first, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(first)) + strings.TrimSuffix(s[n:], ".") + "."
}
