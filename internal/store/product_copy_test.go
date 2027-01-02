// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package store

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"wiekko.net/internal/database/dbtest"
)

// TestProductTablesCoverSchema fails when a table is neither copied with a
// product nor listed as staying behind (FR-179), and when a copied table
// refers to accounts or to its own rows in a column ProductTables does not
// name.
func TestProductTablesCoverSchema(t *testing.T) {
	conn := dbtest.Open(t, dbtest.SQLite)
	names := func(query string, args ...any) []string {
		t.Helper()
		rows, err := conn.Query(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	tables := names(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	copied := map[string]int{}
	for i, pt := range ProductTables {
		copied[pt.Name] = i
		if !slices.Contains(tables, pt.Name) {
			t.Errorf("ProductTables names %s, which does not exist", pt.Name)
		}
	}
	for _, table := range tables {
		i, ok := copied[table]
		_, stays := NotInProductCopy[table]
		if ok == stays {
			t.Errorf("table %s must be either in ProductTables, so that a product takes it to another server, or in NotInProductCopy", table)
		}
		if !ok {
			continue
		}
		pt := ProductTables[i]
		for _, column := range names(`SELECT name FROM pragma_table_info(?)`, table) {
			var parent string
			err := conn.QueryRow(`SELECT "table" FROM pragma_foreign_key_list(?) WHERE "from" = ?`, table, column).Scan(&parent)
			if err != nil && err != sql.ErrNoRows {
				t.Fatal(err)
			}
			isUser := parent == "users" || strings.HasSuffix(column, "user_id") || strings.HasSuffix(column, "_by")
			if isUser != slices.Contains(pt.Users, column) {
				t.Errorf("%s.%s: holds a user ID: %v, listed in Users: %v", table, column, isUser, !isUser)
			}
			if (parent == table) != slices.Contains(pt.later, column) {
				t.Errorf("%s.%s: refers to the same table: %v", table, column, parent == table)
			}
			if p, ok := copied[parent]; parent != "" && parent != "users" && parent != table && (!ok || p > i) {
				t.Errorf("%s comes before %s, which it refers to", table, parent)
			}
		}
	}
}
