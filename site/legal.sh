#!/bin/sh
# SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
# SPDX-License-Identifier: EUPL-1.2

# Fills the provider's details into the imprint and privacy pages of the
# download site: legal.sh DIR replaces {{LEGAL_NAME}}, {{LEGAL_STREET}},
# {{LEGAL_CITY}}, {{LEGAL_EMAIL}} and {{LEGAL_PHONE}} in DIR/*.html with the
# environment variables SITE_LEGAL_NAME, ... (HTML-escaped). The details are
# not in the repository, which has a public mirror; site/Dockerfile passes
# them in as build arguments. Fails if one is missing or a placeholder is left,
# so a page without the legally required details is never deployed.

set -eu

dir=${1:?usage: legal.sh DIR}

missing=""
for key in NAME STREET CITY EMAIL PHONE; do
    eval "value=\${SITE_LEGAL_$key:-}"
    [ -n "$value" ] || missing="$missing SITE_LEGAL_$key"
done
if [ -n "$missing" ]; then
    echo "legal.sh: not set:$missing (see site/DEPLOYMENT.md, \"Imprint details\")" >&2
    exit 1
fi

# html VALUE: VALUE escaped for HTML text and attributes, then for the
# replacement side of a sed s||| command.
html() {
    printf '%s' "$1" | sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g' -e 's/"/\&quot;/g' \
        -e 's/[\\|&]/\\&/g'
}

script=""
for key in NAME STREET CITY EMAIL PHONE; do
    eval "value=\$SITE_LEGAL_$key"
    script="${script}s|{{LEGAL_$key}}|$(html "$value")|g;"
done

for page in "$dir"/*.html; do
    sed -e "$script" "$page" > "$page.tmp"
    mv "$page.tmp" "$page"
done

if grep -l '{{LEGAL_' "$dir"/*.html >&2; then
    echo "legal.sh: unknown placeholders left in the files above" >&2
    exit 1
fi
