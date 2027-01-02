// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"wiekko.net/internal/httputil"
	"wiekko.net/internal/middleware"
	"wiekko.net/internal/service"
)

// ProductCopyController moves complete products between servers (FR-179).
type ProductCopyController struct {
	copies *service.ProductCopyService
}

// NewProductCopy creates a ProductCopyController.
func NewProductCopy(copies *service.ProductCopyService) *ProductCopyController {
	return &ProductCopyController{copies: copies}
}

const (
	// stallTimeout is how long a large transfer may stand still. It takes the
	// place of the server's limits for a whole request, which a large product
	// on a slow connection would exceed.
	stallTimeout = 2 * time.Minute
	// maxUserMapping bounds the "users" part of an import.
	maxUserMapping = 1 << 20
)

// steady moves a deadline on as long as data flows.
type steady struct {
	set  func(time.Time) error
	last time.Time
}

func (s *steady) progress() {
	if now := time.Now(); now.Sub(s.last) > stallTimeout/10 {
		s.last = now
		_ = s.set(now.Add(stallTimeout)) // not supported in some tests
	}
}

type steadyReader struct {
	r io.Reader
	s steady
}

func (r *steadyReader) Read(p []byte) (int, error) {
	r.s.progress()
	n, err := r.r.Read(p)
	if err != nil {
		// A deadline running out later would count as a lost connection and
		// cancel the request while it is being worked on.
		_ = r.s.set(time.Time{})
	}
	return n, err
}

type steadyWriter struct {
	w io.Writer
	s steady
}

func (w *steadyWriter) Write(p []byte) (int, error) {
	w.s.progress()
	return w.w.Write(p)
}

// Export handles GET /products/{productId}/export. The response is the file
// itself; errors are JSON like everywhere else.
func (c *ProductCopyController) Export(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	productID := r.PathValue("productId")
	file, size, _, err := c.copies.Export(r.Context(), middleware.UserFromContext(r.Context()), productID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer func() { _ = file.Close() }()
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", `attachment; filename="wiekko-product-`+productID+`.zip"`)
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(&steadyWriter{w: w, s: steady{set: rc.SetWriteDeadline}}, file); err != nil {
		slog.Warn("product export cut short", "product_id", productID, "err", err)
	}
}

// Import handles POST /admin/products/import: a multipart form with the file
// in "file", preceded by an optional "users" part, a JSON object that maps
// usernames in the file to users of this server.
func (c *ProductCopyController) Import(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	// Before the client sends gigabytes.
	if err := c.copies.AuthorizeImport(r.Context(), user); err != nil {
		writeServiceError(w, err)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	r.Body = struct {
		io.Reader
		io.Closer
	}{&steadyReader{r: r.Body, s: steady{set: rc.SetReadDeadline}}, r.Body}

	form, err := r.MultipartReader()
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_BODY", `Send a multipart form with the exported product as "file"`)
		return
	}
	var users map[string]string
	for {
		part, err := form.NextPart()
		if err != nil {
			writeImportError(w, err, `the form has no "file"`)
			return
		}
		switch part.FormName() {
		case "users":
			if err := json.NewDecoder(io.LimitReader(part, maxUserMapping)).Decode(&users); err != nil {
				writeImportError(w, err, `"users" must be a JSON object of usernames`)
				return
			}
		case "file":
			res, err := c.copies.Import(r.Context(), user, part, users)
			if err != nil {
				writeImportError(w, err, "")
				return
			}
			logAdminAction(r, "import product", "", "product_id", res.Product.ID)
			lost := make([]map[string]any, 0, len(res.LostDefects))
			for _, l := range res.LostDefects {
				lost = append(lost, map[string]any{"identifier": l.Identifier, "campaign": l.Campaign, "test_title": l.Test})
			}
			httputil.JSON(w, http.StatusCreated, map[string]any{
				"product": productToJSON(res.Product), "rows": res.Rows, "lost_defects": lost,
			})
			return
		}
	}
}

// writeImportError answers a failed import. message replaces the text of an
// error in the form itself.
func writeImportError(w http.ResponseWriter, err error, message string) {
	var tooBig *http.MaxBytesError
	var unknown *service.UnknownUsersError
	switch {
	case errors.As(err, &tooBig):
		httputil.Error(w, http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", middleware.TooLargeMessage(tooBig.Limit)+" See WIEKKO_MAX_IMPORT_BYTES.")
	case message != "":
		httputil.Error(w, http.StatusBadRequest, "INVALID_BODY", message)
	case errors.As(err, &unknown):
		httputil.ErrorWithDetails(w, http.StatusConflict, "UNKNOWN_USERS", errorText(err), map[string]any{"unknown_users": unknown.Usernames})
	case errors.Is(err, service.ErrProductTaken):
		httputil.Error(w, http.StatusConflict, "PRODUCT_EXISTS", errorText(err))
	case errors.Is(err, service.ErrImportVersion):
		httputil.Error(w, http.StatusConflict, "VERSION_MISMATCH", errorText(err))
	case errors.Is(err, service.ErrImportFile):
		httputil.Error(w, http.StatusBadRequest, "INVALID_FILE", errorText(err))
	default:
		writeServiceError(w, err)
	}
}
