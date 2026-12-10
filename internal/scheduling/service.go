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

func serviceRepositoryError(op string, err error) error {
	var classified *Error

	if errors.As(err, &classified) {
		return wrapError(classified.Kind, op, "", err)
	}

	return wrapError(Internal, op, "session repository failed", err)
}
