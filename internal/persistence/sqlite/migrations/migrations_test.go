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

func TestInitializeCreatesSubmissionSchema(t *testing.T) {
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "fresh.sqlite")+"?_foreign_keys=on&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := Initialize(db); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('sessions', 'availability_submissions', 'availability_ranges')").Scan(&count); err != nil || count != 3 {
		t.Fatalf("submission schema tables: %d, %v", count, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'participants'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("obsolete membership table exists: %d, %v", count, err)
	}

	rows, err := db.Query("SELECT name FROM pragma_table_info('availability_submissions') ORDER BY cid")
	if err != nil {
		t.Fatal(err)
	}
	var columns []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	want := []string{"session_id", "user_id", "time_zone"}
	if len(columns) != len(want) {
		t.Fatalf("submission columns: %v", columns)
	}
	for i := range want {
		if columns[i] != want[i] {
			t.Fatalf("submission columns: %v", columns)
		}
	}

	if _, err := db.Exec("INSERT INTO sessions (id, group_id, creator_id, title, status) VALUES ('session', 'group', 'creator', 'Meeting', 'open')"); err != nil {
		t.Fatal(err)
	}
	if err := Initialize(db); err != nil {
		t.Fatalf("reinitializing schema: %v", err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil || count != 2 {
		t.Fatalf("migration count: %d, %v", count, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM sessions WHERE id = 'session'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("reinitializing changed data: %d, %v", count, err)
	}
}

func TestInitializeUpgradesExistingSchedulingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.sqlite")
	database, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	availableMigrations, err := loadMigrations(migrationFiles)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyMigrations(database, availableMigrations[:1]); err != nil {
		t.Fatal(err)
	}

	_, err = database.Exec(`
		INSERT INTO sessions (id, group_id, creator_id, title, status)
		VALUES ('session', 'telegram:-1', 'user', 'Meeting', 'open')`)
	if err != nil {
		t.Fatal(err)
	}

	if err := Initialize(database); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := database.QueryRow("SELECT COUNT(*) FROM sessions WHERE id = 'session'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("scheduling data after migration = %d, %v", count, err)
	}
	if err := database.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil || count != 2 {
		t.Fatalf("applied migration count = %d, %v", count, err)
	}
	if err := Initialize(database); err != nil {
		t.Fatalf("reinitializing upgraded database: %v", err)
	}
}

func TestInitializeCreatesSingleTelegramGroupTable(t *testing.T) {
	database, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "telegram.sqlite")+"?_foreign_keys=on&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	if err := Initialize(database); err != nil {
		t.Fatal(err)
	}

	_, err = database.Exec(`INSERT INTO telegram_groups (group_id, initial_chat_id, current_chat_id)
		VALUES ('telegram:-1', -1, -101)`)
	if err != nil {
		t.Fatal(err)
	}

	var language, notificationMode string
	row := database.QueryRow(`SELECT language, notification_mode FROM telegram_groups WHERE group_id = ?`, "telegram:-1")
	if err := row.Scan(&language, &notificationMode); err != nil {
		t.Fatal(err)
	}
	if language != "en" || notificationMode != "default" {
		t.Fatalf("default settings = %s, %s", language, notificationMode)
	}

	var historyTables int
	err = database.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'telegram_chat_ids'").Scan(&historyTables)
	if err != nil || historyTables != 0 {
		t.Fatalf("obsolete mapping tables = %d, %v", historyTables, err)
	}
}
