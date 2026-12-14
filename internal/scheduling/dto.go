package scheduling

import "time"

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
	// HasCommonAvailability reports whether current or future common availability
	// exists before minimum-duration filtering. It may be true when Ranges is empty.
	HasCommonAvailability bool
	// Ranges contains common availability after minimum-duration filtering.
	Ranges []TimeRangeDTO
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
