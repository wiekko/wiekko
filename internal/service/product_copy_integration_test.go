// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service_test

// Moving a complete product to another server (FR-179), each server with a
// database, accounts and attachment directory of its own.

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"wiekko.net/internal/access"
	"wiekko.net/internal/auth/builtin"
	"wiekko.net/internal/config"
	"wiekko.net/internal/crypto"
	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/devseed"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
	"wiekko.net/internal/storage"
	"wiekko.net/internal/store"
)

// copyServer is one of the servers a product moves between.
type copyServer struct {
	t       *testing.T
	ctx     context.Context
	conn    *sql.DB
	st      *store.Store
	svc     *service.Services
	admin   *model.User
	uploads string
}

func newCopyServer(t *testing.T, driver string, usernames ...string) *copyServer {
	t.Helper()
	s := &copyServer{t: t, ctx: context.Background(), conn: dbtest.Open(t, driver), uploads: t.TempDir()}
	s.st = store.New(s.conn, store.Dialect(driver), crypto.TestKeyRing())
	blobs, err := storage.NewFS(s.uploads, 1<<20)
	s.must(err)
	s.svc = service.New(s.st, builtin.New(s.st.User, 1), &config.Config{SessionTTL: time.Hour, PBKDF2Iterations: 1}, blobs)
	s.admin = s.user("admin")
	for _, name := range usernames {
		s.user(name)
	}
	return s
}

func (s *copyServer) must(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
}

func (s *copyServer) user(name string) *model.User {
	s.t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	u := &model.User{ID: uuid.NewString(), Username: name, Email: name + "@example.test", DisplayName: name,
		PasswordHash: "x", IsAdmin: name == "admin", Status: model.UserStatusActive, CreatedAt: now, UpdatedAt: now}
	s.must(s.st.User.Create(s.ctx, u))
	return u
}

func (s *copyServer) product(name string) *model.Product {
	s.t.Helper()
	p, err := s.svc.Product.Create(s.ctx, s.admin, service.CreateProductInput{Name: name})
	s.must(err)
	return p
}

func (s *copyServer) export(productID string) []byte {
	s.t.Helper()
	f, size, _, err := s.svc.ProductCopy.Export(s.ctx, s.admin, productID)
	s.must(err)
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	s.must(err)
	if int64(len(data)) != size {
		s.t.Errorf("export has %d bytes, said %d", len(data), size)
	}
	return data
}

func (s *copyServer) imp(file []byte, mapping map[string]string) (*service.ImportResult, error) {
	return s.svc.ProductCopy.Import(s.ctx, s.admin, bytes.NewReader(file), mapping)
}

// clean fails unless the server has neither rows nor files of a product.
func (s *copyServer) clean(what, productID string) {
	s.t.Helper()
	for _, pt := range store.ProductTables {
		if n, err := s.st.ProductCopy.Count(s.ctx, pt, productID); err != nil || n != 0 {
			s.t.Errorf("%s: %d rows left in %s, %v", what, n, pt.Name, err)
		}
	}
	s.noFiles(what, productID)
}

func (s *copyServer) noFiles(what, productID string) {
	s.t.Helper()
	if _, err := os.Stat(filepath.Join(s.uploads, productID)); !os.IsNotExist(err) {
		s.t.Errorf("%s: the product's directory was left behind", what)
	}
	if left, _ := os.ReadDir(filepath.Join(s.uploads, ".tmp")); len(left) != 0 {
		s.t.Errorf("%s: temporary files were left behind: %v", what, left)
	}
}

func unzip(t *testing.T, file []byte) map[string][]byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if out[f.Name], err = io.ReadAll(r); err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
	}
	return out
}

func rezip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, data := range entries {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// comparable returns the rows of an export by table, with usernames in place
// of account IDs and timestamps in one form, sorted by content.
func comparable(t *testing.T, file []byte) map[string][]string {
	t.Helper()
	entries := unzip(t, file)
	var head struct {
		Users map[string]string `json:"users"`
	}
	if err := json.Unmarshal(entries["manifest.json"], &head); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for name, data := range entries {
		table, ok := strings.CutPrefix(name, "data/")
		if !ok {
			if name != "manifest.json" {
				out[name] = []string{string(data)}
			}
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		for dec.More() {
			var row map[string]any
			if err := dec.Decode(&row); err != nil {
				t.Fatal(err)
			}
			for c, v := range row {
				s, ok := v.(string)
				if !ok {
					continue
				}
				for id, username := range head.Users {
					s = strings.ReplaceAll(s, id, "user "+username)
				}
				if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
					s = ts.UTC().Format(time.RFC3339Nano)
				} else if d, err := time.Parse(time.DateOnly, s); err == nil {
					s = d.Format(time.RFC3339Nano)
				}
				row[c] = s
			}
			line, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			out[table] = append(out[table], string(line))
		}
		slices.Sort(out[table])
	}
	return out
}

// seedEverything fills the demo product Aviary so that every table has rows
// of it, and returns it with an attachment.
func seedEverything(s *copyServer) (productID string, att *model.Attachment) {
	t, ctx := s.t, s.ctx
	t.Helper()
	s.must(devseed.Seed(ctx, s.svc, s.st, builtin.New(s.st.User, 1), s.admin))
	products, err := s.svc.Product.List(ctx, s.admin)
	s.must(err)
	for _, p := range products {
		if p.Name == "Aviary" {
			productID = p.ID
		}
	}
	svc, admin := s.svc, s.admin
	req := first[*model.Requirement](t, "requirements")(svc.Backlog.ListRequirements(ctx, admin, productID, store.RequirementFilter{}))
	con := first[*model.Constraint](t, "constraints")(svc.Constraint.ListConstraints(ctx, admin, productID, store.ConstraintFilter{}))
	capa := first[*model.Capability](t, "capabilities")(svc.Component.ListCapabilities(ctx, admin, productID))
	tc := first[*model.TestCase](t, "test cases")(svc.Testing.ListTestCases(ctx, admin, productID))
	newer, err := svc.Document.CreateDocument(ctx, admin, service.CreateDocumentInput{ProductID: productID, Title: "Wire format 2", Body: "v2 “quoted” \\ \n"})
	s.must(err)
	older, err := svc.Document.CreateDocument(ctx, admin, service.CreateDocumentInput{ProductID: productID, Title: "Wire format", Body: "v1",
		State: model.DocumentStateSuperseded, SupersededByID: newer.ID})
	s.must(err)
	for kind, id := range map[string]string{"requirement": req.ID, "constraint": con.ID, "test_case": tc.ID} {
		s.must(svc.Document.LinkDocument(ctx, admin, productID, older.ID, kind, id))
	}
	_ = svc.Testing.LinkConstraint(ctx, admin, productID, tc.ID, con.ID)
	_ = svc.Constraint.LinkCapability(ctx, admin, productID, con.ID, capa.ID)
	att, err = svc.Discussion.CreateAttachment(ctx, admin, productID, service.CreateAttachmentInput{
		OwnerType: "requirement", OwnerID: req.ID, Filename: "notes.txt", ContentType: "text/plain", Content: strings.NewReader("tick tock")})
	s.must(err)
	// A user's role, which the audit trail records by account ID.
	cy, err := s.st.User.GetByUsername(ctx, "cy")
	s.must(err)
	s.must(svc.Product.UpdateMember(ctx, admin, productID, cy.ID, model.RoleTester))
	// An account that is gone by the time of the export.
	gone := s.user("gone")
	s.must(svc.Product.AddMember(ctx, admin, productID, gone.ID, model.RoleDeveloper))
	_, err = svc.Discussion.CreateComment(ctx, gone, productID, "requirement", req.ID, "I was here")
	s.must(err)
	s.must(svc.User.AdminDeleteUser(ctx, gone.ID))
	// An item that left for another product keeps its number reserved.
	elsewhere := s.product("Elsewhere")
	moved, err := svc.Backlog.CreateDefect(ctx, admin, service.CreateDefectInput{ProductID: productID, Title: "Wrong place"})
	s.must(err)
	_, err = svc.Transfer.Transfer(ctx, admin, service.TransferRequest{ProductID: productID, TargetID: elsewhere.ID, Items: []string{moved.ID}})
	s.must(err)
	return productID, att
}

// TestProductCopyRoundTrip moves a product with rows in every table between
// every pair of databases, and compares what arrives with what left.
func TestProductCopyRoundTrip(t *testing.T) {
	for _, from := range dbtest.Engines() {
		for _, to := range dbtest.Engines() {
			t.Run(from+" to "+to, func(t *testing.T) {
				a := newCopyServer(t, from)
				b := newCopyServer(t, to, "ada", "bo", "cy")
				pid, att := seedEverything(a)
				left := a.export(pid)
				want := comparable(t, left)
				for _, pt := range store.ProductTables {
					if len(want[pt.Name+".jsonl"]) == 0 {
						t.Errorf("the product has no rows in %s, so the test says nothing about it", pt.Name)
					}
				}
				for name, data := range unzip(t, left) {
					if bytes.Contains(data, []byte("@example.test")) || name == "manifest.json" && bytes.Contains(data, []byte("Lindqvist")) {
						t.Errorf("%s holds an email address or display name", name)
					}
				}
				if again := comparable(t, a.export(pid)); !reflect.DeepEqual(again, want) {
					t.Error("exporting changed the product")
				}

				res, err := b.imp(left, nil)
				b.must(err)
				if res.Product.ID != pid || res.Product.Name != "Aviary" || len(res.LostDefects) != 0 {
					t.Errorf("imported %+v", res)
				}
				got := comparable(t, b.export(pid))
				isImport := func(line string) bool { return strings.Contains(line, `"action":"import"`) }
				if n := len(got["audit_trail.jsonl"]); n != len(want["audit_trail.jsonl"])+1 || !slices.ContainsFunc(got["audit_trail.jsonl"], isImport) {
					t.Errorf("audit trail has %d entries, want %d and the import", n, len(want["audit_trail.jsonl"]))
				}
				got["audit_trail.jsonl"] = slices.DeleteFunc(got["audit_trail.jsonl"], isImport)
				for name := range want {
					if !slices.Equal(got[name], want[name]) {
						for i := range min(len(got[name]), len(want[name])) {
							if got[name][i] != want[name][i] {
								t.Errorf("%s differs:\n got %s\nwant %s", name, got[name][i], want[name][i])
								break
							}
						}
						t.Errorf("%s: %d rows, want %d", name, len(got[name]), len(want[name]))
					}
				}
				b.noFilesLeftOver()

				// The product works there: members have access, files open, and
				// the next item gets the next number.
				cy, err := b.st.User.GetByUsername(b.ctx, "cy")
				b.must(err)
				_, content, err := b.svc.Discussion.OpenAttachment(b.ctx, cy, pid, att.ID)
				b.must(err)
				data, _ := io.ReadAll(content)
				_ = content.Close()
				if string(data) != "tick tock" {
					t.Errorf("attachment = %q", data)
				}
				next := func(s *copyServer) string {
					d, err := s.svc.Backlog.CreateDefect(s.ctx, s.admin, service.CreateDefectInput{ProductID: pid, Title: "Next"})
					s.must(err)
					return d.Identifier
				}
				if here, there := next(a), next(b); here != there {
					t.Errorf("next defect is %s here, %s there", here, there)
				}
			})
		}
	}
}

func (s *copyServer) noFilesLeftOver() {
	s.t.Helper()
	if left, _ := os.ReadDir(filepath.Join(s.uploads, ".tmp")); len(left) != 0 {
		s.t.Errorf("temporary files were left behind: %v", left)
	}
}

// TestProductImportRefused checks every refusal, and that none leaves
// anything behind.
func TestProductImportRefused(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		_ = conn.Close()
		a := newCopyServer(t, driver, "ada", "bo")
		b := newCopyServer(t, driver, "zoe")
		p := a.product("Aviary")
		for name, role := range map[string]string{"ada": model.RoleTester, "bo": model.RoleDeveloper} {
			u, err := a.st.User.GetByUsername(a.ctx, name)
			a.must(err)
			a.must(a.svc.Product.AddMember(a.ctx, a.admin, p.ID, u.ID, role))
			r, err := a.svc.Backlog.CreateRequirement(a.ctx, a.admin, service.CreateRequirementInput{ProductID: p.ID, Title: "For " + name})
			a.must(err)
			_, err = a.svc.Discussion.CreateAttachment(a.ctx, a.admin, p.ID, service.CreateAttachmentInput{
				OwnerType: "requirement", OwnerID: r.ID, Filename: "a.txt", ContentType: "text/plain", Content: strings.NewReader("abc")})
			a.must(err)
			a.must(a.svc.Backlog.AssignRequirement(a.ctx, a.admin, p.ID, r.ID, u.ID))
		}
		shared, err := a.svc.Backlog.CreateRequirement(a.ctx, a.admin, service.CreateRequirementInput{ProductID: p.ID, Title: "For both"})
		a.must(err)
		for _, name := range []string{"ada", "bo"} {
			u, err := a.st.User.GetByUsername(a.ctx, name)
			a.must(err)
			a.must(a.svc.Backlog.AssignRequirement(a.ctx, a.admin, p.ID, shared.ID, u.ID))
		}
		file := a.export(p.ID)
		both := map[string]string{"ADA": "zoe", "bo": "zoe"}

		var unknown *service.UnknownUsersError
		if _, err := b.imp(file, nil); !errors.As(err, &unknown) || !slices.Equal(unknown.Usernames, []string{"ada", "bo"}) {
			t.Errorf("unknown users: %v", err)
		}
		for what, m := range map[string]map[string]string{"target unknown": {"ada": "nobody", "bo": "zoe"}, "source unknown": {"ada": "zoe", "bo": "zoe", "eve": "zoe"}} {
			if _, err := b.imp(file, m); !errors.Is(err, service.ErrImportUsers) {
				t.Errorf("%s: %v", what, err)
			}
		}

		change := func(name string, fn func(string) string) []byte {
			t.Helper()
			e := unzip(t, file)
			if fn == nil {
				delete(e, name)
			} else {
				e[name] = []byte(fn(string(e[name])))
			}
			return rezip(t, e)
		}
		attachment := ""
		for name := range unzip(t, file) {
			if strings.HasPrefix(name, "attachments/") {
				attachment = name
			}
		}
		other := b.product("Other")
		for what, c := range map[string]struct {
			file []byte
			want error
		}{
			"no zip":            {[]byte("hello"), service.ErrImportFile},
			"cut short":         {file[:len(file)/2], service.ErrImportFile},
			"no manifest":       {change("manifest.json", nil), service.ErrImportFile},
			"missing table":     {change("data/comments.jsonl", nil), service.ErrImportFile},
			"missing file":      {change(attachment, nil), service.ErrImportFile},
			"wrong size":        {change(attachment, func(s string) string { return s + "x" }), service.ErrImportFile},
			"stray file":        {change("attachments/"+uuid.NewString(), func(string) string { return "x" }), service.ErrImportFile},
			"path in a name":    {change("attachments/../../x", func(string) string { return "x" }), service.ErrImportFile},
			"broken row":        {change("data/audit_trail.jsonl", func(s string) string { return s + "{" }), service.ErrImportFile},
			"another product":   {change("data/requirements.jsonl", func(s string) string { return strings.Replace(s, p.ID, other.ID, 1) }), service.ErrImportFile},
			"history elsewhere": {change("data/audit_trail.jsonl", func(s string) string { return strings.Replace(s, `"product_id":"`+p.ID, `"product_id":"`+other.ID, 1) }), service.ErrImportFile},
			"other version":     {change("manifest.json", func(s string) string { return strings.Replace(s, `"version":"`, `"version":"x`, 1) }), service.ErrImportVersion},
		} {
			if _, err := b.imp(c.file, both); !errors.Is(err, c.want) {
				t.Errorf("%s: %v, want %v", what, err, c.want)
			}
			b.clean(what, p.ID)
		}

		// Only administrators, and only with a token that could do it all.
		zoe, err := b.st.User.GetByUsername(b.ctx, "zoe")
		b.must(err)
		if _, err := b.svc.ProductCopy.Import(b.ctx, zoe, bytes.NewReader(file), both); !errors.Is(err, service.ErrForbidden) {
			t.Errorf("import by a user: %v", err)
		}
		full := func(change func(*access.Restriction)) context.Context {
			r := &access.Restriction{Grants: access.FullAccess()}
			r.Grants[access.Admin] = access.Write
			change(r)
			return access.WithRestriction(b.ctx, r)
		}
		for what, ctx := range map[string]context.Context{
			"products": full(func(r *access.Restriction) { r.ProductsRestricted = true }),
			"role cap": full(func(r *access.Restriction) { r.RoleCap = model.RoleDeveloper }),
			"scope":    full(func(r *access.Restriction) { r.Grants[access.Defects] = access.Read }),
		} {
			if _, err := b.svc.ProductCopy.Import(ctx, b.admin, bytes.NewReader(file), both); !errors.Is(err, service.ErrForbidden) {
				t.Errorf("import with a token restricted by %s: %v", what, err)
			}
		}
		dev, err := a.st.User.GetByUsername(a.ctx, "bo")
		a.must(err)
		if _, _, _, err := a.svc.ProductCopy.Export(a.ctx, dev, p.ID); !errors.Is(err, service.ErrForbidden) {
			t.Errorf("export by a developer: %v", err)
		}

		// A product of that name.
		b.product("Aviary")
		if _, err := b.imp(file, both); !errors.Is(err, service.ErrProductTaken) {
			t.Errorf("name taken: %v", err)
		}
		b.clean("name taken", p.ID)
		products, err := b.svc.Product.List(b.ctx, b.admin)
		b.must(err)
		for _, q := range products {
			if q.Name == "Aviary" {
				b.must(b.svc.Product.Delete(b.ctx, b.admin, q.ID))
			}
		}

		// Two users become one: a member once, with the higher role.
		_, err = b.imp(file, both)
		b.must(err)
		members, err := b.svc.Product.ListMembers(b.ctx, b.admin, p.ID)
		b.must(err)
		roles := map[string]string{}
		for _, m := range members {
			roles[m.UserID] = m.Role
		}
		if len(members) != 2 || roles[zoe.ID] != model.RoleDeveloper {
			t.Errorf("members = %v", roles)
		}
		if _, err := b.imp(file, both); !errors.Is(err, service.ErrProductTaken) {
			t.Errorf("imported twice: %v", err)
		}
		if _, content, err := b.svc.Discussion.OpenAttachment(b.ctx, b.admin, p.ID, strings.TrimPrefix(attachment, "attachments/")); err != nil {
			t.Errorf("the refused second import took the files of the first: %v", err)
		} else {
			_ = content.Close()
		}

		// Deleted and imported again: the history of the first stay is kept.
		b.must(b.svc.Product.Delete(b.ctx, b.admin, p.ID))
		_, err = b.imp(file, both)
		b.must(err)
	})
}

// TestProductCopyOutsideDefects moves a product whose campaign recorded a
// defect that was transferred to another product since (FR-180).
func TestProductCopyOutsideDefects(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		_ = conn.Close()
		a := newCopyServer(t, driver)
		p, other := a.product("Client"), a.product("Server")
		tc, err := a.svc.Testing.CreateTestCase(a.ctx, a.admin, service.CreateTestCaseInput{ProductID: p.ID, Title: "Login works", ExecutionMode: "manual"})
		a.must(err)
		c, err := a.svc.Testing.CreateCampaign(a.ctx, a.admin, service.CreateCampaignInput{ProductID: p.ID, Name: "R1", TestCaseIDs: []string{tc.ID}})
		a.must(err)
		_, err = a.svc.Testing.ActivateCampaign(a.ctx, a.admin, p.ID, c.ID)
		a.must(err)
		d, err := a.svc.Backlog.CreateDefect(a.ctx, a.admin, service.CreateDefectInput{ProductID: p.ID, Title: "Broken"})
		a.must(err)
		results, err := a.st.CampaignResult.ListByCampaignID(a.ctx, c.ID)
		a.must(err)
		_, err = a.svc.Testing.SetResultStatus(a.ctx, a.admin, p.ID, c.ID, results[0].ID, model.CampaignResultStatusFailed, d.ID)
		a.must(err)
		_, err = a.svc.Transfer.Transfer(a.ctx, a.admin, service.TransferRequest{ProductID: p.ID, TargetID: other.ID, Items: []string{d.ID}})
		a.must(err)
		client, server := a.export(p.ID), a.export(other.ID)

		// On its own, the result keeps its verdict and a comment the defect.
		b := newCopyServer(t, driver)
		res, err := b.imp(client, nil)
		b.must(err)
		if want := []service.LostDefect{{Identifier: d.Identifier, Campaign: "R1", Test: "Login works"}}; !slices.Equal(res.LostDefects, want) {
			t.Errorf("lost = %v, want %v", res.LostDefects, want)
		}
		r, err := b.st.CampaignResult.GetByID(b.ctx, results[0].ID)
		b.must(err)
		if r.Status != model.CampaignResultStatusFailed || len(r.DefectIDs) != 0 {
			t.Errorf("result = %+v", r)
		}
		comments, err := b.svc.Discussion.ListComments(b.ctx, b.admin, p.ID, "test_case", tc.ID)
		b.must(err)
		if len(comments) != 1 || !strings.Contains(comments[0].Body, d.Identifier+" in “R1”") {
			t.Errorf("comments = %+v", comments)
		}
		// The old number stays taken, and the defect is found once its
		// product follows.
		if next, err := b.svc.Backlog.CreateDefect(b.ctx, b.admin, service.CreateDefectInput{ProductID: p.ID, Title: "Next"}); err != nil || next.Identifier == d.Identifier {
			t.Errorf("next defect = %+v, %v", next, err)
		}
		_, err = b.imp(server, nil)
		b.must(err)
		var moved *service.MovedError
		if _, err := b.svc.Backlog.ResolveDefectRef(b.ctx, b.admin, p.ID, d.Identifier); !errors.As(err, &moved) || moved.ProductID != other.ID {
			t.Errorf("old identifier: %v", err)
		}

		// With the other product there first, the result keeps its defect.
		b2 := newCopyServer(t, driver)
		_, err = b2.imp(server, nil)
		b2.must(err)
		res, err = b2.imp(client, nil)
		b2.must(err)
		r, err = b2.st.CampaignResult.GetByID(b2.ctx, results[0].ID)
		b2.must(err)
		if len(res.LostDefects) != 0 || !slices.Equal(r.DefectIDs, []string{d.ID}) {
			t.Errorf("lost %v, result %+v", res.LostDefects, r)
		}

		// Exported from before the transfer, the product still has the defect,
		// which is on the server already.
		back, err := a.svc.Backlog.CreateDefect(a.ctx, a.admin, service.CreateDefectInput{ProductID: p.ID, Title: "Goes later"})
		a.must(err)
		before := a.export(p.ID)
		_, err = a.svc.Transfer.Transfer(a.ctx, a.admin, service.TransferRequest{ProductID: p.ID, TargetID: other.ID, Items: []string{back.ID}})
		a.must(err)
		b3 := newCopyServer(t, driver)
		_, err = b3.imp(a.export(other.ID), nil)
		b3.must(err)
		if _, err := b3.imp(before, nil); !errors.Is(err, service.ErrProductTaken) || !strings.Contains(fmt.Sprint(err), "transferred") {
			t.Errorf("an item that is there already: %v", err)
		}
		b3.noFiles("an item that is there already", p.ID)
	})
}

// TestProductImportTooLarge counts the unpacked size.
func TestProductImportTooLarge(t *testing.T) {
	a := newCopyServer(t, dbtest.SQLite)
	p := a.product("Aviary")
	file := a.export(p.ID)
	blobs, err := storage.NewFS(t.TempDir(), 1<<20)
	a.must(err)
	small := service.New(a.st, builtin.New(a.st.User, 1), &config.Config{MaxImportBytes: 1 << 10}, blobs)
	if _, err := small.ProductCopy.Import(a.ctx, a.admin, bytes.NewReader(file), nil); !errors.Is(err, storage.ErrTooLarge) {
		t.Errorf("too large: %v", err)
	}
}
