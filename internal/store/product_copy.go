// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Copying a whole product between servers (FR-179). Rows are read and written
// as they are, without going through the models: an export that named every
// column would silently lose one added later. ProductTables lists the tables;
// a test fails when the schema has one that is in neither list below.

// ProductTable is a table with rows that belong to a product.
type ProductTable struct {
	Name string
	// where selects a product's rows; it takes the product ID once.
	where string
	order string // primary key
	// Users are the columns holding user IDs, which differ between servers.
	Users []string
	// later are references to rows of the same table, which may come after
	// the row itself. They are set once all rows exist.
	later []string
}

const ofProduct = "product_id = ?"

func under(column, parent string) string {
	return column + " IN (SELECT id FROM " + parent + " WHERE product_id = ?)"
}

// ProductTables are the tables of a product in the order an import fills
// them: referenced rows first.
var ProductTables = []ProductTable{
	{Name: "products", where: "id = ?"},
	{Name: "product_roles", where: ofProduct, Users: []string{"user_id"}},
	{Name: "milestones", where: ofProduct},
	{Name: "components", where: ofProduct},
	{Name: "capabilities", where: ofProduct},
	{Name: "statuses", where: ofProduct},
	{Name: "categories", where: ofProduct},
	{Name: "sprints", where: ofProduct},
	{Name: "runtime_environments", where: ofProduct},
	{Name: "pyramid_levels", where: ofProduct, later: []string{"parent_id"}},
	{Name: "requirements", where: ofProduct, later: []string{"parent_id"}},
	{Name: "defects", where: ofProduct},
	{Name: "constraints", where: ofProduct},
	{Name: "documents", where: ofProduct, later: []string{"superseded_by_id"}},
	{Name: "document_revisions", where: under("document_id", "documents"), Users: []string{"user_id"}},
	{Name: "test_cases", where: ofProduct},
	{Name: "test_case_environments", where: under("test_case_id", "test_cases")},
	{Name: "testing_campaigns", where: ofProduct, Users: []string{"closed_by"}},
	{Name: "campaign_tests", where: under("campaign_id", "testing_campaigns")},
	{Name: "campaign_results", where: under("campaign_id", "testing_campaigns"), Users: []string{"executed_by"}},
	{Name: "campaign_result_events", where: under("campaign_id", "testing_campaigns"), Users: []string{"user_id"}},
	{Name: TableResultDefects, order: "result_id, defect_id",
		where: "result_id IN (SELECT r.id FROM campaign_results r JOIN testing_campaigns c ON c.id = r.campaign_id WHERE c.product_id = ?)"},
	{Name: TableEventDefects, order: "event_id, defect_id",
		where: "event_id IN (SELECT e.id FROM campaign_result_events e JOIN testing_campaigns c ON c.id = e.campaign_id WHERE c.product_id = ?)"},
	{Name: "requirement_assignments", where: under("requirement_id", "requirements"), Users: []string{"user_id"}},
	{Name: "defect_assignments", where: under("defect_id", "defects"), Users: []string{"user_id"}},
	{Name: "test_case_requirements", where: under("test_case_id", "test_cases")},
	{Name: "test_case_constraints", where: under("test_case_id", "test_cases")},
	{Name: "test_case_documents", where: under("test_case_id", "test_cases")},
	{Name: "requirement_capabilities", where: under("requirement_id", "requirements")},
	{Name: "constraint_capabilities", where: under("constraint_id", "constraints")},
	{Name: "requirement_documents", where: under("requirement_id", "requirements")},
	{Name: "constraint_documents", where: under("constraint_id", "constraints")},
	{Name: "defect_links", where: under("defect_id", "defects")},
	{Name: "transferred_items", where: ofProduct, order: "item_id"},
	{Name: "comments", where: ofProduct, Users: []string{"user_id"}},
	{Name: TableAttachments, where: ofProduct, Users: []string{"user_id"}},
	{Name: TableAudit, where: ofProduct, Users: []string{"user_id"}},
}

// Tables an export or import treats specially.
const (
	TableAttachments   = "attachments"
	TableAudit         = "audit_trail"
	TableResultDefects = "campaign_result_defects"
	TableEventDefects  = "campaign_result_event_defects"
)

// NotInProductCopy are the tables that stay behind, and why.
var NotInProductCopy = map[string]string{
	"_nexmap_meta":                   "belongs to the database",
	"schema_migrations":              "belongs to the database",
	"settings":                       "belongs to the server",
	"users":                          "accounts are matched by username",
	"personal_data":                  "belongs to accounts",
	"sessions":                       "belongs to accounts",
	"totp_recovery_codes":            "belongs to accounts",
	"login_challenges":               "belongs to accounts",
	"password_reset_tokens":          "belongs to accounts",
	"external_identities":            "belongs to accounts",
	"external_flows":                 "belongs to accounts",
	"personal_access_tokens":         "credentials of the old server",
	"personal_access_token_products": "credentials of the old server",
	"invitations":                    "links to the old server",
	"notifications":                  "about events on the old server",
	"notification_items":             "about events on the old server",
	"notification_mutes":             "belongs to accounts",
}

// CopiedRow is a row as an export holds it: strings, numbers (json.Number or
// int64) and nil by column name. Booleans are 0 and 1, and timestamps RFC 3339
// strings, whichever engine they come from.
type CopiedRow map[string]any

// Text returns a column's string, or "" for NULL.
func (r CopiedRow) Text(column string) string {
	s, _ := r[column].(string)
	return s
}

// ErrRowExists is returned when a row to insert is already there.
var ErrRowExists = errors.New("this is already on the server")

// ProductCopyStore reads and writes all rows of a product.
type ProductCopyStore interface {
	// Read calls fn for every row of the product, table by table in the order
	// of ProductTables, all from one moment in time. fn must not use the
	// database.
	Read(ctx context.Context, productID string, fn func(t ProductTable, r CopiedRow) error) error
	// Usernames maps the IDs of all existing accounts to their usernames.
	Usernames(ctx context.Context) (map[string]string, error)
	// Insert writes the rows next yields until it returns nil and reports how
	// many there were. A row that exists makes it fail with ErrRowExists,
	// except in the audit trail, which outlives a deleted product: what is
	// left there of an earlier stay is kept.
	Insert(ctx context.Context, t ProductTable, next func() (CopiedRow, error)) (int, error)
	// Count returns how many rows of the table belong to the product.
	Count(ctx context.Context, t ProductTable, productID string) (int, error)
}

type productCopyStore struct{ db *DB }

func (s *productCopyStore) Read(ctx context.Context, productID string, fn func(t ProductTable, r CopiedRow) error) error {
	// On SQLite any transaction sees one state of the database.
	var opts *sql.TxOptions
	if s.db.dialect == Postgres {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, t := range ProductTables {
		if err := readTable(ctx, tx, t, productID, fn); err != nil {
			return fmt.Errorf("read %s: %w", t.Name, err)
		}
	}
	return nil
}

func readTable(ctx context.Context, tx *Tx, t ProductTable, productID string, fn func(t ProductTable, r CopiedRow) error) error {
	order := t.order
	if order == "" {
		order = "id"
	}
	rows, err := tx.QueryContext(ctx, `SELECT * FROM `+t.Name+` WHERE `+t.where+` ORDER BY `+order, productID)
	if err != nil {
		return err
	}
	defer closeRows(rows)
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	values, dest := make([]any, len(columns)), make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		r := make(CopiedRow, len(columns))
		for i, c := range columns {
			if r[c], err = portable(values[i]); err != nil {
				return fmt.Errorf("column %s: %w", c, err)
			}
		}
		if err := fn(t, r); err != nil {
			return err
		}
	}
	return rows.Err()
}

// portable turns a driver value into one both engines can store.
func portable(v any) (any, error) {
	switch v := v.(type) {
	case nil, string, int64:
		return v, nil
	case int32:
		return int64(v), nil
	case bool:
		if v {
			return int64(1), nil
		}
		return int64(0), nil
	case []byte:
		return string(v), nil
	case time.Time:
		return FormatTimestamp(v), nil
	}
	return nil, fmt.Errorf("unexpected type %T", v)
}

func (s *productCopyStore) Usernames(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, username FROM users`)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// columnTypes returns the table's columns and whether each is a boolean.
func (s *productCopyStore) columnTypes(ctx context.Context, table string) (columns []string, isBool []bool, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM `+table+` WHERE 1 = 0`)
	if err != nil {
		return nil, nil, err
	}
	defer closeRows(rows)
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, nil, err
	}
	for _, t := range types {
		columns = append(columns, t.Name())
		isBool = append(isBool, strings.HasPrefix(strings.ToUpper(t.DatabaseTypeName()), "BOOL"))
	}
	return columns, isBool, rows.Err()
}

func (s *productCopyStore) Insert(ctx context.Context, t ProductTable, next func() (CopiedRow, error)) (int, error) {
	columns, isBool, err := s.columnTypes(ctx, t.Name)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	// Without the DO NOTHING, Postgres would report a conflict by aborting
	// the transaction.
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO `+t.Name+` ("`+strings.Join(columns, `", "`)+`") VALUES (?`+
		strings.Repeat(", ?", len(columns)-1)+`) ON CONFLICT DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()

	type reference struct{ id, column, target string }
	var references []reference
	n := 0
	for {
		r, err := next()
		if err != nil {
			return 0, err
		}
		if r == nil {
			break
		}
		n++
		if len(r) != len(columns) {
			return 0, fmt.Errorf("row %d of %s has %d columns, want %d", n, t.Name, len(r), len(columns))
		}
		args := make([]any, len(columns))
		for i, c := range columns {
			v, ok := r[c]
			if !ok {
				return 0, fmt.Errorf("row %d of %s has no column %s", n, t.Name, c)
			}
			if v != nil && slices.Contains(t.later, c) {
				references = append(references, reference{r.Text("id"), c, r.Text(c)})
				v = nil
			}
			if args[i], err = bindable(v, isBool[i]); err != nil {
				return 0, fmt.Errorf("row %d of %s, column %s: %w", n, t.Name, c, err)
			}
		}
		res, err := stmt.ExecContext(ctx, args...)
		if err != nil {
			return 0, fmt.Errorf("write %s: %w", t.Name, err)
		}
		if added, err := res.RowsAffected(); err != nil {
			return 0, err
		} else if added == 0 && t.Name != TableAudit {
			return 0, ErrRowExists
		}
	}
	for _, ref := range references {
		if _, err := tx.ExecContext(ctx, `UPDATE `+t.Name+` SET `+ref.column+` = ? WHERE id = ?`, ref.target, ref.id); err != nil {
			return 0, fmt.Errorf("write %s: %w", t.Name, err)
		}
	}
	return n, tx.Commit()
}

// bindable turns a value of an export into a statement argument.
func bindable(v any, isBool bool) (any, error) {
	if n, ok := v.(json.Number); ok {
		i, err := n.Int64()
		if err != nil {
			return nil, errors.New("not a whole number")
		}
		v = i
	}
	switch v := v.(type) {
	case nil, string:
		return v, nil
	case int64:
		if isBool {
			return v != 0, nil
		}
		return v, nil
	}
	return nil, fmt.Errorf("unexpected type %T", v)
}

func (s *productCopyStore) Count(ctx context.Context, t ProductTable, productID string) (n int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t.Name+` WHERE `+t.where, productID).Scan(&n)
	return n, err
}
