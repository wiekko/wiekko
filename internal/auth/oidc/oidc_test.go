// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package oidc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wiekko.net/internal/auth"
	"wiekko.net/internal/auth/oidc/oidctest"
)

const publicURL = "https://wiekko.example.com"

var (
	ada = oidctest.Person{Subject: "subject-ada", Username: "ada", Email: "ada@example.com", Name: "Ada L."}
	req = auth.ExternalRequest{State: "state-1", Nonce: "nonce-1", Verifier: strings.Repeat("v", 43)}
)

// trip sends ada to the provider and returns what came of it.
func trip(t *testing.T, idp *oidctest.Provider, back auth.ExternalRequest) (*auth.ExternalIdentity, error) {
	t.Helper()
	p, err := New(idp.Config(), publicURL+"/")
	if err != nil {
		t.Fatal(err)
	}
	idp.Person = ada
	authURL, err := p.AuthURL(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	answer := idp.Visit(t, authURL)
	if got := answer.Scheme + "://" + answer.Host + answer.Path; got != publicURL+CallbackPath {
		t.Fatalf("sent back to %q", got)
	}
	return p.Exchange(context.Background(), answer.Query().Get("code"), back)
}

func TestOIDCExchange(t *testing.T) {
	t.Run("identity", func(t *testing.T) {
		id, err := trip(t, oidctest.New(t), req)
		if err != nil {
			t.Fatal(err)
		}
		if id.Subject != ada.Subject || id.Username != ada.Username || id.Email != ada.Email || id.DisplayName != ada.Name {
			t.Errorf("identity = %+v", id)
		}
		if time.Since(id.AuthTime) > time.Minute {
			t.Errorf("auth time = %v", id.AuthTime)
		}
	})
	t.Run("details from userinfo", func(t *testing.T) {
		idp := oidctest.New(t)
		idp.ProfileInUserInfo, idp.PostSecretOnly = true, true
		id, err := trip(t, idp, req)
		if err != nil || id.Email != ada.Email || id.Username != ada.Username {
			t.Errorf("identity = %+v, %v", id, err)
		}
	})
	t.Run("userinfo about somebody else is ignored", func(t *testing.T) {
		idp := oidctest.New(t)
		idp.ProfileInUserInfo, idp.UserInfoSubject = true, "somebody-else"
		id, err := trip(t, idp, req)
		if err != nil || id.Subject != ada.Subject || id.Email != "" {
			t.Errorf("identity = %+v, %v", id, err)
		}
	})
}

// Every answer that is not exactly what was asked for is refused, and the
// error repeats nothing the provider said.
func TestOIDCRefusesManipulatedAnswers(t *testing.T) {
	claim := func(name string, value any) func(*oidctest.Provider) {
		return func(p *oidctest.Provider) { p.Claims = func(c map[string]any) { c[name] = value } }
	}
	for name, manipulate := range map[string]func(*oidctest.Provider){
		"forged signature": func(p *oidctest.Provider) { p.ForgeSignature = true },
		"other issuer":     claim("iss", "https://evil.example.com"),
		"other audience":   claim("aud", "another-client"),
		"other party":      claim("azp", "another-client"),
		"two audiences":    claim("aud", []string{oidctest.ClientID, "another-client"}),
		"expired":          claim("exp", time.Now().Add(-time.Hour).Unix()),
		"other nonce":      claim("nonce", "nonce-2"),
		"no nonce":         func(p *oidctest.Provider) { p.Claims = func(c map[string]any) { delete(c, "nonce") } },
		"no subject":       claim("sub", ""),
	} {
		t.Run(name, func(t *testing.T) {
			idp := oidctest.New(t)
			manipulate(idp)
			id, err := trip(t, idp, req)
			if !errors.Is(err, auth.ErrProviderAnswer) {
				t.Fatalf("identity %+v, err = %v; want ErrProviderAnswer", id, err)
			}
			for _, secret := range []string{ada.Subject, ada.Email, ada.Name, oidctest.ClientSecret} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error repeats %q: %v", secret, err)
				}
			}
		})
	}
	t.Run("other verifier", func(t *testing.T) {
		back := req
		back.Verifier = strings.Repeat("w", 43)
		if _, err := trip(t, oidctest.New(t), back); !errors.Is(err, auth.ErrProviderAnswer) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("wrong client secret", func(t *testing.T) {
		idp := oidctest.New(t)
		cfg := idp.Config()
		cfg.ClientSecret = "mistyped-secret"
		p, err := New(cfg, publicURL)
		if err != nil {
			t.Fatal(err)
		}
		authURL, err := p.AuthURL(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Exchange(context.Background(), idp.Visit(t, authURL).Query().Get("code"), req)
		if !errors.Is(err, auth.ErrProviderAnswer) || !strings.Contains(err.Error(), "invalid_client") || strings.Contains(err.Error(), "mistyped") {
			t.Errorf("err = %v; want invalid_client without the secret", err)
		}
	})
}

func TestOIDCUnavailable(t *testing.T) {
	ctx := context.Background()
	idp := oidctest.New(t)
	p, err := New(idp.Config(), publicURL)
	if err != nil {
		t.Fatal(err)
	}
	idp.Broken = true
	if _, err := p.AuthURL(ctx, req); !errors.Is(err, auth.ErrProviderUnavailable) || strings.Contains(err.Error(), "upstream") {
		t.Errorf("broken provider: %v", err)
	}
	// It is asked again as soon as it is back.
	idp.Broken = false
	if _, err := p.AuthURL(ctx, req); err != nil {
		t.Errorf("provider is back: %v", err)
	}

	wrong := oidctest.New(t)
	wrong.Issuer = wrong.URL + "/"
	if p, err = New(wrong.Config(), publicURL); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AuthURL(ctx, req); !errors.Is(err, auth.ErrProviderUnavailable) || !strings.Contains(err.Error(), "WIEKKO_OIDC_ISSUER") {
		t.Errorf("issuer mismatch: %v", err)
	}
}

func TestOIDCFreshSignIn(t *testing.T) {
	idp := oidctest.New(t)
	p, err := New(idp.Config(), publicURL)
	if err != nil {
		t.Fatal(err)
	}
	for _, fresh := range []bool{false, true} {
		r := req
		r.Fresh = fresh
		authURL, err := p.AuthURL(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		idp.Visit(t, authURL)
		if got := idp.LastAuth.Get("prompt") == "login" && idp.LastAuth.Get("max_age") == "0"; got != fresh {
			t.Errorf("fresh %v: request %v", fresh, idp.LastAuth)
		}
	}
}

func TestOIDCCertificateAuthorities(t *testing.T) {
	idp := oidctest.New(t)
	cfg := idp.Config()
	cfg.CAFile = filepath.Join(t.TempDir(), "ca.pem")
	if _, err := New(cfg, publicURL); err == nil {
		t.Error("missing file accepted")
	}
	if err := os.WriteFile(cfg.CAFile, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, publicURL); err == nil {
		t.Error("file without a certificate accepted")
	}
}
