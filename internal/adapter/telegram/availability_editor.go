package telegram

import (
	"errors"
	"fmt"
	"time"

	"github.com/hekoh99/sync-up/internal/scheduling"
)

var (
	ErrEmptyAvailabilitySelection = errors.New("availability selection is empty")
	ErrAvailabilityRangeNotFound  = errors.New("availability range is not in the editor")
	ErrInvalidAvailabilitySlot    = errors.New("invalid availability slot")
	ErrPastAvailabilitySlot       = errors.New("cannot add a slot that has already started")
)

// SlotSelection describes how much of a slot is present in the editor.
type SlotSelection int

const (
	SlotUnselected SlotSelection = iota
	SlotPartiallySelected
	SlotFullySelected
)

// AvailabilityEditor contains temporary edits for one user's submission.
// The caller owns the editor and is responsible for synchronizing access.
type AvailabilityEditor struct {
	timeZone      string
	availability  scheduling.Availability
	hadSubmission bool
}

// NewAvailabilityEditor initializes an editor from a complete existing submission,
// or an empty editor when submission is nil. It never changes persisted data.
func NewAvailabilityEditor(submission *scheduling.AvailabilitySubmissionDTO) (*AvailabilityEditor, error) {
	if submission == nil {
		return &AvailabilityEditor{}, nil
	}

	ranges := make([]scheduling.TimeRange, 0, len(submission.Ranges))
	for _, storedRange := range submission.Ranges {
		timeRange, err := scheduling.NewTimeRange(storedRange.Start, storedRange.End)
		if err != nil {
			return nil, fmt.Errorf("load availability editor: %w", err)
		}

		ranges = append(ranges, timeRange)
	}

	availability, err := scheduling.NewAvailability(ranges)
	if err != nil {
		return nil, fmt.Errorf("load availability editor: %w", err)
	}

	validated, err := scheduling.NewAvailabilitySubmission(submission.UserID, submission.TimeZone, availability)
	if err != nil {
		return nil, fmt.Errorf("load availability editor: %w", err)
	}

	return &AvailabilityEditor{
		timeZone:      validated.TimeZone(),
		availability:  validated.Availability(),
		hadSubmission: true,
	}, nil
}

// HadSubmission indicates whether the editor was initialized from a submission.
func (editor *AvailabilityEditor) HadSubmission() bool {
	return editor.hadSubmission
}

func (editor *AvailabilityEditor) TimeZone() string {
	return editor.timeZone
}

// SetTimeZone changes editor presentation without shifting selected UTC instants.
func (editor *AvailabilityEditor) SetTimeZone(timeZone string) error {
	if timeZone == "" || timeZone == "Local" {
		return ErrInvalidTimeZone
	}

	if _, err := time.LoadLocation(timeZone); err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidTimeZone, timeZone)
	}

	editor.setValidatedTimeZone(timeZone)
	return nil
}

// setValidatedTimeZone requires the caller to have validated the IANA zone.
func (editor *AvailabilityEditor) setValidatedTimeZone(timeZone string) {
	editor.timeZone = timeZone
}

// Ranges returns a copy of the normalized selected UTC ranges.
func (editor *AvailabilityEditor) Ranges() []scheduling.TimeRange {
	return editor.availability.Ranges()
}

// Selection reports whether a slot is unselected, partly selected, or fully
// selected. It checks the interval shape but does not validate the time zone's
// slot grid; callers should use slots generated for the current time zone.
func (editor *AvailabilityEditor) Selection(slot TimeSlot) (SlotSelection, error) {
	if editor.timeZone == "" {
		return SlotUnselected, ErrInvalidTimeZone
	}

	slotRange, err := availabilitySlotRange(slot)
	if err != nil {
		return SlotUnselected, err
	}

	return editor.selection(slotRange), nil
}

// ToggleSlot adds an unselected or partially selected slot, or removes a fully
// selected slot. Past slots may be removed but may not be newly selected.
func (editor *AvailabilityEditor) ToggleSlot(slot TimeSlot, now time.Time) error {
	slotRange, err := editor.validateSlot(slot)
	if err != nil {
		return err
	}

	return editor.toggleRange(slotRange, now)
}

// toggleRange is used only after a slot has been validated for the current grid.
func (editor *AvailabilityEditor) toggleRange(slotRange scheduling.TimeRange, now time.Time) error {
	if editor.selection(slotRange) == SlotFullySelected {
		return editor.subtractRange(slotRange)
	}

	if slotRange.Start().Before(now) {
		return ErrPastAvailabilitySlot
	}

	ranges := editor.availability.Ranges()
	ranges = append(ranges, slotRange)
	updated, err := scheduling.NewAvailability(ranges)
	if err != nil {
		return err
	}

	editor.availability = updated
	return nil
}

// RemoveRange removes an exact normalized range shown in the editor summary.
func (editor *AvailabilityEditor) RemoveRange(selected scheduling.TimeRange) error {
	if !selected.IsValid() {
		return ErrAvailabilityRangeNotFound
	}

	for _, timeRange := range editor.availability.Ranges() {
		if timeRange.Start().Equal(selected.Start()) && timeRange.End().Equal(selected.End()) {
			return editor.subtractRange(selected)
		}
	}

	return ErrAvailabilityRangeNotFound
}

// Submission returns the complete temporary selection for a final submission.
// An empty editor is not a withdrawal; withdrawal requires a separate operation.
func (editor *AvailabilityEditor) Submission() (string, scheduling.Availability, error) {
	if editor.availability.IsEmpty() {
		return "", scheduling.Availability{}, ErrEmptyAvailabilitySelection
	}

	if editor.timeZone == "" {
		return "", scheduling.Availability{}, ErrInvalidTimeZone
	}

	return editor.timeZone, editor.availability, nil
}

func (editor *AvailabilityEditor) validateSlot(slot TimeSlot) (scheduling.TimeRange, error) {
	if editor.timeZone == "" {
		return scheduling.TimeRange{}, ErrInvalidTimeZone
	}

	slotRange, err := availabilitySlotRange(slot)
	if err != nil {
		return scheduling.TimeRange{}, err
	}

	location, err := time.LoadLocation(editor.timeZone)
	if err != nil {
		return scheduling.TimeRange{}, fmt.Errorf("%w: %s", ErrInvalidTimeZone, editor.timeZone)
	}

	localStart := slotRange.Start().In(location)
	date := LocalDate{Year: localStart.Year(), Month: localStart.Month(), Day: localStart.Day()}
	validSlots, err := GenerateTimeSlots(date, editor.timeZone, slotRange.Start())
	if err != nil {
		return scheduling.TimeRange{}, err
	}

	for _, validSlot := range validSlots {
		if validSlot.StartUTC.Equal(slotRange.Start()) && validSlot.EndUTC.Equal(slotRange.End()) {
			return slotRange, nil
		}
	}

	return scheduling.TimeRange{}, ErrInvalidAvailabilitySlot
}

func availabilitySlotRange(slot TimeSlot) (scheduling.TimeRange, error) {
	slotRange, err := scheduling.NewTimeRange(slot.StartUTC, slot.EndUTC)
	if err != nil || slotRange.Duration() != timeSlotDuration {
		return scheduling.TimeRange{}, ErrInvalidAvailabilitySlot
	}

	return slotRange, nil
}

func (editor *AvailabilityEditor) selection(slotRange scheduling.TimeRange) SlotSelection {
	if editor.availability.Contains(slotRange) {
		return SlotFullySelected
	}

	for _, existing := range editor.availability.Ranges() {
		if _, overlaps := existing.Intersect(slotRange); overlaps {
			return SlotPartiallySelected
		}
	}

	return SlotUnselected
}

func (editor *AvailabilityEditor) subtractRange(removed scheduling.TimeRange) error {
	remaining := make([]scheduling.TimeRange, 0)

	for _, existing := range editor.availability.Ranges() {
		if _, overlaps := existing.Intersect(removed); !overlaps {
			remaining = append(remaining, existing)
			continue
		}

		if existing.Start().Before(removed.Start()) {
			left, err := scheduling.NewTimeRange(existing.Start(), removed.Start())
			if err != nil {
				return err
			}
			remaining = append(remaining, left)
		}

		if existing.End().After(removed.End()) {
			right, err := scheduling.NewTimeRange(removed.End(), existing.End())
			if err != nil {
				return err
			}
			remaining = append(remaining, right)
		}
	}

	updated, err := scheduling.NewAvailability(remaining)
	if err != nil {
		return err
	}

	editor.availability = updated
	return nil
}
