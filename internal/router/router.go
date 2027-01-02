// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"cmp"
	"net/http"
	"net/netip"

	"wiekko.net/internal/config"
	"wiekko.net/internal/controller"
	"wiekko.net/internal/middleware"
	"wiekko.net/internal/service"
	"wiekko.net/web/templates"
)

// Options are the settings the HTTP layer needs besides the services.
type Options struct {
	// CookieSecure says the server is reached over HTTPS: cookies are marked
	// Secure and HSTS is sent.
	CookieSecure bool
	// DevMode mounts the component catalogue.
	DevMode bool
	// MaxUploadBytes is the largest accepted attachment.
	MaxUploadBytes int64
	// MaxImportBytes is the largest accepted product import (FR-179).
	MaxImportBytes int64
	// TrustedProxies are the addresses whose X-Forwarded-For header is
	// believed (see middleware.ClientIP).
	TrustedProxies []netip.Prefix
	// PublicURL is the address users reach the server at, if configured.
	PublicURL string
	// Legal are the operator's imprint and privacy notice, if configured.
	Legal templates.LegalLinks
}

// New creates the top-level HTTP handler with all routes and middleware applied.
func New(svc *service.Services, opts Options) (http.Handler, error) {
	mux := http.NewServeMux()

	crossOrigin, err := middleware.CrossOrigin(opts.PublicURL)
	if err != nil {
		return nil, err
	}

	mountStatic(mux)
	mountPages(mux, svc, opts.CookieSecure, opts.MaxUploadBytes, opts.PublicURL)
	mountAPIv1(mux, svc, opts.CookieSecure)

	if opts.DevMode {
		dev := controller.NewDevController()
		mux.HandleFunc("GET /dev/catalogue", dev.Catalogue)
	}

	stack := middleware.Chain(
		middleware.RequestID,
		middleware.ClientIP(opts.TrustedProxies),
		middleware.Logging,
		middleware.Recovery,
		middleware.SecurityHeaders(opts.CookieSecure),
		crossOrigin,
		middleware.LimitBody(opts.MaxUploadBytes, cmp.Or(opts.MaxImportBytes, config.DefaultMaxImportBytes)),
		middleware.Authenticate(svc.Auth, svc.Auth),
		// Before the 2FA rules: a password someone else knows is replaced first.
		middleware.RequirePasswordChange,
		middleware.RequireTwoFactorEnrollment(svc.TwoFactor),
		withLegalLinks(opts.Legal),
	)

	return stack(mux), nil
}

// withLegalLinks hands the imprint and privacy links to the templates.
func withLegalLinks(links templates.LegalLinks) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if !links.Any() {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(templates.WithLegalLinks(r.Context(), links)))
		})
	}
}
