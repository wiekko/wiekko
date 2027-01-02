// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"wiekko.net/internal/middleware"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

// refResolver turns an entity reference from the URL into the entity's ID.
type refResolver func(ctx context.Context, user *model.User, productID, ref string) (string, error)

// resolveDefect turns a defect reference from a request body or query into
// the defect's ID; empty references and a nil resolver pass through.
func resolveDefect(r *http.Request, resolve refResolver, ref string) (string, error) {
	if ref == "" || resolve == nil {
		return ref, nil
	}
	return resolve(r.Context(), middleware.UserFromContext(r.Context()), r.PathValue("productId"), ref)
}

// ResolveRefs rewrites the named path values from human-readable identifiers
// ("FR-12", "AC-42") to entity IDs before the handler runs, so every route
// below /requirements/{id} or /constraints/{id} accepts either form without
// each handler knowing about identifiers. IDs pass through unchanged. It must
// run after authentication.
func ResolveRefs(resolve refResolver, names ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user := middleware.UserFromContext(r.Context())
			productID := r.PathValue("productId")
			for _, name := range names {
				ref := r.PathValue(name)
				if ref == "" {
					continue
				}
				id, err := resolve(r.Context(), user, productID, ref)
				if err != nil {
					if to := movedLocation(r, productID, name, ref, err); to != "" {
						http.Redirect(w, r, to, http.StatusTemporaryRedirect)
						return
					}
					writeServiceError(w, err)
					return
				}
				r.SetPathValue(name, id)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// movedLocation is where a read of an item that was transferred to another
// product continues (FR-180), or "" if it does not: for users without access
// there, and for writes, whose other references would mean something else in
// the other product.
func movedLocation(r *http.Request, productID, param, ref string, err error) string {
	var moved *service.MovedError
	if !errors.As(err, &moved) || moved.ProductID == "" || param != "id" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return ""
	}
	_, path, ok := strings.Cut(r.URL.EscapedPath(), "/products/"+url.PathEscape(productID)+"/")
	if !ok {
		return ""
	}
	parts := strings.Split(path, "/") // requirements/{id}/…
	if len(parts) < 2 {
		return ""
	}
	parts[1] = moved.ItemID
	to := url.URL{Path: "/api/v1/products/" + moved.ProductID + "/" + strings.Join(parts, "/"), RawQuery: r.URL.RawQuery}
	return to.String()
}
