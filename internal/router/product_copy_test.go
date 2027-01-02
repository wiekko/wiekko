// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"wiekko.net/internal/access"
	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

// slowly hands out its content in pieces with a pause between them.
type slowly struct {
	r     io.Reader
	n     int
	pause time.Duration
}

func (s *slowly) Read(p []byte) (int, error) {
	time.Sleep(s.pause)
	return s.r.Read(p[:min(len(p), s.n)])
}

// TestProductCopyAPI exports and imports a product through REST (FR-179).
func TestProductCopyAPI(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newAccountEnv(t, driver, db)
		ctx := context.Background()
		pid := e.product.ID
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		token := func(user *model.User, change func(access.Grants)) string {
			t.Helper()
			g := access.FullAccess()
			change(g)
			res, err := e.svc.PAT.Create(ctx, user, service.CreatePATInput{Name: "t", Grants: g, Password: goodPassword})
			must(err)
			return res.RawToken
		}
		admin := token(e.admin, func(g access.Grants) { g[access.Admin] = access.Write })
		call := func(base, method, path, token, contentType string, body io.Reader) (*http.Response, string) {
			t.Helper()
			req, err := http.NewRequest(method, base+"/api/v1"+path, body)
			must(err)
			req.Header.Set("Authorization", "Bearer "+token)
			if contentType != "" {
				req.Header.Set("Content-Type", contentType)
			}
			resp, err := e.client().Do(req)
			must(err)
			return resp, readBody(t, resp)
		}
		form := func(users, file string) (string, *bytes.Buffer) {
			t.Helper()
			var buf bytes.Buffer
			w := multipart.NewWriter(&buf)
			if users != "" {
				must(w.WriteField("users", users))
			}
			if file != "" {
				part, err := w.CreateFormFile("file", "p.zip")
				must(err)
				_, err = io.WriteString(part, file)
				must(err)
			}
			must(w.Close())
			return w.FormDataContentType(), &buf
		}
		const importPath = "/admin/products/import"
		exportPath := "/products/" + pid + "/export"

		// Only owners export, and only with a token that may read everything.
		e.invite("dev", model.RoleDeveloper)
		dev, err := e.st.User.GetByUsername(ctx, "dev")
		must(err)
		devToken := token(dev, func(access.Grants) {})
		if resp, body := call(e.srv.URL, http.MethodGet, exportPath, devToken, "", nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("export by a developer: %d %s", resp.StatusCode, body)
		}
		narrow := token(e.admin, func(g access.Grants) { delete(g, access.Defects) })
		if resp, body := call(e.srv.URL, http.MethodGet, exportPath, narrow, "", nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("export with a narrow token: %d %s", resp.StatusCode, body)
		}
		resp, file := call(e.srv.URL, http.MethodGet, exportPath, admin, "", nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/zip" ||
			resp.Header.Get("Cache-Control") != "no-store" || !strings.HasPrefix(file, "PK") {
			t.Fatalf("export: %d %v", resp.StatusCode, resp.Header)
		}

		// Importing needs an administrator and the admin scope.
		for what, tok := range map[string]string{"a developer": devToken, "no admin scope": token(e.admin, func(access.Grants) {})} {
			ct, body := form("", file)
			if resp, text := call(e.srv.URL, http.MethodPost, importPath, tok, ct, body); resp.StatusCode != http.StatusForbidden {
				t.Errorf("import, %s: %d %s", what, resp.StatusCode, text)
			}
		}
		for what, c := range map[string]struct {
			users, file, code string
			status            int
		}{
			"still there": {"", file, "PRODUCT_EXISTS", http.StatusConflict},
			"no file":     {"", "", "INVALID_BODY", http.StatusBadRequest},
			"bad users":   {"[1]", file, "INVALID_BODY", http.StatusBadRequest},
			"no zip":      {"", "hello", "INVALID_FILE", http.StatusBadRequest},
		} {
			ct, body := form(c.users, c.file)
			if resp, text := call(e.srv.URL, http.MethodPost, importPath, admin, ct, body); resp.StatusCode != c.status || !strings.Contains(text, c.code) {
				t.Errorf("import, %s: %d %s, want %d %s", what, resp.StatusCode, text, c.status, c.code)
			}
		}
		if resp, text := call(e.srv.URL, http.MethodPost, importPath, admin, "application/json", strings.NewReader("{}")); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("import of JSON: %d %s", resp.StatusCode, text)
		}

		// The user is unknown once the account is gone by its name.
		must(e.svc.Product.Delete(ctx, e.admin, pid))
		_, err = db.Exec(`UPDATE users SET username = 'renamed' WHERE username = 'dev'`)
		must(err)
		ct, body := form("", file)
		if resp, text := call(e.srv.URL, http.MethodPost, importPath, admin, ct, body); resp.StatusCode != http.StatusConflict ||
			!strings.Contains(text, "UNKNOWN_USERS") || !strings.Contains(text, `"unknown_users":["dev"]`) {
			t.Errorf("unknown users: %d %s", resp.StatusCode, text)
		}

		// A server whose limits for a whole request are shorter than the
		// transfer, as with a large product on a slow connection.
		slow := httptest.NewUnstartedServer(e.srv.Config.Handler)
		slow.Config.ReadTimeout, slow.Config.WriteTimeout = 500*time.Millisecond, 500*time.Millisecond
		slow.Start()
		defer slow.Close()
		ct, body = form(`{"dev":"renamed"}`, file)
		resp, text := call(slow.URL, http.MethodPost, importPath, admin, ct, &slowly{r: body, n: body.Len()/10 + 1, pause: 120 * time.Millisecond})
		if resp.StatusCode != http.StatusCreated || !strings.Contains(text, `"id":"`+pid+`"`) || !strings.Contains(text, `"lost_defects":[]`) {
			t.Fatalf("import: %d %s", resp.StatusCode, text)
		}
		members, err := e.svc.Product.ListMembers(ctx, e.admin, pid)
		must(err)
		if len(members) != 2 {
			t.Errorf("members = %+v", members)
		}
	})
}
