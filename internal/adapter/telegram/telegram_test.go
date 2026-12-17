package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/hekoh99/sync-up/internal/scheduling"
)

func TestGenerateTimeSlotsAcrossDateTransitions(t *testing.T) {
	testCases := []struct {
		name      string
		date      LocalDate
		zone      string
		wantCount int
	}{
		{name: "ordinary date", date: LocalDate{2026, time.February, 1}, zone: "America/Toronto", wantCount: 48},
		{name: "spring forward", date: LocalDate{2026, time.March, 8}, zone: "America/Toronto", wantCount: 46},
		{name: "fall back", date: LocalDate{2026, time.November, 1}, zone: "America/Toronto", wantCount: 50},
		{name: "half hour backward transition", date: LocalDate{2026, time.April, 5}, zone: "Australia/Lord_Howe", wantCount: 49},
		{name: "half hour forward transition", date: LocalDate{2026, time.October, 4}, zone: "Australia/Lord_Howe", wantCount: 47},
		{name: "midnight gap", date: LocalDate{1986, time.January, 1}, zone: "Asia/Kathmandu", wantCount: 47},
		{name: "nonstandard remainder", date: LocalDate{1972, time.January, 7}, zone: "Africa/Monrovia", wantCount: 46},
		{name: "skipped date", date: LocalDate{2011, time.December, 30}, zone: "Pacific/Apia", wantCount: 0},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			slots, err := GenerateTimeSlots(testCase.date, testCase.zone, time.Time{})
			if err != nil {
				t.Fatal(err)
			}

			if len(slots) != testCase.wantCount {
				t.Fatalf("got %d slots, want %d", len(slots), testCase.wantCount)
			}

			location, err := time.LoadLocation(testCase.zone)
			if err != nil {
				t.Fatal(err)
			}

			for index, slot := range slots {
				if slot.StartUTC.Location() != time.UTC || slot.EndUTC.Location() != time.UTC ||
					slot.EndUTC.Sub(slot.StartUTC) != 30*time.Minute {
					t.Fatalf("slot %d is not a 30-minute UTC range: %+v", index, slot)
				}

				lastInstant := slot.EndUTC.Add(-time.Nanosecond).In(location)
				if !isLocalDate(slot.LocalStart, testCase.date) || !isLocalDate(lastInstant, testCase.date) {
					t.Fatalf("slot %d extends outside the requested date: %+v", index, slot)
				}

				if !slot.LocalStart.Equal(slot.StartUTC) || !slot.LocalEnd.Equal(slot.EndUTC) {
					t.Fatalf("slot %d local instants differ from UTC: %+v", index, slot)
				}

				if index > 0 && slot.StartUTC.Before(slots[index-1].EndUTC) {
					t.Fatalf("slot %d overlaps its predecessor", index)
				}
			}
		})
	}
}

func TestGenerateTimeSlotsDistinguishesRepeatedTimes(t *testing.T) {
	date := LocalDate{2026, time.November, 1}
	slots, err := GenerateTimeSlots(date, "America/Toronto", time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	var repeated []TimeSlot
	for _, slot := range slots {
		if slot.LocalStart.Hour() == 1 && slot.LocalStart.Minute() == 30 {
			repeated = append(repeated, slot)
		}
	}

	if len(repeated) != 2 {
		t.Fatalf("got %d occurrences of 01:30, want 2", len(repeated))
	}

	_, firstOffset := repeated[0].LocalStart.Zone()
	_, secondOffset := repeated[1].LocalStart.Zone()
	if firstOffset != -4*60*60 || secondOffset != -5*60*60 ||
		repeated[1].StartUTC.Sub(repeated[0].StartUTC) != time.Hour {
		t.Fatalf("repeated times are not distinct: %+v", repeated)
	}
}

func TestGenerateTimeSlotsAnchorsToFirstInstantOfLocalDate(t *testing.T) {
	slots, err := GenerateTimeSlots(LocalDate{1986, time.January, 1}, "Asia/Kathmandu", time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	if len(slots) == 0 || slots[0].LocalStart.Hour() != 0 || slots[0].LocalStart.Minute() != 15 {
		t.Fatalf("midnight transition produced incorrect first slot: %+v", slots)
	}

	last := slots[len(slots)-1]
	if last.LocalEnd.Hour() != 23 || last.LocalEnd.Minute() != 45 {
		t.Fatalf("incomplete final interval should be excluded: %+v", last)
	}

	future, err := GenerateTimeSlots(LocalDate{5000, time.January, 1}, "UTC", time.Time{})
	if err != nil || len(future) != 48 {
		t.Fatalf("future date = %d slots, %v; want 48 slots", len(future), err)
	}
}

func TestGenerateTimeSlotsFiltersPastStartsWithoutShiftingGrid(t *testing.T) {
	date := LocalDate{2026, time.June, 1}
	now := time.Date(2026, time.June, 1, 10, 15, 0, 0, time.UTC)
	slots, err := GenerateTimeSlots(date, "UTC", now)
	if err != nil {
		t.Fatal(err)
	}

	wantStart := time.Date(2026, time.June, 1, 10, 30, 0, 0, time.UTC)
	if len(slots) != 27 || !slots[0].StartUTC.Equal(wantStart) {
		t.Fatalf("first slot or count incorrect: %+v", slots)
	}

	slots, err = GenerateTimeSlots(date, "UTC", wantStart)
	if err != nil || len(slots) != 27 || !slots[0].StartUTC.Equal(wantStart) {
		t.Fatalf("slot at now should be selectable: %v, %v", slots, err)
	}

	slots, err = GenerateTimeSlots(date, "UTC", time.Date(2026, time.June, 2, 0, 0, 0, 0, time.UTC))
	if err != nil || len(slots) != 0 {
		t.Fatalf("past date = %v, %v; want no slots", slots, err)
	}
}

func TestGenerateTimeSlotsValidatesInputsAndStorageRange(t *testing.T) {
	testCases := []struct {
		name string
		date LocalDate
		zone string
		want error
	}{
		{name: "invalid day", date: LocalDate{2025, time.February, 29}, zone: "UTC", want: ErrInvalidLocalDate},
		{name: "invalid month", date: LocalDate{2026, 13, 1}, zone: "UTC", want: ErrInvalidLocalDate},
		{name: "empty zone", date: LocalDate{2026, 1, 1}, zone: "", want: ErrInvalidTimeZone},
		{name: "server local zone", date: LocalDate{2026, 1, 1}, zone: "Local", want: ErrInvalidTimeZone},
		{name: "unknown zone", date: LocalDate{2026, 1, 1}, zone: "Mars/Olympus", want: ErrInvalidTimeZone},
		{name: "outside year", date: LocalDate{10000, 1, 1}, zone: "UTC", want: ErrDateOutOfRange},
		{name: "UTC end outside storage", date: LocalDate{9999, 12, 31}, zone: "UTC", want: ErrDateOutOfRange},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := GenerateTimeSlots(testCase.date, testCase.zone, time.Time{})
			if !errors.Is(err, testCase.want) {
				t.Fatalf("got %v, want %v", err, testCase.want)
			}
		})
	}
}

func isLocalDate(instant time.Time, date LocalDate) bool {
	return instant.Year() == date.Year && instant.Month() == date.Month && instant.Day() == date.Day
}

func TestAvailabilityEditorPartialSlotEditingAndExactRemoval(t *testing.T) {
	start := time.Date(2030, time.March, 1, 9, 10, 0, 0, time.UTC)
	end := time.Date(2030, time.March, 1, 9, 50, 0, 0, time.UTC)
	submission := &scheduling.AvailabilitySubmissionDTO{
		UserID:   "user",
		TimeZone: "UTC",
		Ranges:   []scheduling.TimeRangeDTO{{Start: start, End: end}},
	}

	editor, err := NewAvailabilityEditor(submission)
	if err != nil {
		t.Fatal(err)
	}

	zone, availability, err := editor.Submission()
	if err != nil || zone != "UTC" || !availability.Ranges()[0].Start().Equal(start) || !availability.Ranges()[0].End().Equal(end) {
		t.Fatalf("unchanged editor lost original boundaries: %q, %v, %v", zone, availability.Ranges(), err)
	}

	date := LocalDate{Year: 2030, Month: time.March, Day: 1}
	slots, err := GenerateTimeSlots(date, "UTC", time.Date(2030, time.March, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	first := slots[18]
	second := slots[19]

	state, err := editor.Selection(first)
	if err != nil || state != SlotPartiallySelected {
		t.Fatalf("first slot state = %v, %v; want partial", state, err)
	}

	if err := editor.ToggleSlot(first, first.StartUTC); err != nil {
		t.Fatal(err)
	}
	ranges := editor.Ranges()
	if len(ranges) != 1 || !ranges[0].Start().Equal(first.StartUTC) || !ranges[0].End().Equal(end) {
		t.Fatalf("partial selection did not add the entire slot: %v", ranges)
	}

	if err := editor.ToggleSlot(first, first.StartUTC); err != nil {
		t.Fatal(err)
	}
	ranges = editor.Ranges()
	if len(ranges) != 1 || !ranges[0].Start().Equal(second.StartUTC) || !ranges[0].End().Equal(end) {
		t.Fatalf("full slot removal changed other selected instants: %v", ranges)
	}

	if err := editor.RemoveRange(ranges[0]); err != nil {
		t.Fatal(err)
	}
	if !editor.HadSubmission() || len(editor.Ranges()) != 0 {
		t.Fatal("empty edit should retain the distinction from a new editor")
	}
	if _, _, err := editor.Submission(); !errors.Is(err, ErrEmptyAvailabilitySelection) {
		t.Fatalf("empty editor returned %v; want empty editor error", err)
	}
	if err := editor.RemoveRange(ranges[0]); !errors.Is(err, ErrAvailabilityRangeNotFound) {
		t.Fatalf("removing a missing range = %v", err)
	}
	if len(submission.Ranges) != 1 || !submission.Ranges[0].Start.Equal(start) || !submission.Ranges[0].End.Equal(end) {
		t.Fatal("editor edits modified the source submission")
	}
}

func TestAvailabilityEditorPreservesPastAndChangesTimeZone(t *testing.T) {
	pastStart := time.Date(2029, time.January, 1, 9, 0, 0, 0, time.UTC)
	pastEnd := pastStart.Add(15 * time.Minute)
	futureStart := time.Date(2030, time.January, 1, 10, 0, 0, 0, time.UTC)
	futureEnd := futureStart.Add(time.Hour)
	editor, err := NewAvailabilityEditor(&scheduling.AvailabilitySubmissionDTO{
		UserID:   "user",
		TimeZone: "UTC",
		Ranges: []scheduling.TimeRangeDTO{
			{Start: pastStart, End: pastEnd},
			{Start: futureStart, End: futureEnd},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := editor.SetTimeZone("Asia/Kathmandu"); err != nil {
		t.Fatal(err)
	}
	if err := editor.SetTimeZone("Local"); !errors.Is(err, ErrInvalidTimeZone) {
		t.Fatalf("invalid time zone = %v", err)
	}
	if editor.TimeZone() != "Asia/Kathmandu" {
		t.Fatal("invalid time zone changed the editor")
	}

	zone, availability, err := editor.Submission()
	if err != nil || zone != "Asia/Kathmandu" {
		t.Fatalf("submission = %s, %v", zone, err)
	}
	ranges := availability.Ranges()
	if len(ranges) != 2 || !ranges[0].Start().Equal(pastStart) || !ranges[0].End().Equal(pastEnd) ||
		!ranges[1].Start().Equal(futureStart) || !ranges[1].End().Equal(futureEnd) {
		t.Fatalf("time zone change changed UTC ranges: %v", ranges)
	}

	pastSlots, err := GenerateTimeSlots(LocalDate{2029, time.January, 1}, "Asia/Kathmandu", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var partiallySelected TimeSlot
	for _, slot := range pastSlots {
		state, err := editor.Selection(slot)
		if err != nil {
			t.Fatal(err)
		}
		if state == SlotPartiallySelected {
			partiallySelected = slot
			break
		}
	}

	if err := editor.ToggleSlot(partiallySelected, futureStart); !errors.Is(err, ErrPastAvailabilitySlot) {
		t.Fatalf("adding a past partial slot = %v", err)
	}
	if !editor.Ranges()[0].Start().Equal(pastStart) || !editor.Ranges()[0].End().Equal(pastEnd) {
		t.Fatal("rejected selection changed past availability")
	}
}

func TestAvailabilityEditorMultiDateAndRepeatedDSTSlots(t *testing.T) {
	editor, err := NewAvailabilityEditor(nil)
	if err != nil || editor.HadSubmission() {
		t.Fatalf("new editor = %v, %v", editor, err)
	}
	if err := editor.SetTimeZone("America/Toronto"); err != nil {
		t.Fatal(err)
	}

	slots, err := GenerateTimeSlots(LocalDate{2026, time.November, 1}, "America/Toronto", time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	var repeated []TimeSlot
	for _, slot := range slots {
		if slot.LocalStart.Hour() == 1 && slot.LocalStart.Minute() == 30 {
			repeated = append(repeated, slot)
		}
	}
	if len(repeated) != 2 {
		t.Fatal("expected two repeated slots")
	}

	for _, slot := range repeated {
		if err := editor.ToggleSlot(slot, slot.StartUTC); err != nil {
			t.Fatal(err)
		}
	}

	nextDay, err := GenerateTimeSlots(LocalDate{2026, time.November, 2}, "America/Toronto", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := editor.ToggleSlot(nextDay[0], nextDay[0].StartUTC); err != nil {
		t.Fatal(err)
	}
	if len(editor.Ranges()) != 3 {
		t.Fatalf("distinct dates and repeated slots were not retained: %v", editor.Ranges())
	}

	if err := editor.ToggleSlot(repeated[0], repeated[0].StartUTC.Add(time.Hour)); err != nil {
		t.Fatalf("removing a fully selected past slot: %v", err)
	}
	state, err := editor.Selection(repeated[1])
	if err != nil || state != SlotFullySelected {
		t.Fatalf("removing one repeated slot changed the other: %v, %v", state, err)
	}

	invalidSlot := repeated[1]
	invalidSlot.StartUTC = invalidSlot.StartUTC.Add(time.Minute)
	invalidSlot.EndUTC = invalidSlot.EndUTC.Add(time.Minute)
	if err := editor.ToggleSlot(invalidSlot, invalidSlot.StartUTC); !errors.Is(err, ErrInvalidAvailabilitySlot) {
		t.Fatalf("off-grid slot = %v", err)
	}
}

func TestAvailabilityEditorMergesAndSplitsAcrossMidnight(t *testing.T) {
	editor, err := NewAvailabilityEditor(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := editor.Submission(); !errors.Is(err, ErrEmptyAvailabilitySelection) {
		t.Fatalf("new empty editor = %v", err)
	}
	if err := editor.SetTimeZone("UTC"); err != nil {
		t.Fatal(err)
	}

	firstDate, err := GenerateTimeSlots(LocalDate{2030, time.January, 1}, "UTC", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	secondDate, err := GenerateTimeSlots(LocalDate{2030, time.January, 2}, "UTC", time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	selected := []TimeSlot{firstDate[47], secondDate[0], secondDate[1]}
	for _, slot := range selected {
		if err := editor.ToggleSlot(slot, slot.StartUTC); err != nil {
			t.Fatal(err)
		}
	}

	ranges := editor.Ranges()
	if len(ranges) != 1 || !ranges[0].Start().Equal(selected[0].StartUTC) || !ranges[0].End().Equal(selected[2].EndUTC) {
		t.Fatalf("adjacent slots did not merge across midnight: %v", ranges)
	}

	if err := editor.ToggleSlot(selected[1], selected[1].StartUTC); err != nil {
		t.Fatal(err)
	}
	ranges = editor.Ranges()
	if len(ranges) != 2 || !ranges[0].Start().Equal(selected[0].StartUTC) ||
		!ranges[0].End().Equal(selected[0].EndUTC) || !ranges[1].Start().Equal(selected[2].StartUTC) ||
		!ranges[1].End().Equal(selected[2].EndUTC) {
		t.Fatalf("removing a middle slot did not preserve both sides: %v", ranges)
	}

	ranges[0] = scheduling.TimeRange{}
	if len(editor.Ranges()) != 2 || !editor.Ranges()[0].IsValid() {
		t.Fatal("changing returned ranges modified the editor")
	}
}

func TestAvailabilityEditorRejectsInvalidExistingSubmission(t *testing.T) {
	start := time.Date(2030, time.January, 1, 9, 0, 0, 0, time.UTC)
	for _, submission := range []scheduling.AvailabilitySubmissionDTO{
		{UserID: "user", TimeZone: "UTC"},
		{UserID: "user", TimeZone: "Local", Ranges: []scheduling.TimeRangeDTO{{Start: start, End: start.Add(time.Hour)}}},
		{UserID: "user", TimeZone: "UTC", Ranges: []scheduling.TimeRangeDTO{{Start: start, End: start}}},
	} {
		if _, err := NewAvailabilityEditor(&submission); err == nil {
			t.Fatalf("invalid submission accepted: %+v", submission)
		}
	}
}

func TestAvailabilityEditorSelectionAndToggleValidation(t *testing.T) {
	editor, err := NewAvailabilityEditor(nil)
	if err != nil {
		t.Fatal(err)
	}

	date := LocalDate{Year: 2030, Month: time.January, Day: 1}
	slots, err := GenerateTimeSlots(date, "UTC", time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := editor.Selection(slots[0]); !errors.Is(err, ErrInvalidTimeZone) {
		t.Fatalf("selection without a time zone = %v", err)
	}

	if err := editor.SetTimeZone("UTC"); err != nil {
		t.Fatal(err)
	}

	invalidSlot := slots[0]
	invalidSlot.EndUTC = invalidSlot.StartUTC
	if _, err := editor.Selection(invalidSlot); !errors.Is(err, ErrInvalidAvailabilitySlot) {
		t.Fatalf("selection with empty interval = %v", err)
	}

	invalidSlot.EndUTC = invalidSlot.StartUTC.Add(15 * time.Minute)
	if _, err := editor.Selection(invalidSlot); !errors.Is(err, ErrInvalidAvailabilitySlot) {
		t.Fatalf("selection with wrong duration = %v", err)
	}

	offGridSlot := slots[0]
	offGridSlot.StartUTC = offGridSlot.StartUTC.Add(time.Minute)
	offGridSlot.EndUTC = offGridSlot.EndUTC.Add(time.Minute)
	state, err := editor.Selection(offGridSlot)
	if err != nil || state != SlotUnselected {
		t.Fatalf("read-only selection = %v, %v; want unselected", state, err)
	}

	if err := editor.ToggleSlot(offGridSlot, offGridSlot.StartUTC); !errors.Is(err, ErrInvalidAvailabilitySlot) {
		t.Fatalf("off-grid toggle = %v", err)
	}

	if err := editor.SetTimeZone("Asia/Kathmandu"); err != nil {
		t.Fatal(err)
	}
	if err := editor.ToggleSlot(slots[0], slots[0].StartUTC); !errors.Is(err, ErrInvalidAvailabilitySlot) {
		t.Fatalf("stale slot after time zone change = %v", err)
	}
	if len(editor.Ranges()) != 0 {
		t.Fatal("invalid interactions changed the editor")
	}
}

func TestInputStateManagerLifecycleAndIsolation(t *testing.T) {
	manager := NewInputStateManager()
	firstKey := InputKey{GroupID: "group-a", UserID: "user-a"}
	otherUser := InputKey{GroupID: "group-a", UserID: "user-b"}
	otherGroup := InputKey{GroupID: "group-b", UserID: "user-a"}
	initial := InputState{Operation: "availability", Step: "date", SessionID: "session-a"}

	first, err := manager.Start(firstKey, initial)
	if err != nil || first.FlowID == "" {
		t.Fatalf("start = %+v, %v", first, err)
	}
	if _, err := manager.Start(firstKey, initial); !errors.Is(err, ErrInputAlreadyActive) {
		t.Fatalf("starting a second flow = %v", err)
	}
	if _, err := manager.Start(otherUser, initial); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(otherGroup, initial); err != nil {
		t.Fatal(err)
	}

	stored, err := manager.Get(firstKey)
	if err != nil || stored.FlowID != first.FlowID {
		t.Fatalf("stored flow = %+v, %v", stored, err)
	}

	replacement, err := manager.Replace(firstKey, first.FlowID, InputState{Operation: "rename", SessionID: "session-b"})
	if err != nil || replacement.FlowID == first.FlowID {
		t.Fatalf("replace = %+v, %v", replacement, err)
	}
	if _, err := manager.Replace(firstKey, first.FlowID, initial); !errors.Is(err, ErrInputOutdated) {
		t.Fatalf("outdated replacement = %v", err)
	}
	if err := manager.Remove(firstKey, first.FlowID); !errors.Is(err, ErrInputOutdated) {
		t.Fatalf("outdated removal = %v", err)
	}
	if err := manager.Remove(firstKey, replacement.FlowID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Get(firstKey); !errors.Is(err, ErrInputNotFound) {
		t.Fatalf("removed state = %v", err)
	}
	if _, err := manager.Get(otherUser); err != nil {
		t.Fatalf("another user's state was removed: %v", err)
	}
	if _, err := manager.Get(otherGroup); err != nil {
		t.Fatalf("another group's state was removed: %v", err)
	}

	freshManager := NewInputStateManager()
	if _, err := freshManager.Get(otherUser); !errors.Is(err, ErrInputNotFound) {
		t.Fatalf("new manager retained input state: %v", err)
	}
}

func TestInputStateManagerExpirationAndReplyCorrelation(t *testing.T) {
	manager := NewInputStateManager()
	now := time.Date(2030, time.January, 1, 12, 0, 0, 0, time.UTC)
	manager.now = func() time.Time { return now }
	key := InputKey{GroupID: "group", UserID: "user"}
	state, err := manager.Start(key, InputState{
		Operation:       "title",
		Step:            "title input",
		PromptMessageID: 123,
	})
	if err != nil {
		t.Fatal(err)
	}

	now = now.Add(29 * time.Minute)
	if _, err := manager.GetForReply(key, 124); !errors.Is(err, ErrInputReplyMismatch) {
		t.Fatalf("reply to another prompt = %v", err)
	}
	if _, err := manager.GetForReply(key, 0); !errors.Is(err, ErrInputReplyMismatch) {
		t.Fatalf("reply without a prompt = %v", err)
	}
	if _, err := manager.Get(key); err != nil {
		t.Fatal(err)
	}

	now = now.Add(time.Minute)
	if _, err := manager.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatalf("invalid replies or read extended timeout: %v", err)
	}

	state, err = manager.Start(key, InputState{Operation: "title", PromptMessageID: 123})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(29 * time.Minute)
	state, err = manager.GetForReply(key, 123)
	if err != nil || !state.LastActivity.Equal(now) {
		t.Fatalf("valid reply = %+v, %v", state, err)
	}

	now = now.Add(29 * time.Minute)
	state.Step = "confirm"
	state.PromptMessageID = 456
	state, err = manager.Update(key, state.FlowID, state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.GetForReply(key, 123); !errors.Is(err, ErrInputReplyMismatch) {
		t.Fatalf("reply to previous prompt = %v", err)
	}

	now = now.Add(30 * time.Minute)
	if removed := manager.PruneExpired(); removed != 1 {
		t.Fatalf("pruned %d expired states, want 1", removed)
	}
	if err := manager.Remove(key, state.FlowID); !errors.Is(err, ErrInputNotFound) {
		t.Fatalf("remove expired flow = %v", err)
	}
}

func TestInputStateManagerSessionAndGroupInvalidation(t *testing.T) {
	manager := NewInputStateManager()
	firstKey := InputKey{GroupID: "group-a", UserID: "user-a"}
	secondKey := InputKey{GroupID: "group-a", UserID: "user-b"}
	otherGroup := InputKey{GroupID: "group-b", UserID: "user-a"}
	first, err := manager.Start(firstKey, InputState{Operation: "edit", SessionID: "session-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(secondKey, InputState{Operation: "edit", SessionID: "session-a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(otherGroup, InputState{Operation: "edit", SessionID: "session-a"}); err != nil {
		t.Fatal(err)
	}

	first.SessionID = "session-b"
	if _, err := manager.Update(firstKey, first.FlowID, first); !errors.Is(err, ErrInputOutdated) {
		t.Fatalf("retargeting an active flow = %v", err)
	}
	if removed := manager.InvalidateSession("group-a", "session-a"); removed != 2 {
		t.Fatalf("invalidated %d states, want 2", removed)
	}
	if _, err := manager.Get(otherGroup); err != nil {
		t.Fatalf("invalidation affected another group: %v", err)
	}
	if removed := manager.ClearGroup("group-b"); removed != 1 {
		t.Fatalf("cleared %d states, want 1", removed)
	}
}

func TestInputStateManagerConcurrentStarts(t *testing.T) {
	manager := NewInputStateManager()
	key := InputKey{GroupID: "group", UserID: "user"}
	const attempts = 20
	results := make(chan error, attempts)
	var workers sync.WaitGroup

	for index := 0; index < attempts; index++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			_, err := manager.Start(key, InputState{Operation: "title"})
			results <- err
		}()
	}

	workers.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, ErrInputAlreadyActive) {
			t.Fatalf("unexpected start error: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("got %d successful starts, want 1", successes)
	}
}

func TestInputStateManagerOwnsAvailabilityEditor(t *testing.T) {
	manager := NewInputStateManager()
	key := InputKey{GroupID: "group", UserID: "user"}
	state, err := manager.Start(key, InputState{Operation: "availability", SessionID: "session"})
	if err != nil {
		t.Fatal(err)
	}

	err = manager.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		if data != nil {
			t.Fatal("new flow unexpectedly has data")
		}

		editor, err := NewAvailabilityEditor(nil)
		if err != nil {
			return nil, err
		}
		if err := editor.SetTimeZone("UTC"); err != nil {
			return nil, err
		}

		return editor, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := manager.Get(key)
	if err != nil || snapshot.data != nil {
		t.Fatalf("metadata snapshot exposed flow data: %+v, %v", snapshot, err)
	}

	snapshot.Step = "calendar"
	state, err = manager.Update(key, state.FlowID, snapshot)
	if err != nil {
		t.Fatal(err)
	}

	slots, err := GenerateTimeSlots(LocalDate{2030, time.January, 1}, "UTC", time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	const attempts = 20
	results := make(chan error, attempts)
	var workers sync.WaitGroup
	for index := 0; index < attempts; index++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			results <- manager.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
				editor, ok := data.(*AvailabilityEditor)
				if !ok {
					return data, errors.New("missing availability editor")
				}

				if err := editor.ToggleSlot(slots[0], slots[0].StartUTC); err != nil {
					return data, err
				}

				return editor, nil
			})
		}()
	}
	workers.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}

	err = manager.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		editor, ok := data.(*AvailabilityEditor)
		if !ok || editor.TimeZone() != "UTC" || len(editor.Ranges()) != 0 {
			t.Errorf("editor lost or concurrent toggles were not serialized")
		}

		return data, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	called := false
	err = manager.UpdateData(key, "outdated", func(data InputFlowData) (InputFlowData, error) {
		called = true
		return data, nil
	})
	if !errors.Is(err, ErrInputOutdated) || called {
		t.Fatalf("outdated flow accessed data: %v", err)
	}

	if _, err := manager.Replace(key, state.FlowID, InputState{Operation: "rename"}); err != nil {
		t.Fatal(err)
	}
	if err := manager.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		t.Fatal("old flow accessed replacement data")
		return data, nil
	}); !errors.Is(err, ErrInputOutdated) {
		t.Fatalf("replaced flow data access = %v", err)
	}
}

type testRuntimeChats struct {
	mutex  sync.Mutex
	groups map[int64]ChatGroup
}

func (repository *testRuntimeChats) RegisterChat(ctx context.Context, chatID int64) (ChatGroup, error) {
	repository.mutex.Lock()
	defer repository.mutex.Unlock()

	if group, ok := repository.groups[chatID]; ok {
		return group, nil
	}
	group := ChatGroup{GroupID: "telegram:" + strconv.FormatInt(chatID, 10), CurrentChatID: chatID}
	repository.groups[chatID] = group
	return group, nil
}

func (repository *testRuntimeChats) FindByChatID(ctx context.Context, chatID int64) (ChatGroup, error) {
	repository.mutex.Lock()
	defer repository.mutex.Unlock()

	group, ok := repository.groups[chatID]
	if !ok {
		return ChatGroup{}, ErrChatNotFound
	}
	return group, nil
}

func (repository *testRuntimeChats) FindByGroupID(ctx context.Context, groupID string) (ChatGroup, error) {
	repository.mutex.Lock()
	defer repository.mutex.Unlock()

	for _, group := range repository.groups {
		if group.GroupID == groupID {
			return group, nil
		}
	}
	return ChatGroup{}, ErrChatNotFound
}

func (repository *testRuntimeChats) MigrateChat(ctx context.Context, oldChatID, newChatID int64) (ChatGroup, error) {
	repository.mutex.Lock()
	defer repository.mutex.Unlock()

	group, ok := repository.groups[oldChatID]
	if !ok {
		return ChatGroup{}, ErrChatNotFound
	}
	if existing, ok := repository.groups[newChatID]; ok && existing.GroupID != group.GroupID {
		return ChatGroup{}, ErrChatMappingConflict
	}
	if group.CurrentChatID != oldChatID && group.CurrentChatID != newChatID {
		return ChatGroup{}, ErrChatMappingConflict
	}
	group.CurrentChatID = newChatID
	repository.groups[oldChatID] = group
	repository.groups[newChatID] = group
	return group, nil
}

func (*testRuntimeChats) SetLanguage(context.Context, string, Language) error { return nil }
func (*testRuntimeChats) SetNotificationMode(context.Context, string, NotificationMode) error {
	return nil
}

func TestUpdateExecutorOrderingBackpressureAndDeduplication(t *testing.T) {
	started := make(chan int64, 8)
	releaseFirst := make(chan struct{})
	releaseOther := make(chan struct{})
	executor := newUpdateExecutor(2, 3, 4, func(ctx context.Context, groupID string, update *models.Update) {
		started <- update.ID
		switch update.ID {
		case 1:
			<-releaseFirst
		case 3:
			<-releaseOther
		}
	})

	ctx := context.Background()
	if err := executor.submit(ctx, "a", &models.Update{ID: 1}); err != nil {
		t.Fatal(err)
	}
	if got := awaitUpdateID(t, started); got != 1 {
		t.Fatalf("first update = %d", got)
	}
	if err := executor.submit(ctx, "a", &models.Update{ID: 2}); err != nil {
		t.Fatal(err)
	}
	if err := executor.submit(ctx, "b", &models.Update{ID: 3}); err != nil {
		t.Fatal(err)
	}
	if got := awaitUpdateID(t, started); got != 3 {
		t.Fatalf("independent group did not progress: %d", got)
	}

	if err := executor.submit(ctx, "a", &models.Update{ID: 1}); err != nil {
		t.Fatalf("duplicate should not block on capacity: %v", err)
	}
	admission := make(chan error, 1)
	go func() { admission <- executor.submit(ctx, "c", &models.Update{ID: 4}) }()
	select {
	case err := <-admission:
		t.Fatalf("full executor did not apply backpressure: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	close(releaseOther)
	select {
	case err := <-admission:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("admission did not resume")
	}
	if got := awaitUpdateID(t, started); got != 4 {
		t.Fatalf("update %d ran while group a was blocked", got)
	}

	close(releaseFirst)
	if got := awaitUpdateID(t, started); got != 2 {
		t.Fatalf("group a order = %d", got)
	}
	shutdownContext, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := executor.shutdown(shutdownContext); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-started:
		t.Fatalf("duplicate was processed: %d", got)
	default:
	}
	if len(executor.queues) != 0 || len(executor.inFlight) != 0 {
		t.Fatal("executor retained inactive group resources")
	}
}

func TestUpdateExecutorShutdownCancelsAndDiscards(t *testing.T) {
	started := make(chan int64, 2)
	executor := newUpdateExecutor(1, 2, 2, func(ctx context.Context, groupID string, update *models.Update) {
		started <- update.ID
		<-ctx.Done()
	})
	if err := executor.submit(context.Background(), "group", &models.Update{ID: 1}); err != nil {
		t.Fatal(err)
	}
	awaitUpdateID(t, started)
	if err := executor.submit(context.Background(), "group", &models.Update{ID: 2}); err != nil {
		t.Fatal(err)
	}

	shutdownContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := executor.shutdown(shutdownContext); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown = %v", err)
	}
	select {
	case updateID := <-started:
		t.Fatalf("discarded update ran: %d", updateID)
	default:
	}
	if err := executor.submit(context.Background(), "group", &models.Update{ID: 3}); !errors.Is(err, ErrExecutorStopped) {
		t.Fatalf("admission after shutdown = %v", err)
	}
}

func awaitUpdateID(t *testing.T, updates <-chan int64) int64 {
	t.Helper()
	select {
	case updateID := <-updates:
		return updateID
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for update")
		return 0
	}
}

func TestOrderedPollingAdmissionAndMigration(t *testing.T) {
	requests := make(chan int64, 4)
	firstBatch := `{"ok":true,"result":[
		{"update_id":3,"message":{"message_id":3,"date":1,"chat":{"id":-1011,"type":"supergroup"},"migrate_from_chat_id":-11}},
		{"update_id":1,"message":{"message_id":1,"date":1,"chat":{"id":-11,"type":"group"},"text":"ordinary conversation"}},
		{"update_id":2,"message":{"message_id":2,"date":1,"chat":{"id":-11,"type":"group"},"migrate_to_chat_id":-1011}},
		{"update_id":4,"callback_query":{"id":"callback-1","from":{"id":10,"is_bot":false,"first_name":"User"},"chat_instance":"chat","data":"old","message":{"message_id":4,"date":1,"chat":{"id":-1011,"type":"supergroup"}}}}
	]}`

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var payload struct {
			Offset         int64    `json:"offset"`
			AllowedUpdates []string `json:"allowed_updates"`
		}
		decoder := json.NewDecoder(request.Body)
		if err := decoder.Decode(&payload); err != nil {
			t.Errorf("decode polling request: %v", err)
			return
		}
		requests <- payload.Offset
		if len(payload.AllowedUpdates) != 4 {
			t.Errorf("required update types not configured: %v", payload.AllowedUpdates)
		}
		if payload.Offset == 0 {
			_, _ = io.WriteString(writer, firstBatch)
			return
		}
		<-request.Context().Done()
	}))
	defer server.Close()

	chats := &testRuntimeChats{groups: make(map[int64]ChatGroup)}
	runtime := &Runtime{
		chats:  chats,
		poller: &updatePoller{client: server.Client(), endpoint: server.URL},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	started := make(chan int64, 4)
	groupIDs := make(chan string, 4)
	release := make(chan struct{})
	executor := newUpdateExecutor(1, 1, 4, func(ctx context.Context, groupID string, update *models.Update) {
		groupIDs <- groupID
		started <- update.ID
		if update.ID == 2 {
			<-release
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- runtime.receive(ctx, executor) }()

	if offset := awaitUpdateID(t, requests); offset != 0 {
		t.Fatalf("initial offset = %d", offset)
	}
	if updateID := awaitUpdateID(t, started); updateID != 2 {
		t.Fatalf("first admitted update = %d", updateID)
	}
	if groupID := <-groupIDs; groupID != "telegram:-11" {
		t.Fatalf("migration used group %q", groupID)
	}
	select {
	case offset := <-requests:
		t.Fatalf("polling advanced to %d before queue admission", offset)
	case <-time.After(30 * time.Millisecond):
	}

	close(release)
	for _, expected := range []int64{3, 4} {
		if updateID := awaitUpdateID(t, started); updateID != expected {
			t.Fatalf("got update %d, want %d", updateID, expected)
		}
		if groupID := <-groupIDs; groupID != "telegram:-11" {
			t.Fatalf("update %d used group %q", expected, groupID)
		}
	}
	if offset := awaitUpdateID(t, requests); offset != 5 {
		t.Fatalf("next polling offset = %d, want 5", offset)
	}

	group, err := chats.FindByChatID(ctx, -11)
	if err != nil || group.CurrentChatID != -1011 {
		t.Fatalf("migrated mapping = %+v, %v", group, err)
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("polling cancellation = %v", err)
	}
	shutdownContext, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if err := executor.shutdown(shutdownContext); err != nil {
		t.Fatal(err)
	}
}

func TestDevelopmentRuntimeResponsesUseTelegramClient(t *testing.T) {
	requests := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := request.ParseMultipartForm(1024 * 1024); err != nil {
			t.Errorf("parse telegram request: %v", err)
			return
		}
		if strings.HasSuffix(request.URL.Path, "/answerCallbackQuery") {
			requests <- "callback:" + request.FormValue("callback_query_id")
			_, _ = io.WriteString(writer, `{"ok":true,"result":true}`)
			return
		}
		if strings.HasSuffix(request.URL.Path, "/sendMessage") {
			requests <- "message:" + request.FormValue("chat_id")
			_, _ = io.WriteString(writer, `{"ok":true,"result":{"message_id":1,"date":1,"chat":{"id":42,"type":"private"}}}`)
		}
	}))
	defer server.Close()

	messenger, err := bot.New("1:test", bot.WithSkipGetMe(), bot.WithServerURL(server.URL), bot.WithHTTPClient(time.Second, server.Client()))
	if err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{messenger: messenger, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	runtime.handleUpdate(context.Background(), "callback:query", &models.Update{
		CallbackQuery: &models.CallbackQuery{ID: "query"},
	})
	runtime.handleUpdate(context.Background(), "private:42", &models.Update{
		Message: &models.Message{Chat: models.Chat{ID: 42, Type: models.ChatTypePrivate}, Text: "/start"},
	})

	for _, expected := range []string{"callback:query", "message:42"} {
		select {
		case request := <-requests:
			if request != expected {
				t.Fatalf("request = %q, want %q", request, expected)
			}
		case <-time.After(time.Second):
			t.Fatal("telegram API request was not made")
		}
	}
}

func TestPollingStopsAtConflictingMigration(t *testing.T) {
	requests := make(chan int64, 2)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var payload struct {
			Offset int64 `json:"offset"`
		}
		decoder := json.NewDecoder(request.Body)
		if err := decoder.Decode(&payload); err != nil {
			t.Errorf("decode polling request: %v", err)
			return
		}
		requests <- payload.Offset
		_, _ = io.WriteString(writer, `{"ok":true,"result":[
			{"update_id":1,"message":{"message_id":1,"date":1,"chat":{"id":42,"type":"private"},"text":"/start"}},
			{"update_id":2,"message":{"message_id":2,"date":1,"chat":{"id":-1,"type":"group"},"migrate_to_chat_id":-2}},
			{"update_id":3,"message":{"message_id":3,"date":1,"chat":{"id":43,"type":"private"},"text":"/start"}}
		]}`)
	}))
	defer server.Close()

	chats := &testRuntimeChats{groups: make(map[int64]ChatGroup)}
	if _, err := chats.RegisterChat(context.Background(), -1); err != nil {
		t.Fatal(err)
	}
	if _, err := chats.RegisterChat(context.Background(), -2); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	runtime := &Runtime{
		chats:  chats,
		poller: &updatePoller{client: server.Client(), endpoint: server.URL},
		logger: slog.New(slog.NewTextHandler(&logs, nil)),
	}
	processed := make(chan int64, 2)
	executor := newUpdateExecutor(1, 2, 4, func(ctx context.Context, groupID string, update *models.Update) {
		processed <- update.ID
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := runtime.receive(ctx, executor)
	if !errors.Is(err, ErrChatMappingConflict) {
		t.Fatalf("conflicting migration = %v", err)
	}
	if !strings.Contains(logs.String(), "telegram migration mapping failed") {
		t.Fatal("migration failure was not clearly logged")
	}
	if offset := awaitUpdateID(t, requests); offset != 0 {
		t.Fatalf("initial polling offset = %d", offset)
	}
	if err := executor.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if updateID := awaitUpdateID(t, processed); updateID != 1 {
		t.Fatalf("previously admitted update = %d", updateID)
	}
	if len(processed) != 0 || len(requests) != 0 {
		t.Fatal("polling or processing advanced past the failed migration")
	}
}

func TestPollingRateLimitDoesNotExposeToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(writer, `{"ok":false,"error_code":429,"description":"secret-token","parameters":{"retry_after":3}}`)
	}))
	defer server.Close()

	poller := &updatePoller{client: server.Client(), endpoint: server.URL + "/secret-token"}
	_, err := poller.getUpdates(context.Background(), 0)
	var apiError *pollingError
	if !errors.As(err, &apiError) || apiError.status != 429 || apiError.retryAfter != 3*time.Second {
		t.Fatalf("rate limit error = %v", err)
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatal("polling error exposed a token")
	}
}

func TestRuntimeRunWithTelegramHTTP(t *testing.T) {
	responses := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case strings.HasSuffix(request.URL.Path, "/getUpdates"):
			var payload struct {
				Offset int64 `json:"offset"`
			}
			decoder := json.NewDecoder(request.Body)
			if err := decoder.Decode(&payload); err != nil {
				t.Errorf("decode polling request: %v", err)
				return
			}
			if payload.Offset == 0 {
				_, _ = io.WriteString(writer, `{"ok":true,"result":[
					{"update_id":1,"message":{"message_id":1,"date":1,"chat":{"id":-10,"type":"group"},"text":"/start"}},
					{"update_id":2,"message":{"message_id":2,"date":1,"chat":{"id":42,"type":"private"},"text":"/start"}},
					{"update_id":3,"callback_query":{"id":"query","from":{"id":10,"is_bot":false,"first_name":"User"},"chat_instance":"chat","data":"old","message":{"message_id":3,"date":1,"chat":{"id":-10,"type":"group"}}}}
				]}`)
				return
			}
			<-request.Context().Done()
		case strings.HasSuffix(request.URL.Path, "/answerCallbackQuery"):
			responses <- "callback"
			_, _ = io.WriteString(writer, `{"ok":true,"result":true}`)
		case strings.HasSuffix(request.URL.Path, "/sendMessage"):
			if err := request.ParseMultipartForm(1024 * 1024); err != nil {
				t.Errorf("parse telegram request: %v", err)
				return
			}
			responses <- "message:" + request.FormValue("chat_id")
			_, _ = io.WriteString(writer, `{"ok":true,"result":{"message_id":1,"date":1,"chat":{"id":42,"type":"private"}}}`)
		}
	}))
	defer server.Close()

	messenger, err := bot.New("1:test", bot.WithSkipGetMe(), bot.WithServerURL(server.URL), bot.WithHTTPClient(time.Second, server.Client()))
	if err != nil {
		t.Fatal(err)
	}
	chats := &testRuntimeChats{groups: make(map[int64]ChatGroup)}
	lookup := &testMemberLookup{members: map[int64]*models.ChatMember{
		1:  testMember(models.ChatMemberTypeAdministrator, false),
		10: testMember(models.ChatMemberTypeMember, false),
	}}
	runtime := &Runtime{
		chats:     chats,
		messenger: messenger,
		poller:    &updatePoller{client: server.Client(), endpoint: server.URL + "/getUpdates"},
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		authorizer: &authorizer{
			chats:   chats,
			members: lookup,
			botID:   1,
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- runtime.Run(ctx) }()

	received := make(map[string]bool)
	for index := 0; index < 2; index++ {
		select {
		case response := <-responses:
			received[response] = true
		case <-time.After(2 * time.Second):
			t.Fatal("development runtime did not send expected responses")
		}
	}
	if !received["callback"] || !received["message:42"] {
		t.Fatalf("unexpected runtime responses: %v", received)
	}

	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("runtime shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runtime did not shut down")
	}

	select {
	case response := <-responses:
		t.Fatalf("group scheduling response was exposed prematurely: %s", response)
	default:
	}
	if len(lookup.calls) != 2 || lookup.calls[0].UserID != 1 || lookup.calls[1].UserID != 10 {
		t.Fatalf("callback did not verify the bot and sender: %+v", lookup.calls)
	}
}

func TestUpdateExecutorRecentDeduplicationIsBounded(t *testing.T) {
	started := make(chan int64, 4)
	releaseSecond := make(chan struct{})
	executor := newUpdateExecutor(1, 1, 1, func(ctx context.Context, groupID string, update *models.Update) {
		started <- update.ID
		if update.ID == 2 {
			<-releaseSecond
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := executor.submit(ctx, "group", &models.Update{ID: 1}); err != nil {
		t.Fatal(err)
	}
	if got := awaitUpdateID(t, started); got != 1 {
		t.Fatalf("first update = %d", got)
	}
	if err := executor.submit(ctx, "group", &models.Update{ID: 2}); err != nil {
		t.Fatal(err)
	}
	if got := awaitUpdateID(t, started); got != 2 {
		t.Fatalf("second update = %d", got)
	}
	if err := executor.submit(ctx, "group", &models.Update{ID: 1}); err != nil {
		t.Fatalf("recent duplicate was not suppressed: %v", err)
	}

	close(releaseSecond)
	if err := executor.submit(ctx, "group", &models.Update{ID: 3}); err != nil {
		t.Fatal(err)
	}
	if got := awaitUpdateID(t, started); got != 3 {
		t.Fatalf("third update = %d", got)
	}
	if err := executor.submit(ctx, "group", &models.Update{ID: 1}); err != nil {
		t.Fatal(err)
	}
	if got := awaitUpdateID(t, started); got != 1 {
		t.Fatalf("evicted update did not run again: %d", got)
	}
	if err := executor.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRateLimitRetryIsBounded(t *testing.T) {
	attempts := 0
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err := retryRateLimit(ctx, func() error {
		attempts++
		if attempts == 1 {
			return &bot.TooManyRequestsError{RetryAfter: 1}
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("rate limit retry: %d attempts, %v", attempts, err)
	}

	attempts = 0
	permanentError := errors.New("permanent error")
	err = retryRateLimit(ctx, func() error {
		attempts++
		return permanentError
	})
	if !errors.Is(err, permanentError) || attempts != 1 {
		t.Fatalf("permanent error: %d attempts, %v", attempts, err)
	}

	cancelledContext, stop := context.WithCancel(context.Background())
	stop()
	attempts = 0
	err = retryRateLimit(cancelledContext, func() error {
		attempts++
		return &bot.TooManyRequestsError{RetryAfter: 1}
	})
	if !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Fatalf("cancelled retry: %d attempts, %v", attempts, err)
	}
}

type testMemberLookup struct {
	members map[int64]*models.ChatMember
	errors  map[int64]error
	calls   []bot.GetChatMemberParams
}

func (lookup *testMemberLookup) GetChatMember(
	ctx context.Context,
	params *bot.GetChatMemberParams,
) (*models.ChatMember, error) {
	lookup.calls = append(lookup.calls, *params)
	if err := lookup.errors[params.UserID]; err != nil {
		return nil, err
	}
	return lookup.members[params.UserID], nil
}

func testMember(status models.ChatMemberType, restrictedMember bool) *models.ChatMember {
	member := &models.ChatMember{Type: status}
	switch status {
	case models.ChatMemberTypeOwner:
		member.Owner = &models.ChatMemberOwner{}
	case models.ChatMemberTypeAdministrator:
		member.Administrator = &models.ChatMemberAdministrator{}
	case models.ChatMemberTypeMember:
		member.Member = &models.ChatMemberMember{}
	case models.ChatMemberTypeRestricted:
		member.Restricted = &models.ChatMemberRestricted{IsMember: restrictedMember}
	case models.ChatMemberTypeLeft:
		member.Left = &models.ChatMemberLeft{}
	case models.ChatMemberTypeBanned:
		member.Banned = &models.ChatMemberBanned{}
	}
	return member
}

func testGroupMessage(chatID, userID int64) *models.Update {
	return &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: userID},
		},
	}
}

func TestAuthorizationChecksCurrentMembershipAndAdmin(t *testing.T) {
	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: "telegram:-10", CurrentChatID: -1010},
	}}
	lookup := &testMemberLookup{members: map[int64]*models.ChatMember{
		1:  testMember(models.ChatMemberTypeAdministrator, false),
		20: testMember(models.ChatMemberTypeMember, false),
	}}
	authorization := &authorizer{chats: chats, members: lookup, botID: 1}
	update := testGroupMessage(-10, 20)

	member, err := authorization.authorize(context.Background(), update, false)
	if err != nil || member.GroupID != "telegram:-10" || member.UserID != "telegram:20" || member.ChatID != -1010 {
		t.Fatalf("authorized member = %+v, %v", member, err)
	}
	if len(lookup.calls) != 2 || lookup.calls[0].ChatID != int64(-1010) ||
		lookup.calls[0].UserID != 1 || lookup.calls[1].ChatID != int64(-1010) || lookup.calls[1].UserID != 20 {
		t.Fatalf("membership checks did not use current chat and actual sender: %+v", lookup.calls)
	}

	if _, err := authorization.authorize(context.Background(), update, true); !errors.Is(err, ErrGroupAdminRequired) {
		t.Fatalf("ordinary member changing settings = %v", err)
	}
	for _, status := range []models.ChatMemberType{models.ChatMemberTypeOwner, models.ChatMemberTypeAdministrator} {
		lookup.members[20] = testMember(status, false)
		if _, err := authorization.authorize(context.Background(), update, true); err != nil {
			t.Fatalf("administrator %s rejected: %v", status, err)
		}
	}

	lookup.members[20] = testMember(models.ChatMemberTypeRestricted, true)
	if _, err := authorization.authorize(context.Background(), update, false); err != nil {
		t.Fatalf("restricted current member rejected: %v", err)
	}
	lookup.members[20] = testMember(models.ChatMemberTypeRestricted, false)
	if _, err := authorization.authorize(context.Background(), update, false); !errors.Is(err, ErrGroupMembershipRequired) {
		t.Fatalf("restricted nonmember = %v", err)
	}
	for _, status := range []models.ChatMemberType{models.ChatMemberTypeLeft, models.ChatMemberTypeBanned} {
		lookup.members[20] = testMember(status, false)
		if _, err := authorization.authorize(context.Background(), update, false); !errors.Is(err, ErrGroupMembershipRequired) {
			t.Fatalf("departed status %s = %v", status, err)
		}
	}

	lookup.members[20] = testMember(models.ChatMemberTypeMember, false)
	lookup.members[1] = testMember(models.ChatMemberTypeMember, false)
	if _, err := authorization.authorize(context.Background(), update, false); !errors.Is(err, ErrBotAdminRequired) {
		t.Fatalf("bot without administrator status = %v", err)
	}
	lookup.members[1] = testMember(models.ChatMemberTypeAdministrator, false)
	lookup.errors = map[int64]error{1: errors.New("temporary bot lookup failure")}
	if _, err := authorization.authorize(context.Background(), update, false); !errors.Is(err, ErrAuthorizationUnavailable) {
		t.Fatalf("failed bot membership lookup = %v", err)
	}
	lookup.errors = map[int64]error{20: errors.New("temporary lookup failure")}
	if _, err := authorization.authorize(context.Background(), update, false); !errors.Is(err, ErrAuthorizationUnavailable) {
		t.Fatalf("failed membership lookup = %v", err)
	}
	lookup.errors = nil
	lookup.members[20] = &models.ChatMember{Type: models.ChatMemberTypeRestricted}
	if _, err := authorization.authorize(context.Background(), update, false); !errors.Is(err, ErrAuthorizationUnavailable) {
		t.Fatalf("incomplete membership result = %v", err)
	}
}

func TestAuthorizationRejectsUnsupportedIdentities(t *testing.T) {
	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: "telegram:-10", CurrentChatID: -10},
	}}
	lookup := &testMemberLookup{members: map[int64]*models.ChatMember{}}
	authorization := &authorizer{chats: chats, members: lookup, botID: 1}

	anonymous := testGroupMessage(-10, 20)
	anonymous.Message.SenderChat = &models.Chat{ID: -10, Type: models.ChatTypeGroup}
	botSender := testGroupMessage(-10, 20)
	botSender.Message.From.IsBot = true
	missingSender := testGroupMessage(-10, 20)
	missingSender.Message.From = nil
	privateChat := testGroupMessage(-10, 20)
	privateChat.Message.Chat.Type = models.ChatTypePrivate

	for _, update := range []*models.Update{nil, anonymous, botSender, missingSender, privateChat} {
		if _, err := authorization.authorize(context.Background(), update, false); !errors.Is(err, ErrIdentityUnavailable) {
			t.Fatalf("unsupported identity = %v", err)
		}
	}
	if len(lookup.calls) != 0 {
		t.Fatal("unsupported identities triggered membership lookups")
	}
}

func TestAuthorizationUsesCallbackSender(t *testing.T) {
	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: "telegram:-10", CurrentChatID: -10},
	}}
	lookup := &testMemberLookup{members: map[int64]*models.ChatMember{
		1:  testMember(models.ChatMemberTypeAdministrator, false),
		20: testMember(models.ChatMemberTypeMember, false),
		21: testMember(models.ChatMemberTypeMember, false),
	}}
	authorization := &authorizer{chats: chats, members: lookup, botID: 1}
	update := &models.Update{CallbackQuery: &models.CallbackQuery{
		From: models.User{ID: 20},
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{
			Chat: models.Chat{ID: -10, Type: models.ChatTypeSupergroup},
			From: &models.User{ID: 1, IsBot: true},
		}},
	}}

	member, err := authorization.authorize(context.Background(), update, false)
	if err != nil || member.UserID != "telegram:20" || member.GroupID != "telegram:-10" {
		t.Fatalf("callback sender = %+v, %v", member, err)
	}
	if lookup.calls[len(lookup.calls)-1].UserID != 20 {
		t.Fatal("callback used the message author instead of the callback sender")
	}

	update.CallbackQuery.From.ID = 21
	member, err = authorization.authorize(context.Background(), update, false)
	if err != nil || member.UserID != "telegram:21" {
		t.Fatalf("another current member = %+v, %v", member, err)
	}

	lookup.members[21] = testMember(models.ChatMemberTypeLeft, false)
	if _, err := authorization.authorize(context.Background(), update, false); !errors.Is(err, ErrGroupMembershipRequired) {
		t.Fatalf("departed callback sender = %v", err)
	}
}

func TestSessionErrorMessageHidesInaccessibleAndMissingSessions(t *testing.T) {
	for _, kind := range []scheduling.ErrorKind{scheduling.NotFound, scheduling.Forbidden} {
		err := fmt.Errorf("session lookup: %w", &scheduling.Error{Kind: kind})
		if message := sessionErrorMessage(err); message != "This session is unavailable." {
			t.Fatalf("session error %s = %q", kind, message)
		}
	}

	if message := sessionErrorMessage(errors.New("private internal error")); message != "Unable to complete this action. Please try again." {
		t.Fatalf("unexpected error message = %q", message)
	}
}

func TestAuthorizationUsesTelegramMemberAPI(t *testing.T) {
	type memberRequest struct {
		chatID string
		userID string
	}
	requests := make(chan memberRequest, 2)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !strings.HasSuffix(request.URL.Path, "/getChatMember") {
			t.Errorf("unexpected Telegram method: %s", request.URL.Path)
			return
		}
		if err := request.ParseMultipartForm(1024 * 1024); err != nil {
			t.Errorf("parse membership request: %v", err)
			return
		}

		userID := request.FormValue("user_id")
		requests <- memberRequest{chatID: request.FormValue("chat_id"), userID: userID}
		if userID == "1" {
			_, _ = io.WriteString(writer, `{"ok":true,"result":{"status":"administrator","user":{"id":1,"is_bot":true,"first_name":"Bot"}}}`)
			return
		}
		_, _ = io.WriteString(writer, `{"ok":true,"result":{"status":"restricted","user":{"id":20,"is_bot":false,"first_name":"User"},"is_member":true}}`)
	}))
	defer server.Close()

	client, err := bot.New(
		"1:test",
		bot.WithSkipGetMe(),
		bot.WithServerURL(server.URL),
		bot.WithHTTPClient(time.Second, server.Client()),
	)
	if err != nil {
		t.Fatal(err)
	}

	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: "telegram:-10", CurrentChatID: -1010},
	}}
	authorization := &authorizer{chats: chats, members: client, botID: client.ID()}
	member, err := authorization.authorize(context.Background(), testGroupMessage(-10, 20), false)
	if err != nil || member.ChatID != -1010 {
		t.Fatalf("Telegram membership authorization = %+v, %v", member, err)
	}

	for _, userID := range []string{"1", "20"} {
		select {
		case request := <-requests:
			if request.chatID != "-1010" || request.userID != userID {
				t.Fatalf("membership request = %+v, want current chat and user %s", request, userID)
			}
		case <-time.After(time.Second):
			t.Fatal("Telegram membership lookup was not made")
		}
	}
}

func TestRuntimeAcknowledgesUnauthorizedGroupCallback(t *testing.T) {
	messages := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := request.ParseMultipartForm(1024 * 1024); err != nil {
			t.Errorf("parse callback response: %v", err)
			return
		}
		messages <- request.FormValue("text")
		_, _ = io.WriteString(writer, `{"ok":true,"result":true}`)
	}))
	defer server.Close()

	messenger, err := bot.New(
		"1:test",
		bot.WithSkipGetMe(),
		bot.WithServerURL(server.URL),
		bot.WithHTTPClient(time.Second, server.Client()),
	)
	if err != nil {
		t.Fatal(err)
	}
	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: "telegram:-10", CurrentChatID: -10},
	}}
	lookup := &testMemberLookup{members: map[int64]*models.ChatMember{
		1:  testMember(models.ChatMemberTypeAdministrator, false),
		20: testMember(models.ChatMemberTypeLeft, false),
	}}
	runtime := &Runtime{
		messenger:  messenger,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		authorizer: &authorizer{chats: chats, members: lookup, botID: 1},
	}
	update := &models.Update{CallbackQuery: &models.CallbackQuery{
		ID:   "query",
		From: models.User{ID: 20},
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{
			Chat: models.Chat{ID: -10, Type: models.ChatTypeGroup},
		}},
	}}

	runtime.handleUpdate(context.Background(), "telegram:-10", update)
	select {
	case message := <-messages:
		if message != "You must be a current group member to use this action." {
			t.Fatalf("unauthorized callback message = %q", message)
		}
	case <-time.After(time.Second):
		t.Fatal("unauthorized callback was not acknowledged")
	}
}
