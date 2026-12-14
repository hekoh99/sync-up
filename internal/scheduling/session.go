package scheduling

import (
	"sort"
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
	id           string
	groupID      string
	creatorID    string
	title        string
	status       SessionStatus
	participants map[string]Participant
	confirmed    TimeRange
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
		id:           id,
		groupID:      groupID,
		creatorID:    creatorID,
		title:        title,
		status:       SessionOpen,
		participants: make(map[string]Participant),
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

func (s *Session) FindParticipantByID(userID string) (Participant, bool) {
	participant, ok := s.participants[userID]

	return participant, ok
}

// Participants returns the existing availability records, not a Group membership roster.
// Participant remains the availability data holder until the submission model is refactored.
func (s *Session) Participants() []Participant {
	participants := make([]Participant, 0, len(s.participants))

	for _, participant := range s.participants {
		participants = append(participants, participant)
	}

	return participants
}

func (s *Session) ParticipantCount() int {
	return len(s.participants)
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

	participant, ok := s.participants[userID]
	if !ok {
		return newError(NotFound, "Session.SetTimeZone", "availability record does not exist")
	}

	if err := participant.SetTimeZone(zone); err != nil {
		return err
	}

	s.participants[userID] = participant

	return nil
}

func (s *Session) SubmitAvailability(userID, timeZone string, availability Availability) error {
	if err := s.requireOpen(); err != nil {
		return err
	}

	participant, err := NewParticipant(userID, timeZone)
	if err != nil {
		return err
	}

	if err := participant.SubmitAvailability(availability); err != nil {
		return err
	}

	s.participants[userID] = participant

	return nil
}

// CommonAvailability intersects submitted availability records from the given instant.
func (s *Session) CommonAvailability(now time.Time) Availability {
	var common Availability
	hasSubmission := false

	for _, participant := range s.participants {
		availability, submitted := participant.AvailabilityFrom(now) // 과거 시간 범위 제외

		if !submitted {
			continue
		}

		if !hasSubmission {
			common = availability
			hasSubmission = true
			continue
		}

		common = common.Intersect(availability)

		if common.IsEmpty() {
			break
		}
	}

	return common
}

// UnsubmittedUserIDs describes retained availability records, not Group membership.
func (s *Session) UnsubmittedUserIDs() []string {
	var ids []string

	for id, participant := range s.participants {
		if !participant.submitted {
			ids = append(ids, id)
		}
	}

	sort.Strings(ids)

	return ids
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
	ID           string
	GroupID      string
	CreatorID    string
	Title        string
	Status       SessionStatus
	Participants []Participant
	Confirmed    *TimeRange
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

	participants := make(map[string]Participant, len(state.Participants))

	for _, participant := range state.Participants {
		if _, exists := participants[participant.UserID()]; exists {
			return nil, newError(
				InvalidInput,
				"ReconstituteSession",
				"duplicate participant ID",
			)
		}

		if err := participant.validate(); err != nil {
			return nil, err
		}

		participants[participant.UserID()] = participant
	}

	session := &Session{
		id:           state.ID,
		groupID:      state.GroupID,
		creatorID:    state.CreatorID,
		title:        state.Title,
		status:       state.Status,
		participants: participants,
	}

	if state.Confirmed != nil {
		session.confirmed = *state.Confirmed
	}

	return session, nil
}
