package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/hekoh99/sync-up/internal/persistence/sqlite/migrations"
	"github.com/hekoh99/sync-up/internal/scheduling"
	"github.com/mattn/go-sqlite3"
	gormsqlite "gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type Repository struct {
	writeDB  *sql.DB
	writeORM *gorm.DB
	readDB   *sql.DB
	readORM  *gorm.DB
}

var _ scheduling.SessionRepository = (*Repository)(nil)

// Open opens a database and initializes the repository schema.
func Open(path string) (*Repository, error) {
	if strings.TrimSpace(path) == "" {
		return nil, repoError(scheduling.InvalidInput, "sqlite.Open", "database path is required", nil)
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
		return nil, repoError(scheduling.Internal, "sqlite.Open", "open writer", err)
	}

	db.SetMaxOpenConns(1)

	if err := migrations.Initialize(db); err != nil {
		db.Close()

		return nil, repoError(scheduling.Internal, "sqlite.Open", "initialize schema", err)
	}

	if path != ":memory:" {
		if err := enableWAL(db); err != nil {
			db.Close()

			return nil, repoError(scheduling.Internal, "sqlite.Open", "enable WAL", err)
		}
	}

	orm, err := openGORM(db)
	if err != nil {
		db.Close()

		return nil, repoError(scheduling.Internal, "sqlite.Open", "initialize writer", err)
	}

	repository := &Repository{
		writeDB:  db,
		writeORM: orm,
		readDB:   db,
		readORM:  orm,
	}

	// Private in-memory databases cannot use WAL or be shared by separate pools.
	if path == ":memory:" {
		return repository, nil
	}

	query.Set("_txlock", "deferred")
	query.Set("_query_only", "on")
	dsn.RawQuery = query.Encode()

	readDB, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		db.Close()

		return nil, repoError(scheduling.Internal, "sqlite.Open", "open reader", err)
	}
	readDB.SetMaxOpenConns(4)

	readORM, err := openGORM(readDB)
	if err != nil {
		readDB.Close()
		db.Close()

		return nil, repoError(scheduling.Internal, "sqlite.Open", "initialize reader", err)
	}

	repository.readDB = readDB
	repository.readORM = readORM

	return repository, nil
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

func (r *Repository) Close() error {
	if r.readDB == r.writeDB {
		return r.writeDB.Close()
	}

	return errors.Join(r.readDB.Close(), r.writeDB.Close())
}

func (r *Repository) Create(ctx context.Context, session *scheduling.Session) error {
	if session == nil {
		return repoError(scheduling.InvalidInput, "sqlite.Create", "session is required", nil)
	}

	if err := validateTimestamps(session); err != nil {
		return err
	}

	return r.write(ctx, "sqlite.Create", func(tx *gorm.DB) error {
		err := insertSession(tx, session)
		if err != nil {
			return sessionWriteError("sqlite.Create", err)
		}

		if err := insertSubmissions(tx, session); err != nil {
			return repoError(scheduling.Internal, "sqlite.Create", "save submissions", err)
		}

		return nil
	})
}

func (r *Repository) Get(ctx context.Context, id string) (*scheduling.Session, error) {
	var session *scheduling.Session

	err := r.readORM.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		session, err = loadSession(tx, id)

		return err
	})
	if err != nil {
		return nil, readError("sqlite.Get", err)
	}

	return session, nil
}

func (r *Repository) FindByGroup(ctx context.Context, groupID string) ([]*scheduling.Session, error) {
	sessions := make([]*scheduling.Session, 0)

	err := r.readORM.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ids []string

		if err := tx.Model(&sessionModel{}).
			Where("group_id = ?", groupID).
			Pluck("id", &ids).Error; err != nil {
			return err
		}

		var err error
		sessions, err = loadSessions(tx, ids)

		return err
	})
	if err != nil {
		return nil, repoError(scheduling.Internal, "sqlite.FindByGroup", "read sessions", err)
	}

	return sessions, nil
}

func (r *Repository) FindOpenByGroup(ctx context.Context, groupID string) (*scheduling.Session, error) {
	var session *scheduling.Session

	err := r.readORM.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row sessionModel
		err := tx.Where("group_id = ? AND status = ?", groupID, scheduling.SessionOpen).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		session, err = loadSession(tx, row.ID)
		return err
	})
	if err != nil {
		return nil, readError("sqlite.FindOpenByGroup", err)
	}

	return session, nil
}

func (r *Repository) FindOpenSessionRecoveryTargets(ctx context.Context) ([]scheduling.OpenSessionRecoveryTarget, error) {
	const query = `
		SELECT sessions.group_id, sessions.id, availability_submissions.user_id
		FROM sessions
		LEFT JOIN availability_submissions ON availability_submissions.session_id = sessions.id
		WHERE sessions.status = ?
		ORDER BY sessions.group_id, sessions.id, availability_submissions.user_id`

	rows, err := r.readDB.QueryContext(ctx, query, scheduling.SessionOpen)
	if err != nil {
		return nil, repoError(scheduling.Internal, "sqlite.FindOpenSessionRecoveryTargets", "read recovery targets", err)
	}
	defer rows.Close()

	targets := make([]scheduling.OpenSessionRecoveryTarget, 0)

	for rows.Next() {
		var groupID string
		var sessionID string
		var userID sql.NullString

		if err := rows.Scan(&groupID, &sessionID, &userID); err != nil {
			return nil, repoError(scheduling.Internal, "sqlite.FindOpenSessionRecoveryTargets", "read recovery target", err)
		}

		if len(targets) == 0 || targets[len(targets)-1].SessionID != sessionID {
			targets = append(targets, scheduling.OpenSessionRecoveryTarget{
				GroupID:      groupID,
				SessionID:    sessionID,
				SubmitterIDs: make([]string, 0),
			})
		}

		if userID.Valid {
			index := len(targets) - 1
			targets[index].SubmitterIDs = append(targets[index].SubmitterIDs, userID.String)
		}
	}

	if err := rows.Err(); err != nil {
		return nil, repoError(scheduling.Internal, "sqlite.FindOpenSessionRecoveryTargets", "read recovery targets", err)
	}

	return targets, nil
}

func (r *Repository) Delete(ctx context.Context, id string) error {
	return r.write(ctx, "sqlite.Delete", func(tx *gorm.DB) error {
		result := tx.Where("id = ?", id).Delete(&sessionModel{})
		if result.Error != nil {
			return repoError(scheduling.Internal, "sqlite.Delete", "delete session", result.Error)
		}
		if result.RowsAffected == 0 {
			return repoError(scheduling.NotFound, "sqlite.Delete", "session not found", nil)
		}

		return nil
	})
}

func (r *Repository) Update(ctx context.Context, id string, change func(*scheduling.Session) error) error {
	if change == nil {
		return repoError(scheduling.InvalidInput, "sqlite.Update", "callback is required", nil)
	}

	return r.write(ctx, "sqlite.Update", func(tx *gorm.DB) error {
		session, err := loadSession(tx, id)
		if err != nil {
			return readError("sqlite.Update", err)
		}

		groupID := session.GroupID()

		if err := change(session); err != nil {
			return err
		}

		if session.ID() != id || session.GroupID() != groupID {
			return repoError(scheduling.InvalidInput, "sqlite.Update", "session ID and group ID cannot change", nil)
		}

		if err := validateTimestamps(session); err != nil {
			return err
		}

		columns := []string{
			"creator_id",
			"title",
			"status",
			"confirmed_start",
			"confirmed_end",
		}

		if err := updateSession(tx, session, columns); err != nil {
			return sessionWriteError("sqlite.Update", err)
		}

		if err := tx.Where("session_id = ?", id).Delete(&availabilitySubmissionModel{}).Error; err != nil {
			return repoError(scheduling.Internal, "sqlite.Update", "replace submissions", err)
		}

		if err := insertSubmissions(tx, session); err != nil {
			return repoError(scheduling.Internal, "sqlite.Update", "save submissions", err)
		}

		return nil
	})
}

func validateTimestamps(session *scheduling.Session) error {
	valid := func(value time.Time) bool {
		year := value.UTC().Year()

		return year >= 0 && year <= 9999
	}

	if confirmed, ok := session.ConfirmedTime(); ok {
		if !valid(confirmed.Start()) || !valid(confirmed.End()) {
			return repoError(scheduling.InvalidInput, "sqlite", "timestamps must have a UTC year between 0000 and 9999", nil)
		}
	}

	for _, submission := range session.Submissions() {
		availability := submission.Availability()

		for _, r := range availability.Ranges() {
			if !valid(r.Start()) || !valid(r.End()) {
				return repoError(scheduling.InvalidInput, "sqlite", "timestamps must have a UTC year between 0000 and 9999", nil)
			}
		}
	}

	return nil
}

func (r *Repository) write(ctx context.Context, op string, action func(*gorm.DB) error) error {
	err := r.writeORM.WithContext(ctx).Transaction(action)
	if err == nil {
		return nil
	}

	var domainErr *scheduling.Error
	if errors.As(err, &domainErr) {
		return err
	}

	return repoError(scheduling.Internal, op, "transaction failed", err)
}

func readError(op string, err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return repoError(scheduling.NotFound, op, "session not found", err)
	}

	return repoError(scheduling.Internal, op, "read session", err)
}

func sessionWriteError(op string, err error) error {
	var sqliteErr sqlite3.Error

	if errors.As(err, &sqliteErr) {
		switch sqliteErr.ExtendedCode {
		case sqlite3.ErrConstraintPrimaryKey:
			return repoError(
				scheduling.Conflict, op,
				"session ID already exists", err,
			)
		case sqlite3.ErrConstraintUnique:
			return repoError(
				scheduling.Conflict, op,
				"group already has an open session", err,
			)
		}
	}

	return repoError(
		scheduling.Internal, op, "save session", err,
	)
}

func repoError(kind scheduling.ErrorKind, op, message string, cause error) error {
	return &scheduling.Error{
		Kind:    kind,
		Op:      op,
		Message: message,
		Cause:   cause,
	}
}
