package scheduling

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type serviceTestRepository struct {
	mu       sync.Mutex
	sessions map[string]*Session
	failure  error
}

func copyTestSession(session *Session) *Session {
	copy := *session
	copy.participants = make(map[string]Participant, len(session.participants))

	for id, participant := range session.participants {
		copy.participants[id] = participant
	}

	return &copy
}

func (r *serviceTestRepository) Create(ctx context.Context, session *Session) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}

	if r.failure != nil {
		return r.failure
	}

	if _, ok := r.sessions[session.ID()]; ok {
		return newError(Conflict, "repository.Create", "duplicate ID")
	}

	r.sessions[session.ID()] = copyTestSession(session)

	return nil
}

func (r *serviceTestRepository) Get(ctx context.Context, id string) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if r.failure != nil {
		return nil, r.failure
	}

	session, ok := r.sessions[id]
	if !ok {
		return nil, newError(NotFound, "repository.Get", "session not found")
	}

	return copyTestSession(session), nil
}

func (r *serviceTestRepository) FindByGroup(ctx context.Context, groupID string) ([]*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if r.failure != nil {
		return nil, r.failure
	}

	var sessions []*Session

	for _, session := range r.sessions {
		if session.GroupID() == groupID {
			sessions = append(sessions, copyTestSession(session))
		}
	}

	return sessions, nil
}

func (r *serviceTestRepository) Update(ctx context.Context, id string, change func(*Session) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}

	current, ok := r.sessions[id]
	if !ok {
		return newError(NotFound, "repository.Update", "session not found")
	}

	updated := copyTestSession(current)
	if err := change(updated); err != nil {
		return err
	}

	if r.failure != nil {
		return r.failure
	}

	r.sessions[id] = updated

	return nil
}

type retryOnceRepository struct {
	SessionRepository
}

func (r *retryOnceRepository) Update(ctx context.Context, id string, change func(*Session) error) error {
	snapshot, err := r.SessionRepository.Get(ctx, id)
	if err != nil {
		return err
	}

	if err := change(snapshot); err != nil {
		return err
	}

	return r.SessionRepository.Update(ctx, id, change)
}

func TestNewServiceRequiresDependencies(t *testing.T) {
	repository := &serviceTestRepository{}
	generator := func() string {
		return "id"
	}

	_, err := NewService(nil, time.Now, generator)
	requireErrorKind(t, err, InvalidInput)

	_, err = NewService(repository, nil, generator)
	requireErrorKind(t, err, InvalidInput)

	_, err = NewService(repository, time.Now, nil)
	requireErrorKind(t, err, InvalidInput)
}

func TestServiceSessionInformationAndSettings(t *testing.T) {
	ctx := context.Background()
	repository := &serviceTestRepository{
		sessions: make(map[string]*Session),
	}

	service, err := NewService(repository, func() time.Time {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}, func() string {
		return "id"
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.CreateSession(ctx, "group", "creator", "Meeting"); err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r, _ := NewTimeRange(start, start.Add(time.Hour))
	availability, _ := NewAvailability([]TimeRange{
		r,
	})

	if err := repository.Update(ctx, "id", func(session *Session) error {
		return session.SubmitAvailability("creator", "UTC", availability)
	}); err != nil {
		t.Fatal(err)
	}

	details, err := service.GetSession(ctx, "id", "group")
	if err != nil {
		t.Fatal(err)
	}

	if details.SessionID != "id" || details.Title != "Meeting" || details.CreatorID != "creator" || details.Status != string(SessionOpen) || len(details.Participants) != 1 || details.ConfirmedTime != nil {
		t.Fatalf("unexpected session details: %+v", details)
	}

	for i := range details.Participants {
		participant := &details.Participants[i]
		if participant.UserID == "creator" {
			if !participant.Availability.Submitted || len(participant.Availability.Ranges) != 1 {
				t.Fatal("submitted availability missing")
			}

			participant.Availability.Ranges[0].Start = start.Add(time.Hour)
		}
	}

	details.Participants[0].UserID = "changed"

	fresh, err := service.GetSession(ctx, "id", "group")
	if err != nil {
		t.Fatal(err)
	}

	for _, participant := range fresh.Participants {
		if participant.UserID == "creator" && !participant.Availability.Ranges[0].Start.Equal(start) {
			t.Fatal("DTO mutation changed stored availability")
		}
	}

	_, err = service.GetSession(ctx, "id", "outsider")
	requireErrorKind(t, err, Forbidden)

	_, err = service.GetSession(ctx, "missing", "group")
	requireErrorKind(t, err, NotFound)

	if err := service.UpdateTitle(ctx, "id", "group", "New title"); err != nil {
		t.Fatal(err)
	}

	if err := service.UpdateTimeZone(ctx, "id", "group", "creator", "Asia/Seoul"); err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, service.UpdateTitle(ctx, "id", "outsider", "bad"), Forbidden)
	requireErrorKind(t, service.UpdateTimeZone(ctx, "id", "group", "creator", "Invalid/Zone"), InvalidInput)

	fresh, err = service.GetSession(ctx, "id", "group")
	if err != nil || fresh.Title != "New title" {
		t.Fatalf("title not persisted: %v", err)
	}

	for _, participant := range fresh.Participants {
		if participant.UserID == "creator" && (participant.TimeZone != "Asia/Seoul" || !participant.Availability.Ranges[0].Start.Equal(start)) {
			t.Fatal("timezone update changed availability or was not persisted")
		}
	}

	failure := errors.New("storage failed")
	repository.failure = failure
	err = service.UpdateTitle(ctx, "id", "group", "unsaved")
	requireErrorKind(t, err, Internal)

	if !errors.Is(err, failure) {
		t.Fatal("storage cause was not preserved")
	}

	repository.failure = nil

	if repository.sessions["id"].Title() != "New title" {
		t.Fatal("failed update modified persisted state")
	}
}

func TestGetSessionReturnsCompleteAndOrderedSubmissions(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	clockCalls := 0

	repository := &serviceTestRepository{
		sessions: make(map[string]*Session),
	}

	service, err := NewService(repository, func() time.Time {
		clockCalls++

		return now.Add(time.Duration(clockCalls-1) * time.Hour)
	}, func() string {
		return "id"
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.CreateSession(ctx, "group", "z", "Meeting"); err != nil {
		t.Fatal(err)
	}

	past, _ := NewTimeRange(now.Add(-2*time.Hour), now.Add(-time.Hour))
	crossing, _ := NewTimeRange(now.Add(-time.Hour), now.Add(time.Hour))
	pastAvailability, _ := NewAvailability([]TimeRange{
		past,
	})
	crossingAvailability, _ := NewAvailability([]TimeRange{
		crossing,
	})

	if err := repository.Update(ctx, "id", func(session *Session) error {
		if err := session.SubmitAvailability("a", "UTC", pastAvailability); err != nil {
			return err
		}

		if err := session.SubmitAvailability("b", "UTC", crossingAvailability); err != nil {
			return err
		}

		return session.SubmitAvailability("c", "UTC", crossingAvailability)
	}); err != nil {
		t.Fatal(err)
	}

	details, err := service.GetSession(ctx, "id", "group")
	if err != nil {
		t.Fatal(err)
	}

	if clockCalls != 0 {
		t.Fatalf("clock called %d times", clockCalls)
	}

	for i, id := range []string{
		"a",
		"b",
		"c",
	} {
		if details.Participants[i].UserID != id {
			t.Fatalf("participants not ordered: %+v", details.Participants)
		}
	}

	pastResult := details.Participants[0].Availability
	if !pastResult.Submitted || len(pastResult.Ranges) != 1 ||
		!pastResult.Ranges[0].Start.Equal(past.Start()) || !pastResult.Ranges[0].End.Equal(past.End()) {
		t.Fatal("session details must retain entirely past availability")
	}

	for _, participant := range details.Participants[1:3] {
		ranges := participant.Availability.Ranges
		if !participant.Availability.Submitted || len(ranges) != 1 ||
			!ranges[0].Start.Equal(crossing.Start()) || !ranges[0].End.Equal(crossing.End()) {
			t.Fatalf("session details changed stored range: %+v", participant)
		}
	}

	stored, _ := repository.sessions["id"].FindParticipantByID("b")
	storedAvailability, _ := stored.Availability()
	if !storedAvailability.Ranges()[0].Start().Equal(crossing.Start()) {
		t.Fatal("query modified stored availability")
	}
}

func TestServiceAvailabilityManagement(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	clockCalls := 0

	repository := &serviceTestRepository{
		sessions: make(map[string]*Session),
	}

	service, err := NewService(repository, func() time.Time {
		clockCalls++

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

	initial, err := service.GetMyAvailability(ctx, "id", "group", "a")
	if err != nil || initial.Submitted || initial.Ranges == nil || len(initial.Ranges) != 0 {
		t.Fatalf("unsubmitted result: %+v, %v", initial, err)
	}

	common, err := service.GetCommonAvailability(ctx, "id", "group", nil)
	if err != nil || common.SubmittedParticipantCount != 0 || common.HasCommonAvailability || len(common.Ranges) != 0 || len(common.UnsubmittedUserIDs) != 0 {
		t.Fatalf("no submissions: %+v, %v", common, err)
	}

	_, err = service.GetMyAvailability(ctx, "id", "other-group", "outsider")
	requireErrorKind(t, err, Forbidden)

	_, err = service.GetCommonAvailability(ctx, "id", "outsider", nil)
	requireErrorKind(t, err, Forbidden)

	_, err = service.GetMyAvailability(ctx, "missing", "group", "a")
	requireErrorKind(t, err, NotFound)

	negative := -time.Second
	_, err = service.GetCommonAvailability(ctx, "id", "group", &negative)
	requireErrorKind(t, err, InvalidInput)

	past, _ := NewTimeRange(now.Add(-2*time.Hour), now.Add(-time.Hour))
	short, _ := NewTimeRange(now.Add(-30*time.Minute), now.Add(30*time.Minute))
	oneHour, _ := NewTimeRange(now.Add(time.Hour), now.Add(2*time.Hour))
	availability, _ := NewAvailability([]TimeRange{
		past,
		short,
		oneHour,
	})

	beforeSubmission := clockCalls
	if err := service.SubmitAvailability(ctx, "id", "group", "a", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	if clockCalls != beforeSubmission {
		t.Fatal("submission must not depend on the current time")
	}

	storedParticipant, _ := repository.sessions["id"].FindParticipantByID("a")
	stored, _ := storedParticipant.Availability()
	if len(stored.Ranges()) != 3 || !stored.Ranges()[0].Start().Equal(past.Start()) {
		t.Fatal("submission clipped past availability")
	}

	beforeQuery := clockCalls
	myAvailability, err := service.GetMyAvailability(ctx, "id", "group", "a")
	if err != nil || !myAvailability.Submitted || len(myAvailability.Ranges) != 3 || !myAvailability.Ranges[0].Start.Equal(past.Start()) {
		t.Fatalf("complete availability: %+v, %v", myAvailability, err)
	}

	if clockCalls != beforeQuery {
		t.Fatal("individual availability query must not depend on the current time")
	}

	common, err = service.GetCommonAvailability(ctx, "id", "group", nil)
	if err != nil || common.SubmittedParticipantCount != 1 || !common.HasCommonAvailability || len(common.Ranges) != 1 || !common.Ranges[0].Start.Equal(oneHour.Start()) || len(common.UnsubmittedUserIDs) != 0 {
		t.Fatalf("default minimum: %+v, %v", common, err)
	}

	zero := time.Duration(0)
	common, err = service.GetCommonAvailability(ctx, "id", "group", &zero)
	if err != nil || len(common.Ranges) != 2 {
		t.Fatalf("zero minimum: %+v, %v", common, err)
	}

	large := 3 * time.Hour
	common, err = service.GetCommonAvailability(ctx, "id", "group", &large)
	if err != nil || !common.HasCommonAvailability || len(common.Ranges) != 0 {
		t.Fatalf("filtered overlap: %+v, %v", common, err)
	}

	if err := service.SubmitAvailability(ctx, "id", "group", "b", "UTC", Availability{}); err != nil {
		t.Fatal(err)
	}

	common, err = service.GetCommonAvailability(ctx, "id", "group", &zero)
	if err != nil || common.SubmittedParticipantCount != 2 || common.HasCommonAvailability || len(common.Ranges) != 0 {
		t.Fatalf("empty submission: %+v, %v", common, err)
	}

	requireErrorKind(t, service.SubmitAvailability(ctx, "id", "other-group", "outsider", "UTC", availability), Forbidden)
	requireErrorKind(t, service.SubmitAvailability(ctx, "missing", "group", "a", "UTC", availability), NotFound)

	failure := errors.New("storage unavailable")
	repository.failure = failure
	err = service.SubmitAvailability(ctx, "id", "group", "a", "UTC", Availability{})
	requireErrorKind(t, err, Internal)

	if !errors.Is(err, failure) {
		t.Fatal("storage cause lost")
	}

	repository.failure = nil
	storedParticipant, _ = repository.sessions["id"].FindParticipantByID("a")
	stored, _ = storedParticipant.Availability()
	if len(stored.Ranges()) != 3 {
		t.Fatal("failed submission modified stored availability")
	}
}

func TestServiceConcurrentAvailabilitySubmissions(t *testing.T) {
	ctx := context.Background()
	repository := &serviceTestRepository{
		sessions: make(map[string]*Session),
	}

	service, err := NewService(repository, time.Now, func() string {
		return "id"
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.CreateSession(ctx, "group", "a", "Meeting"); err != nil {
		t.Fatal(err)
	}

	results := make(chan error, 2)

	for _, id := range []string{
		"a",
		"b",
	} {
		go func() {
			results <- service.SubmitAvailability(ctx, "id", "group", id, "UTC", Availability{})
		}()
	}

	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}

	for _, participant := range repository.sessions["id"].Participants() {
		if _, submitted := participant.Availability(); !submitted {
			t.Fatalf("submission lost for %s", participant.UserID())
		}
	}
}

func TestConfirmSessionRechecksTimeOnRetry(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	clockCalls := 0

	repository := &serviceTestRepository{
		sessions: make(map[string]*Session),
	}

	session, err := NewSession("id", "group", "Meeting", "a")
	if err != nil {
		t.Fatal(err)
	}

	selected, _ := NewTimeRange(now.Add(time.Hour), now.Add(2*time.Hour))
	availability, _ := NewAvailability([]TimeRange{
		selected,
	})

	if err := session.SubmitAvailability("a", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	service, err := NewService(&retryOnceRepository{
		SessionRepository: repository,
	}, func() time.Time {
		clockCalls++

		return now.Add(time.Duration(clockCalls-1) * 90 * time.Minute)
	}, func() string {
		return "unused"
	})
	if err != nil {
		t.Fatal(err)
	}

	err = service.ConfirmSession(ctx, "id", "group", selected)
	requireErrorKind(t, err, InvalidInput)

	if clockCalls != 2 || repository.sessions["id"].Status() != SessionOpen {
		t.Fatal("retry did not recheck time or changed stored state")
	}
}

func TestServiceGroupBoundaryAndLifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	service, err := NewService(repository, func() time.Time { return now }, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}

	created, err := service.CreateSession(ctx, "group", "creator", "Meeting")
	if err != nil || created.SessionID != "session" {
		t.Fatalf("create: %+v, %v", created, err)
	}

	details, err := service.GetSession(ctx, "session", "group")
	if err != nil || details.GroupID != "group" || len(details.Participants) != 0 {
		t.Fatalf("created session: %+v, %v", details, err)
	}

	_, err = service.CreateSession(ctx, "other-group", "other", "Replacement")
	requireErrorKind(t, err, Conflict)

	r, _ := NewTimeRange(now, now.Add(30*time.Minute))
	availability, _ := NewAvailability([]TimeRange{r})
	if err := service.SubmitAvailability(ctx, "session", "group", "submitter", "Asia/Seoul", availability); err != nil {
		t.Fatal(err)
	}

	_, err = service.GetSession(ctx, "session", "other-group")
	requireErrorKind(t, err, Forbidden)
	_, err = service.GetMyAvailability(ctx, "session", "other-group", "submitter")
	requireErrorKind(t, err, Forbidden)
	_, err = service.GetCommonAvailability(ctx, "session", "other-group", nil)
	requireErrorKind(t, err, Forbidden)
	requireErrorKind(t, service.UpdateTitle(ctx, "session", "other-group", "Changed"), Forbidden)
	requireErrorKind(t, service.UpdateTimeZone(ctx, "session", "other-group", "submitter", "UTC"), Forbidden)
	requireErrorKind(t, service.SubmitAvailability(ctx, "session", "other-group", "submitter", "UTC", Availability{}), Forbidden)
	requireErrorKind(t, service.ConfirmSession(ctx, "session", "other-group", r), Forbidden)

	common, err := service.GetCommonAvailability(ctx, "session", "group", nil)
	if err != nil || !common.HasCommonAvailability || len(common.Ranges) != 0 {
		t.Fatalf("short common range should be filtered from the default query: %+v, %v", common, err)
	}

	// Confirmation has no participant requirement or query-duration minimum.
	if err := service.ConfirmSession(ctx, "session", "group", r); err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, service.UpdateTitle(ctx, "session", "group", "Changed"), InvalidState)
	requireErrorKind(t, service.UpdateTimeZone(ctx, "session", "group", "submitter", "UTC"), InvalidState)
	requireErrorKind(t, service.SubmitAvailability(ctx, "session", "group", "submitter", "UTC", availability), InvalidState)
	requireErrorKind(t, service.ConfirmSession(ctx, "session", "group", r), InvalidState)

	details, err = service.GetSession(ctx, "session", "group")
	if err != nil || details.Status != string(SessionConfirmed) || details.Title != "Meeting" ||
		details.ConfirmedTime == nil || !details.ConfirmedTime.Start.Equal(now) {
		t.Fatalf("immutable confirmed session: %+v, %v", details, err)
	}

	if _, ok := repository.sessions["session"].FindParticipantByID("creator"); ok {
		t.Fatal("creator received an automatic availability record")
	}
}

func TestGetGroupSessionsIncludesHistoryWithoutSubmissions(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	service, err := NewService(repository, func() time.Time { return now }, func() string { return "unused" })
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		id      string
		groupID string
		start   time.Time
	}{
		{id: "open", groupID: "group"},
		{id: "past", groupID: "group", start: now.Add(-2 * time.Hour)},
		{id: "past-old", groupID: "group", start: now.Add(-3 * time.Hour)},
		{id: "past-tie", groupID: "group", start: now.Add(-2 * time.Hour)},
		{id: "ending-now", groupID: "group", start: now.Add(-time.Hour)},
		{id: "ongoing", groupID: "group", start: now.Add(-30 * time.Minute)},
		{id: "starting-now", groupID: "group", start: now},
		{id: "future", groupID: "group", start: now.Add(time.Hour)},
		{id: "future-tie", groupID: "group", start: now.Add(time.Hour)},
		{id: "future-late", groupID: "group", start: now.Add(2 * time.Hour)},
		{id: "other", groupID: "other-group"},
	} {
		state := SessionState{
			ID:        tc.id,
			GroupID:   tc.groupID,
			CreatorID: "creator",
			Title:     "Meeting",
			Status:    SessionOpen,
		}
		if !tc.start.IsZero() {
			r, _ := NewTimeRange(tc.start, tc.start.Add(time.Hour))
			state.Status = SessionConfirmed
			state.Confirmed = &r
		}

		session, err := ReconstituteSession(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := repository.Create(ctx, session); err != nil {
			t.Fatal(err)
		}
	}

	want := []string{
		"ongoing", "starting-now",
		"future", "future-tie", "future-late",
		"ending-now", "past", "past-tie", "past-old",
	}
	result, err := service.GetGroupSessions(ctx, "group")
	if err != nil || result.Open == nil || result.Open.SessionID != "open" || len(result.Confirmed) != len(want) {
		t.Fatalf("group sessions: %+v, %v", result, err)
	}
	for i, id := range want {
		if result.Confirmed[i].SessionID != id {
			t.Fatalf("confirmed ordering: %+v", result.Confirmed)
		}
	}

	delete(repository.sessions, "open")
	confirmedOnly, err := service.GetGroupSessions(ctx, "group")
	if err != nil || confirmedOnly.Open != nil || len(confirmedOnly.Confirmed) != len(want) {
		t.Fatalf("group without an open session: %+v, %v", confirmedOnly, err)
	}

	empty, err := service.GetGroupSessions(ctx, "empty-group")
	if err != nil || empty.Open != nil || len(empty.Confirmed) != 0 {
		t.Fatalf("empty group: %+v, %v", empty, err)
	}
}

func TestGetGroupSessionsRejectsMultipleOpenSessions(t *testing.T) {
	ctx := context.Background()
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	service, err := NewService(repository, time.Now, func() string { return "unused" })
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"first", "second"} {
		session, err := NewSession(id, "group", "Meeting", "creator")
		if err != nil {
			t.Fatal(err)
		}
		if err := repository.Create(ctx, session); err != nil {
			t.Fatal(err)
		}
	}

	result, err := service.GetGroupSessions(ctx, "group")
	requireErrorKind(t, err, Internal)
	if result.Open != nil || len(result.Confirmed) != 0 {
		t.Fatalf("inconsistent state returned a partial result: %+v", result)
	}
}

func TestSubmitAvailabilityRetryDoesNotUseClock(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	session, err := NewSession("session", "group", "Meeting", "creator")
	if err != nil {
		t.Fatal(err)
	}

	originalRange, _ := NewTimeRange(now.Add(2*time.Hour), now.Add(3*time.Hour))
	original, _ := NewAvailability([]TimeRange{originalRange})
	if err := session.SubmitAvailability("user", "UTC", original); err != nil {
		t.Fatal(err)
	}
	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	clockCalls := 0
	service, err := NewService(&retryOnceRepository{SessionRepository: repository}, func() time.Time {
		clockCalls++
		return now.Add(time.Duration(clockCalls-1) * 90 * time.Minute)
	}, func() string { return "unused" })
	if err != nil {
		t.Fatal(err)
	}

	r, _ := NewTimeRange(now.Add(-2*time.Hour), now.Add(-time.Hour))
	availability, _ := NewAvailability([]TimeRange{r})
	err = service.SubmitAvailability(ctx, "session", "group", "user", "Asia/Seoul", availability)
	if err != nil {
		t.Fatal(err)
	}

	stored, err := repository.Get(ctx, "session")
	if err != nil {
		t.Fatal(err)
	}
	participant, _ := stored.FindParticipantByID("user")
	got, _ := participant.Availability()
	if clockCalls != 0 || participant.TimeZone() != "Asia/Seoul" || len(got.Ranges()) != 1 || got.Ranges()[0] != r {
		t.Fatal("retry depended on the clock or lost the complete replacement submission")
	}
}
