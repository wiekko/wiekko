// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"errors"
	"log/slog"
	"net/http"

	"wiekko.net/internal/httputil"
	"wiekko.net/internal/middleware"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

// ExternalController handles the API endpoints for the connection to an
// external sign-in provider (FR-184). Signing in there takes a browser, so
// connecting and confirming return the address to open in the browser that
// holds the session.
type ExternalController struct {
	external     *service.ExternalAuthService
	cookieSecure bool
}

// NewExternal creates an ExternalController.
func NewExternal(external *service.ExternalAuthService, cookieSecure bool) *ExternalController {
	return &ExternalController{external: external, cookieSecure: cookieSecure}
}

// Status handles GET /user/me/external-sign-in.
func (c *ExternalController) Status(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	connected, err := c.external.Connection(r.Context(), user)
	if err != nil {
		c.writeError(w, r, err)
		return
	}
	resp := map[string]any{
		"available":    c.external.Enabled(),
		"connected":    connected != nil,
		"has_password": user.HasPassword(),
		"confirmed":    c.external.Confirmed(r.Context(), user),
	}
	if c.external.Enabled() {
		resp["provider"] = c.external.Name()
	}
	if connected != nil {
		resp["connected_at"] = connected.CreatedAt
	}
	httputil.JSON(w, http.StatusOK, resp)
}

// Connect handles POST /user/me/external-sign-in/connect.
func (c *ExternalController) Connect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if r.ContentLength != 0 && !httputil.DecodeJSON(w, r, &req) {
		return
	}
	c.begin(w, r, service.ExternalStart{Purpose: model.ExternalFlowConnect, Password: req.Password})
}

// Confirm handles POST /user/me/external-sign-in/confirm.
func (c *ExternalController) Confirm(w http.ResponseWriter, r *http.Request) {
	c.begin(w, r, service.ExternalStart{Purpose: model.ExternalFlowConfirm, ReturnTo: "/user/profile"})
}

func (c *ExternalController) begin(w http.ResponseWriter, r *http.Request, in service.ExternalStart) {
	in.User = middleware.UserFromContext(r.Context())
	in.ClientIP = clientIP(r)
	trip, err := c.external.Begin(r.Context(), in)
	if err != nil {
		c.writeError(w, r, err)
		return
	}
	setExternalCookie(w, trip.Token, c.cookieSecure)
	httputil.JSON(w, http.StatusOK, map[string]any{
		"authorization_url": trip.URL,
		"expires_in":        int(service.ExternalFlowTTL.Seconds()),
	})
}

// Disconnect handles DELETE /user/me/external-sign-in.
func (c *ExternalController) Disconnect(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	if err := c.external.Disconnect(r.Context(), user.ID); err != nil {
		c.writeError(w, r, err)
		return
	}
	slog.Info("external sign-in disconnected", "user_id", user.ID)
	httputil.JSON(w, http.StatusOK, map[string]bool{"connected": false})
}

var externalErrorCodes = map[error]string{
	service.ErrSessionRequired:          "SESSION_REQUIRED",
	service.ErrConfirmationRequired:     "CONFIRMATION_REQUIRED",
	service.ErrIncorrectPassword:        "INVALID_PASSWORD",
	service.ErrPasswordRequired:         "INVALID_PASSWORD",
	service.ErrExternalOnlyWayIn:        "ONLY_WAY_TO_SIGN_IN",
	service.ErrExternalAlreadyConnected: "ALREADY_CONNECTED",
	service.ErrExternalNotConnected:     "NOT_CONNECTED",
}

func (c *ExternalController) writeError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, service.ErrExternalDisabled) {
		httputil.Error(w, http.StatusNotFound, "NOT_AVAILABLE", sentence(err.Error()))
		return
	}
	code := "EXTERNAL_SIGN_IN_FAILED"
	for known, name := range externalErrorCodes {
		if errors.Is(err, known) {
			code = name
		}
	}
	message, status := externalMessage(w, r, err, c.external.Name())
	httputil.Error(w, status, code, message)
}
