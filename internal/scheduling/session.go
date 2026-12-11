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
	SessionCancelled SessionStatus = "cancelled"
)

// Session owns membership, submission permissions, and the meeting lifecycle.
type Session struct {
	id           string
	creatorID    string
	title        string
	status       SessionStatus
	participants map[string]Participant
	confirmed    TimeRange
}

func NewSession(id, title, creatorID, timeZone string) (*Session, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(title) == "" {
		return nil, newError(
			InvalidInput,
			"NewSession",
			"session ID and title must not be empty",
		)
	}

	creator, err := NewParticipant(creatorID, timeZone)
	if err != nil {
		return nil, err
	}

	return &Session{
		id:        id,
		creatorID: creatorID,
		title:     title,
		status:    SessionOpen,
		participants: map[string]Participant{
			creatorID: creator,
		},
	}, nil
}

func (s *Session) ID() string {
	return s.id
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

// 현 참여자를 반환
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

func (s *Session) requireParticipant(userID string) error {
	if _, ok := s.participants[userID]; !ok {
		return newError(
			Forbidden,
			"Session.requireParticipant",
			"user is not a participant",
		)
	}

	return nil
}

func (s *Session) requireOpenParticipant(userID string) error {
	if s.status != SessionOpen {
		return newError(
			InvalidState,
			"Session.requireOpenParticipant",
			"session is not open",
		)
	}

	return s.requireParticipant(userID)
}

func (s *Session) Join(userID, timeZone string) error {
	if s.status != SessionOpen {
		return newError(
			InvalidState,
			"Session.Join",
			"session is not open",
		)
	}

	if _, ok := s.participants[userID]; ok {
		return newError(
			Conflict,
			"Session.Join",
			"user is already a participant",
		)
	}

	participant, err := NewParticipant(userID, timeZone)
	if err != nil {
		return err
	}

	s.participants[userID] = participant

	return nil
}

func (s *Session) Leave(userID string) error {
	if err := s.requireOpenParticipant(userID); err != nil {
		return err
	}

	delete(s.participants, userID)

	return nil
}

func (s *Session) SetTitle(actorID, title string) error {
	if err := s.requireOpenParticipant(actorID); err != nil {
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
	if err := s.requireOpenParticipant(userID); err != nil {
		return err
	}

	participant := s.participants[userID]
	if err := participant.SetTimeZone(zone); err != nil {
		return err
	}

	s.participants[userID] = participant

	return nil
}

func (s *Session) SubmitAvailability(userID string, availability Availability) error {
	if err := s.requireOpenParticipant(userID); err != nil {
		return err
	}

	participant := s.participants[userID]
	if err := participant.SubmitAvailability(availability); err != nil {
		return err
	}

	s.participants[userID] = participant

	return nil
}

// 가능한 시간대를 제출한 세션 참여자들에 한해 공통 시간 범위 반환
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

func (s *Session) Confirm(actorID string, selected TimeRange, now time.Time) error {
	if err := s.requireOpenParticipant(actorID); err != nil {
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

func (s *Session) RevokeConfirmation(actorID string) error {
	if err := s.requireParticipant(actorID); err != nil {
		return err
	}

	if s.status != SessionConfirmed {
		return newError(
			InvalidState,
			"Session.RevokeConfirmation",
			"session is not confirmed",
		)
	}

	s.confirmed = TimeRange{}
	s.status = SessionOpen

	return nil
}

func (s *Session) Cancel(actorID string) error {
	if err := s.requireParticipant(actorID); err != nil {
		return err
	}

	if s.status != SessionOpen && s.status != SessionConfirmed {
		return newError(
			InvalidState,
			"Session.Cancel",
			"session is already cancelled",
		)
	}

	s.confirmed = TimeRange{}
	s.status = SessionCancelled

	return nil
}

// SessionState describes an existing session independently of storage.
type SessionState struct {
	ID           string
	CreatorID    string
	Title        string
	Status       SessionStatus
	Participants []Participant
	Confirmed    *TimeRange
}

// ReconstituteSession restores structural state without executing transitions.
func ReconstituteSession(state SessionState) (*Session, error) {
	if strings.TrimSpace(state.ID) == "" || strings.TrimSpace(state.CreatorID) == "" {
		return nil, newError(
			InvalidInput,
			"ReconstituteSession",
			"session ID and creator ID are required",
		)
	}

	switch state.Status {
	case SessionOpen, SessionCancelled:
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
