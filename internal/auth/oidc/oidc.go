// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

// Package oidc signs people in through an OpenID Connect provider such as
// Pocket ID (FR-184), with the authorization code flow and PKCE.
//
// Errors never contain what the provider said about a person, nor tokens or
// the client secret: callers log them (SC-47).
package oidc

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"wiekko.net/internal/auth"
	"wiekko.net/internal/config"
)

// CallbackPath is where the provider sends the browser back to.
const CallbackPath = "/login/oidc/callback"

const (
	requestTimeout = 10 * time.Second
	// discoveryTTL is short, so that a sign-in notices a provider that is down
	// and can say so, instead of sending the browser to a dead address.
	discoveryTTL = time.Minute
	// maxClaimLength bounds what is taken over from the provider.
	maxClaimLength = 255
)

// Provider is an auth.ExternalProvider for OpenID Connect.
type Provider struct {
	cfg         config.OIDCConfig
	redirectURL string
	client      *http.Client

	mu           sync.Mutex
	discovered   *gooidc.Provider
	discoveredAt time.Time
}

var _ auth.ExternalProvider = (*Provider)(nil)

// New creates a provider. publicURL is the address users reach Wiekko at. The
// provider is not contacted yet: Wiekko starts without it.
func New(cfg config.OIDCConfig, publicURL string) (*Provider, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("oidc: read certificate authorities: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("oidc: %s contains no PEM certificate", cfg.CAFile)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &Provider{
		cfg:         cfg,
		redirectURL: strings.TrimRight(publicURL, "/") + CallbackPath,
		client:      &http.Client{Transport: transport, Timeout: requestTimeout},
	}, nil
}

// Name implements auth.ExternalProvider.
func (p *Provider) Name() string { return p.cfg.Name }

// Issuer implements auth.ExternalProvider.
func (p *Provider) Issuer() string { return p.cfg.Issuer }

// RedirectURL is the address to register at the provider.
func (p *Provider) RedirectURL() string { return p.redirectURL }

// discover returns the provider's endpoints and keys, read anew if they are
// older than maxAge (0: any age will do).
func (p *Provider) discover(ctx context.Context, maxAge time.Duration) (*gooidc.Provider, error) {
	p.mu.Lock()
	known, at := p.discovered, p.discoveredAt
	p.mu.Unlock()
	if known != nil && (maxAge == 0 || time.Since(at) < maxAge) {
		return known, nil
	}
	// Not under the lock: a provider that does not answer would otherwise make
	// everybody wait in line.
	found, err := gooidc.NewProvider(gooidc.ClientContext(ctx, p.client), p.cfg.Issuer)
	if err != nil {
		var mismatch *gooidc.IssuerMismatchError
		if errors.As(err, &mismatch) {
			return nil, fmt.Errorf("%w: WIEKKO_OIDC_ISSUER is %q, but the provider calls itself %q",
				auth.ErrProviderUnavailable, mismatch.Provided, mismatch.Discovered)
		}
		// Other errors can quote the whole answer.
		reason := "no usable discovery document"
		var failed *url.Error
		if errors.As(err, &failed) {
			reason = failed.Error()
		}
		return nil, fmt.Errorf("%w: discovery: %s", auth.ErrProviderUnavailable, reason)
	}
	p.mu.Lock()
	p.discovered, p.discoveredAt = found, time.Now()
	p.mu.Unlock()
	return found, nil
}

// oauth returns the OAuth 2.0 side of the provider.
func (p *Provider) oauth(found *gooidc.Provider) *oauth2.Config {
	endpoint := found.Endpoint()
	// Without a statement, client_secret_basic is the default (OpenID Connect
	// Discovery 1.0, section 3). Trying both would send the code twice.
	endpoint.AuthStyle = oauth2.AuthStyleInHeader
	var meta struct {
		Methods []string `json:"token_endpoint_auth_methods_supported"`
	}
	if err := found.Claims(&meta); err == nil && len(meta.Methods) > 0 &&
		!slices.Contains(meta.Methods, "client_secret_basic") {
		endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	return &oauth2.Config{
		ClientID:     p.cfg.ClientID,
		ClientSecret: p.cfg.ClientSecret,
		Endpoint:     endpoint,
		RedirectURL:  p.redirectURL,
		Scopes:       []string{gooidc.ScopeOpenID, "profile", "email"},
	}
}

// AuthURL implements auth.ExternalProvider.
func (p *Provider) AuthURL(ctx context.Context, req auth.ExternalRequest) (string, error) {
	found, err := p.discover(ctx, discoveryTTL)
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{gooidc.Nonce(req.Nonce), oauth2.S256ChallengeOption(req.Verifier)}
	if req.Fresh {
		// max_age makes the provider say when the person signed in.
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("max_age", "0"))
	}
	return p.oauth(found).AuthCodeURL(req.State, opts...), nil
}

// profileClaims are the standard claims about a person.
type profileClaims struct {
	Subject  string `json:"sub"`
	Username string `json:"preferred_username"`
	Email    string `json:"email"`
	Name     string `json:"name"`
}

// Exchange implements auth.ExternalProvider.
func (p *Provider) Exchange(ctx context.Context, code string, req auth.ExternalRequest) (*auth.ExternalIdentity, error) {
	found, err := p.discover(ctx, 0)
	if err != nil {
		return nil, err
	}
	ctx = gooidc.ClientContext(ctx, p.client)
	conf := p.oauth(found)
	token, err := conf.Exchange(ctx, code, oauth2.VerifierOption(req.Verifier))
	if err != nil {
		return nil, exchangeError(err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok || raw == "" {
		return nil, fmt.Errorf("%w: no ID token", auth.ErrProviderAnswer)
	}
	// Checks signature, issuer, audience and expiry.
	idToken, err := found.VerifierContext(ctx, &gooidc.Config{ClientID: p.cfg.ClientID}).Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("%w: ID token: %s", auth.ErrProviderAnswer, verifyReason(err))
	}
	if req.Nonce == "" || subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(req.Nonce)) != 1 {
		return nil, fmt.Errorf("%w: ID token: wrong nonce", auth.ErrProviderAnswer)
	}
	var claims struct {
		profileClaims
		AuthorizedParty string `json:"azp"`
		AuthTime        int64  `json:"auth_time"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("%w: ID token: unreadable claims", auth.ErrProviderAnswer)
	}
	if claims.AuthorizedParty != "" && claims.AuthorizedParty != p.cfg.ClientID ||
		claims.AuthorizedParty == "" && len(idToken.Audience) > 1 {
		return nil, fmt.Errorf("%w: ID token: issued to another client", auth.ErrProviderAnswer)
	}
	if idToken.Subject == "" || len(idToken.Subject) > maxClaimLength || strings.ContainsAny(idToken.Subject, "\r\n") {
		return nil, fmt.Errorf("%w: ID token: no usable subject", auth.ErrProviderAnswer)
	}

	profile := claims.profileClaims
	if (profile.Username == "" || profile.Email == "" || profile.Name == "") && found.UserInfoEndpoint() != "" {
		// Some providers give these details only here. They are suggestions,
		// so the sign-in goes on without them.
		if more, ok := p.userInfo(ctx, found, token, idToken.Subject); ok {
			profile.Username = first(profile.Username, more.Username)
			profile.Email = first(profile.Email, more.Email)
			profile.Name = first(profile.Name, more.Name)
		}
	}
	id := &auth.ExternalIdentity{
		Subject:     idToken.Subject,
		Username:    clip(profile.Username),
		Email:       clip(profile.Email),
		DisplayName: clip(profile.Name),
	}
	if claims.AuthTime > 0 {
		id.AuthTime = time.Unix(claims.AuthTime, 0)
	}
	return id, nil
}

func (p *Provider) userInfo(ctx context.Context, found *gooidc.Provider, token *oauth2.Token, subject string) (profileClaims, bool) {
	info, err := found.UserInfo(ctx, oauth2.StaticTokenSource(token))
	// The subject has to match, or the answer may be about somebody else
	// (OpenID Connect Core 1.0, section 5.3.2).
	if err != nil || info.Subject != subject {
		return profileClaims{}, false
	}
	var claims profileClaims
	if err := info.Claims(&claims); err != nil {
		return profileClaims{}, false
	}
	return claims, true
}

// exchangeError describes a failed code exchange without the provider's
// answer, which may repeat what was sent.
func exchangeError(err error) error {
	var refused *oauth2.RetrieveError
	if !errors.As(err, &refused) {
		return fmt.Errorf("%w: code exchange: no usable answer", auth.ErrProviderUnavailable)
	}
	status := 0
	if refused.Response != nil {
		status = refused.Response.StatusCode
	}
	kind := auth.ErrProviderAnswer
	if status >= 500 {
		kind = auth.ErrProviderUnavailable
	}
	return fmt.Errorf("%w: code exchange refused (status %d, %s)", kind, status, oauthErrorCode(refused.ErrorCode))
}

// oauthErrorCodes are the codes worth telling an administrator about; anything
// else the provider sends is not logged.
var oauthErrorCodes = []string{
	"invalid_request", "invalid_client", "invalid_grant", "unauthorized_client",
	"unsupported_grant_type", "invalid_scope", "server_error", "temporarily_unavailable",
}

func oauthErrorCode(code string) string {
	if slices.Contains(oauthErrorCodes, code) {
		return code
	}
	return "no known error code"
}

// verifyReason says which check an ID token failed. The library's messages can
// quote the token, so they are not passed on.
func verifyReason(err error) string {
	var expired *gooidc.TokenExpiredError
	msg := err.Error()
	switch {
	case errors.As(err, &expired):
		return "expired"
	case strings.Contains(msg, "different provider"):
		return "wrong issuer"
	case strings.Contains(msg, "expected audience"):
		return "wrong audience"
	case strings.Contains(msg, "signature"), strings.Contains(msg, "signed with"):
		return "signature not valid"
	case strings.Contains(msg, "nbf"):
		return "not valid yet"
	}
	return "not valid"
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxClaimLength {
		return ""
	}
	return s
}
