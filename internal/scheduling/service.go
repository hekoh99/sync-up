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

	return toSessionDetailsDTO(session), nil
}

// GetOpenSession returns the Group's Open Session, or nil when none exists.
func (s *Service) GetOpenSession(ctx context.Context, groupID string) (*SessionDetailsDTO, error) {
	session, err := s.repository.FindOpenByGroup(ctx, groupID)
	if err != nil {
		return nil, serviceRepositoryError("Service.GetOpenSession", err)
	}

	if session == nil {
		return nil, nil
	}

	if err := requireGroup(session, groupID); err != nil {
		return nil, err
	}

	result := toSessionDetailsDTO(session)
	return &result, nil
}

// GetOpenSessionRecoveryTargets is for trusted membership reconciliation only.
func (s *Service) GetOpenSessionRecoveryTargets(ctx context.Context) ([]OpenSessionRecoveryTarget, error) {
	targets, err := s.repository.FindOpenSessionRecoveryTargets(ctx)
	if err != nil {
		return nil, serviceRepositoryError("Service.GetOpenSessionRecoveryTargets", err)
	}

	return targets, nil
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

func (s *Service) GetMyAvailability(ctx context.Context, sessionID, groupID, userID string) (*AvailabilitySubmissionDTO, error) {
	session, err := s.repository.Get(ctx, sessionID)
	if err != nil {
		return nil, serviceRepositoryError("Service.GetMyAvailability", err)
	}

	if err := requireGroup(session, groupID); err != nil {
		return nil, err
	}

	submission, ok := session.FindSubmissionByUserID(userID)
	if !ok {
		return nil, nil
	}

	result := toAvailabilitySubmissionDTO(submission)

	return &result, nil
}

// SubmitAvailability reports whether the successful write replaced
// an existing submission. The result is meaningful only when err is nil.
func (s *Service) SubmitAvailability(
	ctx context.Context,
	sessionID, groupID, userID, timeZone string,
	availability Availability,
) (bool, error) {
	var replaced bool

	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		replaced = false

		if err := requireGroup(session, groupID); err != nil {
			return err
		}

		_, existed := session.FindSubmissionByUserID(userID)
		if err := session.SubmitAvailability(userID, timeZone, availability); err != nil {
			return err
		}

		replaced = existed
		return nil
	})
	if err != nil {
		return false, serviceRepositoryError("Service.SubmitAvailability", err)
	}

	return replaced, nil
}

// WithdrawAvailability reports whether the successful update removed a submission.
func (s *Service) WithdrawAvailability(ctx context.Context, sessionID, groupID, userID string) (bool, error) {
	var removed bool

	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		removed = false

		if err := requireGroup(session, groupID); err != nil {
			return err
		}

		_, exists := session.FindSubmissionByUserID(userID)
		if err := session.RemoveAvailability(userID); err != nil {
			return err
		}

		removed = exists
		return nil
	})
	if err != nil {
		return false, serviceRepositoryError("Service.WithdrawAvailability", err)
	}

	return removed, nil
}

// 사용자가 채팅방을 나갈 때에 대한 처리.
// HandleMemberDeparture accepts trusted departure events from adapters, which
// must handle event ordering and reject stale events after a user rejoins.
// It remains bound to the Open Session found by its initial lookup and reports
// whether a submission was removed. The result is meaningful only on success.
func (s *Service) HandleMemberDeparture(ctx context.Context, groupID, departedUserID string) (bool, error) {
	open, err := s.repository.FindOpenByGroup(ctx, groupID)
	if err != nil {
		return false, serviceRepositoryError("Service.HandleMemberDeparture", err)
	}

	if open == nil {
		return false, nil
	}

	if err := requireGroup(open, groupID); err != nil {
		return false, err
	}

	return s.HandleMemberDepartureFromSession(ctx, open.ID(), groupID, departedUserID)
}

// HandleMemberDepartureFromSession removes a trusted departure from exactly the
// inspected Session. Missing or confirmed Sessions are successful no-ops.
// Adapters must establish event freshness before invoking this operation.
func (s *Service) HandleMemberDepartureFromSession(
	ctx context.Context,
	sessionID, groupID, departedUserID string,
) (bool, error) {
	var removed bool

	err := s.repository.Update(ctx, sessionID, func(session *Session) error {
		removed = false

		if err := requireGroup(session, groupID); err != nil {
			return err
		}

		if session.Status() == SessionConfirmed {
			return nil
		}

		_, existed := session.FindSubmissionByUserID(departedUserID)
		if err := session.RemoveAvailability(departedUserID); err != nil {
			return err
		}

		removed = existed
		return nil
	})
	if err != nil {
		var classified *Error
		if errors.As(err, &classified) && classified.Kind == NotFound {
			return false, nil
		}
		return false, serviceRepositoryError("Service.HandleMemberDepartureFromSession", err)
	}

	return removed, nil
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
	zones := make(map[string]struct{})
	for _, submission := range session.Submissions() {
		zones[submission.TimeZone()] = struct{}{}
	}

	timeZones := make([]string, 0, len(zones))
	for zone := range zones {
		timeZones = append(timeZones, zone)
	}
	sort.Strings(timeZones)

	ranges := common.Ranges()
	filtered := make([]TimeRangeDTO, 0, len(ranges))

	for _, r := range ranges {
		if r.Duration() >= minimum {
			filtered = append(filtered, toTimeRangeDTO(r))
		}
	}

	return CommonAvailabilityDTO{
		SubmissionCount:       session.SubmissionCount(),
		TimeZones:             timeZones,
		HasCommonAvailability: !common.IsEmpty(),
		Ranges:                filtered,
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

func (s *Service) DeleteSession(ctx context.Context, sessionID, groupID string) error {
	session, err := s.repository.Get(ctx, sessionID)
	if err != nil {
		return serviceRepositoryError("Service.DeleteSession", err)
	}

	if err := requireGroup(session, groupID); err != nil {
		return err
	}

	// Group identity is immutable and Session IDs are never reused, so the
	// authorization remains valid even if the Session changes before deletion.
	if err := s.repository.Delete(ctx, sessionID); err != nil {
		return serviceRepositoryError("Service.DeleteSession", err)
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
