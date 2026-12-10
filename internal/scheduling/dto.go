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
	Title         string
	CreatorID     string
	Status        string
	Participants  []ParticipantDetailsDTO
	ConfirmedTime *TimeRangeDTO
}

type ParticipantDetailsDTO struct {
	UserID       string
	TimeZone     string
	Availability ParticipantAvailabilityDTO
}

type ParticipantAvailabilityDTO struct {
	Submitted bool
	Ranges    []TimeRangeDTO
}

type CommonAvailabilityDTO struct {
	SubmittedParticipantCount int
	HasCommonAvailability     bool
	Ranges                    []TimeRangeDTO
	UnsubmittedUserIDs        []string
}

type ActiveSessionsDTO struct {
	Open      []OpenSessionSummaryDTO
	Confirmed []ConfirmedSessionSummaryDTO
}

type OpenSessionSummaryDTO struct {
	SessionID                 string
	Title                     string
	ParticipantCount          int
	SubmittedParticipantCount int
	RequesterHasSubmitted     bool
}

type ConfirmedSessionSummaryDTO struct {
	SessionID         string
	Title             string
	ParticipantCount  int
	ConfirmedTime     TimeRangeDTO
	RequesterTimeZone string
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

func toParticipantAvailabilityDTO(availability Availability, submitted bool) ParticipantAvailabilityDTO {
	return ParticipantAvailabilityDTO{
		Submitted: submitted,
		Ranges:    toTimeRangeDTOs(availability.Ranges()),
	}
}
