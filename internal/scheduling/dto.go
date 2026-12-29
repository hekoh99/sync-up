package scheduling

import (
	"sort"
	"time"
)

// TimeRangeDTO represents a half-open interval as UTC instants.
type TimeRangeDTO struct {
	Start time.Time
	End   time.Time
}

type SessionCreationDTO struct {
	SessionID string
}

type SessionDetailsDTO struct {
	SessionID     string
	GroupID       string
	Title         string
	CreatorID     string
	Status        string
	Submissions   []AvailabilitySubmissionDTO
	ConfirmedTime *TimeRangeDTO
}

type AvailabilitySubmissionDTO struct {
	UserID   string
	TimeZone string
	Ranges   []TimeRangeDTO
}

type CommonAvailabilityDTO struct {
	SubmissionCount int
	// TimeZones contains the distinct zones of the submissions used in this calculation.
	TimeZones []string
	// HasCommonAvailability reports whether current or future common availability
	// exists before minimum-duration filtering. It may be true when Ranges is empty.
	HasCommonAvailability bool
	// Ranges contains common availability after minimum-duration filtering.
	Ranges []TimeRangeDTO
}

// OpenSessionRecoveryTarget identifies one Open Session and its submitters.
type OpenSessionRecoveryTarget struct {
	GroupID      string
	SessionID    string
	SubmitterIDs []string
}

type GroupSessionsDTO struct {
	Open      *OpenSessionSummaryDTO
	Confirmed []ConfirmedSessionSummaryDTO
}

type OpenSessionSummaryDTO struct {
	SessionID string
	Title     string
}

type ConfirmedSessionSummaryDTO struct {
	SessionID     string
	Title         string
	ConfirmedTime TimeRangeDTO
}

func toTimeRangeDTO(r TimeRange) TimeRangeDTO {
	return TimeRangeDTO{
		Start: r.Start(),
		End:   r.End(),
	}
}

func toTimeRangeDTOs(ranges []TimeRange) []TimeRangeDTO {
	result := make([]TimeRangeDTO, 0, len(ranges))

	for _, r := range ranges {
		result = append(result, toTimeRangeDTO(r))
	}

	return result
}

func toAvailabilitySubmissionDTO(submission AvailabilitySubmission) AvailabilitySubmissionDTO {
	return AvailabilitySubmissionDTO{
		UserID:   submission.UserID(),
		TimeZone: submission.TimeZone(),
		Ranges:   toTimeRangeDTOs(submission.Availability().Ranges()),
	}
}

func toSessionDetailsDTO(session *Session) SessionDetailsDTO {
	submissions := session.Submissions()
	sort.Slice(submissions, func(i, j int) bool {
		return submissions[i].UserID() < submissions[j].UserID()
	})

	details := SessionDetailsDTO{
		SessionID:   session.ID(),
		GroupID:     session.GroupID(),
		Title:       session.Title(),
		CreatorID:   session.CreatorID(),
		Status:      string(session.Status()),
		Submissions: make([]AvailabilitySubmissionDTO, 0, len(submissions)),
	}

	if confirmed, ok := session.ConfirmedTime(); ok {
		confirmedDTO := toTimeRangeDTO(confirmed)
		details.ConfirmedTime = &confirmedDTO
	}

	for _, submission := range submissions {
		details.Submissions = append(details.Submissions, toAvailabilitySubmissionDTO(submission))
	}

	return details
}
