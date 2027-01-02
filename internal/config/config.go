// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package config

import (
	"net/netip"
	"time"

	"wiekko.net/internal/mail"
)

const (
	DefaultHost             = "localhost"
	DefaultPort             = "8080"
	DefaultLogLevel         = "info"
	DefaultLogFile          = ""
	DefaultDBDriver         = "sqlite"
	DefaultDBDsn            = "wiekko.db"
	DefaultSessionTTL       = 24 * time.Hour
	DefaultPBKDF2Iterations = 600_000
	DefaultCookieSecure     = true
	DefaultDevMode          = false
	DefaultUploadDir        = "./uploads"
	DefaultMaxUploadBytes   = 10 << 20 // 10 MiB
	DefaultMaxImportBytes   = 2 << 30  // 2 GiB
	DefaultAllowedUploads   = ""       // empty = every file type is accepted
	// DefaultTrustedProxies covers a reverse proxy on the same host or on a
	// private (container) network. Requests from public addresses are never
	// believed about who their client is.
	DefaultTrustedProxies = "127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7"
)

type Config struct {
	Host             string
	Port             string
	LogLevel         string
	LogFile          string
	DBDriver         string
	DBDsn            string
	SessionTTL       time.Duration
	PBKDF2Iterations int
	CookieSecure     bool
	EncryptionKey    string
	DevMode          bool
	InitialAdminUser string
	InitialAdminPass string
	UploadDir        string
	MaxUploadBytes   int64
	// MaxImportBytes is the largest product an administrator can import
	// (FR-179), counted unpacked.
	MaxImportBytes int64
	AllowedUploads string
	// PublicURL is the address users reach the server at ("https://wiekko.example.com"),
	// without a trailing slash. Empty: links are built from the request.
	PublicURL string
	// ImprintURL and PrivacyURL are the operator's imprint and privacy notice
	// (absolute http(s) URLs). The sign-in pages and the About dialog link to
	// them when set.
	ImprintURL string
	PrivacyURL string
	// TrustedProxies are the addresses whose X-Forwarded-For header is
	// believed when determining a client's address. Empty: none.
	TrustedProxies []netip.Prefix
	// Mail configures the transport for invitation and password reset emails
	// (AC-10). Its zero value means wiekko sends no mail.
	Mail mail.Config
	// OIDC configures the external sign-in provider (FR-184). Its zero value
	// means users sign in with username and password only.
	OIDC OIDCConfig
}

// OIDCConfig describes an OpenID Connect provider.
type OIDCConfig struct {
	// Issuer is the provider's issuer address, exactly as its discovery
	// document states it (a trailing slash matters).
	Issuer       string
	ClientID     string
	ClientSecret string
	// Name is what the sign-in button calls the provider.
	Name string
	// CAFile is a PEM file with further certificate authorities to trust when
	// talking to the provider.
	CAFile string
	// SecondFactor declares that a sign-in at the provider is as good as a
	// second factor, so that Wiekko does not ask for its own.
	SecondFactor bool
}

// Enabled reports whether a provider is configured.
func (c OIDCConfig) Enabled() bool { return c.Issuer != "" }
