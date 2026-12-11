package scheduling

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type membershipTestRepository struct {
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

func (r *membershipTestRepository) Create(ctx context.Context, session *Session) error {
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

func (r *membershipTestRepository) Get(ctx context.Context, id string) (*Session, error) {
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

func (r *membershipTestRepository) FindByParticipant(ctx context.Context, userID string) ([]*Session, error) {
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
		if _, ok := session.FindParticipantByID(userID); ok {
			sessions = append(sessions, copyTestSession(session))
		}
	}

	return sessions, nil
}

func (r *membershipTestRepository) Update(ctx context.Context, id string, change func(*Session) error) error {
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

func TestServiceMembership(t *testing.T) {
	ctx := context.Background()
	repository := &membershipTestRepository{
		sessions: make(map[string]*Session),
	}

	service, err := NewService(repository, time.Now, func() string {
		return "session"
	})
	if err != nil {
		t.Fatal(err)
	}

	created, err := service.CreateSession(ctx, "creator", "Meeting", "UTC")
	if err != nil || created.SessionID != "session" {
		t.Fatalf("create: %v, %v", created, err)
	}

	if _, ok := repository.sessions["session"].FindParticipantByID("creator"); !ok {
		t.Fatal("creator was not persisted")
	}

	_, err = service.CreateSession(ctx, "other", "Different", "UTC")
	requireErrorKind(t, err, Conflict)

	if repository.sessions["session"].Title() != "Meeting" {
		t.Fatal("duplicate creation overwrote session")
	}

	if err := service.JoinSession(ctx, "session", "member", "UTC"); err != nil {
		t.Fatal(err)
	}

	err = repository.Update(ctx, "session", func(session *Session) error {
		return session.SubmitAvailability("member", Availability{})
	})
	if err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, service.JoinSession(ctx, "session", "member", "UTC"), Conflict)
	requireErrorKind(t, service.JoinSession(ctx, "missing", "member", "UTC"), NotFound)
	requireErrorKind(t, service.LeaveSession(ctx, "session", "outsider"), Forbidden)

	failure := errors.New("storage unavailable")
	repository.failure = failure
	err = service.LeaveSession(ctx, "session", "member")
	requireErrorKind(t, err, Internal)

	if !errors.Is(err, failure) {
		t.Fatal("repository cause was lost")
	}

	if _, ok := repository.sessions["session"].FindParticipantByID("member"); !ok {
		t.Fatal("failed persistence changed stored membership")
	}

	repository.failure = nil

	if err := service.LeaveSession(ctx, "session", "member"); err != nil {
		t.Fatal(err)
	}

	if err := service.JoinSession(ctx, "session", "member", "UTC"); err != nil {
		t.Fatal(err)
	}

	member, _ := repository.sessions["session"].FindParticipantByID("member")
	if _, submitted := member.Availability(); submitted {
		t.Fatal("rejoined member retained submission")
	}
}

func TestServiceConcurrentJoins(t *testing.T) {
	repository := &membershipTestRepository{
		sessions: make(map[string]*Session),
	}

	service, err := NewService(repository, time.Now, func() string {
		return "session"
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := service.CreateSession(ctx, "creator", "Meeting", "UTC"); err != nil {
		t.Fatal(err)
	}

	const count = 20
	results := make(chan error, count)

	for i := 0; i < count; i++ {
		userID := fmt.Sprintf("user-%d", i)

		go func() {
			results <- service.JoinSession(ctx, "session", userID, "UTC")
		}()
	}

	for i := 0; i < count; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}

	if got := len(repository.sessions["session"].Participants()); got != count+1 {
		t.Fatalf("got %d participants, want %d", got, count+1)
	}
}

func TestNewServiceRequiresDependencies(t *testing.T) {
	repository := &membershipTestRepository{}
	generator := func() string {
		return "id"
	}

	_, err := NewService(nil, time.Now, generator)
	requireErrorKind(t, err, InvalidInput)

	var nilRepository *membershipTestRepository
	_, err = NewService(nilRepository, time.Now, generator)
	requireErrorKind(t, err, InvalidInput)

	_, err = NewService(repository, nil, generator)
	requireErrorKind(t, err, InvalidInput)

	_, err = NewService(repository, time.Now, nil)
	requireErrorKind(t, err, InvalidInput)
}

func TestServiceSessionInformationAndSettings(t *testing.T) {
	ctx := context.Background()
	repository := &membershipTestRepository{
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

	if _, err := service.CreateSession(ctx, "creator", "Meeting", "UTC"); err != nil {
		t.Fatal(err)
	}

	if err := service.JoinSession(ctx, "id", "member", "UTC"); err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r, _ := NewTimeRange(start, start.Add(time.Hour))
	availability, _ := NewAvailability([]TimeRange{
		r,
	})

	if err := repository.Update(ctx, "id", func(session *Session) error {
		return session.SubmitAvailability("creator", availability)
	}); err != nil {
		t.Fatal(err)
	}

	details, err := service.GetSession(ctx, "id", "member")
	if err != nil {
		t.Fatal(err)
	}

	if details.SessionID != "id" || details.Title != "Meeting" || details.CreatorID != "creator" || details.Status != string(SessionOpen) || len(details.Participants) != 2 || details.ConfirmedTime != nil {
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

	fresh, err := service.GetSession(ctx, "id", "creator")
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

	_, err = service.GetSession(ctx, "missing", "creator")
	requireErrorKind(t, err, NotFound)

	if err := service.UpdateTitle(ctx, "id", "member", "New title"); err != nil {
		t.Fatal(err)
	}

	if err := service.UpdateTimeZone(ctx, "id", "creator", "Asia/Seoul"); err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, service.UpdateTitle(ctx, "id", "outsider", "bad"), Forbidden)
	requireErrorKind(t, service.UpdateTimeZone(ctx, "id", "creator", "Invalid/Zone"), InvalidInput)

	fresh, err = service.GetSession(ctx, "id", "member")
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
	err = service.UpdateTitle(ctx, "id", "creator", "unsaved")
	requireErrorKind(t, err, Internal)

	if !errors.Is(err, failure) {
		t.Fatal("storage cause was not preserved")
	}

	repository.failure = nil

	if repository.sessions["id"].Title() != "New title" {
		t.Fatal("failed update modified persisted state")
	}

	if err := service.LeaveSession(ctx, "id", "creator"); err != nil {
		t.Fatal(err)
	}

	_, err = service.GetSession(ctx, "id", "creator")
	requireErrorKind(t, err, Forbidden)
}

func TestGetSessionClipsAndOrdersParticipants(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	clockCalls := 0

	repository := &membershipTestRepository{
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

	if _, err := service.CreateSession(ctx, "z", "Meeting", "UTC"); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{
		"b",
		"a",
		"c",
	} {
		if err := service.JoinSession(ctx, "id", id, "UTC"); err != nil {
			t.Fatal(err)
		}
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
		if err := session.SubmitAvailability("a", pastAvailability); err != nil {
			return err
		}

		if err := session.SubmitAvailability("b", crossingAvailability); err != nil {
			return err
		}

		return session.SubmitAvailability("c", crossingAvailability)
	}); err != nil {
		t.Fatal(err)
	}

	details, err := service.GetSession(ctx, "id", "z")
	if err != nil {
		t.Fatal(err)
	}

	if clockCalls != 1 {
		t.Fatalf("clock called %d times", clockCalls)
	}

	for i, id := range []string{
		"a",
		"b",
		"c",
		"z",
	} {
		if details.Participants[i].UserID != id {
			t.Fatalf("participants not ordered: %+v", details.Participants)
		}
	}

	empty := details.Participants[0].Availability
	if !empty.Submitted || empty.Ranges == nil || len(empty.Ranges) != 0 {
		t.Fatal("expired submission must have a non-nil empty range collection")
	}

	for _, participant := range details.Participants[1:3] {
		ranges := participant.Availability.Ranges
		if !participant.Availability.Submitted || len(ranges) != 1 || !ranges[0].Start.Equal(now) || !ranges[0].End.Equal(now.Add(time.Hour)) {
			t.Fatalf("incorrect clipped range: %+v", participant)
		}
	}

	unsubmitted := details.Participants[3].Availability
	if unsubmitted.Submitted || unsubmitted.Ranges == nil || len(unsubmitted.Ranges) != 0 {
		t.Fatal("unsubmitted availability was not preserved")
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

	repository := &membershipTestRepository{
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

	if _, err := service.CreateSession(ctx, "a", "Meeting", "UTC"); err != nil {
		t.Fatal(err)
	}

	if err := service.JoinSession(ctx, "id", "b", "UTC"); err != nil {
		t.Fatal(err)
	}

	initial, err := service.GetMyAvailability(ctx, "id", "a")
	if err != nil || initial.Submitted || initial.Ranges == nil || len(initial.Ranges) != 0 {
		t.Fatalf("unsubmitted result: %+v, %v", initial, err)
	}

	common, err := service.GetCommonAvailability(ctx, "id", "a", nil)
	if err != nil || common.SubmittedParticipantCount != 0 || common.HasCommonAvailability || len(common.Ranges) != 0 || len(common.UnsubmittedUserIDs) != 2 {
		t.Fatalf("no submissions: %+v, %v", common, err)
	}

	_, err = service.GetMyAvailability(ctx, "id", "outsider")
	requireErrorKind(t, err, Forbidden)

	_, err = service.GetCommonAvailability(ctx, "id", "outsider", nil)
	requireErrorKind(t, err, Forbidden)

	_, err = service.GetMyAvailability(ctx, "missing", "a")
	requireErrorKind(t, err, NotFound)

	negative := -time.Second
	_, err = service.GetCommonAvailability(ctx, "id", "a", &negative)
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
	if err := service.SubmitAvailability(ctx, "id", "a", availability); err != nil {
		t.Fatal(err)
	}

	if clockCalls != beforeSubmission {
		t.Fatal("submission called the clock")
	}

	storedParticipant, _ := repository.sessions["id"].FindParticipantByID("a")
	stored, _ := storedParticipant.Availability()
	if len(stored.Ranges()) != 3 || !stored.Ranges()[0].Start().Equal(past.Start()) {
		t.Fatal("submission clipped past availability")
	}

	myAvailability, err := service.GetMyAvailability(ctx, "id", "a")
	if err != nil || !myAvailability.Submitted || len(myAvailability.Ranges) != 2 || !myAvailability.Ranges[0].Start.Equal(now) {
		t.Fatalf("clipped availability: %+v, %v", myAvailability, err)
	}

	common, err = service.GetCommonAvailability(ctx, "id", "b", nil)
	if err != nil || common.SubmittedParticipantCount != 1 || !common.HasCommonAvailability || len(common.Ranges) != 1 || !common.Ranges[0].Start.Equal(oneHour.Start()) || len(common.UnsubmittedUserIDs) != 1 {
		t.Fatalf("default minimum: %+v, %v", common, err)
	}

	zero := time.Duration(0)
	common, err = service.GetCommonAvailability(ctx, "id", "a", &zero)
	if err != nil || len(common.Ranges) != 2 {
		t.Fatalf("zero minimum: %+v, %v", common, err)
	}

	large := 3 * time.Hour
	common, err = service.GetCommonAvailability(ctx, "id", "a", &large)
	if err != nil || !common.HasCommonAvailability || len(common.Ranges) != 0 {
		t.Fatalf("filtered overlap: %+v, %v", common, err)
	}

	if err := service.SubmitAvailability(ctx, "id", "b", Availability{}); err != nil {
		t.Fatal(err)
	}

	common, err = service.GetCommonAvailability(ctx, "id", "a", &zero)
	if err != nil || common.SubmittedParticipantCount != 2 || common.HasCommonAvailability || len(common.Ranges) != 0 {
		t.Fatalf("empty submission: %+v, %v", common, err)
	}

	requireErrorKind(t, service.SubmitAvailability(ctx, "id", "outsider", availability), Forbidden)
	requireErrorKind(t, service.SubmitAvailability(ctx, "missing", "a", availability), NotFound)

	failure := errors.New("storage unavailable")
	repository.failure = failure
	err = service.SubmitAvailability(ctx, "id", "a", Availability{})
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
	repository := &membershipTestRepository{
		sessions: make(map[string]*Session),
	}

	service, err := NewService(repository, time.Now, func() string {
		return "id"
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.CreateSession(ctx, "a", "Meeting", "UTC"); err != nil {
		t.Fatal(err)
	}

	if err := service.JoinSession(ctx, "id", "b", "UTC"); err != nil {
		t.Fatal(err)
	}

	results := make(chan error, 2)

	for _, id := range []string{
		"a",
		"b",
	} {
		go func() {
			results <- service.SubmitAvailability(ctx, "id", id, Availability{})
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

func TestServiceSessionLifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	repository := &membershipTestRepository{
		sessions: make(map[string]*Session),
	}

	service, err := NewService(repository, func() time.Time {
		return now
	}, func() string {
		return "id"
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.CreateSession(ctx, "a", "Meeting", "UTC"); err != nil {
		t.Fatal(err)
	}

	if err := service.JoinSession(ctx, "id", "b", "UTC"); err != nil {
		t.Fatal(err)
	}

	selected, _ := NewTimeRange(now.Add(time.Hour), now.Add(90*time.Minute))
	availability, _ := NewAvailability([]TimeRange{
		selected,
	})

	if err := service.SubmitAvailability(ctx, "id", "a", availability); err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, service.ConfirmSession(ctx, "id", "outsider", selected), Forbidden)
	requireErrorKind(t, service.ConfirmSession(ctx, "missing", "a", selected), NotFound)

	failure := errors.New("storage failure")
	repository.failure = failure
	err = service.ConfirmSession(ctx, "id", "a", selected)
	requireErrorKind(t, err, Internal)

	if !errors.Is(err, failure) || repository.sessions["id"].Status() != SessionOpen {
		t.Fatal("failed confirmation lost cause or modified stored session")
	}

	repository.failure = nil

	if err := service.ConfirmSession(ctx, "id", "b", selected); err != nil {
		t.Fatal(err)
	}

	confirmed, ok := repository.sessions["id"].ConfirmedTime()
	if !ok || !confirmed.Start().Equal(selected.Start()) || !confirmed.End().Equal(selected.End()) {
		t.Fatal("confirmation was not persisted")
	}

	requireErrorKind(t, service.ConfirmSession(ctx, "id", "a", selected), InvalidState)
	requireErrorKind(t, service.RevokeConfirmation(ctx, "id", "outsider"), Forbidden)

	if err := service.RevokeConfirmation(ctx, "id", "b"); err != nil {
		t.Fatal(err)
	}

	participant, _ := repository.sessions["id"].FindParticipantByID("a")
	stored, submitted := participant.Availability()
	if !submitted || !stored.Contains(selected) || repository.sessions["id"].Status() != SessionOpen {
		t.Fatal("revocation did not preserve availability")
	}

	if err := service.SubmitAvailability(ctx, "id", "a", Availability{}); err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, service.ConfirmSession(ctx, "id", "a", selected), InvalidInput)

	if err := service.CancelSession(ctx, "id", "b"); err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, service.CancelSession(ctx, "id", "a"), InvalidState)
	requireErrorKind(t, service.RevokeConfirmation(ctx, "id", "a"), InvalidState)
}

func TestConfirmSessionRechecksTimeOnRetry(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	clockCalls := 0

	repository := &membershipTestRepository{
		sessions: make(map[string]*Session),
	}

	session, err := NewSession("id", "Meeting", "a", "UTC")
	if err != nil {
		t.Fatal(err)
	}

	selected, _ := NewTimeRange(now.Add(time.Hour), now.Add(2*time.Hour))
	availability, _ := NewAvailability([]TimeRange{
		selected,
	})

	if err := session.SubmitAvailability("a", availability); err != nil {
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

	err = service.ConfirmSession(ctx, "id", "a", selected)
	requireErrorKind(t, err, InvalidInput)

	if clockCalls != 2 || repository.sessions["id"].Status() != SessionOpen {
		t.Fatal("retry did not recheck time or changed stored state")
	}
}

func TestGetActiveSessions(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	clockCalls := 0

	repository := &membershipTestRepository{
		sessions: make(map[string]*Session),
	}

	service, err := NewService(repository, func() time.Time {
		clockCalls++

		return now
	}, func() string {
		return "unused"
	})
	if err != nil {
		t.Fatal(err)
	}

	newSession := func(id string) *Session {
		session, err := NewSession(id, id, "user", "Asia/Seoul")
		if err != nil {
			t.Fatal(err)
		}

		return session
	}

	open := newSession("open")
	if err := open.Join("other", "UTC"); err != nil {
		t.Fatal(err)
	}

	if err := open.SubmitAvailability("other", Availability{}); err != nil {
		t.Fatal(err)
	}

	if err := repository.Create(ctx, open); err != nil {
		t.Fatal(err)
	}

	for _, item := range []struct {
		id    string
		start time.Duration
		end   time.Duration
	}{
		{
			id:    "future",
			start: 2 * time.Hour,
			end:   3 * time.Hour,
		},
		{
			id:    "ongoing",
			start: -time.Hour,
			end:   time.Hour,
		},
		{
			id:    "ends-now",
			start: -time.Hour,
			end:   0,
		},
		{
			id:    "ended",
			start: -2 * time.Hour,
			end:   -time.Hour,
		},
	} {
		session := newSession(item.id)
		meeting, err := NewTimeRange(now.Add(item.start), now.Add(item.end))
		if err != nil {
			t.Fatal(err)
		}

		availability, err := NewAvailability([]TimeRange{
			meeting,
		})
		if err != nil {
			t.Fatal(err)
		}

		if err := session.SubmitAvailability("user", availability); err != nil {
			t.Fatal(err)
		}

		if err := session.Confirm("user", meeting, meeting.Start()); err != nil {
			t.Fatal(err)
		}

		if err := repository.Create(ctx, session); err != nil {
			t.Fatal(err)
		}
	}

	cancelled := newSession("cancelled")
	if err := cancelled.Cancel("user"); err != nil {
		t.Fatal(err)
	}

	if err := repository.Create(ctx, cancelled); err != nil {
		t.Fatal(err)
	}

	left := newSession("left")
	if err := left.Leave("user"); err != nil {
		t.Fatal(err)
	}

	if err := repository.Create(ctx, left); err != nil {
		t.Fatal(err)
	}

	result, err := service.GetActiveSessions(ctx, "user")
	if err != nil {
		t.Fatal(err)
	}

	if clockCalls != 1 || len(result.Open) != 1 || result.Open[0].SessionID != "open" || result.Open[0].ParticipantCount != 2 || result.Open[0].SubmittedParticipantCount != 1 || result.Open[0].RequesterHasSubmitted {
		t.Fatalf("unexpected open sessions: %+v; clock calls: %d", result.Open, clockCalls)
	}

	if len(result.Confirmed) != 2 || result.Confirmed[0].SessionID != "ongoing" || result.Confirmed[1].SessionID != "future" || result.Confirmed[0].RequesterTimeZone != "Asia/Seoul" {
		t.Fatalf("unexpected confirmed sessions: %+v", result.Confirmed)
	}

	if repository.sessions["ended"].Status() != SessionConfirmed || repository.sessions["ends-now"].Status() != SessionConfirmed {
		t.Fatal("query changed meeting status")
	}

	if err := service.RevokeConfirmation(ctx, "future", "user"); err != nil {
		t.Fatal(err)
	}

	if err := service.CancelSession(ctx, "ongoing", "user"); err != nil {
		t.Fatal(err)
	}

	result, err = service.GetActiveSessions(ctx, "user")
	if err != nil || len(result.Open) != 2 || len(result.Confirmed) != 0 {
		t.Fatalf("lifecycle changes not reflected: %+v, %v", result, err)
	}

	empty, err := service.GetActiveSessions(ctx, "outsider")
	if err != nil || empty.Open == nil || empty.Confirmed == nil || len(empty.Open) != 0 || len(empty.Confirmed) != 0 {
		t.Fatalf("unexpected empty result: %+v, %v", empty, err)
	}

	failure := errors.New("storage unavailable")
	repository.failure = failure
	_, err = service.GetActiveSessions(ctx, "user")
	requireErrorKind(t, err, Internal)

	if !errors.Is(err, failure) {
		t.Fatal("repository cause was lost")
	}
}

func TestGetActiveSessionsOrdering(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	repository := &membershipTestRepository{
		sessions: make(map[string]*Session),
	}

	service, err := NewService(repository, func() time.Time {
		return now
	}, func() string {
		return "unused"
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, item := range []struct {
		id        string
		title     string
		submitted bool
	}{
		{
			id:        "submitted-a",
			title:     "A",
			submitted: true,
		},
		{
			id:    "unsubmitted-z",
			title: "Z",
		},
		{
			id:    "unsubmitted-b",
			title: "A",
		},
		{
			id:    "unsubmitted-a",
			title: "A",
		},
	} {
		session, err := NewSession(item.id, item.title, "user", "UTC")
		if err != nil {
			t.Fatal(err)
		}

		if item.submitted {
			if err := session.SubmitAvailability("user", Availability{}); err != nil {
				t.Fatal(err)
			}
		}

		if err := repository.Create(ctx, session); err != nil {
			t.Fatal(err)
		}
	}

	meeting, err := NewTimeRange(now.Add(time.Hour), now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := NewAvailability([]TimeRange{
		meeting,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{
		"confirmed-b",
		"confirmed-a",
	} {
		session, err := NewSession(id, id, "user", "UTC")
		if err != nil {
			t.Fatal(err)
		}

		if err := session.SubmitAvailability("user", availability); err != nil {
			t.Fatal(err)
		}

		if err := session.Confirm("user", meeting, now); err != nil {
			t.Fatal(err)
		}

		if err := repository.Create(ctx, session); err != nil {
			t.Fatal(err)
		}
	}

	result, err := service.GetActiveSessions(ctx, "user")
	if err != nil {
		t.Fatal(err)
	}

	wantOpen := []string{
		"unsubmitted-a",
		"unsubmitted-b",
		"unsubmitted-z",
		"submitted-a",
	}

	if len(result.Open) != len(wantOpen) {
		t.Fatalf("unexpected open sessions: %+v", result.Open)
	}

	for i, id := range wantOpen {
		if result.Open[i].SessionID != id {
			t.Fatalf("unexpected open ordering: %+v", result.Open)
		}
	}

	if len(result.Confirmed) != 2 || result.Confirmed[0].SessionID != "confirmed-a" || result.Confirmed[1].SessionID != "confirmed-b" {
		t.Fatalf("unexpected confirmed ordering: %+v", result.Confirmed)
	}
}

func TestReconstitutionPreservesStateWithoutTransitions(t *testing.T) {
	start := time.Date(1900, 1, 1, 0, 0, 0, 123, time.UTC)
	r, _ := NewTimeRange(start, start.Add(time.Hour))
	availability, _ := NewAvailability([]TimeRange{
		r,
	})

	participant, err := ReconstituteParticipant(ParticipantState{
		UserID:       "member",
		TimeZone:     "Asia/Seoul",
		Availability: availability,
		Submitted:    true,
	})
	if err != nil {
		t.Fatal(err)
	}

	participants := []Participant{
		participant,
	}

	session, err := ReconstituteSession(SessionState{
		ID:           "id",
		CreatorID:    "former-creator",
		Title:        "Meeting",
		Status:       SessionConfirmed,
		Participants: participants,
		Confirmed:    &r,
	})
	if err != nil {
		t.Fatal(err)
	}

	participants[0] = Participant{}
	r = TimeRange{}

	stored, ok := session.FindParticipantByID("member")
	if !ok || session.CreatorID() != "former-creator" {
		t.Fatal("participant or creator lost")
	}

	storedAvailability, submitted := stored.Availability()
	if !submitted || !storedAvailability.Ranges()[0].Start().Equal(start) {
		t.Fatal("historical availability lost")
	}

	confirmed, ok := session.ConfirmedTime()
	if !ok || !confirmed.Start().Equal(start) {
		t.Fatal("confirmed time was not copied")
	}

	for _, status := range []SessionStatus{
		SessionOpen,
		SessionCancelled,
	} {
		empty, err := ReconstituteSession(SessionState{
			ID:        "empty",
			CreatorID: "former",
			Status:    status,
		})
		if err != nil || empty.ParticipantCount() != 0 || empty.Status() != status {
			t.Fatalf("empty session: %v, %v", empty, err)
		}
	}

	emptySubmission, err := ReconstituteParticipant(ParticipantState{
		UserID:    "empty",
		TimeZone:  "UTC",
		Submitted: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, submitted = emptySubmission.Availability()
	if !submitted {
		t.Fatal("submitted empty availability lost")
	}

	_, err = ReconstituteParticipant(ParticipantState{
		UserID:       "invalid",
		TimeZone:     "UTC",
		Availability: availability,
	})
	requireErrorKind(t, err, InvalidInput)

	_, err = ReconstituteSession(SessionState{
		ID:        "invalid",
		CreatorID: "creator",
		Status:    SessionConfirmed,
	})
	requireErrorKind(t, err, InvalidInput)

	_, err = ReconstituteSession(SessionState{
		ID:        "duplicate",
		CreatorID: "creator",
		Status:    SessionOpen,
		Participants: []Participant{
			participant,
			participant,
		},
	})
	requireErrorKind(t, err, InvalidInput)
}
