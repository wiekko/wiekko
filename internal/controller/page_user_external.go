// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"log/slog"
	"net/http"

	"wiekko.net/internal/middleware"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
	userpage "wiekko.net/web/templates/pages/user"
)

// WithExternal lets users connect their account to an external sign-in
// provider (FR-184).
func (c *PageUserController) WithExternal(external *service.ExternalAuthService, cookieSecure bool) *PageUserController {
	c.external, c.cookieSecure = external, cookieSecure
	return c
}

// confirmProps says how the user confirms something sensitive.
func (c *PageUserController) confirmProps(r *http.Request, user *model.User) userpage.ConfirmProps {
	p := userpage.ConfirmProps{HasPassword: user.HasPassword()}
	if p.HasPassword {
		return p
	}
	if connected, err := c.external.Connection(r.Context(), user); err == nil && connected != nil {
		p.Provider = c.external.Name()
		p.Confirmed = c.external.Confirmed(r.Context(), user)
	}
	return p
}

func (c *PageUserController) providerCard(r *http.Request, user *model.User) userpage.ProviderCardProps {
	p := userpage.ProviderCardProps{Name: c.external.Name(), Confirm: c.confirmProps(r, user)}
	connected, err := c.external.Connection(r.Context(), user)
	if err != nil {
		p.Feedback, p.IsError = errorText(err), true
	}
	if connected != nil {
		p.ConnectedAt = connected.CreatedAt
	}
	return p
}

// ConnectProvider handles POST /user/profile/provider/connect.
func (c *PageUserController) ConnectProvider(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	c.leaveForProvider(w, r, service.ExternalStart{
		Purpose: model.ExternalFlowConnect, User: user, Password: r.FormValue("password"),
	})
}

// ConfirmAtProvider handles POST /user/profile/provider/confirm: users without
// a password sign in at the provider again instead of entering one.
func (c *PageUserController) ConfirmAtProvider(w http.ResponseWriter, r *http.Request) {
	returnTo := "/user/profile"
	if r.FormValue("return_to") == "tokens" {
		returnTo = "/user/tokens"
	}
	c.leaveForProvider(w, r, service.ExternalStart{
		Purpose: model.ExternalFlowConfirm, User: middleware.UserFromContext(r.Context()), ReturnTo: returnTo,
	})
}

func (c *PageUserController) leaveForProvider(w http.ResponseWriter, r *http.Request, in service.ExternalStart) {
	in.ClientIP = clientIP(r)
	trip, err := c.external.Begin(r.Context(), in)
	if err != nil {
		message, _ := externalMessage(w, r, err, c.external.Name())
		if in.Purpose == model.ExternalFlowConfirm {
			// Asked for in several places; htmx-errors.js shows it as a toast.
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(message))
			return
		}
		card := c.providerCard(r, in.User)
		card.Feedback, card.IsError = message, true
		c.renderProviderCard(w, r, card)
		return
	}
	setExternalCookie(w, trip.Token, c.cookieSecure)
	w.Header().Set("HX-Redirect", trip.URL)
	w.WriteHeader(http.StatusOK)
}

// DisconnectProvider handles POST /user/profile/provider/disconnect.
func (c *PageUserController) DisconnectProvider(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	err := c.external.Disconnect(r.Context(), user.ID)
	card := c.providerCard(r, user)
	if err != nil {
		card.Feedback, _ = externalMessage(w, r, err, c.external.Name())
		card.IsError = true
	} else {
		slog.Info("external sign-in disconnected", "user_id", user.ID)
		card.Feedback = "Your account is no longer connected."
	}
	c.renderProviderCard(w, r, card)
}

func (c *PageUserController) renderProviderCard(w http.ResponseWriter, r *http.Request, card userpage.ProviderCardProps) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = userpage.ProviderCard(card).Render(r.Context(), w)
}
