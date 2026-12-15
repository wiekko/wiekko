// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package database_test

import (
	"database/sql"
	"strings"
	"testing"

	"wiekko.net/internal/database"
)

// TestMigrationKeepsResultDefects checks migration 7 (FR-173): results and
// events keep the one defect they could have until then.
func TestMigrationKeepsResultDefects(t *testing.T) {
	eachEmpty(t, func(t *testing.T, driver string, db *sql.DB) {
		upTo6, err := database.MigrationsUpTo(driver, 6)
		if err != nil {
			t.Fatal(err)
		}
		if err := database.MigrateFS(db, driver, upTo6, nil); err != nil {
			t.Fatalf("migrate to 6: %v", err)
		}
		// #n stands for an ID, NOW for a timestamp.
		expand := func(q string) string {
			for i := 9; i > 0; i-- {
				n := string(rune('0' + i))
				q = strings.ReplaceAll(q, "#"+n, "'00000000-0000-4000-8000-00000000000"+n+"'")
			}
			return strings.ReplaceAll(q, "NOW", "'2026-01-01T00:00:00Z'")
		}
		for _, q := range []string{
			`INSERT INTO products (id, name, created_at, updated_at) VALUES (#1, 'Aviary', NOW, NOW)`,
			`INSERT INTO defects (id, product_id, title, created_at, updated_at) VALUES (#2, #1, 'Crash', NOW, NOW)`,
			`INSERT INTO testing_campaigns (id, product_id, name, created_at, updated_at) VALUES (#3, #1, 'Release', NOW, NOW)`,
			`INSERT INTO campaign_tests (id, campaign_id, title, created_at) VALUES (#4, #3, 'Login', NOW)`,
			`INSERT INTO campaign_tests (id, campaign_id, title, created_at) VALUES (#5, #3, 'Logout', NOW)`,
			`INSERT INTO campaign_results (id, campaign_id, campaign_test_id, status, defect_id, updated_at) VALUES (#6, #3, #4, 'failed', #2, NOW)`,
			`INSERT INTO campaign_results (id, campaign_id, campaign_test_id, status, updated_at) VALUES (#7, #3, #5, 'passed', NOW)`,
			`INSERT INTO campaign_result_events (id, result_id, campaign_id, to_status, defect_id, created_at) VALUES (#8, #6, #3, 'failed', #2, NOW)`,
			`INSERT INTO campaign_result_events (id, result_id, campaign_id, to_status, created_at) VALUES (#9, #7, #3, 'passed', NOW)`,
		} {
			if _, err := db.Exec(expand(q)); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}

		if err := database.Migrate(db, driver, nil); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		for q, want := range map[string]int{
			`SELECT COUNT(*) FROM campaign_results`:                                                      2,
			`SELECT COUNT(*) FROM campaign_result_defects`:                                               1,
			`SELECT COUNT(*) FROM campaign_result_defects WHERE result_id = #6 AND defect_id = #2`:       1,
			`SELECT COUNT(*) FROM campaign_result_events`:                                                2,
			`SELECT COUNT(*) FROM campaign_result_event_defects`:                                         1,
			`SELECT COUNT(*) FROM campaign_result_event_defects WHERE event_id = #8 AND defect_id = #2`:  1,
			`SELECT COUNT(*) FROM campaign_result_event_defects WHERE event_id = #8 AND change = 'kept'`: 1,
		} {
			var n int
			if err := db.QueryRow(expand(q)).Scan(&n); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			if n != want {
				t.Errorf("%s = %d, want %d", q, n, want)
			}
		}
	})
}
