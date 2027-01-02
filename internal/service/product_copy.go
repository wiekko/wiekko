// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service

import (
	"archive/zip"
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"wiekko.net/internal/access"
	"wiekko.net/internal/buildinfo"
	"wiekko.net/internal/model"
	"wiekko.net/internal/storage"
	"wiekko.net/internal/store"
)

// Moving a complete product to another server (FR-179). The export is a zip
// file with the product's rows as JSON lines, one file per table, and its
// attachments; the import writes them back unchanged, except for the IDs of
// accounts, which are matched by username.

const (
	copyFormat      = "wiekko-product"
	copyManifest    = "manifest.json"
	copyData        = "data/"
	copyAttachments = "attachments/"
	// copyManifestMax bounds the one part of the file that is read into
	// memory as a whole.
	copyManifestMax = 16 << 20

	roleFieldPrefix = "role of user "

	// AuditActionImport records that a product came from another server.
	AuditActionImport = "import"
)

// copyHeader is the manifest of an exported product.
type copyHeader struct {
	Format     string `json:"format"`
	Version    string `json:"version"` // of the server that wrote the file
	ExportedAt string `json:"exported_at"`
	Product    struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"product"`
	// Users maps the account IDs in the data to usernames. Accounts that no
	// longer exist are not listed; their IDs stay as they are.
	Users map[string]string `json:"users"`
	// OutsideDefects are defects that campaign results refer to although they
	// were transferred to another product (FR-180), with the identifiers they
	// had here.
	OutsideDefects map[string]string `json:"outside_defects,omitempty"`
}

// Errors of an import that are about the request or the file.
var (
	// ErrImportFile is returned for a file that is no complete export.
	ErrImportFile = errors.New("this is not a complete product export")
	// ErrImportVersion is returned if the file comes from another version.
	ErrImportVersion = errors.New("the servers run different versions")
	// ErrProductTaken is returned if the product, or one with its name, is
	// already there.
	ErrProductTaken = errors.New("the product cannot be added to this server")
	// ErrImportUsers is returned for a user mapping that cannot be used.
	ErrImportUsers = errors.New("the user mapping is not possible")
)

// UnknownUsersError lists the usernames of an import this server does not
// have.
type UnknownUsersError struct{ Usernames []string }

func (e *UnknownUsersError) Error() string {
	return "these users do not exist on this server: " + strings.Join(e.Usernames, ", ") +
		"; create their accounts or map them to existing users"
}

// ProductCopyService exports and imports products.
type ProductCopyService struct {
	st       *store.Store
	blobs    storage.Store
	authz    *Authorizer
	maxBytes int64
}

// userFields calls fn for every account ID in the row and stores what it
// returns. In the audit trail, IDs also stand in the changed values (an
// assignee) and in the name of the changed field (a member's role).
func userFields(t store.ProductTable, r store.CopiedRow, fn func(id string) string) {
	for _, c := range t.Users {
		if id := r.Text(c); id != "" {
			r[c] = fn(id)
		}
	}
	if t.Name != store.TableAudit {
		return
	}
	for _, c := range []string{"old_value", "new_value"} {
		if v := r.Text(c); isUUID(v) {
			r[c] = fn(v)
		}
	}
	if id, ok := strings.CutPrefix(r.Text("field_name"), roleFieldPrefix); ok {
		r["field_name"] = roleFieldPrefix + fn(id)
	}
}

func isUUID(s string) bool {
	return len(s) == 36 && uuid.Validate(s) == nil
}

// Export writes the product to a temporary file, which the caller must close.
// It changes nothing. Requires owner role.
func (s *ProductCopyService) Export(ctx context.Context, user *model.User, productID string) (file storage.Scratch, size int64, product *model.Product, err error) {
	if _, err := s.authz.RequireRole(ctx, user, productID, model.RoleOwner); err != nil {
		return nil, 0, nil, err
	}
	if product, err = s.st.Product.GetByID(ctx, productID); err != nil {
		return nil, 0, nil, err
	}
	// The file is complete before the first byte goes out: the data comes from
	// one moment in time without a slow client holding the database, and a
	// failure is reported as one rather than as a truncated file.
	if file, err = s.blobs.Scratch(ctx); err != nil {
		return nil, 0, nil, err
	}
	defer func() {
		if err != nil {
			_ = file.Close()
			file = nil
		}
	}()
	if err = s.write(ctx, file, product); err != nil {
		return nil, 0, nil, err
	}
	if size, err = file.Seek(0, io.SeekEnd); err != nil {
		return nil, 0, nil, err
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return nil, 0, nil, err
	}
	slog.Info("product exported", "product_id", productID, "user_id", user.ID, "bytes", size)
	return file, size, product, nil
}

func (s *ProductCopyService) write(ctx context.Context, file io.Writer, product *model.Product) error {
	usernames, err := s.st.ProductCopy.Usernames(ctx)
	if err != nil {
		return err
	}
	buffered := bufio.NewWriterSize(file, 1<<20)
	archive := zip.NewWriter(buffered)

	head := copyHeader{Format: copyFormat, Version: buildinfo.String(), ExportedAt: store.Now(), Users: map[string]string{}}
	head.Product.ID, head.Product.Name = product.ID, product.Name

	type attachment struct{ id, name, path, size string }
	var attachments []attachment
	defects, recorded := map[string]bool{}, map[string]bool{}
	left := map[string]string{} // transferred defects: ID to old identifier

	encoders := map[string]*json.Encoder{}
	for _, t := range store.ProductTables {
		encoders[t.Name] = nil
	}
	encoder := func(table string) (*json.Encoder, error) {
		if e := encoders[table]; e != nil {
			return e, nil
		}
		w, err := archive.Create(copyData + table + ".jsonl")
		if err != nil {
			return nil, err
		}
		encoders[table] = json.NewEncoder(w)
		return encoders[table], nil
	}
	// Tables come one after the other, as a zip file needs its entries.
	err = s.st.ProductCopy.Read(ctx, product.ID, func(t store.ProductTable, r store.CopiedRow) error {
		userFields(t, r, func(id string) string {
			if name, ok := usernames[id]; ok {
				head.Users[id] = name
			}
			return id
		})
		switch t.Name {
		case "defects":
			defects[r.Text("id")] = true
		case store.TableResultDefects, store.TableEventDefects:
			recorded[r.Text("defect_id")] = true
		case "transferred_items":
			if n, ok := r["sequence_number"].(int64); ok {
				left[r.Text("item_id")] = model.EntityIdentifier(r.Text("prefix"), int(n))
			}
		case store.TableAttachments:
			attachments = append(attachments, attachment{r.Text("id"), r.Text("filename"), r.Text("storage_path"), fmt.Sprint(r["size"])})
			r["storage_path"] = "" // a matter of the server's storage
		}
		e, err := encoder(t.Name)
		if err != nil {
			return err
		}
		return e.Encode(r)
	})
	if err != nil {
		return err
	}
	for _, t := range store.ProductTables { // empty tables have a file as well
		if _, err := encoder(t.Name); err != nil {
			return err
		}
	}
	for id := range recorded {
		if !defects[id] {
			if head.OutsideDefects == nil {
				head.OutsideDefects = map[string]string{}
			}
			head.OutsideDefects[id] = left[id]
		}
	}

	for _, a := range attachments {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Not compressed: most attachments are already.
		w, err := archive.CreateHeader(&zip.FileHeader{Name: copyAttachments + a.id, Method: zip.Store})
		if err != nil {
			return err
		}
		content, err := s.blobs.Open(ctx, a.path)
		if errors.Is(err, storage.ErrNotFound) {
			return fmt.Errorf("the file of the attachment %q is missing; if it was not deleted just now, delete the attachment and export again", a.name)
		}
		if err != nil {
			return err
		}
		n, err := io.Copy(w, content)
		if err := errors.Join(err, content.Close()); err != nil {
			return err
		}
		if fmt.Sprint(n) != a.size {
			return fmt.Errorf("the file of the attachment %q is damaged: it has %d bytes, not %s", a.name, n, a.size)
		}
	}

	w, err := archive.Create(copyManifest)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(w).Encode(head); err != nil {
		return err
	}
	if err := archive.Close(); err != nil {
		return err
	}
	return buffered.Flush()
}

// ImportResult describes an imported product.
type ImportResult struct {
	Product *model.Product
	// Rows counts what was added by table.
	Rows map[string]int
	// LostDefects are the defects that failed results referred to and this
	// server does not have: they were transferred to another product before
	// the export.
	LostDefects []LostDefect
}

// LostDefect is a defect a campaign result no longer refers to.
type LostDefect struct{ Identifier, Campaign, Test string }

// AuthorizeImport checks that the user may import products, for callers that
// want to know before they receive a large file. Only administrators may: an
// import creates content in other people's names.
func (s *ProductCopyService) AuthorizeImport(ctx context.Context, user *model.User) error {
	if !user.IsAdmin {
		return fmt.Errorf("%w: only administrators can import a product", ErrForbidden)
	}
	r := access.FromContext(ctx)
	if r == nil {
		return nil
	}
	// As with creating a product, the token could not reach the result.
	if r.ProductsRestricted {
		return fmt.Errorf("%w: this token is restricted to existing products", ErrForbidden)
	}
	if r.CapRole(model.RoleOwner) != model.RoleOwner {
		return fmt.Errorf("%w: importing a product needs a token with the owner role", ErrForbidden)
	}
	for scope := range access.FullAccess() {
		if !r.Allows(scope, access.Write) {
			return fmt.Errorf("%w: importing a product needs a token with write access to everything in it, not only to %s", ErrForbidden, access.Admin)
		}
	}
	return nil
}

// Import adds an exported product. mapping names, by username in the file,
// the users of this server to use instead. Either everything is added or
// nothing.
func (s *ProductCopyService) Import(ctx context.Context, user *model.User, in io.Reader, mapping map[string]string) (*ImportResult, error) {
	if err := s.AuthorizeImport(ctx, user); err != nil {
		return nil, err
	}
	file, err := s.blobs.Scratch(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	size, err := io.Copy(file, in)
	if err != nil {
		return nil, fmt.Errorf("receive the file: %w", err)
	}
	archive, err := zip.NewReader(file, size)
	if err != nil {
		return nil, fmt.Errorf("%w: it cannot be read as a zip file", ErrImportFile)
	}
	im := &productImport{s: s, user: user, entries: map[string]*zip.File{}}
	if err := im.open(archive); err != nil {
		return nil, err
	}
	if err := im.checkFree(ctx); err != nil {
		return nil, err
	}
	if err := im.matchUsers(ctx, mapping); err != nil {
		return nil, err
	}

	// The files go first: on SQLite a transaction keeps every other request
	// waiting, and large attachments take a while.
	staged, err := s.blobs.Stage(ctx, im.head.Product.ID)
	if err != nil {
		return nil, err
	}
	defer staged.Discard()
	if err := im.stageAttachments(ctx, staged); err != nil {
		return nil, err
	}

	result := &ImportResult{Rows: map[string]int{}}
	committed := false
	err = inTx(ctx, s.st.Tx, func(ctx context.Context) error {
		if err := lock(ctx, s.st.Tx, "product-import"); err != nil {
			return err
		}
		if err := im.checkFree(ctx); err != nil { // another import may have been faster
			return err
		}
		if err := im.insert(ctx, result); err != nil {
			return err
		}
		if err := staged.Commit(ctx); err != nil {
			return err
		}
		committed = true
		return nil
	})
	if err != nil {
		if committed { // the files are in place, but the rows are not
			if err := s.blobs.DeleteProduct(context.WithoutCancel(ctx), im.head.Product.ID); err != nil {
				slog.Error("remove the files of a failed import", "product_id", im.head.Product.ID, "err", err)
			}
		}
		return nil, err
	}
	if result.Product, err = s.st.Product.GetByID(ctx, im.head.Product.ID); err != nil {
		return nil, err
	}
	return result, nil
}

// productImport is one import in progress.
type productImport struct {
	s       *ProductCopyService
	user    *model.User
	head    copyHeader
	entries map[string]*zip.File
	users   map[string]string // account IDs of the file to those of this server
	files   map[string]stagedFile
	missing map[string]bool // outside defects this server does not have
}

type stagedFile struct {
	path string
	size int64
}

// open checks that the file is a complete export by this version.
func (im *productImport) open(archive *zip.Reader) error {
	var total uint64
	for _, f := range archive.File {
		if _, twice := im.entries[f.Name]; twice {
			return fmt.Errorf("%w: it contains %q twice", ErrImportFile, f.Name)
		}
		im.entries[f.Name] = f
		// zip refuses to unpack more than an entry declares.
		if total += f.UncompressedSize64; total > uint64(im.s.maxBytes) || f.UncompressedSize64 > uint64(im.s.maxBytes) {
			return fmt.Errorf("%w: it is larger than this server accepts (%d MiB unpacked, see WIEKKO_MAX_IMPORT_BYTES)", storage.ErrTooLarge, im.s.maxBytes>>20)
		}
	}
	manifest := im.entries[copyManifest]
	if manifest == nil || manifest.UncompressedSize64 > copyManifestMax {
		return fmt.Errorf("%w: it has no %s", ErrImportFile, copyManifest)
	}
	r, err := manifest.Open()
	if err != nil {
		return fmt.Errorf("%w: %s cannot be read", ErrImportFile, copyManifest)
	}
	defer func() { _ = r.Close() }()
	if err := json.NewDecoder(r).Decode(&im.head); err != nil || im.head.Format != copyFormat || !isUUID(im.head.Product.ID) {
		return fmt.Errorf("%w: %s is not valid", ErrImportFile, copyManifest)
	}
	if v := buildinfo.String(); im.head.Version != v {
		return fmt.Errorf("%w: the file was exported by %s, this server is %s; update the older one and export again", ErrImportVersion, im.head.Version, v)
	}
	known := map[string]bool{copyManifest: true}
	for _, t := range store.ProductTables {
		name := copyData + t.Name + ".jsonl"
		if im.entries[name] == nil {
			return fmt.Errorf("%w: %s is missing", ErrImportFile, name)
		}
		known[name] = true
	}
	for name := range im.entries {
		if id, ok := strings.CutPrefix(name, copyAttachments); !known[name] && (!ok || !isUUID(id)) {
			return fmt.Errorf("%w: it contains the unknown entry %q", ErrImportFile, name)
		}
	}
	return nil
}

// checkFree makes sure the product can be added under its ID and name.
func (im *productImport) checkFree(ctx context.Context) error {
	p := im.head.Product
	products, err := im.s.st.Product.List(ctx)
	if err != nil {
		return err
	}
	for _, other := range products {
		if other.ID == p.ID {
			return fmt.Errorf("%w: it is already here, as %q", ErrProductTaken, other.Name)
		}
		if other.Name == p.Name {
			return fmt.Errorf("%w: another product is named %q; rename one of the two first", ErrProductTaken, p.Name)
		}
	}
	return nil
}

// matchUsers finds an account for every user in the file.
func (im *productImport) matchUsers(ctx context.Context, mapping map[string]string) error {
	to := map[string]string{}
	for from, target := range mapping {
		to[strings.ToLower(strings.TrimSpace(from))] = strings.TrimSpace(target)
	}
	im.users = map[string]string{}
	var unknown []string
	used := map[string]bool{}
	for id, name := range im.head.Users {
		key := strings.ToLower(name)
		target, mapped := to[key]
		if mapped {
			used[key] = true
		} else {
			target = name
		}
		u, err := im.s.st.User.GetByUsername(ctx, target)
		switch {
		case err == nil:
			im.users[id] = u.ID
		case !errors.Is(err, sql.ErrNoRows):
			return err
		case mapped:
			return fmt.Errorf("%w: there is no user %q to use for %q", ErrImportUsers, target, name)
		default:
			unknown = append(unknown, name)
		}
	}
	for _, from := range slices.Sorted(maps.Keys(to)) {
		if !used[from] {
			return fmt.Errorf("%w: the product has no user %q", ErrImportUsers, from)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return &UnknownUsersError{Usernames: unknown}
	}
	return nil
}

func (im *productImport) stageAttachments(ctx context.Context, staged storage.Staged) error {
	im.files = map[string]stagedFile{}
	for name, f := range im.entries {
		id, ok := strings.CutPrefix(name, copyAttachments)
		if !ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := f.Open()
		if err != nil {
			return fmt.Errorf("%w: %s cannot be read", ErrImportFile, name)
		}
		path, size, err := staged.Save(ctx, id, r)
		_ = r.Close()
		if errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) || errors.Is(err, io.ErrUnexpectedEOF) {
			return fmt.Errorf("%w: %s is damaged", ErrImportFile, name)
		}
		if err != nil {
			return err
		}
		im.files[id] = stagedFile{path, size}
	}
	return nil
}

// insert writes all rows. It runs in the import's transaction.
func (im *productImport) insert(ctx context.Context, result *ImportResult) error {
	st := im.s.st
	im.missing = map[string]bool{}
	for id := range im.head.OutsideDefects {
		_, err := st.Defect.GetByID(ctx, id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			im.missing[id] = true
		case err != nil:
			return err
		}
	}
	lost := map[string][]string{} // results to the defects they lose
	for _, t := range store.ProductTables {
		rows, done, err := im.rows(t, lost)
		if err != nil {
			return err
		}
		n, err := st.ProductCopy.Insert(ctx, t, rows)
		done()
		if errors.Is(err, store.ErrRowExists) {
			return fmt.Errorf("%w: something in it is already here, such as an item that was transferred to another product and came with that one", ErrProductTaken)
		}
		if err != nil {
			return err
		}
		result.Rows[t.Name] = n
		if t.Name == store.TableAudit {
			continue // checked row by row, see rows
		}
		// Whatever does not count as the product's would have been added to
		// another one.
		if have, err := st.ProductCopy.Count(ctx, t, im.head.Product.ID); err != nil {
			return err
		} else if have != n {
			return fmt.Errorf("%w: %s holds rows of another product", ErrImportFile, t.Name)
		}
	}
	if len(im.files) > 0 {
		return fmt.Errorf("%w: it holds files without an attachment", ErrImportFile)
	}
	if err := im.recordLostDefects(ctx, lost, result); err != nil {
		return err
	}
	return st.Audit.Create(ctx, &model.AuditEntry{
		ID: uuid.New().String(), ProductID: im.head.Product.ID, EntityType: "product", EntityID: im.head.Product.ID,
		UserID: im.user.ID, Action: AuditActionImport, CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

// rows reads a table's rows from the file, adapted to this server.
func (im *productImport) rows(t store.ProductTable, lost map[string][]string) (next func() (store.CopiedRow, error), done func(), err error) {
	name := copyData + t.Name + ".jsonl"
	damaged := func(err error) error {
		return fmt.Errorf("%w: %s is damaged (%v)", ErrImportFile, name, err)
	}
	r, err := im.entries[name].Open()
	if err != nil {
		return nil, nil, damaged(err)
	}
	dec := json.NewDecoder(r)
	dec.UseNumber()
	read := func() (store.CopiedRow, error) {
		var row store.CopiedRow
		if err := dec.Decode(&row); errors.Is(err, io.EOF) {
			return nil, nil
		} else if err != nil {
			return nil, damaged(err)
		}
		if row == nil {
			return nil, damaged(errors.New("empty row"))
		}
		return row, nil
	}

	// Two users of the file can become the same one here. That user is a
	// member once, with the higher role, and assigned once.
	if t.Name == "product_roles" {
		var roles []store.CopiedRow
		for {
			row, err := read()
			if err != nil {
				_ = r.Close()
				return nil, nil, err
			}
			if row == nil {
				break
			}
			roles = append(roles, row)
		}
		slices.SortStableFunc(roles, func(a, b store.CopiedRow) int {
			return roleRank(b.Text("role")) - roleRank(a.Text("role"))
		})
		read = func() (store.CopiedRow, error) {
			if len(roles) == 0 {
				return nil, nil
			}
			row := roles[0]
			roles = roles[1:]
			return row, nil
		}
	}
	once := map[string]string{"product_roles": "product_id", "requirement_assignments": "requirement_id", "defect_assignments": "defect_id"}[t.Name]
	seen := map[string]bool{}

	next = func() (store.CopiedRow, error) {
		for {
			row, err := read()
			if row == nil || err != nil {
				return nil, err
			}
			userFields(t, row, func(id string) string {
				if here, ok := im.users[id]; ok {
					return here
				}
				return id
			})
			if once != "" {
				key := row.Text(once) + " " + row.Text("user_id")
				if seen[key] {
					continue
				}
				seen[key] = true
			}
			switch t.Name {
			case "products":
				if row.Text("id") != im.head.Product.ID || row.Text("name") != im.head.Product.Name {
					return nil, fmt.Errorf("%w: it describes two products", ErrImportFile)
				}
			case store.TableAudit:
				if row.Text("product_id") != im.head.Product.ID {
					return nil, fmt.Errorf("%w: %s holds rows of another product", ErrImportFile, t.Name)
				}
			case store.TableResultDefects, store.TableEventDefects:
				if id := row.Text("defect_id"); im.missing[id] {
					if result := row.Text("result_id"); result != "" {
						lost[result] = append(lost[result], im.head.OutsideDefects[id])
					}
					continue
				}
			case store.TableAttachments:
				id := row.Text("id")
				f, ok := im.files[id]
				if !ok || fmt.Sprint(row["size"]) != fmt.Sprint(f.size) {
					return nil, fmt.Errorf("%w: the file of attachment %s is missing or has the wrong size", ErrImportFile, id)
				}
				row["storage_path"] = f.path
				delete(im.files, id)
			}
			return row, nil
		}
	}
	return next, func() { _ = r.Close() }, nil
}

// recordLostDefects leaves a comment on the test cases whose failed results
// referred to defects this server does not have. The results keep their
// verdict.
func (im *productImport) recordLostDefects(ctx context.Context, lost map[string][]string, result *ImportResult) error {
	st := im.s.st
	notes := map[string][]string{} // by test case
	for _, id := range slices.Sorted(maps.Keys(lost)) {
		res, err := st.CampaignResult.GetByID(ctx, id)
		if err != nil {
			return err
		}
		campaign, err := st.TestingCampaign.GetByID(ctx, res.CampaignID)
		if err != nil {
			return err
		}
		for _, identifier := range lost[id] {
			result.LostDefects = append(result.LostDefects, LostDefect{Identifier: identifier, Campaign: campaign.Name, Test: res.TestTitle})
		}
		if res.TestCaseID != "" {
			notes[res.TestCaseID] = append(notes[res.TestCaseID], fmt.Sprintf("- %s in “%s”", strings.Join(lost[id], ", "), campaign.Name))
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for testCase, lines := range notes {
		if err := st.Comment.Create(ctx, &model.Comment{
			ID: uuid.New().String(), ProductID: im.head.Product.ID, OwnerType: model.OwnerTypeTestCase, OwnerID: testCase, UserID: im.user.ID,
			Body: "This product was moved from another server. Results of this test case referred to defects that had been transferred to another product and are not on this server:\n\n" +
				strings.Join(lines, "\n"),
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
	}
	return nil
}
