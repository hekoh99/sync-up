package scheduling

import (
	"strings"
	"time"
)

// Participant stores session-specific identity, display time zone and submission state.
// Session membership, authorization and lifecycle rules are enforced by the session.
type Participant struct {
	userID       string
	timeZone     string
	availability Availability
	submitted    bool
}

func NewParticipant(userID, timeZone string) (Participant, error) {
	if strings.TrimSpace(userID) == "" {
		return Participant{}, newError(
			InvalidInput,
			"NewParticipant",
			"user ID must not be empty",
		)
	}

	p := Participant{
		userID: userID,
	}
	if err := p.SetTimeZone(timeZone); err != nil {
		return Participant{}, err
	}
	return p, nil
}

// SetTimeZone changes the display zone without changing registered instants.
func (p *Participant) SetTimeZone(name string) error {
	// Local depends on the server environment and is not an IANA identifier.
	if name == "" || name == "Local" {
		return newError(
			InvalidInput,
			"Participant.SetTimeZone",
			"time zone must be an IANA time zone identifier",
		)
	}

	if _, err := time.LoadLocation(name); err != nil {
		return wrapError(
			InvalidInput,
			"Participant.SetTimeZone",
			"time zone must be an IANA time zone identifier",
			err,
		)
	}
	p.timeZone = name

	return nil
}

func (p Participant) UserID() string {
	return p.userID
}

func (p Participant) TimeZone() string {
	return p.timeZone
}

// Availability returns the complete registered availability and submission status.
func (p Participant) Availability() (Availability, bool) {
	return p.availability, p.submitted
}

func (p *Participant) SubmitAvailability(availability Availability) error {
	for _, r := range availability.ranges {
		if !r.IsValid() {
			return newError(
				InvalidInput,
				"Participant.SubmitAvailability",
				"invalid availability range",
			)
		}
	}

	p.availability = availability
	p.submitted = true

	return nil
}

// AvailabilityFrom returns the submitted availability clipped to the given instant,
// suitable for editing. The boolean distinguishes unsubmitted from submitted empty.
func (p Participant) AvailabilityFrom(now time.Time) (Availability, bool) {
	if !p.submitted {
		return Availability{}, false
	}
	return p.availability.From(now), true
}

// ParticipantState describes an existing participant independently of storage.
type ParticipantState struct {
	UserID       string
	TimeZone     string
	Availability Availability
	Submitted    bool
}

// ReconstituteParticipant restores a participant without performing a submission.
func ReconstituteParticipant(state ParticipantState) (Participant, error) {
	participant := Participant{
		userID:       state.UserID,
		timeZone:     state.TimeZone,
		availability: state.Availability,
		submitted:    state.Submitted,
	}

	if err := participant.validate(); err != nil {
		return Participant{}, err
	}

	return participant, nil
}

func (p Participant) validate() error {
	if strings.TrimSpace(p.userID) == "" || strings.TrimSpace(p.timeZone) == "" {
		return newError(
			InvalidInput,
			"ReconstituteParticipant",
			"participant ID and time zone are required",
		)
	}

	if !p.submitted && !p.availability.IsEmpty() {
		return newError(
			InvalidInput,
			"ReconstituteParticipant",
			"unsubmitted availability must be empty",
		)
	}

	return nil
}
