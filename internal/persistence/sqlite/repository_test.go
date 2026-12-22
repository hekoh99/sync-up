package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hekoh99/sync-up/internal/adapter/telegram"
	"github.com/hekoh99/sync-up/internal/scheduling"
	"gorm.io/gorm"
)

// testSessionRepository associates each test repository with its database owner.
type testSessionRepository struct {
	*Repository
	database *Database
}

func openTestRepository(path string) (*testSessionRepository, error) {
	database, err := Open(path)
	if err != nil {
		return nil, err
	}

	return &testSessionRepository{Repository: NewSessionRepository(database), database: database}, nil
}

func (repository *testSessionRepository) Close() error {
	return repository.database.Close()
}

func requireKind(t *testing.T, err error, kind scheduling.ErrorKind) {
	t.Helper()

	var target *scheduling.Error
	if !errors.As(err, &target) || target.Kind != kind {
		t.Fatalf("got error %v, want kind %v", err, kind)
	}
}

func TestLocalAvailabilitySurvivesSQLiteRoundTrip(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "availability.sqlite")
	repository, err := openTestRepository(path)
	if err != nil {
		t.Fatal(err)
	}

	session, err := scheduling.NewSession("session", "group", "Meeting", "user")
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	service, err := scheduling.NewService(repository, time.Now, func() string { return "unused" })
	if err != nil {
		t.Fatal(err)
	}

	date := telegram.LocalDate{
		Year:  2035,
		Month: time.January,
		Day:   10,
	}
	slots, err := telegram.GenerateTimeSlots(date, "America/Toronto", time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	editor, err := telegram.NewAvailabilityEditor(nil)
	if err != nil {
		t.Fatal(err)
	}

	if err := editor.SetTimeZone("America/Toronto"); err != nil {
		t.Fatal(err)
	}

	selected := slots[0]
	if err := editor.ToggleSlot(selected, time.Time{}); err != nil {
		t.Fatal(err)
	}

	zone, availability, err := editor.Submission()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.SubmitAvailability(ctx, "session", "group", "user", zone, availability); err != nil {
		t.Fatal(err)
	}

	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	repository, err = openTestRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	service, err = scheduling.NewService(repository, time.Now, func() string { return "unused" })
	if err != nil {
		t.Fatal(err)
	}

	stored, err := service.GetMyAvailability(ctx, "session", "group", "user")
	if err != nil || stored == nil || stored.TimeZone != "America/Toronto" || len(stored.Ranges) != 1 {
		t.Fatalf("stored availability = %+v, %v", stored, err)
	}

	if !stored.Ranges[0].Start.Equal(selected.StartUTC) || !stored.Ranges[0].End.Equal(selected.EndUTC) {
		t.Fatalf("stored range = %+v, selected = %+v", stored.Ranges[0], selected)
	}

	location, err := time.LoadLocation(stored.TimeZone)
	if err != nil {
		t.Fatal(err)
	}

	if stored.Ranges[0].Start.In(location).Format("15:04") != "00:00" ||
		stored.Ranges[0].End.In(location).Format("15:04") != "00:30" {
		t.Fatal("persisted UTC instants did not reproduce the selected local times")
	}
}

func TestRecoveryTargetsAndSessionBoundDeparture(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "recovery.sqlite")
	repository, err := openTestRepository(path)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	meeting, _ := scheduling.NewTimeRange(start, start.Add(time.Hour))
	availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{meeting})

	for _, entry := range []struct {
		id        string
		groupID   string
		confirmed bool
		users     []string
	}{
		{id: "old", groupID: "group-a", users: []string{"z", "a"}},
		{id: "empty", groupID: "group-b"},
		{id: "history", groupID: "group-c", confirmed: true, users: []string{"former"}},
	} {
		session, err := scheduling.NewSession(entry.id, entry.groupID, "Meeting", "creator")
		if err != nil {
			t.Fatal(err)
		}

		for _, userID := range entry.users {
			if err := session.SubmitAvailability(userID, "UTC", availability); err != nil {
				t.Fatal(err)
			}
		}

		if entry.confirmed {
			if err := session.Confirm(meeting, start); err != nil {
				t.Fatal(err)
			}
		}

		if err := repository.Create(ctx, session); err != nil {
			t.Fatal(err)
		}
	}

	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	repository, err = openTestRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	service, err := scheduling.NewService(repository, time.Now, func() string { return "unused" })
	if err != nil {
		t.Fatal(err)
	}

	targets, err := service.GetOpenSessionRecoveryTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if len(targets) != 2 || targets[0].GroupID != "group-a" || targets[0].SessionID != "old" ||
		len(targets[0].SubmitterIDs) != 2 || targets[0].SubmitterIDs[0] != "a" || targets[0].SubmitterIDs[1] != "z" ||
		targets[1].SessionID != "empty" || len(targets[1].SubmitterIDs) != 0 {
		t.Fatalf("unexpected recovery targets: %+v", targets)
	}

	_, err = service.HandleMemberDepartureFromSession(ctx, "old", "other-group", "a")
	requireKind(t, err, scheduling.Forbidden)

	if err := service.DeleteSession(ctx, "old", "group-a"); err != nil {
		t.Fatal(err)
	}

	replacement, err := scheduling.NewSession("new", "group-a", "Replacement", "creator")
	if err != nil {
		t.Fatal(err)
	}

	if err := replacement.SubmitAvailability("a", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	if err := repository.Create(ctx, replacement); err != nil {
		t.Fatal(err)
	}

	removed, err := service.HandleMemberDepartureFromSession(ctx, targets[0].SessionID, "group-a", "a")
	if err != nil || removed {
		t.Fatalf("deleted target result = %v, %v; want false, nil", removed, err)
	}

	stored, err := service.GetMyAvailability(ctx, "new", "group-a", "a")
	if err != nil || stored == nil {
		t.Fatalf("replacement submission was affected: %v", err)
	}

	replaced, err := service.SubmitAvailability(ctx, "new", "group-a", "b", "UTC", availability)
	if err != nil || replaced {
		t.Fatalf("new submission result = %v, %v; want false, nil", replaced, err)
	}

	replaced, err = service.SubmitAvailability(ctx, "new", "group-a", "b", "UTC", availability)
	if err != nil || !replaced {
		t.Fatalf("replacement result = %v, %v; want true, nil", replaced, err)
	}

	removed, err = service.HandleMemberDeparture(ctx, "group-a", "b")
	if err != nil || !removed {
		t.Fatalf("departure result = %v, %v; want true, nil", removed, err)
	}

	removed, err = service.HandleMemberDeparture(ctx, "group-a", "b")
	if err != nil || removed {
		t.Fatalf("repeated departure result = %v, %v; want false, nil", removed, err)
	}

	stored, err = service.GetMyAvailability(ctx, "new", "group-a", "a")
	if err != nil || stored == nil {
		t.Fatalf("repeated departure affected another submission: %v", err)
	}

	removed, err = service.HandleMemberDepartureFromSession(ctx, "history", "group-c", "former")
	if err != nil || removed {
		t.Fatalf("confirmed target result = %v, %v; want false, nil", removed, err)
	}

	stored, err = service.GetMyAvailability(ctx, "history", "group-c", "former")
	if err != nil || stored == nil {
		t.Fatalf("confirmed submission was affected: %v", err)
	}
}

func TestRelationalPersistenceAndIsolation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "schedule db.sqlite")

	repository, err := openTestRepository(path)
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

	var submissions, ranges int
	if err := repository.writeDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM availability_submissions WHERE session_id = ?", "id").Scan(&submissions); err != nil {
		t.Fatal(err)
	}

	if err := repository.writeDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM availability_ranges WHERE session_id = ?", "id").Scan(&ranges); err != nil {
		t.Fatal(err)
	}

	if submissions != 1 || ranges != 1 {
		t.Fatal("relational rows were not saved")
	}

	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	repository, err = openTestRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	stored, err := repository.Get(ctx, "id")
	if err != nil {
		t.Fatal(err)
	}

	confirmed, ok := stored.ConfirmedTime()
	if !ok || !confirmed.Start().Equal(start) || stored.CreatorID() != "creator" || len(stored.Submissions()) != 1 {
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
	repository, err := openTestRepository(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	session, _ := scheduling.NewSession("id", "group", "Meeting", "creator")
	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r, _ := scheduling.NewTimeRange(start, start.Add(time.Hour))
	availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{r})

	failure := errors.New("callback failed")
	err = repository.Update(ctx, "id", func(session *scheduling.Session) error {
		if err := session.SubmitAvailability("other", "UTC", availability); err != nil {
			return err
		}

		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal("callback error lost")
	}

	_, err = repository.writeDB.ExecContext(ctx, `CREATE TRIGGER reject_other BEFORE INSERT ON availability_submissions WHEN NEW.user_id = 'other' BEGIN SELECT RAISE(ABORT, 'failed'); END`)
	if err != nil {
		t.Fatal(err)
	}

	err = repository.Update(ctx, "id", func(session *scheduling.Session) error {
		return session.SubmitAvailability("other", "UTC", availability)
	})
	requireKind(t, err, scheduling.Internal)

	stored, err := repository.Get(ctx, "id")
	if err != nil || len(stored.Submissions()) != 0 {
		t.Fatal("failed write modified stored session")
	}

	if _, ok := stored.FindSubmissionByUserID("other"); ok {
		t.Fatal("failed write modified availability records")
	}

	if _, err := repository.writeDB.ExecContext(ctx, "DROP TRIGGER reject_other"); err != nil {
		t.Fatal(err)
	}

	if err := repository.Update(ctx, "id", func(session *scheduling.Session) error {
		return session.SubmitAvailability("creator", "UTC", availability)
	}); err != nil {
		t.Fatal(err)
	}

	stored, err = repository.Get(ctx, "id")
	if err != nil {
		t.Fatal(err)
	}

	submission, _ := stored.FindSubmissionByUserID("creator")
	storedAvailability := submission.Availability()
	if len(storedAvailability.Ranges()) != 1 || storedAvailability.Ranges()[0] != r {
		t.Fatal("availability submission did not round trip")
	}

	if err := repository.Update(ctx, "id", func(session *scheduling.Session) error {
		return session.RemoveAvailability("creator")
	}); err != nil {
		t.Fatal(err)
	}

	stored, err = repository.Get(ctx, "id")
	if err != nil || len(stored.Submissions()) != 0 || stored.Status() != scheduling.SessionOpen {
		t.Fatal("empty open session did not round trip")
	}
}

func TestConcurrentUpdatesAcrossRepositories(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "concurrent.sqlite")

	first, err := openTestRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	second, err := openTestRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	session, _ := scheduling.NewSession("id", "group", "Meeting", "creator")
	if err := first.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r, _ := scheduling.NewTimeRange(start, start.Add(time.Hour))
	availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{r})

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
				return session.SubmitAvailability(id, "UTC", availability)
			})
		}()
	}

	for i := 0; i < count; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}

	stored, err := first.Get(ctx, "id")
	if err != nil || len(stored.Submissions()) != count {
		t.Fatalf("lost concurrent updates: %v", err)
	}
}

func TestServiceWithRelationalRepository(t *testing.T) {
	ctx := context.Background()
	repository, err := openTestRepository(filepath.Join(t.TempDir(), "service.sqlite"))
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

	if _, err := service.SubmitAvailability(ctx, "id", "group", "a", "UTC", availability); err != nil {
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
	repository, err := openTestRepository(":memory:")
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
		session, err := scheduling.NewSession(fmt.Sprintf("id-%d", i), fmt.Sprintf("group-%d", i), "Meeting", "user")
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

		submission, _ := stored.FindSubmissionByUserID("user")
		got := submission.Availability()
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

func TestReconstitutedSessionWithoutSubmissions(t *testing.T) {
	ctx := context.Background()
	repository, err := openTestRepository(":memory:")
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
	if !ok || len(stored.Submissions()) != 0 || stored.CreatorID() != "former" || !got.Start().Equal(start) {
		t.Fatal("historical session without submissions was not restored")
	}
}

func TestTimestampConstraints(t *testing.T) {
	repository, err := openTestRepository(":memory:")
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

	_, err = repository.writeDB.Exec("INSERT INTO availability_submissions (session_id, user_id, time_zone) VALUES (?, ?, ?)", "open", "user", "UTC")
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
	repository, err := openTestRepository(":memory:")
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

	a, _ := stored.FindSubmissionByUserID("a")
	aAvailability := a.Availability()
	b, _ := stored.FindSubmissionByUserID("b")
	bAvailability := b.Availability()

	if !aAvailability.Contains(replacementRange) || !bAvailability.Contains(first) {
		t.Fatal("aggregate replacement did not preserve submission availability")
	}

	if err := repository.Update(ctx, "id", func(session *scheduling.Session) error {
		return session.RemoveAvailability("a")
	}); err != nil {
		t.Fatal(err)
	}

	var remaining int
	if err := repository.writeDB.QueryRow("SELECT COUNT(*) FROM availability_ranges WHERE user_id = ?", "a").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("cascade did not remove departed submission ranges: %d, %v", remaining, err)
	}
}

func TestBatchWritesAndReads(t *testing.T) {
	ctx := context.Background()
	repository, err := openTestRepository(":memory:")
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
	if err != nil || len(stored.Submissions()) != 120 {
		t.Fatalf("batched creation: %v", err)
	}

	confirmedEnd := start.Add(time.Hour)
	var sessionRows []sessionModel
	var submissionRows []availabilitySubmissionModel
	var rangeRows []availabilityRangeModel

	for i := 0; i < 405; i++ {
		id := fmt.Sprintf("bulk-%03d", i)
		sessionRows = append(sessionRows, sessionModel{
			ID:             id,
			GroupID:        "group",
			CreatorID:      "user",
			Title:          "Meeting",
			Status:         string(scheduling.SessionConfirmed),
			ConfirmedStart: &start,
			ConfirmedEnd:   &confirmedEnd,
		})
		submission, err := scheduling.NewAvailabilitySubmission("user", "UTC", availability)
		if err != nil {
			t.Fatal(err)
		}
		row, ranges := submissionRecords(id, submission)
		submissionRows = append(submissionRows, row)
		rangeRows = append(rangeRows, ranges...)

	}

	if err := repository.writeORM.Transaction(func(tx *gorm.DB) error {
		if err := tx.CreateInBatches(&sessionRows, insertBatchSize).Error; err != nil {
			return err
		}

		return insertSubmissionRecords(tx, submissionRows, rangeRows)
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
			repository, err := openTestRepository(path)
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

	repository, err := openTestRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	var count int
	if err := repository.writeDB.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil || count != 2 {
		t.Fatalf("migration count: %d, %v", count, err)
	}
}

func TestUnsupportedTimestampsAreRejected(t *testing.T) {
	repository, err := openTestRepository(":memory:")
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
			repository, err := openTestRepository(path)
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

	repository, err := openTestRepository(filepath.Join(t.TempDir(), "wal.sqlite"))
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
	first, err := openTestRepository(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	second, err := openTestRepository(":memory:")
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

func TestGroupIdentityCannotChangeDuringUpdate(t *testing.T) {
	repository, err := openTestRepository(":memory:")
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

func TestRepositoryRejectsInvalidSubmissions(t *testing.T) {
	for _, tc := range []struct {
		name     string
		timeZone string
		hasRange bool
	}{
		{name: "empty submission", timeZone: "UTC"},
		{name: "invalid time zone", timeZone: "Invalid/Zone", hasRange: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repository, err := openTestRepository(":memory:")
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
			row := availabilitySubmissionModel{SessionID: "session", UserID: "user", TimeZone: tc.timeZone}
			if err := repository.writeORM.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			if tc.hasRange {
				start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
				r := availabilityRangeModel{SessionID: "session", UserID: "user", Start: start, End: start.Add(time.Hour)}
				if err := repository.writeORM.Create(&r).Error; err != nil {
					t.Fatal(err)
				}
			}

			_, err = repository.Get(ctx, "session")
			requireKind(t, err, scheduling.Internal)
			var count int
			if err := repository.writeDB.QueryRow("SELECT COUNT(*) FROM availability_submissions WHERE session_id = ?", "session").Scan(&count); err != nil || count != 1 {
				t.Fatalf("invalid submission row was silently changed: %d, %v", count, err)
			}
		})
	}
}

func TestRangeInsertFailureRollsBackAggregate(t *testing.T) {
	ctx := context.Background()
	repository, err := openTestRepository(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r, _ := scheduling.NewTimeRange(start, start.Add(time.Hour))
	availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{r})
	session, err := scheduling.NewSession("session", "group", "Meeting", "creator")
	if err != nil {
		t.Fatal(err)
	}
	if err := session.SubmitAvailability("user", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	const rejectRanges = `CREATE TRIGGER reject_ranges BEFORE INSERT ON availability_ranges BEGIN SELECT RAISE(ABORT, 'failed'); END`
	if _, err := repository.writeDB.Exec(rejectRanges); err != nil {
		t.Fatal(err)
	}
	requireKind(t, repository.Create(ctx, session), scheduling.Internal)
	_, err = repository.Get(ctx, "session")
	requireKind(t, err, scheduling.NotFound)

	if _, err := repository.writeDB.Exec("DROP TRIGGER reject_ranges"); err != nil {
		t.Fatal(err)
	}
	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.writeDB.Exec(rejectRanges); err != nil {
		t.Fatal(err)
	}

	replacementRange, _ := scheduling.NewTimeRange(start.Add(2*time.Hour), start.Add(3*time.Hour))
	replacement, _ := scheduling.NewAvailability([]scheduling.TimeRange{replacementRange})
	err = repository.Update(ctx, "session", func(session *scheduling.Session) error {
		if err := session.SetTitle("Changed"); err != nil {
			return err
		}
		return session.SubmitAvailability("user", "Asia/Seoul", replacement)
	})
	requireKind(t, err, scheduling.Internal)

	stored, err := repository.Get(ctx, "session")
	if err != nil {
		t.Fatal(err)
	}
	submission, ok := stored.FindSubmissionByUserID("user")
	if !ok || stored.Title() != "Meeting" || submission.TimeZone() != "UTC" ||
		len(submission.Availability().Ranges()) != 1 || submission.Availability().Ranges()[0] != r {
		t.Fatal("failed range insert partially persisted the aggregate replacement")
	}
}

func TestSubmissionForeignKeysAndCascades(t *testing.T) {
	for _, target := range []string{"submission", "session"} {
		t.Run(target, func(t *testing.T) {
			ctx := context.Background()
			repository, err := openTestRepository(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer repository.Close()

			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			r, _ := scheduling.NewTimeRange(start, start.Add(time.Hour))
			availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{r})
			session, err := scheduling.NewSession("session", "group", "Meeting", "creator")
			if err != nil {
				t.Fatal(err)
			}
			if err := session.SubmitAvailability("user", "UTC", availability); err != nil {
				t.Fatal(err)
			}
			if err := repository.Create(ctx, session); err != nil {
				t.Fatal(err)
			}
			other, err := scheduling.NewSession("other", "other-group", "Other", "creator")
			if err != nil {
				t.Fatal(err)
			}
			if err := repository.Create(ctx, other); err != nil {
				t.Fatal(err)
			}

			orphan := availabilitySubmissionModel{SessionID: "missing", UserID: "user", TimeZone: "UTC"}
			if err := repository.writeORM.Create(&orphan).Error; err == nil {
				t.Fatal("submission without a session was accepted")
			}
			duplicate := availabilitySubmissionModel{SessionID: "session", UserID: "user", TimeZone: "UTC"}
			if err := repository.writeORM.Create(&duplicate).Error; err == nil {
				t.Fatal("duplicate user submission was accepted")
			}
			orphanRange := availabilityRangeModel{SessionID: "other", UserID: "user", Start: start, End: start.Add(time.Hour)}
			if err := repository.writeORM.Create(&orphanRange).Error; err == nil {
				t.Fatal("range matched a submission in another session")
			}

			statement := "DELETE FROM availability_submissions WHERE session_id = ? AND user_id = ?"
			args := []any{"session", "user"}
			if target == "session" {
				statement = "DELETE FROM sessions WHERE id = ?"
				args = []any{"session"}
			}
			if _, err := repository.writeDB.Exec(statement, args...); err != nil {
				t.Fatal(err)
			}

			var count int
			if err := repository.writeDB.QueryRow("SELECT COUNT(*) FROM availability_submissions WHERE session_id = ?", "session").Scan(&count); err != nil || count != 0 {
				t.Fatalf("submission rows after deletion: %d, %v", count, err)
			}
			if err := repository.writeDB.QueryRow("SELECT COUNT(*) FROM availability_ranges WHERE session_id = ?", "session").Scan(&count); err != nil || count != 0 {
				t.Fatalf("range rows after deletion: %d, %v", count, err)
			}
			if _, err := repository.Get(ctx, "other"); err != nil {
				t.Fatalf("deletion affected another session: %v", err)
			}
			if target == "submission" {
				stored, err := repository.Get(ctx, "session")
				if err != nil || len(stored.Submissions()) != 0 {
					t.Fatalf("submission deletion affected the session: %v", err)
				}
			}
		})
	}
}

func TestReconstitutionRejectsInvalidStoredRanges(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		end  time.Time
	}{
		{name: "empty interval", end: start},
		{name: "reversed interval", end: start.Add(-time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := reconstituteSession(
				sessionModel{
					ID:        "session",
					GroupID:   "group",
					CreatorID: "creator",
					Title:     "Meeting",
					Status:    string(scheduling.SessionOpen),
				},
				[]availabilitySubmissionModel{{SessionID: "session", UserID: "user", TimeZone: "UTC"}},
				[]availabilityRangeModel{{SessionID: "session", UserID: "user", Start: start, End: tc.end}},
			)
			requireKind(t, err, scheduling.InvalidInput)
		})
	}
}

func TestServiceGroupUseCasesWithSQLite(t *testing.T) {
	ctx := context.Background()
	repository, err := openTestRepository(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	nextID := 0
	service, err := scheduling.NewService(repository, func() time.Time { return now }, func() string {
		nextID++
		return fmt.Sprintf("session-%d", nextID)
	})
	if err != nil {
		t.Fatal(err)
	}
	created, err := service.CreateSession(ctx, "group", "creator", "Meeting")
	if err != nil {
		t.Fatal(err)
	}
	selected, _ := scheduling.NewTimeRange(now, now.Add(time.Hour))
	availability, _ := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if _, err := service.SubmitAvailability(ctx, created.SessionID, "group", "user", "UTC", availability); err != nil {
		t.Fatal(err)
	}
	if err := service.ConfirmSession(ctx, created.SessionID, "group", selected); err != nil {
		t.Fatal(err)
	}
	current, err := service.CreateSession(ctx, "group", "another-member", "Next")
	if err != nil {
		t.Fatal(err)
	}
	for _, userID := range []string{"user", "other"} {
		if _, err := service.SubmitAvailability(ctx, current.SessionID, "group", userID, "UTC", availability); err != nil {
			t.Fatal(err)
		}
	}
	open, err := service.GetOpenSession(ctx, "group")
	if err != nil || open == nil || open.SessionID != current.SessionID || len(open.Submissions) != 2 {
		t.Fatalf("open session: %+v, %v", open, err)
	}
	_, err = service.WithdrawAvailability(ctx, current.SessionID, "other-group", "user")
	requireKind(t, err, scheduling.Forbidden)
	if removed, err := service.WithdrawAvailability(ctx, current.SessionID, "group", "user"); err != nil || !removed {
		t.Fatalf("withdrawal = %v, %v", removed, err)
	}
	mine, err := service.GetMyAvailability(ctx, current.SessionID, "group", "user")
	if err != nil || mine != nil {
		t.Fatalf("withdrawn submission: %+v, %v", mine, err)
	}

	var remainingRanges int
	row := repository.readDB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM availability_ranges WHERE session_id = ? AND user_id = ?",
		current.SessionID,
		"user",
	)
	err = row.Scan(&remainingRanges)
	if err != nil || remainingRanges != 0 {
		t.Fatalf("withdrawal retained availability ranges: %d, %v", remainingRanges, err)
	}

	if _, err := service.SubmitAvailability(ctx, current.SessionID, "group", "user", "Asia/Seoul", availability); err != nil {
		t.Fatal(err)
	}
	if _, err := service.HandleMemberDeparture(ctx, "group", "user"); err != nil {
		t.Fatal(err)
	}
	open, err = service.GetOpenSession(ctx, "group")
	if err != nil || open == nil || len(open.Submissions) != 1 || open.Submissions[0].UserID != "other" {
		t.Fatal("departure changed the wrong current submissions")
	}
	history, err := service.GetSession(ctx, created.SessionID, "group")
	if err != nil || len(history.Submissions) != 1 || history.Submissions[0].UserID != "user" {
		t.Fatal("departure changed confirmed history")
	}
	requireKind(t, service.DeleteSession(ctx, created.SessionID, "other-group"), scheduling.Forbidden)
	for _, id := range []string{created.SessionID, current.SessionID} {
		if err := service.DeleteSession(ctx, id, "group"); err != nil {
			t.Fatal(err)
		}
		_, err := repository.Get(ctx, id)
		requireKind(t, err, scheduling.NotFound)
	}
	open, err = service.GetOpenSession(ctx, "group")
	if err != nil || open != nil {
		t.Fatalf("deleted open session: %+v, %v", open, err)
	}
	if _, err := service.HandleMemberDeparture(ctx, "group", "user"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := repository.writeDB.QueryRow("SELECT COUNT(*) FROM availability_submissions").Scan(&count); err != nil || count != 0 {
		t.Fatalf("service deletion retained submissions: %d, %v", count, err)
	}
	if err := repository.writeDB.QueryRow("SELECT COUNT(*) FROM availability_ranges").Scan(&count); err != nil || count != 0 {
		t.Fatalf("service deletion retained ranges: %d, %v", count, err)
	}
}

func TestChatRepositoryPersistenceAndMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "groups.sqlite")
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	chats := NewChatRepository(database)

	group, err := chats.RegisterChat(ctx, -123)
	if err != nil || group.GroupID != "telegram:-123" || group.CurrentChatID != -123 ||
		group.Language != telegram.LanguageEnglish || group.NotificationMode != telegram.NotificationDefault {
		t.Fatalf("registered group = %+v, %v", group, err)
	}

	service, err := scheduling.NewService(NewSessionRepository(database), time.Now, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateSession(ctx, group.GroupID, "telegram:1", "Meeting"); err != nil {
		t.Fatal(err)
	}

	if err := chats.SetLanguage(ctx, group.GroupID, telegram.LanguageKorean); err != nil {
		t.Fatal(err)
	}
	if err := chats.SetNotificationMode(ctx, group.GroupID, telegram.NotificationSilent); err != nil {
		t.Fatal(err)
	}

	migrated, err := chats.MigrateChat(ctx, -123, -100123)
	if err != nil || migrated.GroupID != group.GroupID || migrated.CurrentChatID != -100123 ||
		migrated.Language != telegram.LanguageKorean || migrated.NotificationMode != telegram.NotificationSilent {
		t.Fatalf("migrated group = %+v, %v", migrated, err)
	}

	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	database, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	chats = NewChatRepository(database)

	for _, chatID := range []int64{-123, -100123} {
		found, err := chats.FindByChatID(ctx, chatID)
		if err != nil || found != migrated {
			t.Fatalf("resolve %d = %+v, %v", chatID, found, err)
		}
	}

	found, err := chats.FindByGroupID(ctx, group.GroupID)
	if err != nil || found != migrated {
		t.Fatalf("resolve group = %+v, %v", found, err)
	}

	service, err = scheduling.NewService(NewSessionRepository(database), time.Now, func() string { return "unused" })
	if err != nil {
		t.Fatal(err)
	}
	open, err := service.GetOpenSession(ctx, found.GroupID)
	if err != nil || open == nil || open.SessionID != "session" {
		t.Fatalf("existing session after migration = %+v, %v", open, err)
	}

	registered, err := chats.RegisterChat(ctx, -123)
	if err != nil || registered != migrated {
		t.Fatalf("historical chat registration = %+v, %v", registered, err)
	}
}

func TestChatRepositoryMigrationConflictsAndIdempotency(t *testing.T) {
	ctx := context.Background()
	database, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	if database.writeDB != database.readDB {
		t.Fatal("in-memory repositories must share the same connection pool")
	}
	chats := NewChatRepository(database)

	group, err := chats.RegisterChat(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	other, err := chats.RegisterChat(ctx, -2)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := chats.MigrateChat(ctx, -1, -2); !errors.Is(err, telegram.ErrChatMappingConflict) {
		t.Fatalf("merging unrelated groups = %v", err)
	}
	if _, err := chats.MigrateChat(ctx, -1, -101); err != nil {
		t.Fatal(err)
	}
	duplicate, err := chats.MigrateChat(ctx, -1, -101)
	if err != nil || duplicate.CurrentChatID != -101 {
		t.Fatalf("duplicate migration = %+v, %v", duplicate, err)
	}
	if _, err := chats.MigrateChat(ctx, -1, -103); !errors.Is(err, telegram.ErrChatMappingConflict) {
		t.Fatalf("outdated migration = %v", err)
	}
	if _, err := chats.MigrateChat(ctx, -101, -2); !errors.Is(err, telegram.ErrChatMappingConflict) {
		t.Fatalf("migration into another group's initial chat = %v", err)
	}
	if _, err := chats.MigrateChat(ctx, -2, -1); !errors.Is(err, telegram.ErrChatMappingConflict) {
		t.Fatalf("migration into an already migrated group's initial chat = %v", err)
	}
	if _, err := chats.FindByChatID(ctx, -103); !errors.Is(err, telegram.ErrChatNotFound) {
		t.Fatalf("conflicting migration created mapping: %v", err)
	}

	unchanged, err := chats.FindByGroupID(ctx, other.GroupID)
	if err != nil || unchanged != other {
		t.Fatalf("unrelated group changed: %+v, %v", unchanged, err)
	}
	current, err := chats.FindByGroupID(ctx, group.GroupID)
	if err != nil || current.CurrentChatID != -101 {
		t.Fatalf("current group = %+v, %v", current, err)
	}
}

func TestChatRepositoryRollsBackMigrationAndValidatesSettings(t *testing.T) {
	ctx := context.Background()
	database, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	chats := NewChatRepository(database)
	group, err := chats.RegisterChat(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}

	_, err = database.writeDB.ExecContext(ctx, `
		CREATE TRIGGER reject_chat_move BEFORE UPDATE OF current_chat_id ON telegram_groups
		BEGIN SELECT RAISE(ABORT, 'test failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chats.MigrateChat(ctx, -1, -101); err == nil {
		t.Fatal("migration unexpectedly succeeded")
	}
	if _, err := chats.FindByChatID(ctx, -101); !errors.Is(err, telegram.ErrChatNotFound) {
		t.Fatalf("failed migration retained a new chat mapping: %v", err)
	}
	current, err := chats.FindByGroupID(ctx, group.GroupID)
	if err != nil || current != group {
		t.Fatalf("failed migration changed group: %+v, %v", current, err)
	}

	if err := chats.SetLanguage(ctx, group.GroupID, "fr"); !errors.Is(err, telegram.ErrInvalidChatSettings) {
		t.Fatalf("invalid language = %v", err)
	}
	if err := chats.SetNotificationMode(ctx, group.GroupID, "loud"); !errors.Is(err, telegram.ErrInvalidChatSettings) {
		t.Fatalf("invalid notification mode = %v", err)
	}
	if err := chats.SetLanguage(ctx, "telegram:-missing", telegram.LanguageEnglish); !errors.Is(err, telegram.ErrChatNotFound) {
		t.Fatalf("missing group setting = %v", err)
	}
	if _, err := chats.RegisterChat(ctx, 42); !errors.Is(err, telegram.ErrInvalidChatSettings) {
		t.Fatalf("private chat registration = %v", err)
	}
}

func TestMigrationDiscardsOnlyEmptyDuplicateAtomically(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		language   telegram.Language
		mode       telegram.NotificationMode
		hasSession bool
		failUpdate bool
		wantMove   bool
	}{
		{
			name:     "empty",
			wantMove: true,
		},
		{
			name:     "language",
			language: telegram.LanguageKorean,
		},
		{
			name: "notifications",
			mode: telegram.NotificationSilent,
		},
		{
			name:       "session",
			hasSession: true,
		},
		{
			name:       "rollback",
			failUpdate: true,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := context.Background()
			database, err := Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()

			chats := NewChatRepository(database)
			original, err := chats.RegisterChat(ctx, -11)
			if err != nil {
				t.Fatal(err)
			}

			duplicate, err := chats.RegisterChat(ctx, -100111)
			if err != nil {
				t.Fatal(err)
			}

			if err := chats.SetLanguage(ctx, original.GroupID, telegram.LanguageKorean); err != nil {
				t.Fatal(err)
			}

			if err := chats.SetNotificationMode(ctx, original.GroupID, telegram.NotificationSilent); err != nil {
				t.Fatal(err)
			}

			if testCase.language != "" {
				if err := chats.SetLanguage(ctx, duplicate.GroupID, testCase.language); err != nil {
					t.Fatal(err)
				}
			}

			if testCase.mode != "" {
				if err := chats.SetNotificationMode(ctx, duplicate.GroupID, testCase.mode); err != nil {
					t.Fatal(err)
				}
			}

			sessions := NewSessionRepository(database)
			originalSession, err := scheduling.NewSession("original", original.GroupID, "Original", "user")
			if err != nil {
				t.Fatal(err)
			}

			if err := sessions.Create(ctx, originalSession); err != nil {
				t.Fatal(err)
			}

			if testCase.hasSession {
				session, err := scheduling.NewSession("duplicate", duplicate.GroupID, "Duplicate", "user")
				if err != nil {
					t.Fatal(err)
				}

				if err := sessions.Create(ctx, session); err != nil {
					t.Fatal(err)
				}
			}

			if testCase.failUpdate {
				_, err := database.writeDB.ExecContext(ctx, `
					CREATE TRIGGER reject_duplicate_move BEFORE UPDATE OF current_chat_id ON telegram_groups
					BEGIN SELECT RAISE(ABORT, 'test failure'); END`)
				if err != nil {
					t.Fatal(err)
				}
			}

			moved, err := chats.MigrateChatDiscardingEmptyDuplicate(ctx, -11, -100111)
			if testCase.wantMove {
				if err != nil || moved.GroupID != original.GroupID || moved.CurrentChatID != -100111 ||
					moved.Language != telegram.LanguageKorean || moved.NotificationMode != telegram.NotificationSilent {
					t.Fatalf("migration = %+v, %v", moved, err)
				}

				for _, id := range []int64{-11, -100111} {
					found, err := chats.FindByChatID(ctx, id)
					if err != nil || found.GroupID != original.GroupID {
						t.Fatalf("lookup %d = %+v, %v", id, found, err)
					}
				}

				if _, err := chats.FindByGroupID(ctx, duplicate.GroupID); !errors.Is(err, telegram.ErrChatNotFound) {
					t.Fatalf("duplicate group remains: %v", err)
				}

				if _, err := chats.MigrateChat(ctx, -11, -100111); err != nil {
					t.Fatalf("repeated migration = %v", err)
				}
			} else {
				if err == nil || (!testCase.failUpdate && !errors.Is(err, telegram.ErrChatMappingConflict)) {
					t.Fatalf("expected rejected migration, got %v", err)
				}

				found, err := chats.FindByGroupID(ctx, duplicate.GroupID)
				if err != nil || found.CurrentChatID != -100111 {
					t.Fatalf("duplicate was lost after failure: %+v, %v", found, err)
				}

				found, err = chats.FindByGroupID(ctx, original.GroupID)
				if err != nil || found.CurrentChatID != -11 || found.Language != telegram.LanguageKorean ||
					found.NotificationMode != telegram.NotificationSilent {
					t.Fatalf("original mapping changed after failure: %+v, %v", found, err)
				}
			}

			stored, err := sessions.Get(ctx, "original")
			if err != nil || stored.GroupID() != original.GroupID {
				t.Fatalf("original session changed: %+v, %v", stored, err)
			}
		})
	}
}

func TestChatRepositoryConcurrentRegistrationAndMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "concurrent-groups.sqlite")
	firstDatabase, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer firstDatabase.Close()

	secondDatabase, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer secondDatabase.Close()

	first := NewChatRepository(firstDatabase)
	second := NewChatRepository(secondDatabase)

	repositories := []*ChatRepository{first, second}
	registrationResults := make(chan error, len(repositories))
	for _, repository := range repositories {
		go func() {
			group, err := repository.RegisterChat(ctx, -44)
			if err == nil && group.GroupID != "telegram:-44" {
				err = errors.New("registration returned unexpected GroupID")
			}
			registrationResults <- err
		}()
	}
	for range repositories {
		if err := <-registrationResults; err != nil {
			t.Fatal(err)
		}
	}

	settingResults := make(chan error, 2)
	go func() {
		settingResults <- first.SetLanguage(ctx, "telegram:-44", telegram.LanguageKorean)
	}()
	go func() {
		settingResults <- second.SetNotificationMode(ctx, "telegram:-44", telegram.NotificationOff)
	}()
	for index := 0; index < 2; index++ {
		if err := <-settingResults; err != nil {
			t.Fatal(err)
		}
	}

	migrationResults := make(chan error, 2)
	for index, repository := range repositories {
		newChatID := int64(-4401 - index)
		go func() {
			_, err := repository.MigrateChat(ctx, -44, newChatID)
			migrationResults <- err
		}()
	}

	var successes, conflicts int
	for range repositories {
		err := <-migrationResults
		if err == nil {
			successes++
		} else if errors.Is(err, telegram.ErrChatMappingConflict) {
			conflicts++
		} else {
			t.Fatalf("unexpected migration error: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("migration outcomes: %d successes, %d conflicts", successes, conflicts)
	}

	group, err := first.FindByChatID(ctx, -44)
	if err != nil || (group.CurrentChatID != -4401 && group.CurrentChatID != -4402) {
		t.Fatalf("current group = %+v, %v", group, err)
	}
	if group.Language != telegram.LanguageKorean || group.NotificationMode != telegram.NotificationOff {
		t.Fatalf("concurrent setting updates were lost: %+v", group)
	}
	for _, chatID := range []int64{-4401, -4402} {
		resolved, err := first.FindByChatID(ctx, chatID)
		if chatID == group.CurrentChatID {
			if err != nil || resolved.GroupID != group.GroupID {
				t.Fatalf("winning chat mapping = %+v, %v", resolved, err)
			}
		} else if !errors.Is(err, telegram.ErrChatNotFound) {
			t.Fatalf("losing chat mapping persisted: %+v, %v", resolved, err)
		}
	}
}
