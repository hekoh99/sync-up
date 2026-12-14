package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hekoh99/sync-up/internal/scheduling"
	"gorm.io/gorm"
)

func requireKind(t *testing.T, err error, kind scheduling.ErrorKind) {
	t.Helper()

	var target *scheduling.Error
	if !errors.As(err, &target) || target.Kind != kind {
		t.Fatalf("got error %v, want kind %v", err, kind)
	}
}

func TestRelationalPersistenceAndIsolation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "schedule db.sqlite")

	repository, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	session, err := scheduling.NewSession("id", "group", "Meeting", "creator")
	if err != nil {
		t.Fatal(err)
	}

	start := time.Date(2020, 1, 1, 0, 0, 0, 123456789, time.UTC)
	meeting, _ := scheduling.NewTimeRange(start, start.Add(time.Hour))
	availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{
		meeting,
	})

	if err := session.SubmitAvailability("member", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	if err := session.Confirm(meeting, start); err != nil {
		t.Fatal(err)
	}

	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	requireKind(t, repository.Create(ctx, session), scheduling.Conflict)

	var participants, ranges int
	if err := repository.writeDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM participants WHERE session_id = ?", "id").Scan(&participants); err != nil {
		t.Fatal(err)
	}

	if err := repository.writeDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM availability_ranges WHERE session_id = ?", "id").Scan(&ranges); err != nil {
		t.Fatal(err)
	}

	if participants != 1 || ranges != 1 {
		t.Fatal("relational rows were not saved")
	}

	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	repository, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	stored, err := repository.Get(ctx, "id")
	if err != nil {
		t.Fatal(err)
	}

	confirmed, ok := stored.ConfirmedTime()
	if !ok || !confirmed.Start().Equal(start) || stored.CreatorID() != "creator" || stored.ParticipantCount() != 1 {
		t.Fatal("confirmed session did not round trip")
	}

	// Mutating the returned value cannot change the authoritative aggregate.
	*stored = scheduling.Session{}

	stored, err = repository.Get(ctx, "id")
	if err != nil || stored.Status() != scheduling.SessionConfirmed {
		t.Fatal("mutating returned session changed persisted state")
	}

	matches, err := repository.FindByGroup(ctx, "group")
	if err != nil || len(matches) != 1 || matches[0].ID() != "id" {
		t.Fatalf("group lookup: %v, %v", matches, err)
	}

	matches, err = repository.FindByGroup(ctx, "other-group")
	if err != nil || len(matches) != 0 {
		t.Fatal("another group was returned")
	}

	_, err = repository.Get(ctx, "missing")
	requireKind(t, err, scheduling.NotFound)
}

func TestAtomicUpdatesAndSubmissionState(t *testing.T) {
	ctx := context.Background()
	repository, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	session, _ := scheduling.NewSession("id", "group", "Meeting", "creator")
	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	failure := errors.New("callback failed")
	err = repository.Update(ctx, "id", func(session *scheduling.Session) error {
		if err := session.SubmitAvailability("other", "UTC", scheduling.Availability{}); err != nil {
			return err
		}

		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal("callback error lost")
	}

	_, err = repository.writeDB.ExecContext(ctx, `CREATE TRIGGER reject_other BEFORE INSERT ON participants WHEN NEW.user_id = 'other' BEGIN SELECT RAISE(ABORT, 'failed'); END`)
	if err != nil {
		t.Fatal(err)
	}

	err = repository.Update(ctx, "id", func(session *scheduling.Session) error {
		return session.SubmitAvailability("other", "UTC", scheduling.Availability{})
	})
	requireKind(t, err, scheduling.Internal)

	stored, err := repository.Get(ctx, "id")
	if err != nil || stored.ParticipantCount() != 0 {
		t.Fatal("failed write modified stored session")
	}

	if _, ok := stored.FindParticipantByID("other"); ok {
		t.Fatal("failed write modified availability records")
	}

	if _, err := repository.writeDB.ExecContext(ctx, "DROP TRIGGER reject_other"); err != nil {
		t.Fatal(err)
	}

	if err := repository.Update(ctx, "id", func(session *scheduling.Session) error {
		return session.SubmitAvailability("creator", "UTC", scheduling.Availability{})
	}); err != nil {
		t.Fatal(err)
	}

	stored, err = repository.Get(ctx, "id")
	if err != nil {
		t.Fatal(err)
	}

	participant, _ := stored.FindParticipantByID("creator")
	_, submitted := participant.Availability()
	if !submitted {
		t.Fatal("submitted empty availability did not round trip")
	}

	if err := repository.Update(ctx, "id", func(session *scheduling.Session) error {
		return replaceWithoutAvailability(session, "creator")
	}); err != nil {
		t.Fatal(err)
	}

	stored, err = repository.Get(ctx, "id")
	if err != nil || stored.ParticipantCount() != 0 || stored.Status() != scheduling.SessionOpen {
		t.Fatal("empty open session did not round trip")
	}
}

func TestConcurrentUpdatesAcrossRepositories(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "concurrent.sqlite")

	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	session, _ := scheduling.NewSession("id", "group", "Meeting", "creator")
	if err := first.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	const count = 20
	results := make(chan error, count)

	for i := 0; i < count; i++ {
		id := fmt.Sprintf("user-%d", i)
		repository := first

		if i%2 == 0 {
			repository = second
		}

		go func() {
			results <- repository.Update(ctx, "id", func(session *scheduling.Session) error {
				return session.SubmitAvailability(id, "UTC", scheduling.Availability{})
			})
		}()
	}

	for i := 0; i < count; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}

	stored, err := first.Get(ctx, "id")
	if err != nil || stored.ParticipantCount() != count {
		t.Fatalf("lost concurrent updates: %v", err)
	}
}

func TestServiceWithRelationalRepository(t *testing.T) {
	ctx := context.Background()
	repository, err := Open(filepath.Join(t.TempDir(), "service.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	service, err := scheduling.NewService(repository, func() time.Time {
		return now
	}, func() string {
		return "id"
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.CreateSession(ctx, "group", "a", "Meeting"); err != nil {
		t.Fatal(err)
	}

	meeting, _ := scheduling.NewTimeRange(now.Add(time.Hour), now.Add(2*time.Hour))
	availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{
		meeting,
	})

	if err := service.SubmitAvailability(ctx, "id", "group", "a", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	if err := service.ConfirmSession(ctx, "id", "group", meeting); err != nil {
		t.Fatal(err)
	}

	active, err := service.GetGroupSessions(ctx, "group")
	if err != nil || len(active.Confirmed) != 1 || active.Confirmed[0].SessionID != "id" {
		t.Fatalf("active meetings: %+v, %v", active, err)
	}

	stored, err := repository.Get(ctx, "id")
	if err != nil || stored.Status() != scheduling.SessionConfirmed || stored.GroupID() != "group" {
		t.Fatalf("confirmed group session: %v", err)
	}

	requireKind(t, service.UpdateTitle(ctx, "id", "group", "Changed"), scheduling.InvalidState)
	requireKind(t, service.ConfirmSession(ctx, "id", "group", meeting), scheduling.InvalidState)
	_, err = service.GetSession(ctx, "id", "other-group")
	requireKind(t, err, scheduling.Forbidden)
}

func TestTimestampPrecisionAndOrdering(t *testing.T) {
	ctx := context.Background()
	repository, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	times := []time.Time{
		time.Date(0, 1, 1, 0, 0, 0, 1, time.UTC),
		time.Date(1969, 12, 31, 23, 59, 59, 999999999, time.UTC),
		time.Date(2026, 1, 1, 0, 0, 0, 1, time.FixedZone("offset", 3600)),
		time.Date(9999, 1, 1, 0, 0, 0, 999999999, time.UTC),
	}

	for i, start := range times {
		session, err := scheduling.NewSession(fmt.Sprintf("id-%d", i), "group", "Meeting", "user")
		if err != nil {
			t.Fatal(err)
		}

		r, err := scheduling.NewTimeRange(start, start.Add(time.Nanosecond))
		if err != nil {
			t.Fatal(err)
		}

		availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{
			r,
		})

		if err := session.SubmitAvailability("user", "UTC", availability); err != nil {
			t.Fatal(err)
		}

		if err := repository.Create(ctx, session); err != nil {
			t.Fatal(err)
		}

		stored, err := repository.Get(ctx, session.ID())
		if err != nil {
			t.Fatal(err)
		}

		participant, _ := stored.FindParticipantByID("user")
		got, _ := participant.Availability()
		storedRange := got.Ranges()[0]

		if !storedRange.Start().Equal(start) || !storedRange.End().Equal(start.Add(time.Nanosecond)) || storedRange.Start().Location() != time.UTC {
			t.Fatalf("timestamp did not round trip: %v", storedRange.Start())
		}
	}

	rows, err := repository.writeDB.QueryContext(ctx, "SELECT session_id FROM availability_ranges ORDER BY start")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	index := 0

	for rows.Next() {
		var id string

		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}

		if id != fmt.Sprintf("id-%d", index) {
			t.Fatalf("timestamp ordering: got %s at %d", id, index)
		}

		index++
	}

	if err := rows.Err(); err != nil || index != len(times) {
		t.Fatalf("timestamp ordering rows: %d, %v", index, err)
	}
}

func TestUnversionedDatabaseIsRejectedWithoutChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}

	_, err = db.Exec(`
CREATE TABLE sessions (id TEXT PRIMARY KEY, creator_id TEXT, title TEXT, status TEXT, confirmed_start_sec INTEGER, confirmed_start_nano INTEGER, confirmed_end_sec INTEGER, confirmed_end_nano INTEGER);
CREATE TABLE participants (session_id TEXT, user_id TEXT, time_zone TEXT, submitted INTEGER, PRIMARY KEY (session_id, user_id), FOREIGN KEY (session_id) REFERENCES sessions(id));
CREATE INDEX participants_user_id ON participants (user_id, session_id);
CREATE TABLE availability_ranges (session_id TEXT, user_id TEXT, start_sec INTEGER, start_nano INTEGER, end_sec INTEGER, end_nano INTEGER, FOREIGN KEY (session_id, user_id) REFERENCES participants(session_id, user_id));
INSERT INTO sessions VALUES ('id', 'former', 'Meeting', 'confirmed', 0, 123, 3600, 456);
INSERT INTO participants VALUES ('id', 'member', 'UTC', 1);
INSERT INTO availability_ranges VALUES ('id', 'member', 0, 123, 3600, 456);
`)
	if err != nil {
		t.Fatal(err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = Open(path)
	if err == nil {
		t.Fatal("unversioned database was accepted")
	}

	db, err = sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var creator string
	if err := db.QueryRow("SELECT creator_id FROM sessions WHERE id = ?", "id").Scan(&creator); err != nil || creator != "former" {
		t.Fatalf("unversioned data was modified: %q, %v", creator, err)
	}

}

func TestReconstitutedSessionWithoutParticipants(t *testing.T) {
	ctx := context.Background()
	repository, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	start := time.Date(1950, 1, 1, 12, 0, 0, 987654321, time.UTC)
	confirmed, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	session, err := scheduling.ReconstituteSession(scheduling.SessionState{
		ID:        "id",
		GroupID:   "group",
		CreatorID: "former",
		Title:     "historical",
		Status:    scheduling.SessionConfirmed,
		Confirmed: &confirmed,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	stored, err := repository.Get(ctx, "id")
	if err != nil {
		t.Fatal(err)
	}

	got, ok := stored.ConfirmedTime()
	if !ok || stored.ParticipantCount() != 0 || stored.CreatorID() != "former" || !got.Start().Equal(start) {
		t.Fatal("historical session without participants was not restored")
	}
}

func TestTimestampConstraints(t *testing.T) {
	repository, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)

	_, err = repository.writeDB.Exec("INSERT INTO sessions (id, group_id, creator_id, title, status, confirmed_start, confirmed_end) VALUES (?, ?, ?, ?, ?, ?, ?)", "invalid", "group", "user", "meeting", "confirmed", end, start)
	if err == nil {
		t.Fatal("reversed confirmation was accepted")
	}

	_, err = repository.writeDB.Exec("INSERT INTO sessions (id, group_id, creator_id, title, status, confirmed_start) VALUES (?, ?, ?, ?, ?, ?)", "missing", "group", "user", "meeting", "confirmed", start)
	if err == nil {
		t.Fatal("incomplete confirmation was accepted")
	}

	_, err = repository.writeDB.Exec("INSERT INTO sessions (id, group_id, creator_id, title, status) VALUES (?, ?, ?, ?, ?)", "open", "group", "user", "meeting", "open")
	if err != nil {
		t.Fatal(err)
	}

	_, err = repository.writeDB.Exec("INSERT INTO participants (session_id, user_id, time_zone, submitted) VALUES (?, ?, ?, ?)", "open", "user", "UTC", true)
	if err != nil {
		t.Fatal(err)
	}

	_, err = repository.writeDB.Exec("INSERT INTO availability_ranges (session_id, user_id, start, end) VALUES (?, ?, ?, ?)", "open", "user", start, start)
	if err == nil {
		t.Fatal("empty time range was accepted")
	}
}

func TestFullAggregateReplacement(t *testing.T) {
	ctx := context.Background()
	repository, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	session, err := scheduling.NewSession("id", "group", "Meeting", "a")
	if err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	first, _ := scheduling.NewTimeRange(start, start.Add(time.Hour))
	availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{
		first,
	})

	if err := session.SubmitAvailability("a", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	if err := session.SubmitAvailability("b", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	replacementRange, _ := scheduling.NewTimeRange(start.Add(2*time.Hour), start.Add(3*time.Hour))
	replacement, _ := scheduling.NewAvailability([]scheduling.TimeRange{
		replacementRange,
	})

	if err := repository.Update(ctx, "id", func(session *scheduling.Session) error {
		return session.SubmitAvailability("a", "UTC", replacement)
	}); err != nil {
		t.Fatal(err)
	}

	stored, err := repository.Get(ctx, "id")
	if err != nil {
		t.Fatal(err)
	}

	a, _ := stored.FindParticipantByID("a")
	aAvailability, _ := a.Availability()
	b, _ := stored.FindParticipantByID("b")
	bAvailability, _ := b.Availability()

	if !aAvailability.Contains(replacementRange) || !bAvailability.Contains(first) {
		t.Fatal("aggregate replacement did not preserve participant availability")
	}

	if err := repository.Update(ctx, "id", func(session *scheduling.Session) error {
		return replaceWithoutAvailability(session, "a")
	}); err != nil {
		t.Fatal(err)
	}

	var remaining int
	if err := repository.writeDB.QueryRow("SELECT COUNT(*) FROM availability_ranges WHERE user_id = ?", "a").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("cascade did not remove departed participant ranges: %d, %v", remaining, err)
	}
}

func TestBatchWritesAndReads(t *testing.T) {
	ctx := context.Background()
	repository, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	session, _ := scheduling.NewSession("large", "group", "Large", "user")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	meeting, _ := scheduling.NewTimeRange(start, start.Add(time.Hour))
	availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{
		meeting,
	})

	for i := 0; i < 120; i++ {
		id := fmt.Sprintf("member-%03d", i)

		if err := session.SubmitAvailability(id, "UTC", availability); err != nil {
			t.Fatal(err)
		}
	}

	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	stored, err := repository.Get(ctx, "large")
	if err != nil || stored.ParticipantCount() != 120 {
		t.Fatalf("batched creation: %v", err)
	}

	var sessionRows []sessionModel
	var participantRows []participantModel

	for i := 0; i < 405; i++ {
		id := fmt.Sprintf("bulk-%03d", i)
		sessionRows = append(sessionRows, sessionModel{
			ID:        id,
			GroupID:   "group",
			CreatorID: "user",
			Title:     "Meeting",
			Status:    string(scheduling.SessionOpen),
		})
		participantRows = append(participantRows, participantModel{
			SessionID: id,
			UserID:    "user",
			TimeZone:  "UTC",
		})
	}

	if err := repository.writeORM.Transaction(func(tx *gorm.DB) error {
		if err := tx.CreateInBatches(&sessionRows, insertBatchSize).Error; err != nil {
			return err
		}

		return tx.CreateInBatches(&participantRows, insertBatchSize).Error
	}); err != nil {
		t.Fatal(err)
	}

	queryCount := 0
	if err := repository.readORM.Callback().Query().After("gorm:query").Register("test:query_count", func(tx *gorm.DB) {
		queryCount++
	}); err != nil {
		t.Fatal(err)
	}

	matches, err := repository.FindByGroup(ctx, "group")
	if err != nil {
		t.Fatal(err)
	}

	if len(matches) != 406 || queryCount != 7 {
		t.Fatalf("bulk reads: got %d sessions and %d queries", len(matches), queryCount)
	}
}

func TestConcurrentRepositoryInitialization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.sqlite")
	results := make(chan error, 2)

	for i := 0; i < 2; i++ {
		go func() {
			repository, err := Open(path)
			if err == nil {
				err = repository.Close()
			}

			results <- err
		}()
	}

	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}

	repository, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	var count int
	if err := repository.writeDB.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil || count != 3 {
		t.Fatalf("migration count: %d, %v", count, err)
	}
}

func TestLegacySessionsRequireExplicitGroupMigration(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start string
		end   string
	}{
		{
			name:  "supported timestamps",
			start: "1000000002026-01-01T00:00:00.000000000Z",
			end:   "1000000002026-01-01T01:00:00.123456789Z",
		},
		{
			name:  "unsupported year",
			start: "1000000010000-01-01T00:00:00.000000000Z",
			end:   "1000000010000-01-01T01:00:00.000000000Z",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "old.sqlite")
			db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on&_txlock=immediate")
			if err != nil {
				t.Fatal(err)
			}

			initial, err := os.ReadFile("migrations/001_initial.sql")
			if err != nil {
				t.Fatal(err)
			}

			digest := sha256.Sum256(initial)

			_, err = db.Exec("CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, checksum TEXT NOT NULL)")
			if err != nil {
				t.Fatal(err)
			}

			if _, err := db.Exec(string(initial)); err != nil {
				t.Fatal(err)
			}

			if _, err := db.Exec("INSERT INTO schema_migrations (version, checksum) VALUES (?, ?)", 1, hex.EncodeToString(digest[:])); err != nil {
				t.Fatal(err)
			}

			_, err = db.Exec("INSERT INTO sessions (id, creator_id, title, status, confirmed_start, confirmed_end) VALUES (?, ?, ?, ?, ?, ?)", "id", "user", "Meeting", "confirmed", tc.start, tc.end)
			if err != nil {
				t.Fatal(err)
			}

			_, err = db.Exec("INSERT INTO participants (session_id, user_id, time_zone, submitted) VALUES (?, ?, ?, ?)", "id", "user", "UTC", true)
			if err != nil {
				t.Fatal(err)
			}

			_, err = db.Exec("INSERT INTO availability_ranges (session_id, user_id, start, end) VALUES (?, ?, ?, ?)", "id", "user", tc.start, tc.end)
			if err != nil {
				t.Fatal(err)
			}

			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			repository, err := Open(path)
			if err == nil {
				repository.Close()
				t.Fatal("legacy session without a Group ID was accepted")
			}

			db, err = sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()

			var stored string
			if err := db.QueryRow("SELECT start FROM availability_ranges WHERE session_id = ?", "id").Scan(&stored); err != nil || stored != tc.start {
				t.Fatalf("failed migration changed data: %s, %v", stored, err)
			}
		})
	}
}

func TestUnsupportedTimestampsAreRejected(t *testing.T) {
	repository, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	session, _ := scheduling.NewSession("id", "group", "Meeting", "user")
	start := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	r, _ := scheduling.NewTimeRange(start, start.Add(time.Hour))
	availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{
		r,
	})

	if err := session.SubmitAvailability("user", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	err = repository.Create(context.Background(), session)
	requireKind(t, err, scheduling.InvalidInput)

	_, err = repository.Get(context.Background(), "id")
	requireKind(t, err, scheduling.NotFound)
}

func TestOpenRelativePathWithSpecialCharacters(t *testing.T) {
	workingDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	directory, err := filepath.Rel(workingDirectory, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{
		"question?mark.sqlite",
		"hash#fragment.sqlite",
		"percent%name.sqlite",
		"combined ?#%.sqlite",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(directory, name)
			repository, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer repository.Close()

			if _, err := os.Stat(path); err != nil {
				t.Fatalf("expected database at %q: %v", path, err)
			}

			var foreignKeys, busyTimeout int
			if err := repository.writeDB.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
				t.Fatal(err)
			}

			if err := repository.writeDB.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
				t.Fatal(err)
			}

			if foreignKeys != 1 || busyTimeout != 5000 {
				t.Fatalf("SQLite options were not applied: foreign_keys=%d, busy_timeout=%d", foreignKeys, busyTimeout)
			}
		})
	}
}

func TestWALReadSnapshotDoesNotBlockWriter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	repository, err := Open(filepath.Join(t.TempDir(), "wal.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	if repository.writeDB == repository.readDB || repository.writeDB.Stats().MaxOpenConnections != 1 {
		t.Fatal("file database must use separate read and single-connection write pools")
	}

	var journalMode string
	if err := repository.readDB.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil || journalMode != "wal" {
		t.Fatalf("WAL mode: %q, %v", journalMode, err)
	}

	session, err := scheduling.NewSession("id", "group", "Before", "user")
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	var queryOnly int
	if err := repository.readDB.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil || queryOnly != 1 {
		t.Fatalf("reader query_only: %d, %v", queryOnly, err)
	}

	if _, err := repository.readDB.ExecContext(ctx, "UPDATE sessions SET title = ? WHERE id = ?", "Unexpected", "id"); err == nil {
		t.Fatal("reader accepted a write")
	}

	err = repository.readORM.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		before, err := loadSession(tx, "id")
		if err != nil {
			return err
		}

		if before.Title() != "Before" {
			return fmt.Errorf("unexpected initial title: %s", before.Title())
		}

		if err := repository.Update(ctx, "id", func(session *scheduling.Session) error {
			return session.SetTitle("After")
		}); err != nil {
			return err
		}

		after, err := loadSession(tx, "id")
		if err != nil {
			return err
		}

		if after.Title() != "Before" {
			return fmt.Errorf("read transaction did not retain its snapshot")
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	latest, err := repository.Get(ctx, "id")
	if err != nil || latest.Title() != "After" {
		t.Fatalf("writer did not persist update: %v", err)
	}
}

func TestInMemoryDatabaseUsesPrivateSinglePool(t *testing.T) {
	first, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	second, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	if first.readDB != first.writeDB || first.writeDB.Stats().MaxOpenConnections != 1 {
		t.Fatal("in-memory database must share one connection")
	}

	session, err := scheduling.NewSession("id", "group", "Meeting", "user")
	if err != nil {
		t.Fatal(err)
	}

	if err := first.Create(context.Background(), session); err != nil {
		t.Fatal(err)
	}

	if _, err := first.Get(context.Background(), "id"); err != nil {
		t.Fatal(err)
	}

	_, err = second.Get(context.Background(), "id")
	requireKind(t, err, scheduling.NotFound)
}

// Exercise full aggregate replacement without reintroducing a membership API.
func replaceWithoutAvailability(session *scheduling.Session, userID string) error {
	participants := make([]scheduling.Participant, 0)
	for _, participant := range session.Participants() {
		if participant.UserID() != userID {
			participants = append(participants, participant)
		}
	}

	state := scheduling.SessionState{
		ID:           session.ID(),
		GroupID:      session.GroupID(),
		CreatorID:    session.CreatorID(),
		Title:        session.Title(),
		Status:       session.Status(),
		Participants: participants,
	}
	if confirmed, ok := session.ConfirmedTime(); ok {
		state.Confirmed = &confirmed
	}

	replacement, err := scheduling.ReconstituteSession(state)
	if err != nil {
		return err
	}

	*session = *replacement

	return nil
}

func TestGroupIdentityCannotChangeDuringUpdate(t *testing.T) {
	repository, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	ctx := context.Background()
	session, err := scheduling.NewSession("session", "group", "Meeting", "creator")
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	err = repository.Update(ctx, "session", func(session *scheduling.Session) error {
		replacement, err := scheduling.NewSession(session.ID(), "another-group", "Changed", session.CreatorID())
		if err != nil {
			return err
		}
		*session = *replacement
		return nil
	})
	requireKind(t, err, scheduling.InvalidInput)

	stored, err := repository.Get(ctx, "session")
	if err != nil || stored.GroupID() != "group" || stored.Title() != "Meeting" {
		t.Fatalf("failed reassignment changed stored state: %+v, %v", stored, err)
	}
}
