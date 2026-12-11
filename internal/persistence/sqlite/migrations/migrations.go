package migrations

import (
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
)

//go:embed *.sql
var migrationFiles embed.FS

var migrationName = regexp.MustCompile(`^([0-9]+)_[a-zA-Z0-9_-]+\.sql$`)

type migration struct {
	version  int64
	sql      string
	checksum string
}

func loadMigrations(files fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, err
	}

	migrations := make([]migration, 0, len(entries))
	seen := make(map[int64]bool)

	for _, entry := range entries {
		matches := migrationName.FindStringSubmatch(entry.Name())
		if entry.IsDir() || matches == nil {
			return nil, fmt.Errorf("invalid migration filename %q", entry.Name())
		}

		version, err := strconv.ParseInt(matches[1], 10, 64)
		if err != nil || version <= 0 || seen[version] {
			return nil, fmt.Errorf("invalid or duplicate migration version in %q", entry.Name())
		}

		data, err := fs.ReadFile(files, entry.Name())
		if err != nil {
			return nil, err
		}

		digest := sha256.Sum256(data)
		migrations = append(migrations, migration{
			version:  version,
			sql:      string(data),
			checksum: hex.EncodeToString(digest[:]),
		})
		seen[version] = true
	}

	sort.Slice(migrations, func(i, j int) bool {
		return migrations[i].version < migrations[j].version
	})

	return migrations, nil
}

// Initialize applies the embedded migrations to the database. The SQLite
// connection must use immediate transactions to serialize concurrent callers.
func Initialize(db *sql.DB) error {
	migrations, err := loadMigrations(migrationFiles)
	if err != nil {
		return err
	}

	return applyMigrations(db, migrations)
}

// SQLite's immediate transaction serializes version checks and migration writes.
func applyMigrations(db *sql.DB, migrations []migration) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var migrationTableCount int
	if err := tx.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'").Scan(&migrationTableCount); err != nil {
		return err
	}

	if migrationTableCount == 0 {
		var existingTables int

		if err := tx.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'").Scan(&existingTables); err != nil {
			return err
		}

		if existingTables != 0 {
			return fmt.Errorf("unversioned database is incompatible; recreate it or migrate its data explicitly")
		}

		if _, err := tx.Exec("CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, checksum TEXT NOT NULL)"); err != nil {
			return err
		}
	}

	rows, err := tx.Query("SELECT version, checksum FROM schema_migrations ORDER BY version")
	if err != nil {
		return err
	}

	index := 0

	for rows.Next() {
		var version int64
		var checksum string

		if err := rows.Scan(&version, &checksum); err != nil {
			rows.Close()

			return err
		}

		if index >= len(migrations) || migrations[index].version != version || migrations[index].checksum != checksum {
			rows.Close()

			return fmt.Errorf("incompatible applied migration %d", version)
		}

		index++
	}

	if err := rows.Err(); err != nil {
		rows.Close()

		return err
	}

	if err := rows.Close(); err != nil {
		return err
	}

	for _, item := range migrations[index:] {
		if _, err := tx.Exec(item.sql); err != nil {
			return fmt.Errorf("apply migration %d: %w", item.version, err)
		}

		if _, err := tx.Exec("INSERT INTO schema_migrations (version, checksum) VALUES (?, ?)", item.version, item.checksum); err != nil {
			return err
		}
	}

	return tx.Commit()
}
