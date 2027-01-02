// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package auth

import (
	"context"
	"errors"
	"time"
)

// ExternalProvider signs people in outside Wiekko (SC-35, FR-184): the browser
// is sent to the provider and comes back with a code that the server exchanges
// for the person's identity. It exists next to the password Provider.
type ExternalProvider interface {
	// Name is what users call the provider.
	Name() string
	// Issuer identifies the provider; identities are only unique within it.
	Issuer() string
	// AuthURL returns the address to send the browser to.
	AuthURL(ctx context.Context, req ExternalRequest) (string, error)
	// Exchange turns the code the browser came back with into a verified
	// identity. req must be the one the trip began with.
	Exchange(ctx context.Context, code string, req ExternalRequest) (*ExternalIdentity, error)
}

// ExternalRequest holds the secrets of one trip to the provider. They tie the
// answer to the browser that asked (State), the identity to the trip (Nonce)
// and the code to this server (Verifier, PKCE).
type ExternalRequest struct {
	State    string
	Nonce    string
	Verifier string
	// Fresh asks the provider to have the person sign in again, even with a
	// session there.
	Fresh bool
}

// ExternalIdentity is a person as the provider knows them.
type ExternalIdentity struct {
	Subject string
	// Suggestions for a new account; any may be empty. They are never used to
	// find an existing account.
	Username    string
	Email       string
	DisplayName string
	// AuthTime is when the person signed in at the provider; zero if the
	// provider does not say.
	AuthTime time.Time
}

var (
	// ErrProviderUnavailable is returned when the provider cannot be reached or
	// does not work.
	ErrProviderUnavailable = errors.New("sign-in provider unavailable")
	// ErrProviderAnswer is returned for an answer that fails verification.
	ErrProviderAnswer = errors.New("answer of the sign-in provider not accepted")
)

type sessionIDKey struct{}

// WithSessionID records the web session a request was made with.
func WithSessionID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sessionIDKey{}, id)
}

// SessionIDFromContext returns the web session a request was made with, or ""
// for a request made otherwise.
func SessionIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(sessionIDKey{}).(string)
	return id
}
