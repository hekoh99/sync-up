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
	copy.submissions = make(map[string]AvailabilitySubmission, len(session.submissions))

	for id, submission := range session.submissions {
		copy.submissions[id] = submission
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

	if err := r.checkOpenSession(session); err != nil {
		return err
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

func (r *serviceTestRepository) FindOpenByGroup(ctx context.Context, groupID string) (*Session, error) {
	sessions, err := r.FindByGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}
	for _, session := range sessions {
		if session.Status() == SessionOpen {
			return session, nil
		}
	}
	return nil, nil
}

func (r *serviceTestRepository) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if r.failure != nil {
		return r.failure
	}
	if _, ok := r.sessions[id]; !ok {
		return newError(NotFound, "repository.Delete", "session not found")
	}

	delete(r.sessions, id)
	return nil
}

// The caller holds r.mu while checking and persisting the candidate.
func (r *serviceTestRepository) checkOpenSession(candidate *Session) error {
	if candidate.Status() != SessionOpen {
		return nil
	}
	for _, session := range r.sessions {
		if session.ID() != candidate.ID() && session.GroupID() == candidate.GroupID() && session.Status() == SessionOpen {
			return newError(Conflict, "repository", "group already has an open session")
		}
	}
	return nil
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

	if updated.ID() != id || updated.GroupID() != current.GroupID() {
		return newError(InvalidInput, "repository.Update", "session ID and group ID cannot change")
	}
	if err := r.checkOpenSession(updated); err != nil {
		return err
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

	if details.SessionID != "id" || details.Title != "Meeting" || details.CreatorID != "creator" || details.Status != string(SessionOpen) || len(details.Submissions) != 1 || details.ConfirmedTime != nil {
		t.Fatalf("unexpected session details: %+v", details)
	}

	for i := range details.Submissions {
		submission := &details.Submissions[i]
		if submission.UserID == "creator" {
			if len(submission.Ranges) != 1 {
				t.Fatal("submitted availability missing")
			}

			submission.Ranges[0].Start = start.Add(time.Hour)
		}
	}

	details.Submissions[0].UserID = "changed"

	fresh, err := service.GetSession(ctx, "id", "group")
	if err != nil {
		t.Fatal(err)
	}

	for _, submission := range fresh.Submissions {
		if submission.UserID == "creator" && !submission.Ranges[0].Start.Equal(start) {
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

	for _, submission := range fresh.Submissions {
		if submission.UserID == "creator" && (submission.TimeZone != "Asia/Seoul" || !submission.Ranges[0].Start.Equal(start)) {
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
		if details.Submissions[i].UserID != id {
			t.Fatalf("submissions not ordered: %+v", details.Submissions)
		}
	}

	pastResult := details.Submissions[0]
	if len(pastResult.Ranges) != 1 ||
		!pastResult.Ranges[0].Start.Equal(past.Start()) || !pastResult.Ranges[0].End.Equal(past.End()) {
		t.Fatal("session details must retain entirely past availability")
	}

	for _, submission := range details.Submissions[1:3] {
		ranges := submission.Ranges
		if len(ranges) != 1 ||
			!ranges[0].Start.Equal(crossing.Start()) || !ranges[0].End.Equal(crossing.End()) {
			t.Fatalf("session details changed stored range: %+v", submission)
		}
	}

	stored, _ := repository.sessions["id"].FindSubmissionByUserID("b")
	storedAvailability := stored.Availability()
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
	if err != nil || initial != nil {
		t.Fatalf("unsubmitted result: %+v, %v", initial, err)
	}

	common, err := service.GetCommonAvailability(ctx, "id", "group", nil)
	if err != nil || common.SubmissionCount != 0 || common.HasCommonAvailability || len(common.Ranges) != 0 {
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

	storedSubmission, _ := repository.sessions["id"].FindSubmissionByUserID("a")
	stored := storedSubmission.Availability()
	if len(stored.Ranges()) != 3 || !stored.Ranges()[0].Start().Equal(past.Start()) {
		t.Fatal("submission clipped past availability")
	}

	beforeQuery := clockCalls
	myAvailability, err := service.GetMyAvailability(ctx, "id", "group", "a")
	if err != nil || myAvailability == nil || len(myAvailability.Ranges) != 3 || !myAvailability.Ranges[0].Start.Equal(past.Start()) {
		t.Fatalf("complete availability: %+v, %v", myAvailability, err)
	}

	if clockCalls != beforeQuery {
		t.Fatal("individual availability query must not depend on the current time")
	}

	common, err = service.GetCommonAvailability(ctx, "id", "group", nil)
	if err != nil || common.SubmissionCount != 1 || !common.HasCommonAvailability || len(common.Ranges) != 1 || !common.Ranges[0].Start.Equal(oneHour.Start()) {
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

	requireErrorKind(t, service.SubmitAvailability(ctx, "id", "group", "b", "UTC", Availability{}), InvalidInput)
	pastOnly, _ := NewAvailability([]TimeRange{past})
	if err := service.SubmitAvailability(ctx, "id", "group", "b", "UTC", pastOnly); err != nil {
		t.Fatal(err)
	}

	common, err = service.GetCommonAvailability(ctx, "id", "group", &zero)
	if err != nil || common.SubmissionCount != 2 || common.HasCommonAvailability || len(common.Ranges) != 0 {
		t.Fatalf("past-only submission: %+v, %v", common, err)
	}

	requireErrorKind(t, service.SubmitAvailability(ctx, "id", "other-group", "outsider", "UTC", availability), Forbidden)
	requireErrorKind(t, service.SubmitAvailability(ctx, "missing", "group", "a", "UTC", availability), NotFound)

	failure := errors.New("storage unavailable")
	repository.failure = failure
	err = service.SubmitAvailability(ctx, "id", "group", "a", "UTC", pastOnly)
	requireErrorKind(t, err, Internal)

	if !errors.Is(err, failure) {
		t.Fatal("storage cause lost")
	}

	repository.failure = nil
	storedSubmission, _ = repository.sessions["id"].FindSubmissionByUserID("a")
	stored = storedSubmission.Availability()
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

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r, _ := NewTimeRange(start, start.Add(time.Hour))
	availability, _ := NewAvailability([]TimeRange{r})

	results := make(chan error, 2)

	for _, id := range []string{
		"a",
		"b",
	} {
		go func() {
			results <- service.SubmitAvailability(ctx, "id", "group", id, "UTC", availability)
		}()
	}

	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}

	for _, submission := range repository.sessions["id"].Submissions() {
		if submission.Availability().IsEmpty() {
			t.Fatalf("submission lost for %s", submission.UserID())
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
	if err != nil || details.GroupID != "group" || len(details.Submissions) != 0 {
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

	// Confirmation has no submission requirement or query-duration minimum.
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

	if _, ok := repository.sessions["session"].FindSubmissionByUserID("creator"); ok {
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
		// Deliberately bypass the repository invariant to exercise defensive query handling.
		repository.sessions[id] = session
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
	submission, _ := stored.FindSubmissionByUserID("user")
	got := submission.Availability()
	if clockCalls != 0 || submission.TimeZone() != "Asia/Seoul" || len(got.Ranges()) != 1 || got.Ranges()[0] != r {
		t.Fatal("retry depended on the clock or lost the complete replacement submission")
	}
}

func TestServiceRepositoryGroupOperations(t *testing.T) {
	ctx := context.Background()
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	open, err := repository.FindOpenByGroup(ctx, "group")
	if err != nil || open != nil {
		t.Fatalf("absent open session: %v, %v", open, err)
	}
	session, err := NewSession("old", "group", "Meeting", "creator")
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}
	next, err := NewSession("new", "group", "Next", "creator")
	if err != nil {
		t.Fatal(err)
	}
	requireErrorKind(t, repository.Create(ctx, next), Conflict)
	open, err = repository.FindOpenByGroup(ctx, "group")
	if err != nil || open == nil || open.ID() != "old" {
		t.Fatalf("current open session: %v, %v", open, err)
	}
	if err := open.SetTitle("Detached"); err != nil {
		t.Fatal(err)
	}
	if repository.sessions["old"].Title() != "Meeting" {
		t.Fatal("open session query exposed mutable state")
	}
	if err := repository.Delete(ctx, "old"); err != nil {
		t.Fatal(err)
	}
	requireErrorKind(t, repository.Delete(ctx, "old"), NotFound)
	if err := repository.Create(ctx, next); err != nil {
		t.Fatal(err)
	}
	called := false
	err = repository.Update(ctx, "old", func(session *Session) error {
		called = true
		return session.SetTitle("Stale")
	})
	requireErrorKind(t, err, NotFound)
	if called || repository.sessions["new"].Title() != "Next" {
		t.Fatal("stale update affected the replacement session")
	}
}
