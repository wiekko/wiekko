// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package templates

import "context"

// LegalLinks are the operator's imprint and privacy notice (WIEKKO_IMPRINT_URL,
// WIEKKO_PRIVACY_URL). Either may be empty.
type LegalLinks struct {
	ImprintURL string
	PrivacyURL string
}

// Any reports whether at least one link is set.
func (l LegalLinks) Any() bool { return l.ImprintURL != "" || l.PrivacyURL != "" }

type legalKey struct{}

// WithLegalLinks returns ctx carrying the legal links for the page being
// rendered (router.New puts them on every request).
func WithLegalLinks(ctx context.Context, links LegalLinks) context.Context {
	return context.WithValue(ctx, legalKey{}, links)
}

// LegalLinksFrom returns the links WithLegalLinks stored in ctx, or none.
func LegalLinksFrom(ctx context.Context) LegalLinks {
	l, _ := ctx.Value(legalKey{}).(LegalLinks)
	return l
}
