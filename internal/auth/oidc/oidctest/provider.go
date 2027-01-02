// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

// Package oidctest is an OpenID Connect provider for tests. It checks what a
// real one checks (client, redirect address, PKCE, codes used once) and can be
// told to misbehave.
package oidctest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"wiekko.net/internal/config"
)

// The client registered at the provider.
const (
	ClientID     = "wiekko-test"
	ClientSecret = "provider-client-secret"
)

// Person is who signs in at the provider.
type Person struct {
	Subject, Username, Email, Name string
}

// Provider is a running provider. Change its fields only between requests.
type Provider struct {
	*httptest.Server
	// Person signs in on the next visit.
	Person Person
	// SignedInAgo is how long before the visit the person signed in.
	SignedInAgo time.Duration
	// Claims changes the ID token before it is signed.
	Claims func(claims map[string]any)
	// ForgeSignature signs ID tokens with a key nobody knows.
	ForgeSignature bool
	// ProfileInUserInfo leaves names and email out of the ID token.
	ProfileInUserInfo bool
	// UserInfoSubject replaces the subject in the userinfo answer.
	UserInfoSubject string
	// Issuer replaces the issuer in the discovery document.
	Issuer string
	// PostSecretOnly accepts the client secret in the form only.
	PostSecretOnly bool
	// Broken answers everything with an error page.
	Broken bool

	// LastAuth is the last authorization request.
	LastAuth url.Values

	mu      sync.Mutex
	key     *rsa.PrivateKey
	forged  *rsa.PrivateKey
	pending map[string]grant // by code
	tokens  map[string]Person
}

type grant struct {
	person    Person
	nonce     string
	challenge string
	redirect  string
	authTime  time.Time
}

// New starts a provider that ends with the test.
func New(t *testing.T) *Provider {
	t.Helper()
	p := &Provider{pending: map[string]grant{}, tokens: map[string]Person{}}
	for _, k := range []**rsa.PrivateKey{&p.key, &p.forged} {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		*k = key
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /jwks", p.jwks)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("GET /userinfo", p.userInfo)
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.Broken {
			http.Error(w, "proxy: no upstream", http.StatusBadGateway)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(p.Close)
	return p
}

// Config is the configuration of a server that uses the provider.
func (p *Provider) Config() config.OIDCConfig {
	return config.OIDCConfig{Issuer: p.URL, ClientID: ClientID, ClientSecret: ClientSecret, Name: "Pocket ID"}
}

// Visit opens an address the way a browser would and returns where the
// provider sends it back to.
func (p *Provider) Visit(t *testing.T, authURL string) *url.URL {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(authURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	back, err := resp.Location()
	if err != nil {
		t.Fatalf("provider answered %d without a redirect", resp.StatusCode)
	}
	return back
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	issuer := p.URL
	if p.Issuer != "" {
		issuer = p.Issuer
	}
	methods := []string{"client_secret_basic", "client_secret_post"}
	if p.PostSecretOnly {
		methods = methods[1:]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                issuer,
		"authorization_endpoint":                p.URL + "/authorize",
		"token_endpoint":                        p.URL + "/token",
		"userinfo_endpoint":                     p.URL + "/userinfo",
		"jwks_uri":                              p.URL + "/jwks",
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"token_endpoint_auth_methods_supported": methods,
	})
}

func (p *Provider) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"keys": []any{map[string]any{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "k1",
		"n": b64(p.key.N.Bytes()), "e": b64(big.NewInt(int64(p.key.E)).Bytes()),
	}}})
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p.LastAuth = q
	if q.Get("client_id") != ClientID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	code := rand.Text()
	p.mu.Lock()
	p.pending[code] = grant{
		person: p.Person, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"),
		redirect: q.Get("redirect_uri"), authTime: time.Now().Add(-p.SignedInAgo),
	}
	p.mu.Unlock()
	http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{
		"code": {code}, "state": {q.Get("state")}, "iss": {p.URL},
	}.Encode(), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	id, secret, basic := r.BasicAuth()
	if p.PostSecretOnly == basic {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
		return
	}
	if !basic {
		id, secret = r.FormValue("client_id"), r.FormValue("client_secret")
	}
	if id != ClientID || secret != ClientSecret {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client", "error_description": "secret " + secret + " is wrong"})
		return
	}
	code := r.FormValue("code")
	p.mu.Lock()
	g, ok := p.pending[code]
	delete(p.pending, code)
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
	if !ok || b64(sum[:]) != g.challenge || r.FormValue("redirect_uri") != g.redirect {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
		return
	}
	claims := map[string]any{
		"iss": p.URL, "sub": g.person.Subject, "aud": ClientID, "nonce": g.nonce,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "auth_time": g.authTime.Unix(),
	}
	if !p.ProfileInUserInfo {
		claims["preferred_username"], claims["email"], claims["name"] = g.person.Username, g.person.Email, g.person.Name
	}
	if p.Claims != nil {
		p.Claims(claims)
	}
	access := rand.Text()
	p.mu.Lock()
	p.tokens[access] = g.person
	p.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": 3600, "id_token": p.sign(claims),
	})
}

func (p *Provider) userInfo(w http.ResponseWriter, r *http.Request) {
	var access string
	_, _ = fmt.Sscanf(r.Header.Get("Authorization"), "Bearer %s", &access)
	p.mu.Lock()
	person, ok := p.tokens[access]
	p.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	sub := person.Subject
	if p.UserInfoSubject != "" {
		sub = p.UserInfoSubject
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sub": sub, "preferred_username": person.Username, "email": person.Email, "name": person.Name,
	})
}

func (p *Provider) sign(claims map[string]any) string {
	payload, _ := json.Marshal(claims)
	input := b64([]byte(`{"alg":"RS256","kid":"k1","typ":"JWT"}`)) + "." + b64(payload)
	key := p.key
	if p.ForgeSignature {
		key = p.forged
	}
	sum := sha256.Sum256([]byte(input))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return input + "." + b64(sig)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
