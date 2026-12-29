package scheduling

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// Test repositories and fixtures.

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

func (r *serviceTestRepository) FindOpenSessionRecoveryTargets(ctx context.Context) ([]OpenSessionRecoveryTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if r.failure != nil {
		return nil, r.failure
	}

	targets := make([]OpenSessionRecoveryTarget, 0)

	for _, session := range r.sessions {
		if session.Status() != SessionOpen {
			continue
		}

		target := OpenSessionRecoveryTarget{
			GroupID:      session.GroupID(),
			SessionID:    session.ID(),
			SubmitterIDs: make([]string, 0),
		}

		for _, submission := range session.Submissions() {
			target.SubmitterIDs = append(target.SubmitterIDs, submission.UserID())
		}

		targets = append(targets, target)
	}

	return targets, nil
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

type groupUseCaseRepository struct {
	SessionRepository
	findOpen func(context.Context, string) (*Session, error)
	update   func(context.Context, string, func(*Session) error) error
	delete   func(context.Context, string) error
}

func (r *groupUseCaseRepository) FindOpenByGroup(ctx context.Context, groupID string) (*Session, error) {
	if r.findOpen != nil {
		return r.findOpen(ctx, groupID)
	}
	return r.SessionRepository.FindOpenByGroup(ctx, groupID)
}

func (r *groupUseCaseRepository) Update(ctx context.Context, id string, change func(*Session) error) error {
	if r.update != nil {
		return r.update(ctx, id, change)
	}
	return r.SessionRepository.Update(ctx, id, change)
}

func (r *groupUseCaseRepository) Delete(ctx context.Context, id string) error {
	if r.delete != nil {
		return r.delete(ctx, id)
	}
	return r.SessionRepository.Delete(ctx, id)
}

func groupUseCaseSession(t *testing.T, id, groupID string, confirmed bool, users ...string) *Session {
	t.Helper()
	session, err := NewSession(id, groupID, "Meeting", "creator")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	r, _ := NewTimeRange(start, start.Add(time.Hour))
	availability, _ := NewAvailability([]TimeRange{r})
	for _, userID := range users {
		if err := session.SubmitAvailability(userID, "UTC", availability); err != nil {
			t.Fatal(err)
		}
	}
	if confirmed {
		if err := session.Confirm(r, start); err != nil {
			t.Fatal(err)
		}
	}
	return session
}

func groupUseCaseService(t *testing.T, repository SessionRepository) *Service {
	t.Helper()
	service, err := NewService(repository, func() time.Time {
		t.Fatal("use case unexpectedly consulted the clock")
		return time.Time{}
	}, func() string {
		t.Fatal("use case unexpectedly generated an ID")
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

// Service construction.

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

// Session queries and settings.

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

func TestGetOpenSession(t *testing.T) {
	ctx := context.Background()
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	service := groupUseCaseService(t, repository)
	open, err := service.GetOpenSession(ctx, "group")
	if err != nil || open != nil {
		t.Fatalf("absent open session: %+v, %v", open, err)
	}
	if err := repository.Create(ctx, groupUseCaseSession(t, "history", "group", true, "user")); err != nil {
		t.Fatal(err)
	}
	open, err = service.GetOpenSession(ctx, "group")
	if err != nil || open != nil {
		t.Fatalf("confirmed session appeared as open: %+v, %v", open, err)
	}
	if err := repository.Create(ctx, groupUseCaseSession(t, "open", "group", false, "z", "a")); err != nil {
		t.Fatal(err)
	}
	open, err = service.GetOpenSession(ctx, "group")
	if err != nil || open == nil || open.SessionID != "open" || open.GroupID != "group" ||
		open.Status != string(SessionOpen) || open.ConfirmedTime != nil || len(open.Submissions) != 2 {
		t.Fatalf("open session details: %+v, %v", open, err)
	}
	if open.Submissions[0].UserID != "a" || open.Submissions[1].UserID != "z" {
		t.Fatal("open session submissions are not ordered")
	}
	original := open.Submissions[0].Ranges[0]
	open.Submissions[0].UserID = "changed"
	open.Submissions[0].Ranges[0].Start = time.Time{}
	fresh, err := service.GetOpenSession(ctx, "group")
	if err != nil || fresh == nil || fresh.Submissions[0].UserID != "a" || fresh.Submissions[0].Ranges[0] != original {
		t.Fatal("open session DTO exposed mutable persisted data")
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

// Availability submissions and withdrawal.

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
	if _, err := service.SubmitAvailability(ctx, "id", "group", "a", "UTC", availability); err != nil {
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
	if err != nil || common.SubmissionCount != 1 || !common.HasCommonAvailability || len(common.Ranges) != 1 ||
		!common.Ranges[0].Start.Equal(oneHour.Start()) || len(common.TimeZones) != 1 || common.TimeZones[0] != "UTC" {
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

	_, err = service.SubmitAvailability(ctx, "id", "group", "b", "UTC", Availability{})

	requireErrorKind(t, err, InvalidInput)
	pastOnly, _ := NewAvailability([]TimeRange{past})
	if _, err := service.SubmitAvailability(ctx, "id", "group", "b", "Asia/Seoul", pastOnly); err != nil {
		t.Fatal(err)
	}

	common, err = service.GetCommonAvailability(ctx, "id", "group", &zero)
	if err != nil || common.SubmissionCount != 2 || common.HasCommonAvailability || len(common.Ranges) != 0 ||
		len(common.TimeZones) != 2 || common.TimeZones[0] != "Asia/Seoul" || common.TimeZones[1] != "UTC" {
		t.Fatalf("past-only submission: %+v, %v", common, err)
	}

	_, err = service.SubmitAvailability(ctx, "id", "other-group", "outsider", "UTC", availability)

	requireErrorKind(t, err, Forbidden)
	_, err = service.SubmitAvailability(ctx, "missing", "group", "a", "UTC", availability)
	requireErrorKind(t, err, NotFound)

	failure := errors.New("storage unavailable")
	repository.failure = failure
	_, err = service.SubmitAvailability(ctx, "id", "group", "a", "UTC", pastOnly)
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

func TestWithdrawAvailability(t *testing.T) {
	ctx := context.Background()
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	session := groupUseCaseSession(t, "session", "group", false, "user", "other")
	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}
	service := groupUseCaseService(t, repository)
	_, err := service.WithdrawAvailability(ctx, "session", "other-group", "user")
	requireErrorKind(t, err, Forbidden)
	if removed, err := service.WithdrawAvailability(ctx, "session", "group", "user"); err != nil || !removed {
		t.Fatalf("withdrawal = %v, %v", removed, err)
	}
	mine, err := service.GetMyAvailability(ctx, "session", "group", "user")
	if err != nil || mine != nil {
		t.Fatalf("withdrawal retained submission or time zone: %+v, %v", mine, err)
	}
	if removed, err := service.WithdrawAvailability(ctx, "session", "group", "user"); err != nil || removed {
		t.Fatalf("repeated withdrawal = %v, %v", removed, err)
	}
	if removed, err := service.WithdrawAvailability(ctx, "session", "group", "other"); err != nil || !removed {
		t.Fatalf("other withdrawal = %v, %v", removed, err)
	}
	details, err := service.GetSession(ctx, "session", "group")
	if err != nil || details.Status != string(SessionOpen) || len(details.Submissions) != 0 {
		t.Fatal("last withdrawal changed Session existence or member access")
	}
	availability := session.Submissions()[0].Availability()
	if _, err := service.SubmitAvailability(ctx, "session", "group", "user", "Asia/Seoul", availability); err != nil {
		t.Fatal(err)
	}
	mine, err = service.GetMyAvailability(ctx, "session", "group", "user")
	if err != nil || mine == nil || mine.TimeZone != "Asia/Seoul" {
		t.Fatal("submission after withdrawal did not create a complete new record")
	}
	if err := repository.Create(ctx, groupUseCaseSession(t, "confirmed", "group", true, "user")); err != nil {
		t.Fatal(err)
	}
	_, err = service.WithdrawAvailability(ctx, "confirmed", "group", "user")
	requireErrorKind(t, err, InvalidState)
	_, err = service.WithdrawAvailability(ctx, "confirmed", "group", "missing")
	requireErrorKind(t, err, InvalidState)
	_, err = service.WithdrawAvailability(ctx, "missing", "group", "user")
	requireErrorKind(t, err, NotFound)
}

// Group departure and Session deletion.

func TestHandleMemberDeparture(t *testing.T) {
	ctx := context.Background()
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	service := groupUseCaseService(t, repository)
	if _, err := service.HandleMemberDeparture(ctx, "group", "user"); err != nil {
		t.Fatal(err)
	}
	if err := repository.Create(ctx, groupUseCaseSession(t, "history", "group", true, "user")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.HandleMemberDeparture(ctx, "group", "user"); err != nil {
		t.Fatal(err)
	}
	for _, session := range []*Session{
		groupUseCaseSession(t, "open", "group", false, "user", "other"),
		groupUseCaseSession(t, "other-group", "other-group", false, "user"),
	} {
		if err := repository.Create(ctx, session); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.HandleMemberDeparture(ctx, "group", "missing"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := service.HandleMemberDeparture(ctx, "group", "user"); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := repository.Get(ctx, "open")
	if err != nil || stored.SubmissionCount() != 1 {
		t.Fatal("departure removed unrelated availability or retained the departing user's record")
	}
	if _, ok := stored.FindSubmissionByUserID("other"); !ok {
		t.Fatal("departure changed another user's submission")
	}
	for _, id := range []string{"history", "other-group"} {
		stored, err := repository.Get(ctx, id)
		if err != nil || stored.SubmissionCount() != 1 {
			t.Fatalf("departure affected %s: %v", id, err)
		}
	}
	if _, err := service.HandleMemberDeparture(ctx, "group", "other"); err != nil {
		t.Fatal(err)
	}
	stored, err = repository.Get(ctx, "open")
	if err != nil || stored.Status() != SessionOpen || stored.SubmissionCount() != 0 {
		t.Fatal("last departure removed or closed the Session")
	}
}

func TestDeleteSession(t *testing.T) {
	for _, status := range []SessionStatus{SessionOpen, SessionConfirmed} {
		t.Run(string(status), func(t *testing.T) {
			ctx := context.Background()
			repository := &serviceTestRepository{sessions: make(map[string]*Session)}
			if err := repository.Create(ctx, groupUseCaseSession(t, "session", "group", status == SessionConfirmed, "user")); err != nil {
				t.Fatal(err)
			}
			service := groupUseCaseService(t, repository)
			requireErrorKind(t, service.DeleteSession(ctx, "session", "other-group"), Forbidden)
			if err := service.DeleteSession(ctx, "session", "group"); err != nil {
				t.Fatal(err)
			}
			_, err := service.GetSession(ctx, "session", "group")
			requireErrorKind(t, err, NotFound)
			requireErrorKind(t, service.DeleteSession(ctx, "session", "group"), NotFound)
		})
	}
}

// Group boundaries and lifecycle.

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
	if _, err := service.SubmitAvailability(ctx, "session", "group", "submitter", "Asia/Seoul", availability); err != nil {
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
	_, err = service.SubmitAvailability(ctx, "session", "other-group", "submitter", "UTC", Availability{})
	requireErrorKind(t, err, Forbidden)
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
	_, err = service.SubmitAvailability(ctx, "session", "group", "submitter", "UTC", availability)
	requireErrorKind(t, err, InvalidState)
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

func TestOpenSessionUseCasesRejectWrongGroupLookup(t *testing.T) {
	ctx := context.Background()
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	wrong := groupUseCaseSession(t, "wrong", "other-group", false, "user")
	calls := 0
	service := groupUseCaseService(t, &groupUseCaseRepository{
		SessionRepository: repository,
		findOpen: func(context.Context, string) (*Session, error) {
			return wrong, nil
		},
		update: func(context.Context, string, func(*Session) error) error {
			calls++
			return nil
		},
	})
	_, err := service.GetOpenSession(ctx, "group")
	requireErrorKind(t, err, Forbidden)
	_, err = service.HandleMemberDeparture(ctx, "group", "user")
	requireErrorKind(t, err, Forbidden)
	if calls != 0 {
		t.Fatal("departure attempted to update another Group's Session")
	}
}

// Concurrency, retries, and delayed requests.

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
			_, err := service.SubmitAvailability(ctx, "id", "group", id, "UTC", availability)
			results <- err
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
	_, err = service.SubmitAvailability(ctx, "session", "group", "user", "Asia/Seoul", availability)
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

func TestMutationResultsFollowSuccessfulUpdate(t *testing.T) {
	ctx := context.Background()
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	session := groupUseCaseSession(t, "session", "group", false)
	if err := repository.Create(ctx, session); err != nil {
		t.Fatal(err)
	}

	availableRange, _ := NewTimeRange(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2030, 1, 1, 1, 0, 0, 0, time.UTC))
	availability, _ := NewAvailability([]TimeRange{availableRange})

	// Simulate a retry after another write changes the submission's existence.
	firstAttempt := true
	retryingRepository := &groupUseCaseRepository{
		SessionRepository: repository,
		update: func(ctx context.Context, id string, change func(*Session) error) error {
			if firstAttempt {
				firstAttempt = false
				snapshot, err := repository.Get(ctx, id)
				if err != nil {
					return err
				}

				if err := change(snapshot); err != nil {
					return err
				}

				if err := repository.Update(ctx, id, func(current *Session) error {
					return current.SubmitAvailability("user", "UTC", availability)
				}); err != nil {
					return err
				}
			}

			return repository.Update(ctx, id, change)
		},
	}
	service := groupUseCaseService(t, retryingRepository)

	replaced, err := service.SubmitAvailability(ctx, "session", "group", "user", "UTC", availability)
	if err != nil || !replaced {
		t.Fatalf("replacement result = %v, %v; want true, nil", replaced, err)
	}

	removed, err := service.HandleMemberDepartureFromSession(ctx, "session", "group", "user")
	if err != nil || !removed {
		t.Fatalf("departure result = %v, %v; want true, nil", removed, err)
	}

	removed, err = service.HandleMemberDepartureFromSession(ctx, "session", "group", "user")
	if err != nil || removed {
		t.Fatalf("repeated departure result = %v, %v; want false, nil", removed, err)
	}

	if err := repository.Update(ctx, "session", func(current *Session) error {
		return current.SubmitAvailability("user", "UTC", availability)
	}); err != nil {
		t.Fatal(err)
	}

	retryingRepository.update = func(ctx context.Context, id string, change func(*Session) error) error {
		snapshot, err := repository.Get(ctx, id)
		if err != nil {
			return err
		}

		if err := change(snapshot); err != nil {
			return err
		}

		if err := repository.Update(ctx, id, func(current *Session) error {
			return current.RemoveAvailability("user")
		}); err != nil {
			return err
		}

		return repository.Update(ctx, id, change)
	}

	removed, err = service.HandleMemberDepartureFromSession(ctx, "session", "group", "user")
	if err != nil || removed {
		t.Fatalf("retried departure result = %v, %v; want false, nil", removed, err)
	}

	if err := repository.Update(ctx, "session", func(current *Session) error {
		return current.SubmitAvailability("user", "UTC", availability)
	}); err != nil {
		t.Fatal(err)
	}

	removed, err = service.WithdrawAvailability(ctx, "session", "group", "user")
	if err != nil || removed {
		t.Fatalf("retried withdrawal result = %v, %v; want false, nil", removed, err)
	}

	repository.failure = errors.New("write failed")
	retryingRepository.update = nil
	replaced, err = service.SubmitAvailability(ctx, "session", "group", "user", "UTC", availability)
	if err == nil || replaced {
		t.Fatalf("failed write result = %v, %v; want false and error", replaced, err)
	}

	removed, err = service.WithdrawAvailability(ctx, "session", "group", "user")
	if err == nil || removed {
		t.Fatalf("failed withdrawal result = %v, %v; want false and error", removed, err)
	}
}

func TestDepartureRemainsBoundToInitialSession(t *testing.T) {
	for _, action := range []string{"confirm", "delete"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			repository := &serviceTestRepository{sessions: make(map[string]*Session)}
			old := groupUseCaseSession(t, "old", "group", false, "user")
			if err := repository.Create(ctx, old); err != nil {
				t.Fatal(err)
			}
			service := groupUseCaseService(t, &groupUseCaseRepository{
				SessionRepository: repository,
				update: func(ctx context.Context, id string, change func(*Session) error) error {
					if id != "old" {
						t.Fatalf("departure retargeted Session %s", id)
					}
					if action == "confirm" {
						r := old.Submissions()[0].Availability().Ranges()[0]
						if err := repository.Update(ctx, "old", func(session *Session) error {
							return session.Confirm(r, r.Start())
						}); err != nil {
							return err
						}
					} else if err := repository.Delete(ctx, "old"); err != nil {
						return err
					}
					if err := repository.Create(ctx, groupUseCaseSession(t, "new", "group", false, "user")); err != nil {
						return err
					}
					return repository.Update(ctx, id, change)
				},
			})
			if _, err := service.HandleMemberDeparture(ctx, "group", "user"); err != nil {
				t.Fatal(err)
			}
			fresh, err := repository.Get(ctx, "new")
			if err != nil || fresh.SubmissionCount() != 1 {
				t.Fatal("departure affected the replacement Session")
			}
			if action == "confirm" {
				stored, err := repository.Get(ctx, "old")
				if err != nil || stored.Status() != SessionConfirmed || stored.SubmissionCount() != 1 {
					t.Fatal("departure affected confirmed availability")
				}
			}
		})
	}
}

func TestDelayedWithdrawalAndDeletionDoNotTargetReplacement(t *testing.T) {
	ctx := context.Background()
	repository := &serviceTestRepository{sessions: make(map[string]*Session)}
	if err := repository.Create(ctx, groupUseCaseSession(t, "old", "group", false, "user")); err != nil {
		t.Fatal(err)
	}
	service := groupUseCaseService(t, &groupUseCaseRepository{
		SessionRepository: repository,
		delete: func(ctx context.Context, id string) error {
			if err := repository.Delete(ctx, id); err != nil {
				return err
			}
			if err := repository.Create(ctx, groupUseCaseSession(t, "new", "group", false, "user")); err != nil {
				return err
			}
			return repository.Delete(ctx, id)
		},
	})
	requireErrorKind(t, service.DeleteSession(ctx, "old", "group"), NotFound)
	_, err := service.WithdrawAvailability(ctx, "old", "group", "user")
	requireErrorKind(t, err, NotFound)
	fresh, err := repository.Get(ctx, "new")
	if err != nil || fresh.SubmissionCount() != 1 {
		t.Fatal("delayed request changed the replacement Session")
	}
}

// Persistence failures and repository contract.

func TestGroupUseCaseFailuresPreserveStateAndCauses(t *testing.T) {
	for _, operation := range []string{"get open", "withdraw", "departure lookup", "departure update", "delete lookup", "delete write"} {
		t.Run(operation, func(t *testing.T) {
			ctx := context.Background()
			repository := &serviceTestRepository{sessions: make(map[string]*Session)}
			if err := repository.Create(ctx, groupUseCaseSession(t, "session", "group", false, "user")); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("storage failed")
			adapter := &groupUseCaseRepository{SessionRepository: repository}
			if operation == "departure update" {
				adapter.update = func(ctx context.Context, id string, change func(*Session) error) error {
					repository.failure = failure
					return repository.Update(ctx, id, change)
				}
			} else if operation == "delete write" {
				adapter.delete = func(context.Context, string) error { return failure }
			} else {
				repository.failure = failure
			}
			service := groupUseCaseService(t, adapter)
			var err error
			switch operation {
			case "get open":
				_, err = service.GetOpenSession(ctx, "group")
			case "withdraw":
				_, err = service.WithdrawAvailability(ctx, "session", "group", "user")
			case "departure lookup", "departure update":
				_, err = service.HandleMemberDeparture(ctx, "group", "user")
			case "delete lookup", "delete write":
				err = service.DeleteSession(ctx, "session", "group")
			}
			requireErrorKind(t, err, Internal)
			if !errors.Is(err, failure) {
				t.Fatal("use case lost the repository failure cause")
			}
			repository.failure = nil
			stored, err := repository.Get(ctx, "session")
			if err != nil || stored.SubmissionCount() != 1 || stored.Status() != SessionOpen {
				t.Fatal("failed use case changed persisted state")
			}
		})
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
