package scheduling

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"time"
)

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
	if repository == nil || isNilRepository(repository) || now == nil || generateID == nil {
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

func isNilRepository(repository SessionRepository) bool {
	value := reflect.ValueOf(repository)

	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func (s *Service) CreateSession(
	ctx context.Context,
	creatorID, title, timeZone string,
) (SessionCreationDTO, error) {
	session, err := NewSession(s.generateID(), title, creatorID, timeZone)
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

func (s *Service) JoinSession(ctx context.Context, sessionID, userID, timeZone string) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		return session.Join(userID, timeZone)
	})
	if err != nil {
		return serviceRepositoryError("Service.JoinSession", err)
	}

	return nil
}

func (s *Service) LeaveSession(ctx context.Context, sessionID, userID string) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		return session.Leave(userID)
	})
	if err != nil {
		return serviceRepositoryError("Service.LeaveSession", err)
	}

	return nil
}

func (s *Service) GetSession(ctx context.Context, sessionID, userID string) (SessionDetailsDTO, error) {
	session, err := s.repository.Get(ctx, sessionID)
	if err != nil {
		return SessionDetailsDTO{}, serviceRepositoryError("Service.GetSession", err)
	}

	if _, ok := session.FindParticipantByID(userID); !ok {
		return SessionDetailsDTO{}, newError(
			Forbidden,
			"Service.GetSession",
			"user is not a participant",
		)
	}

	participants := session.Participants()
	sort.Slice(participants, func(i, j int) bool {
		return participants[i].UserID() < participants[j].UserID()
	})

	now := s.now()

	details := SessionDetailsDTO{
		SessionID:    session.ID(),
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
		availability, submitted := participant.AvailabilityFrom(now)
		participantDetails := ParticipantDetailsDTO{
			UserID:       participant.UserID(),
			TimeZone:     participant.TimeZone(),
			Availability: toParticipantAvailabilityDTO(availability, submitted),
		}

		details.Participants = append(details.Participants, participantDetails)
	}

	return details, nil
}

func (s *Service) GetActiveSessions(ctx context.Context, userID string) (ActiveSessionsDTO, error) {
	now := s.now()

	sessions, err := s.repository.FindByParticipant(ctx, userID)
	if err != nil {
		return ActiveSessionsDTO{}, serviceRepositoryError("Service.GetActiveSessions", err)
	}

	result := ActiveSessionsDTO{
		Open:      make([]OpenSessionSummaryDTO, 0),
		Confirmed: make([]ConfirmedSessionSummaryDTO, 0),
	}

	for _, session := range sessions {
		participant, ok := session.FindParticipantByID(userID)
		if !ok {
			continue
		}

		switch session.Status() {
		case SessionOpen:
			participantCount := session.ParticipantCount()
			_, submitted := participant.Availability()

			result.Open = append(result.Open, OpenSessionSummaryDTO{
				SessionID:                 session.ID(),
				Title:                     session.Title(),
				ParticipantCount:          participantCount,
				SubmittedParticipantCount: participantCount - len(session.UnsubmittedUserIDs()),
				RequesterHasSubmitted:     submitted,
			})
		case SessionConfirmed:
			confirmed, ok := session.ConfirmedTime()
			if !ok {
				return ActiveSessionsDTO{}, newError(
					Internal,
					"Service.GetActiveSessions",
					"confirmed session has no confirmed time",
				)
			}

			if !confirmed.End().After(now) {
				continue
			}

			result.Confirmed = append(result.Confirmed, ConfirmedSessionSummaryDTO{
				SessionID:         session.ID(),
				Title:             session.Title(),
				ParticipantCount:  session.ParticipantCount(),
				ConfirmedTime:     toTimeRangeDTO(confirmed),
				RequesterTimeZone: participant.TimeZone(),
			})
		}
	}

	sort.Slice(result.Open, func(i, j int) bool {
		left, right := result.Open[i], result.Open[j]

		if left.RequesterHasSubmitted != right.RequesterHasSubmitted {
			return !left.RequesterHasSubmitted
		}

		if left.Title != right.Title {
			return left.Title < right.Title
		}

		return left.SessionID < right.SessionID
	})

	sort.Slice(result.Confirmed, func(i, j int) bool {
		left, right := result.Confirmed[i], result.Confirmed[j]

		if !left.ConfirmedTime.Start.Equal(right.ConfirmedTime.Start) {
			return left.ConfirmedTime.Start.Before(right.ConfirmedTime.Start)
		}

		return left.SessionID < right.SessionID
	})

	return result, nil
}

func (s *Service) UpdateTitle(ctx context.Context, sessionID, userID, title string) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		return session.SetTitle(userID, title)
	})
	if err != nil {
		return serviceRepositoryError("Service.UpdateTitle", err)
	}

	return nil
}

func (s *Service) UpdateTimeZone(ctx context.Context, sessionID, userID, timeZone string) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		return session.SetTimeZone(userID, timeZone)
	})
	if err != nil {
		return serviceRepositoryError("Service.UpdateTimeZone", err)
	}

	return nil
}

func (s *Service) GetMyAvailability(ctx context.Context, sessionID, userID string) (ParticipantAvailabilityDTO, error) {
	session, err := s.repository.Get(ctx, sessionID)
	if err != nil {
		return ParticipantAvailabilityDTO{}, serviceRepositoryError("Service.GetMyAvailability", err)
	}

	participant, ok := session.FindParticipantByID(userID)
	if !ok {
		return ParticipantAvailabilityDTO{}, newError(
			Forbidden,
			"Service.GetMyAvailability",
			"user is not a participant",
		)
	}

	availability, submitted := participant.AvailabilityFrom(s.now())

	return toParticipantAvailabilityDTO(availability, submitted), nil
}

func (s *Service) SubmitAvailability(ctx context.Context, sessionID, userID string, availability Availability) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		return session.SubmitAvailability(userID, availability)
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
	sessionID, userID string,
	minimumDuration *time.Duration,
) (CommonAvailabilityDTO, error) {
	session, err := s.repository.Get(ctx, sessionID)
	if err != nil {
		return CommonAvailabilityDTO{}, serviceRepositoryError("Service.GetCommonAvailability", err)
	}

	if _, ok := session.FindParticipantByID(userID); !ok {
		return CommonAvailabilityDTO{}, newError(
			Forbidden,
			"Service.GetCommonAvailability",
			"user is not a participant",
		)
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

func (s *Service) ConfirmSession(ctx context.Context, sessionID, userID string, selected TimeRange) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		return session.Confirm(userID, selected, s.now())
	})
	if err != nil {
		return serviceRepositoryError("Service.ConfirmSession", err)
	}

	return nil
}

func (s *Service) RevokeConfirmation(ctx context.Context, sessionID, userID string) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		return session.RevokeConfirmation(userID)
	})
	if err != nil {
		return serviceRepositoryError("Service.RevokeConfirmation", err)
	}

	return nil
}

func (s *Service) CancelSession(ctx context.Context, sessionID, userID string) error {
	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		return session.Cancel(userID)
	})
	if err != nil {
		return serviceRepositoryError("Service.CancelSession", err)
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
