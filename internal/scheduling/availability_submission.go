package scheduling

import (
	"strings"
	"time"
)

// AvailabilitySubmission is a user's complete availability within a Session.
// Its existence represents a submission, not Group membership.
type AvailabilitySubmission struct {
	userID       string
	timeZone     string
	availability Availability
}

// NewAvailabilitySubmission 는 비어있지 않은 availability를 가진 새로운 AvailabilitySubmission을 생성
// Range validity and normalization are enforced by NewAvailability.
func NewAvailabilitySubmission(userID, timeZone string, availability Availability) (AvailabilitySubmission, error) {
	submission := AvailabilitySubmission{
		userID:       userID,
		timeZone:     timeZone,
		availability: availability,
	}
	if err := submission.validate("NewAvailabilitySubmission"); err != nil {
		return AvailabilitySubmission{}, err
	}

	return submission, nil
}

func (s AvailabilitySubmission) UserID() string {
	return s.userID
}

func (s AvailabilitySubmission) TimeZone() string {
	return s.timeZone
}

// Availability returns the complete stored availability, including past ranges.
func (s AvailabilitySubmission) Availability() Availability {
	return s.availability
}

type AvailabilitySubmissionState struct {
	UserID       string
	TimeZone     string
	Availability Availability
}

func ReconstituteAvailabilitySubmission(state AvailabilitySubmissionState) (AvailabilitySubmission, error) {
	submission := AvailabilitySubmission{
		userID:       state.UserID,
		timeZone:     state.TimeZone,
		availability: state.Availability,
	}
	if err := submission.validate("ReconstituteAvailabilitySubmission"); err != nil {
		return AvailabilitySubmission{}, err
	}

	return submission, nil
}

func (s AvailabilitySubmission) validate(op string) error {
	if strings.TrimSpace(s.userID) == "" {
		return newError(InvalidInput, op, "user ID must not be empty")
	}

	// Local depends on the server environment and is not an IANA identifier.
	if s.timeZone == "" || s.timeZone == "Local" {
		return newError(InvalidInput, op, "time zone must be an IANA time zone identifier")
	}
	if _, err := time.LoadLocation(s.timeZone); err != nil {
		return wrapError(InvalidInput, op, "time zone must be an IANA time zone identifier", err)
	}

	if s.availability.IsEmpty() {
		return newError(InvalidInput, op, "availability submission must not be empty")
	}

	return nil
}
