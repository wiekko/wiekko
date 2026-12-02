// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"wiekko.net/web/templates"
)

// Options.Legal reaches the templates through the request context.
func TestWithLegalLinks(t *testing.T) {
	want := templates.LegalLinks{ImprintURL: "https://example.com/imprint", PrivacyURL: "https://example.com/privacy"}
	for _, links := range []templates.LegalLinks{{}, want} {
		var got templates.LegalLinks
		h := withLegalLinks(links)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got = templates.LegalLinksFrom(r.Context())
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/login", nil))
		if got != links {
			t.Errorf("templates saw %+v, want %+v", got, links)
		}
	}
}
