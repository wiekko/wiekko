// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package templates

import (
	"context"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"wiekko.net/web/templates"
)

func renderAuthLayout(t *testing.T, ctx context.Context) string {
	t.Helper()
	var sb strings.Builder
	err := AuthLayout(templates.PageMeta{Title: "Sign in"}).
		Render(templ.WithChildren(ctx, templ.NopComponent), &sb)
	if err != nil {
		t.Fatal(err)
	}
	return sb.String()
}

// The sign-in pages say which cookies are set and link the operator's imprint
// and privacy notice when configured; there is no consent banner, as only
// strictly necessary cookies are set.
func TestAuthLayoutLegalFooter(t *testing.T) {
	out := renderAuthLayout(t, context.Background())
	if !strings.Contains(out, "only uses cookies needed to sign you in") {
		t.Error("sign-in page lacks the cookie note")
	}
	if strings.Contains(out, ">Imprint<") || strings.Contains(out, ">Privacy<") {
		t.Error("sign-in page links an imprint or privacy notice that is not configured")
	}

	ctx := templates.WithLegalLinks(context.Background(), templates.LegalLinks{
		ImprintURL: "https://example.com/imprint",
		PrivacyURL: "https://example.com/privacy",
	})
	out = renderAuthLayout(t, ctx)
	for _, want := range []string{`href="https://example.com/imprint"`, `href="https://example.com/privacy"`} {
		if !strings.Contains(out, want) {
			t.Errorf("sign-in page lacks %s", want)
		}
	}

	ctx = templates.WithLegalLinks(context.Background(), templates.LegalLinks{PrivacyURL: "https://example.com/privacy"})
	out = renderAuthLayout(t, ctx)
	if strings.Contains(out, ">Imprint<") || !strings.Contains(out, ">Privacy<") {
		t.Error("with only a privacy URL, the page should link only the privacy notice")
	}
}
