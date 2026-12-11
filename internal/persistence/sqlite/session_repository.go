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
	db  *sql.DB
	orm *gorm.DB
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
	// GORM transactions must acquire SQLite's write lock before reading the
	// aggregate to prevent concurrent updates from overwriting one another.
	// This setting also serializes read transactions on this connection pool.
	query.Set("_txlock", "immediate")
	dsn.RawQuery = query.Encode()

	db, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		return nil, repoError(scheduling.Internal, "sqlite.Open", "open database", err)
	}

	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	}

	if err := migrations.Initialize(db); err != nil {
		db.Close()

		return nil, repoError(scheduling.Internal, "sqlite.Open", "initialize schema", err)
	}

	orm, err := gorm.Open(gormsqlite.New(gormsqlite.Config{
		Conn: db,
	}), &gorm.Config{
		Logger:                 logger.Default.LogMode(logger.Silent),
		SkipDefaultTransaction: true,
	})
	if err != nil {
		db.Close()

		return nil, repoError(scheduling.Internal, "sqlite.Open", "initialize GORM", err)
	}

	return &Repository{
		db:  db,
		orm: orm,
	}, nil
}

func (r *Repository) Close() error {
	return r.db.Close()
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
			var sqliteErr sqlite3.Error
			if errors.As(err, &sqliteErr) && (sqliteErr.ExtendedCode == sqlite3.ErrConstraintPrimaryKey || sqliteErr.ExtendedCode == sqlite3.ErrConstraintUnique) {
				return repoError(scheduling.Conflict, "sqlite.Create", "session ID already exists", err)
			}

			return repoError(scheduling.Internal, "sqlite.Create", "save session", err)
		}

		if err := insertParticipants(tx, session); err != nil {
			return repoError(scheduling.Internal, "sqlite.Create", "save participants", err)
		}

		return nil
	})
}

func (r *Repository) Get(ctx context.Context, id string) (*scheduling.Session, error) {
	var session *scheduling.Session

	err := r.orm.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		session, err = loadSession(tx, id)

		return err
	})
	if err != nil {
		return nil, readError("sqlite.Get", err)
	}

	return session, nil
}

func (r *Repository) FindByParticipant(ctx context.Context, userID string) ([]*scheduling.Session, error) {
	sessions := make([]*scheduling.Session, 0)

	err := r.orm.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ids []string

		if err := tx.Model(&participantModel{}).Where("user_id = ?", userID).Pluck("session_id", &ids).Error; err != nil {
			return err
		}

		var err error
		sessions, err = loadSessions(tx, ids)

		return err
	})
	if err != nil {
		return nil, repoError(scheduling.Internal, "sqlite.FindByParticipant", "read sessions", err)
	}

	return sessions, nil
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

		original := captureRecords(session)

		if err := change(session); err != nil {
			return err
		}

		if session.ID() != id {
			return repoError(scheduling.InvalidInput, "sqlite.Update", "session ID cannot change", nil)
		}

		if err := validateTimestamps(session); err != nil {
			return err
		}

		if err := saveChanges(tx, original, session); err != nil {
			return repoError(scheduling.Internal, "sqlite.Update", "save changes", err)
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

	for _, participant := range session.Participants() {
		availability, _ := participant.Availability()

		for _, r := range availability.Ranges() {
			if !valid(r.Start()) || !valid(r.End()) {
				return repoError(scheduling.InvalidInput, "sqlite", "timestamps must have a UTC year between 0000 and 9999", nil)
			}
		}
	}

	return nil
}

func (r *Repository) write(ctx context.Context, op string, action func(*gorm.DB) error) error {
	err := r.orm.WithContext(ctx).Transaction(action)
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

func repoError(kind scheduling.ErrorKind, op, message string, cause error) error {
	return &scheduling.Error{
		Kind:    kind,
		Op:      op,
		Message: message,
		Cause:   cause,
	}
}
