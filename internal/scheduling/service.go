package scheduling

import (
	"context"
	"errors"
	"sort"
	"time"
)

// Service relies on adapters to authenticate requesters and establish current
// Group membership. Availability methods take the requester's user ID.
type Service struct {
	repository SessionRepository
	now        func() time.Time
	generateID func() string
}

func NewService(
	repository SessionRepository,
	now func() time.Time,
	generateID func() string,
) (*Service, error) {
	if repository == nil || now == nil || generateID == nil {
		return nil, newError(
			InvalidInput,
			"NewService",
			"repository, time provider, and ID generator are required",
		)
	}

	return &Service{
		repository: repository,
		now:        now,
		generateID: generateID,
	}, nil
}

func (s *Service) CreateSession(
	ctx context.Context,
	groupID, creatorID, title string,
) (SessionCreationDTO, error) {
	session, err := NewSession(s.generateID(), groupID, title, creatorID)
	if err != nil {
		return SessionCreationDTO{}, err
	}

	if err := s.repository.Create(ctx, session); err != nil {
		return SessionCreationDTO{}, serviceRepositoryError("Service.CreateSession", err)
	}

	return SessionCreationDTO{
		SessionID: session.ID(),
	}, nil
}

func (s *Service) GetSession(ctx context.Context, sessionID, groupID string) (SessionDetailsDTO, error) {
	session, err := s.repository.Get(ctx, sessionID)
	if err != nil {
		return SessionDetailsDTO{}, serviceRepositoryError("Service.GetSession", err)
	}

	if err := requireGroup(session, groupID); err != nil {
		return SessionDetailsDTO{}, err
	}

	participants := session.Participants()
	sort.Slice(participants, func(i, j int) bool {
		return participants[i].UserID() < participants[j].UserID()
	})

	details := SessionDetailsDTO{
		SessionID:    session.ID(),
		GroupID:      session.GroupID(),
		Title:        session.Title(),
		CreatorID:    session.CreatorID(),
		Status:       string(session.Status()),
		Participants: make([]ParticipantDetailsDTO, 0, len(participants)),
	}

	if confirmed, ok := session.ConfirmedTime(); ok {
		confirmedDTO := toTimeRangeDTO(confirmed)
		details.ConfirmedTime = &confirmedDTO
	}

	for _, participant := range participants {
		availability, submitted := participant.Availability()
		participantDetails := ParticipantDetailsDTO{
			UserID:       participant.UserID(),
			TimeZone:     participant.TimeZone(),
			Availability: toParticipantAvailabilityDTO(availability, submitted),
		}

		details.Participants = append(details.Participants, participantDetails)
	}

	return details, nil
}

// GetGroupSessions includes both current scheduling and confirmed meeting history.
func (s *Service) GetGroupSessions(ctx context.Context, groupID string) (GroupSessionsDTO, error) {
	sessions, err := s.repository.FindByGroup(ctx, groupID)
	if err != nil {
		return GroupSessionsDTO{}, serviceRepositoryError("Service.GetGroupSessions", err)
	}

	result := GroupSessionsDTO{
		Confirmed: make([]ConfirmedSessionSummaryDTO, 0),
	}

	for _, session := range sessions {
		if err := requireGroup(session, groupID); err != nil {
			return GroupSessionsDTO{}, err
		}

		switch session.Status() {
		case SessionOpen:
			if result.Open != nil {
				return GroupSessionsDTO{}, newError(
					Internal,
					"Service.GetGroupSessions",
					"group has multiple open sessions",
				)
			}

			result.Open = &OpenSessionSummaryDTO{
				SessionID: session.ID(),
				Title:     session.Title(),
			}
		case SessionConfirmed:
			confirmed, _ := session.ConfirmedTime()
			result.Confirmed = append(result.Confirmed, ConfirmedSessionSummaryDTO{
				SessionID:     session.ID(),
				Title:         session.Title(),
				ConfirmedTime: toTimeRangeDTO(confirmed),
			})
		}
	}

	now := s.now()
	priority := func(meeting TimeRangeDTO) int {
		if !meeting.End.After(now) {
			return 2
		}
		if meeting.Start.After(now) {
			return 1
		}
		return 0
	}

	sort.Slice(result.Confirmed, func(i, j int) bool {
		left, right := result.Confirmed[i], result.Confirmed[j]
		leftPriority, rightPriority := priority(left.ConfirmedTime), priority(right.ConfirmedTime)

		if leftPriority != rightPriority {
			return leftPriority < rightPriority
		}

		if !left.ConfirmedTime.Start.Equal(right.ConfirmedTime.Start) {
			if leftPriority == 2 {
				return left.ConfirmedTime.Start.After(right.ConfirmedTime.Start)
			}

			return left.ConfirmedTime.Start.Before(right.ConfirmedTime.Start)
		}

		return left.SessionID < right.SessionID
	})

	return result, nil
}

func (s *Service) UpdateTitle(ctx context.Context, sessionID, groupID, title string) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		if err := requireGroup(session, groupID); err != nil {
			return err
		}

		return session.SetTitle(title)
	})
	if err != nil {
		return serviceRepositoryError("Service.UpdateTitle", err)
	}

	return nil
}

func (s *Service) UpdateTimeZone(ctx context.Context, sessionID, groupID, userID, timeZone string) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		if err := requireGroup(session, groupID); err != nil {
			return err
		}

		return session.SetTimeZone(userID, timeZone)
	})
	if err != nil {
		return serviceRepositoryError("Service.UpdateTimeZone", err)
	}

	return nil
}

func (s *Service) GetMyAvailability(ctx context.Context, sessionID, groupID, userID string) (ParticipantAvailabilityDTO, error) {
	session, err := s.repository.Get(ctx, sessionID)
	if err != nil {
		return ParticipantAvailabilityDTO{}, serviceRepositoryError("Service.GetMyAvailability", err)
	}

	if err := requireGroup(session, groupID); err != nil {
		return ParticipantAvailabilityDTO{}, err
	}

	participant, ok := session.FindParticipantByID(userID)
	if !ok {
		return toParticipantAvailabilityDTO(Availability{}, false), nil
	}

	availability, submitted := participant.Availability()

	return toParticipantAvailabilityDTO(availability, submitted), nil
}

func (s *Service) SubmitAvailability(
	ctx context.Context,
	sessionID, groupID, userID, timeZone string,
	availability Availability,
) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		if err := requireGroup(session, groupID); err != nil {
			return err
		}

		return session.SubmitAvailability(userID, timeZone, availability)
	})
	if err != nil {
		return serviceRepositoryError("Service.SubmitAvailability", err)
	}

	return nil
}

// GetCommonAvailability uses a one-hour minimum when minimumDuration is nil.
// An explicit zero returns all common ranges.
func (s *Service) GetCommonAvailability(
	ctx context.Context,
	sessionID, groupID string,
	minimumDuration *time.Duration,
) (CommonAvailabilityDTO, error) {
	session, err := s.repository.Get(ctx, sessionID)
	if err != nil {
		return CommonAvailabilityDTO{}, serviceRepositoryError("Service.GetCommonAvailability", err)
	}

	if err := requireGroup(session, groupID); err != nil {
		return CommonAvailabilityDTO{}, err
	}

	minimum := time.Hour
	if minimumDuration != nil {
		minimum = *minimumDuration
	}

	if minimum < 0 {
		return CommonAvailabilityDTO{}, newError(
			InvalidInput,
			"Service.GetCommonAvailability",
			"minimum duration must not be negative",
		)
	}

	common := session.CommonAvailability(s.now())
	unsubmitted := session.UnsubmittedUserIDs()
	ranges := common.Ranges()
	filtered := make([]TimeRangeDTO, 0, len(ranges))

	for _, r := range ranges {
		if r.Duration() >= minimum {
			filtered = append(filtered, toTimeRangeDTO(r))
		}
	}

	return CommonAvailabilityDTO{
		SubmittedParticipantCount: session.ParticipantCount() - len(unsubmitted),
		HasCommonAvailability:     !common.IsEmpty(),
		Ranges:                    filtered,
		UnsubmittedUserIDs:        unsubmitted,
	}, nil
}

func (s *Service) ConfirmSession(ctx context.Context, sessionID, groupID string, selected TimeRange) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		if err := requireGroup(session, groupID); err != nil {
			return err
		}

		return session.Confirm(selected, s.now())
	})
	if err != nil {
		return serviceRepositoryError("Service.ConfirmSession", err)
	}

	return nil
}

// Adapters must establish current membership before supplying a Group ID.
func requireGroup(session *Session, groupID string) error {
	if session.GroupID() != groupID {
		return newError(Forbidden, "Service.requireGroup", "session belongs to another group")
	}

	return nil
}

func serviceRepositoryError(op string, err error) error {
	var classified *Error

	if errors.As(err, &classified) {
		return wrapError(classified.Kind, op, "", err)
	}

	return wrapError(Internal, op, "session repository failed", err)
}
