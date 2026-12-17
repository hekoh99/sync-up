package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/hekoh99/sync-up/internal/persistence/sqlite/migrations"
	gormsqlite "gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Database owns the SQLite connection pools and applies schema migrations.
// Repositories borrow its connections; close it after all users have stopped.
type Database struct {
	writeDB  *sql.DB
	writeORM *gorm.DB
	readDB   *sql.DB
	readORM  *gorm.DB
}

// Open opens the SQLite database and applies its migrations.
func Open(path string) (*Database, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("sqlite database path is required")
	}

	dsn := &url.URL{
		Scheme: "file",
	}

	if strings.HasPrefix(path, "/") {
		dsn.Path = path
	} else if path == ":memory:" {
		dsn.Opaque = path
	} else {
		dsn.Opaque = (&url.URL{
			Path: path,
		}).EscapedPath()
	}

	query := dsn.Query()
	query.Set("_busy_timeout", "5000")
	query.Set("_foreign_keys", "on")
	query.Set("_txlock", "immediate")
	dsn.RawQuery = query.Encode()

	db, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("sqlite open writer: %w", err)
	}

	db.SetMaxOpenConns(1)

	if err := migrations.Initialize(db); err != nil {
		db.Close()

		return nil, fmt.Errorf("sqlite initialize schema: %w", err)
	}

	if path != ":memory:" {
		if err := enableWAL(db); err != nil {
			db.Close()

			return nil, fmt.Errorf("sqlite enable WAL: %w", err)
		}
	}

	orm, err := openGORM(db)
	if err != nil {
		db.Close()

		return nil, fmt.Errorf("sqlite initialize writer: %w", err)
	}

	database := &Database{
		writeDB:  db,
		writeORM: orm,
		readDB:   db,
		readORM:  orm,
	}

	// Private in-memory databases cannot use WAL or be shared by separate pools.
	if path == ":memory:" {
		return database, nil
	}

	query.Set("_txlock", "deferred")
	query.Set("_query_only", "on")
	dsn.RawQuery = query.Encode()

	readDB, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		db.Close()

		return nil, fmt.Errorf("sqlite open reader: %w", err)
	}
	readDB.SetMaxOpenConns(4)

	readORM, err := openGORM(readDB)
	if err != nil {
		readDB.Close()
		db.Close()

		return nil, fmt.Errorf("sqlite initialize reader: %w", err)
	}

	database.readDB = readDB
	database.readORM = readORM

	return database, nil
}

func enableWAL(db *sql.DB) error {
	var mode string

	if err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		return err
	}

	if !strings.EqualFold(mode, "wal") {
		return errors.New("SQLite did not enable WAL")
	}

	return nil
}

func openGORM(db *sql.DB) (*gorm.DB, error) {
	return gorm.Open(gormsqlite.New(gormsqlite.Config{
		Conn: db,
	}), &gorm.Config{
		Logger:                 logger.Default.LogMode(logger.Silent),
		SkipDefaultTransaction: true,
	})
}

func (r *Database) Close() error {
	if r.readDB == r.writeDB {
		return r.writeDB.Close()
	}

	return errors.Join(r.readDB.Close(), r.writeDB.Close())
}
