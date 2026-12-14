package migrations

import (
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func TestMigrationValidation(t *testing.T) {
	for _, files := range []fstest.MapFS{
		{
			"000_invalid.sql": &fstest.MapFile{
				Data: []byte("SELECT 1;"),
			},
		},
		{
			"001_a.sql": &fstest.MapFile{
				Data: []byte("SELECT 1;"),
			},
			"1_b.sql": &fstest.MapFile{
				Data: []byte("SELECT 2;"),
			},
		},
		{
			"bad.sql": &fstest.MapFile{
				Data: []byte("SELECT 1;"),
			},
		},
	} {
		if _, err := loadMigrations(files); err == nil {
			t.Fatal("invalid migrations accepted")
		}
	}
}

func TestMigrationRollbackAndCompatibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migration.sqlite")
	db, err := sql.Open("sqlite3", "file:"+path+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	bad := []migration{
		{
			version:  1,
			sql:      "CREATE TABLE first (id INTEGER);",
			checksum: "a",
		},
		{
			version:  2,
			sql:      "INVALID SQL",
			checksum: "b",
		},
	}

	if err := applyMigrations(db, bad); err == nil {
		t.Fatal("invalid migration succeeded")
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('first', 'schema_migrations')").Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed migrations were not rolled back: %d, %v", count, err)
	}

	if err := applyMigrations(db, bad[:1]); err != nil {
		t.Fatal(err)
	}

	if err := applyMigrations(db, bad); err == nil {
		t.Fatal("invalid pending migration succeeded")
	}

	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil || count != 1 {
		t.Fatalf("failed pending migration changed applied versions: %d, %v", count, err)
	}

	if err := applyMigrations(db, bad[:1]); err != nil {
		t.Fatalf("applied migration was rerun: %v", err)
	}

	changed := []migration{
		{
			version:  1,
			sql:      "SELECT 1;",
			checksum: "changed",
		},
	}

	if err := applyMigrations(db, changed); err == nil {
		t.Fatal("changed applied migration accepted")
	}

	if err := applyMigrations(db, nil); err == nil {
		t.Fatal("unknown applied migration accepted")
	}
}

func TestNativeTimestampMigration(t *testing.T) {
	steps, err := loadMigrations(migrationFiles)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		start     string
		end       string
		wantError bool
	}{
		{
			name:  "supported timestamps",
			start: "1000000002026-01-01T00:00:00.000000000Z",
			end:   "1000000002026-01-01T01:00:00.123456789Z",
		},
		{
			name:      "unsupported year",
			start:     "1000000010000-01-01T00:00:00.000000000Z",
			end:       "1000000010000-01-01T01:00:00.000000000Z",
			wantError: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "legacy.sqlite")+"?_foreign_keys=on&_txlock=immediate")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()

			if err := applyMigrations(db, steps[:1]); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO sessions VALUES (?, ?, ?, ?, ?, ?)", "session", "creator", "Meeting", "confirmed", tc.start, tc.end); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO participants VALUES (?, ?, ?, ?)", "session", "user", "UTC", true); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO availability_ranges VALUES (?, ?, ?, ?)", "session", "user", tc.start, tc.end); err != nil {
				t.Fatal(err)
			}

			err = applyMigrations(db, steps[:2])
			if tc.wantError {
				if err == nil {
					t.Fatal("unsupported timestamp was migrated")
				}
				var stored string
				if err := db.QueryRow("SELECT start FROM availability_ranges").Scan(&stored); err != nil || stored != tc.start {
					t.Fatalf("failed migration changed availability: %s, %v", stored, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			var confirmedEnd, availabilityEnd time.Time
			if err := db.QueryRow("SELECT confirmed_end FROM sessions").Scan(&confirmedEnd); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT end FROM availability_ranges").Scan(&availabilityEnd); err != nil {
				t.Fatal(err)
			}
			want := time.Date(2026, 1, 1, 1, 0, 0, 123456789, time.UTC)
			if !confirmedEnd.Equal(want) || !availabilityEnd.Equal(want) {
				t.Fatalf("timestamp migration lost precision: %v, %v", confirmedEnd, availabilityEnd)
			}
		})
	}
}

func TestGroupMigrationRequiresExplicitLegacyIdentity(t *testing.T) {
	steps, err := loadMigrations(migrationFiles)
	if err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "legacy.sqlite")+"?_foreign_keys=on&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := applyMigrations(db, steps[:2]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO sessions (id, creator_id, title, status) VALUES ('legacy', 'creator', 'Meeting', 'open')"); err != nil {
		t.Fatal(err)
	}

	if err := applyMigrations(db, steps); err == nil {
		t.Fatal("legacy session received an invented Group ID")
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil || count != 2 {
		t.Fatalf("failed group migration changed versions: %d, %v", count, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM sessions WHERE id = 'legacy'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("failed group migration removed legacy session: %d, %v", count, err)
	}
}
