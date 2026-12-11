package migrations

import (
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"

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
