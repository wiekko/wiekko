// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package config

import (
	"strings"
	"testing"
)

func TestOIDCConfig(t *testing.T) {
	base := map[string]string{
		"WIEKKO_PUBLIC_URL":         "https://wiekko.example.com",
		"WIEKKO_OIDC_ISSUER":        "https://id.example.com",
		"WIEKKO_OIDC_CLIENT_ID":     "wiekko",
		"WIEKKO_OIDC_CLIENT_SECRET": "very-secret",
	}
	load := func(t *testing.T, change map[string]string) (*Config, error) {
		t.Helper()
		clearWiekkoEnv(t)
		for k, v := range base {
			t.Setenv(k, v)
		}
		for k, v := range change {
			t.Setenv(k, v)
		}
		return Load(nil)
	}

	t.Run("off by default", func(t *testing.T) {
		clearWiekkoEnv(t)
		cfg, err := Load(nil)
		if err != nil || cfg.OIDC.Enabled() {
			t.Fatalf("enabled = %v, err = %v", cfg.OIDC.Enabled(), err)
		}
	})
	t.Run("defaults", func(t *testing.T) {
		cfg, err := load(t, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.OIDC.Enabled() || cfg.OIDC.Name != DefaultOIDCName || cfg.OIDC.SecondFactor {
			t.Errorf("config = %+v", cfg.OIDC)
		}
	})
	for name, change := range map[string]map[string]string{
		"second factor":   {"WIEKKO_OIDC_SECOND_FACTOR": "true"},
		"http localhost":  {"WIEKKO_OIDC_ISSUER": "http://localhost:1411"},
		"http loopback":   {"WIEKKO_OIDC_ISSUER": "http://127.0.0.1:1411"},
		"issuer with a /": {"WIEKKO_OIDC_ISSUER": "https://id.example.com/realms/x/"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := load(t, change)
			if err != nil {
				t.Fatal(err)
			}
			if v := change["WIEKKO_OIDC_ISSUER"]; v != "" && cfg.OIDC.Issuer != v {
				t.Errorf("issuer = %q, want it unchanged", cfg.OIDC.Issuer)
			}
			if change["WIEKKO_OIDC_SECOND_FACTOR"] != "" && !cfg.OIDC.SecondFactor {
				t.Error("second factor not set")
			}
		})
	}
	for name, change := range map[string]map[string]string{
		"no issuer":     {"WIEKKO_OIDC_ISSUER": ""},
		"no client":     {"WIEKKO_OIDC_CLIENT_ID": ""},
		"no secret":     {"WIEKKO_OIDC_CLIENT_SECRET": ""},
		"no public URL": {"WIEKKO_PUBLIC_URL": ""},
		"plain http":    {"WIEKKO_OIDC_ISSUER": "http://id.example.com"},
		"no URL":        {"WIEKKO_OIDC_ISSUER": "id.example.com"},
		"long name":     {"WIEKKO_OIDC_NAME": strings.Repeat("x", 41)},
		"factor typo":   {"WIEKKO_OIDC_SECOND_FACTOR": "ja"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, change); err == nil || strings.Contains(err.Error(), "very-secret") {
				t.Errorf("err = %v; want an error without the secret", err)
			}
		})
	}
}
