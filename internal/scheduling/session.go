package scheduling

import (
	"strings"
	"time"
)

type SessionStatus string

const (
	SessionOpen      SessionStatus = "open"
	SessionConfirmed SessionStatus = "confirmed"
)

// Session owns scheduling data and the meeting lifecycle within a chat group.
// Group membership and authorization are established outside the domain.
type Session struct {
	id          string
	groupID     string
	creatorID   string
	title       string
	status      SessionStatus
	submissions map[string]AvailabilitySubmission
	confirmed   TimeRange
}

func NewSession(id, groupID, title, creatorID string) (*Session, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(groupID) == "" ||
		strings.TrimSpace(title) == "" || strings.TrimSpace(creatorID) == "" {
		return nil, newError(
			InvalidInput,
			"NewSession",
			"session ID, group ID, title, and creator ID are required",
		)
	}

	return &Session{
		id:          id,
		groupID:     groupID,
		creatorID:   creatorID,
		title:       title,
		status:      SessionOpen,
		submissions: make(map[string]AvailabilitySubmission),
	}, nil
}

func (s *Session) ID() string {
	return s.id
}

func (s *Session) GroupID() string {
	return s.groupID
}

func (s *Session) CreatorID() string {
	return s.creatorID
}

func (s *Session) Title() string {
	return s.title
}

func (s *Session) Status() SessionStatus {
	return s.status
}

func (s *Session) ConfirmedTime() (TimeRange, bool) {
	return s.confirmed, s.status == SessionConfirmed
}

func (s *Session) FindSubmissionByUserID(userID string) (AvailabilitySubmission, bool) {
	submission, ok := s.submissions[userID]

	return submission, ok
}

// Submissions returns values without exposing the internal submission map.
func (s *Session) Submissions() []AvailabilitySubmission {
	submissions := make([]AvailabilitySubmission, 0, len(s.submissions))

	for _, submission := range s.submissions {
		submissions = append(submissions, submission)
	}

	return submissions
}

// SubmissionCount returns the number of existing availability submissions.
func (s *Session) SubmissionCount() int {
	return len(s.submissions)
}

func (s *Session) requireOpen() error {
	if s.status != SessionOpen {
		return newError(
			InvalidState,
			"Session.requireOpen",
			"session is not open",
		)
	}

	return nil
}

func (s *Session) SetTitle(title string) error {
	if err := s.requireOpen(); err != nil {
		return err
	}

	if strings.TrimSpace(title) == "" {
		return newError(
			InvalidInput,
			"Session.SetTitle",
			"title must not be empty",
		)
	}

	s.title = title

	return nil
}

func (s *Session) SetTimeZone(userID, zone string) error {
	if err := s.requireOpen(); err != nil {
		return err
	}

	submission, ok := s.submissions[userID]
	if !ok {
		return newError(NotFound, "Session.SetTimeZone", "availability record does not exist")
	}

	replacement, err := NewAvailabilitySubmission(userID, zone, submission.Availability())
	if err != nil {
		return err
	}

	s.submissions[userID] = replacement

	return nil
}

func (s *Session) SubmitAvailability(userID, timeZone string, availability Availability) error {
	if err := s.requireOpen(); err != nil {
		return err
	}

	submission, err := NewAvailabilitySubmission(userID, timeZone, availability)
	if err != nil {
		return err
	}

	s.submissions[userID] = submission

	return nil
}

// RemoveAvailability withdraws the entire submission. Absence is a no-op while Open.
func (s *Session) RemoveAvailability(userID string) error {
	if err := s.requireOpen(); err != nil {
		return err
	}

	delete(s.submissions, userID)

	return nil
}

// CommonAvailability intersects all submissions and excludes past portions.
func (s *Session) CommonAvailability(now time.Time) Availability {
	var common Availability
	first := true

	for _, submission := range s.submissions {
		if first {
			common = submission.Availability()
			first = false
		} else {
			common = common.Intersect(submission.Availability())
		}

		if common.IsEmpty() {
			break
		}
	}

	return common.From(now)
}

func (s *Session) Confirm(selected TimeRange, now time.Time) error {
	if err := s.requireOpen(); err != nil {
		return err
	}

	if !selected.IsValid() {
		return newError(
			InvalidInput,
			"Session.Confirm",
			"invalid confirmation range",
		)
	}

	common := s.CommonAvailability(now)

	if !common.Contains(selected) {
		return newError(
			InvalidInput,
			"Session.Confirm",
			"confirmation range must be contained in common availability",
		)
	}

	s.confirmed = selected
	s.status = SessionConfirmed

	return nil
}

// SessionState describes an existing session independently of storage.
type SessionState struct {
	ID          string
	GroupID     string
	CreatorID   string
	Title       string
	Status      SessionStatus
	Submissions []AvailabilitySubmission
	Confirmed   *TimeRange
}

// ReconstituteSession restores structural state without executing transitions.
func ReconstituteSession(state SessionState) (*Session, error) {
	if strings.TrimSpace(state.ID) == "" || strings.TrimSpace(state.GroupID) == "" ||
		strings.TrimSpace(state.Title) == "" || strings.TrimSpace(state.CreatorID) == "" {
		return nil, newError(
			InvalidInput,
			"ReconstituteSession",
			"session ID, group ID, title, and creator ID are required",
		)
	}

	switch state.Status {
	case SessionOpen:
		if state.Confirmed != nil {
			return nil, newError(
				InvalidInput,
				"ReconstituteSession",
				"only confirmed sessions may have a confirmed time",
			)
		}
	case SessionConfirmed:
		if state.Confirmed == nil || !state.Confirmed.IsValid() {
			return nil, newError(
				InvalidInput,
				"ReconstituteSession",
				"confirmed sessions require a valid confirmed time",
			)
		}
	default:
		return nil, newError(
			InvalidInput,
			"ReconstituteSession",
			"invalid session status",
		)
	}

	submissions := make(map[string]AvailabilitySubmission, len(state.Submissions))

	for _, submission := range state.Submissions {
		if _, exists := submissions[submission.UserID()]; exists {
			return nil, newError(
				InvalidInput,
				"ReconstituteSession",
				"duplicate submission user ID",
			)
		}

		if err := submission.validate("ReconstituteSession"); err != nil {
			return nil, err
		}

		submissions[submission.UserID()] = submission
	}

	session := &Session{
		id:          state.ID,
		groupID:     state.GroupID,
		creatorID:   state.CreatorID,
		title:       state.Title,
		status:      state.Status,
		submissions: submissions,
	}

	if state.Confirmed != nil {
		session.confirmed = *state.Confirmed
	}

	return session, nil
}
