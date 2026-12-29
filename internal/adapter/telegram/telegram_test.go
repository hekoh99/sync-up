package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/hekoh99/sync-up/internal/scheduling"
	"github.com/hekoh99/sync-up/internal/timezone"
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

		return &availabilityFlow{
			editor: editor,
		}, nil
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
				flow, ok := data.(*availabilityFlow)
				if !ok {
					return data, errors.New("missing availability editor")
				}

				if err := flow.editor.ToggleSlot(slots[0], slots[0].StartUTC); err != nil {
					return data, err
				}

				return flow, nil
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
		flow, ok := data.(*availabilityFlow)
		if !ok || flow.editor.TimeZone() != "UTC" || len(flow.editor.Ranges()) != 0 {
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
	mutex               sync.Mutex
	groups              map[int64]ChatGroup
	settingsError       error
	settingWrites       int
	allowEmptyMigration bool
	migrationStarted    chan struct{}
	migrationContinue   chan struct{}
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

func (repository *testRuntimeChats) MigrateChatDiscardingEmptyDuplicate(
	ctx context.Context,
	oldChatID, newChatID int64,
) (ChatGroup, error) {
	if repository.migrationStarted != nil {
		close(repository.migrationStarted)
		select {
		case <-repository.migrationContinue:
		case <-ctx.Done():
			return ChatGroup{}, ctx.Err()
		}
	}

	repository.mutex.Lock()
	defer repository.mutex.Unlock()

	if !repository.allowEmptyMigration {
		return ChatGroup{}, ErrChatMappingConflict
	}

	group, oldExists := repository.groups[oldChatID]
	duplicate, newExists := repository.groups[newChatID]
	if !oldExists || !newExists || group.CurrentChatID != oldChatID ||
		duplicate.CurrentChatID != newChatID {
		return ChatGroup{}, ErrChatMappingConflict
	}

	group.CurrentChatID = newChatID
	repository.groups[oldChatID] = group
	repository.groups[newChatID] = group
	return group, nil
}

func (repository *testRuntimeChats) SetLanguage(_ context.Context, groupID string, language Language) error {
	repository.mutex.Lock()
	defer repository.mutex.Unlock()

	repository.settingWrites++
	if repository.settingsError != nil {
		return repository.settingsError
	}

	for chatID, group := range repository.groups {
		if group.GroupID == groupID {
			group.Language = language
			repository.groups[chatID] = group
		}
	}

	return nil
}

func (repository *testRuntimeChats) SetNotificationMode(
	_ context.Context,
	groupID string,
	mode NotificationMode,
) error {
	repository.mutex.Lock()
	defer repository.mutex.Unlock()

	repository.settingWrites++
	if repository.settingsError != nil {
		return repository.settingsError
	}

	for chatID, group := range repository.groups {
		if group.GroupID == groupID {
			group.NotificationMode = mode
			repository.groups[chatID] = group
		}
	}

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

func TestEmptyDuplicateMigrationReservesWorkAndInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	oldGroup := ChatGroup{
		GroupID:       "telegram:-11",
		CurrentChatID: -11,
	}
	duplicate := ChatGroup{
		GroupID:       "telegram:-100111",
		CurrentChatID: -100111,
	}
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-11:     oldGroup,
			-100111: duplicate,
		},
		allowEmptyMigration: true,
		migrationStarted:    make(chan struct{}),
		migrationContinue:   make(chan struct{}),
	}
	runtime := &Runtime{
		chats:  chats,
		inputs: NewInputStateManager(),
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	processed := make(chan string, 1)
	executor := newUpdateExecutor(1, 4, 4, func(_ context.Context, groupID string, _ *models.Update) {
		processed <- groupID
	})

	migration := &models.Update{
		ID: 1,
		Message: &models.Message{
			Chat: models.Chat{
				ID:   -11,
				Type: models.ChatTypeGroup,
			},
			MigrateToChatID: -100111,
		},
	}

	result := make(chan error, 1)
	go func() {
		result <- runtime.admitMigration(ctx, executor, migration)
	}()

	select {
	case <-chats.migrationStarted:
	case <-ctx.Done():
		t.Fatal("migration did not reserve the duplicate")
	}

	key := InputKey{
		GroupID: duplicate.GroupID,
		UserID:  "user",
	}
	input := InputState{
		Operation: "edit",
	}

	if _, err := runtime.inputs.Start(key, input); !errors.Is(err, errGroupRetired) {
		t.Fatalf("input started during migration: %v", err)
	}

	workResult := make(chan error, 1)
	go func() {
		workResult <- executor.submitInternal(ctx, duplicate.GroupID, func(context.Context) {})
	}()

	select {
	case err := <-workResult:
		t.Fatalf("duplicate accepted work during migration: %v", err)
	default:
	}

	close(chats.migrationContinue)
	if err := <-result; err != nil {
		t.Fatalf("migration admission = %v", err)
	}

	if err := <-workResult; !errors.Is(err, errGroupRetired) {
		t.Fatalf("stale duplicate work was accepted: %v", err)
	}

	if groupID := <-processed; groupID != oldGroup.GroupID {
		t.Fatalf("migration was routed to %q", groupID)
	}

	if err := executor.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestEmptyDuplicateMigrationRejectsActiveInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	duplicateID := "telegram:-100111"
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-11: {
				GroupID:       "telegram:-11",
				CurrentChatID: -11,
			},
			-100111: {
				GroupID:       duplicateID,
				CurrentChatID: -100111,
			},
		},
		allowEmptyMigration: true,
	}
	runtime := &Runtime{
		chats:  chats,
		inputs: NewInputStateManager(),
	}
	executor := newUpdateExecutor(1, 4, 4, func(context.Context, string, *models.Update) {})
	key := InputKey{
		GroupID: duplicateID,
		UserID:  "user",
	}
	input := InputState{
		Operation: "edit",
	}

	if _, err := runtime.inputs.Start(key, input); err != nil {
		t.Fatal(err)
	}

	_, err := runtime.migrateEmptyDuplicate(ctx, executor, -11, -100111)
	if !errors.Is(err, ErrChatMappingConflict) {
		t.Fatalf("migration with active input = %v", err)
	}

	if err := executor.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationWaitsForEarlierDuplicateUpdates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	duplicateID := "telegram:-100111"
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-11: {
				GroupID:       "telegram:-11",
				CurrentChatID: -11,
			},
			-100111: {
				GroupID:       duplicateID,
				CurrentChatID: -100111,
			},
		},
		allowEmptyMigration: true,
	}
	runtime := &Runtime{
		chats:  chats,
		inputs: NewInputStateManager(),
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	started := make(chan struct{})
	release := make(chan struct{})
	processed := make(chan string, 2)
	executor := newUpdateExecutor(1, 4, 4, func(_ context.Context, groupID string, update *models.Update) {
		if update.ID == 1 {
			close(started)
			<-release
		}

		processed <- groupID
	})

	first := &models.Update{
		ID: 1,
		MyChatMember: &models.ChatMemberUpdated{
			Chat: models.Chat{
				ID:   -100111,
				Type: models.ChatTypeSupergroup,
			},
		},
	}

	if err := runtime.admit(ctx, executor, first); err != nil {
		t.Fatal(err)
	}
	<-started

	migration := &models.Update{
		ID: 2,
		Message: &models.Message{
			Chat: models.Chat{
				ID:   -11,
				Type: models.ChatTypeGroup,
			},
			MigrateToChatID: -100111,
		},
	}

	result := make(chan error, 1)
	go func() {
		result <- runtime.admit(ctx, executor, migration)
	}()

	for {
		executor.mutex.Lock()
		_, reserved := executor.reserved[duplicateID]
		changed := executor.changed
		executor.mutex.Unlock()

		if reserved {
			break
		}

		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("migration did not wait for earlier work")
		}
	}

	select {
	case err := <-result:
		t.Fatalf("migration completed before earlier work: %v", err)
	default:
	}

	close(release)
	if err := <-result; err != nil {
		t.Fatalf("migration after earlier work = %v", err)
	}

	if groupID := <-processed; groupID != duplicateID {
		t.Fatalf("earlier update used group %q", groupID)
	}

	if groupID := <-processed; groupID != "telegram:-11" {
		t.Fatalf("migration used group %q", groupID)
	}

	if err := executor.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCancelledMigrationReleasesWaitingGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	release := make(chan struct{})
	executor := newUpdateExecutor(1, 3, 3, func(context.Context, string, *models.Update) {})

	if err := executor.submitInternal(ctx, "duplicate", func(context.Context) {
		close(started)
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	<-started

	result := make(chan error, 1)
	go func() {
		result <- executor.reserveIdleGroup(ctx, "duplicate")
	}()

	for {
		executor.mutex.Lock()
		_, reserved := executor.reserved["duplicate"]
		changed := executor.changed
		executor.mutex.Unlock()

		if reserved {
			break
		}

		<-changed
	}

	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled reservation = %v", err)
	}

	if err := executor.submitInternal(context.Background(), "duplicate", func(context.Context) {}); err != nil {
		t.Fatalf("cancelled reservation blocked new work: %v", err)
	}

	close(release)
	if err := executor.shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationChecksInputCreatedByEarlierWork(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	duplicateID := "telegram:-100111"
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-11: {
				GroupID:       "telegram:-11",
				CurrentChatID: -11,
			},
			-100111: {
				GroupID:       duplicateID,
				CurrentChatID: -100111,
			},
		},
		allowEmptyMigration: true,
	}
	runtime := &Runtime{
		chats:  chats,
		inputs: NewInputStateManager(),
	}
	executor := newUpdateExecutor(1, 4, 4, func(context.Context, string, *models.Update) {})
	started := make(chan struct{})
	release := make(chan struct{})
	inputResult := make(chan error, 1)

	if err := executor.submitInternal(ctx, duplicateID, func(context.Context) {
		close(started)
		<-release

		key := InputKey{
			GroupID: duplicateID,
			UserID:  "user",
		}
		input := InputState{
			Operation: "edit",
		}

		_, err := runtime.inputs.Start(key, input)
		inputResult <- err
	}); err != nil {
		t.Fatal(err)
	}
	<-started

	result := make(chan error, 1)
	go func() {
		_, err := runtime.migrateEmptyDuplicate(ctx, executor, -11, -100111)
		result <- err
	}()

	close(release)
	if err := <-inputResult; err != nil {
		t.Fatalf("earlier work could not create its input: %v", err)
	}

	if err := <-result; !errors.Is(err, ErrChatMappingConflict) {
		t.Fatalf("migration discarded newly created input: %v", err)
	}

	if err := executor.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestFailedDuplicateMigrationReleasesReservations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	duplicateID := "telegram:-100111"
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-11: {
				GroupID:       "telegram:-11",
				CurrentChatID: -11,
			},
			-100111: {
				GroupID:       duplicateID,
				CurrentChatID: -100111,
			},
		},
	}
	runtime := &Runtime{
		chats:  chats,
		inputs: NewInputStateManager(),
	}
	executor := newUpdateExecutor(1, 4, 4, func(context.Context, string, *models.Update) {})

	_, err := runtime.migrateEmptyDuplicate(ctx, executor, -11, -100111)
	if !errors.Is(err, ErrChatMappingConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}

	key := InputKey{
		GroupID: duplicateID,
		UserID:  "user",
	}
	input := InputState{
		Operation: "edit",
	}

	if _, err := runtime.inputs.Start(key, input); err != nil {
		t.Fatalf("failed migration kept input reserved: %v", err)
	}

	if err := executor.submitInternal(ctx, duplicateID, func(context.Context) {}); err != nil {
		t.Fatalf("failed migration kept work reserved: %v", err)
	}

	if err := executor.shutdown(ctx); err != nil {
		t.Fatal(err)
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
	repository := &recoveryTestRepository{}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}

	runtime := &Runtime{
		chats:      chats,
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  messenger,
		getMe:      testBotIdentity,
		poller:     &updatePoller{client: server.Client(), endpoint: server.URL + "/getUpdates"},
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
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
	for index := 0; index < 3; index++ {
		select {
		case response := <-responses:
			received[response] = true
		case <-time.After(2 * time.Second):
			t.Fatal("development runtime did not send expected responses")
		}
	}
	if !received["callback"] || !received["message:42"] || !received["message:-10"] {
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
	if len(lookup.calls) != 3 || lookup.calls[0].UserID != 1 || lookup.calls[1].UserID != 10 {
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
	if !errors.Is(err, context.Canceled) || attempts != 0 {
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

func TestBotRemovalClassificationUsesTelegramMemberAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(writer,
			`{"ok":false,"error_code":403,"description":"Forbidden: bot was kicked from the supergroup chat"}`)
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

	authorization := &authorizer{
		members: client,
		botID:   client.ID(),
	}

	_, err = authorization.getMember(context.Background(), -10, client.ID())
	if !errors.Is(err, errBotRemoved) || !errors.Is(err, ErrBotAdminRequired) {
		t.Fatalf("bot removal lookup = %v", err)
	}

	_, err = authorization.getMember(context.Background(), -10, 20)
	if errors.Is(err, errBotRemoved) || !errors.Is(err, ErrAuthorizationUnavailable) {
		t.Fatalf("submitter lookup misclassified bot removal: %v", err)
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
		chats:      chats,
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

type recoveryTestRepository struct {
	session           *scheduling.Session
	updates           int
	updateError       error
	confirmedGetError error
}

func (repository *recoveryTestRepository) Create(_ context.Context, session *scheduling.Session) error {
	if repository.session != nil && repository.session.Status() == scheduling.SessionOpen {
		return &scheduling.Error{
			Kind: scheduling.Conflict,
		}
	}

	repository.session = session
	return nil
}

func (repository *recoveryTestRepository) Get(_ context.Context, id string) (*scheduling.Session, error) {
	if repository.session == nil || repository.session.ID() != id {
		return nil, &scheduling.Error{Kind: scheduling.NotFound}
	}
	if repository.session.Status() == scheduling.SessionConfirmed && repository.confirmedGetError != nil {
		return nil, repository.confirmedGetError
	}
	return repository.session, nil
}

func (repository *recoveryTestRepository) FindByGroup(_ context.Context, groupID string) ([]*scheduling.Session, error) {
	if repository.session == nil || repository.session.GroupID() != groupID {
		return nil, nil
	}
	return []*scheduling.Session{repository.session}, nil
}

func (repository *recoveryTestRepository) FindOpenByGroup(_ context.Context, groupID string) (*scheduling.Session, error) {
	if repository.session == nil || repository.session.GroupID() != groupID ||
		repository.session.Status() != scheduling.SessionOpen {
		return nil, nil
	}
	return repository.session, nil
}

func (repository *recoveryTestRepository) FindOpenSessionRecoveryTargets(context.Context) ([]scheduling.OpenSessionRecoveryTarget, error) {
	return nil, nil
}

func (repository *recoveryTestRepository) Delete(_ context.Context, id string) error {
	if repository.session == nil || repository.session.ID() != id {
		return &scheduling.Error{Kind: scheduling.NotFound}
	}

	repository.session = nil
	return nil
}

func (repository *recoveryTestRepository) Update(ctx context.Context, id string, change func(*scheduling.Session) error) error {
	repository.updates++
	if repository.updateError != nil {
		return repository.updateError
	}

	session, err := repository.Get(ctx, id)
	if err != nil {
		return err
	}
	return change(session)
}

type recoveryTestMessenger struct {
	messages  []*bot.SendMessageParams
	callbacks []*bot.AnswerCallbackQueryParams
	edits     []*bot.EditMessageTextParams
	editError error
	sendError error
}

func (messenger *recoveryTestMessenger) SendMessage(_ context.Context, params *bot.SendMessageParams) (*models.Message, error) {
	messenger.messages = append(messenger.messages, params)
	if messenger.sendError != nil {
		return nil, messenger.sendError
	}

	return &models.Message{
		ID: len(messenger.messages),
	}, nil
}

func (messenger *recoveryTestMessenger) AnswerCallbackQuery(
	_ context.Context,
	params *bot.AnswerCallbackQueryParams,
) (bool, error) {
	messenger.callbacks = append(messenger.callbacks, params)
	return true, nil
}

func (messenger *recoveryTestMessenger) EditMessageText(
	_ context.Context,
	params *bot.EditMessageTextParams,
) (*models.Message, error) {
	messenger.edits = append(messenger.edits, params)
	if messenger.editError != nil {
		return nil, messenger.editError
	}

	return &models.Message{}, nil
}

func TestRecoveryAndMembershipDepartures(t *testing.T) {
	ctx := context.Background()
	groupID := "telegram:-10"
	now := time.Now().UTC()
	session, err := scheduling.NewSession("session", groupID, "Meeting", "telegram:20")
	if err != nil {
		t.Fatal(err)
	}
	timeRange, err := scheduling.NewTimeRange(now.Add(time.Hour), now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}
	for _, userID := range []string{"telegram:20", "telegram:21"} {
		if err := session.SubmitAvailability(userID, "UTC", availability); err != nil {
			t.Fatal(err)
		}
	}

	repository := &recoveryTestRepository{session: session}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "new" })
	if err != nil {
		t.Fatal(err)
	}
	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: groupID, CurrentChatID: -10, Language: LanguageKorean, NotificationMode: NotificationDefault},
	}}
	lookup := &testMemberLookup{members: map[int64]*models.ChatMember{
		1:  testMember(models.ChatMemberTypeAdministrator, false),
		20: testMember(models.ChatMemberTypeMember, false),
		21: testMember(models.ChatMemberTypeLeft, false),
	}}
	messenger := &recoveryTestMessenger{}
	runtime := &Runtime{
		chats:      chats,
		authorizer: &authorizer{chats: chats, members: lookup, botID: 1},
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  messenger,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		startedAt:  now,
	}

	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer func() {
		runtime.recovery.cancel()
		runtime.recovery.workers.Wait()
	}()

	lookup.errors = map[int64]error{21: errors.New("temporary failure")}
	runtime.recovery.recover(ctx, groupID)
	if runtime.recovery.status(groupID) == recoveryReady {
		t.Fatal("lookup failure marked group ready")
	}
	if _, exists := session.FindSubmissionByUserID("telegram:21"); !exists {
		t.Fatal("lookup failure removed submission")
	}

	lookup.errors = nil
	runtime.recovery.recover(ctx, groupID)
	if runtime.recovery.status(groupID) != recoveryReady {
		t.Fatal("successful reconciliation did not mark group ready")
	}
	if _, exists := session.FindSubmissionByUserID("telegram:21"); exists {
		t.Fatal("departed submitter was not reconciled")
	}
	if len(messenger.messages) != 1 || !messenger.messages[0].DisableNotification ||
		!strings.Contains(messenger.messages[0].Text, "그룹") {
		t.Fatalf("departure notification = %+v", messenger.messages)
	}

	key := InputKey{GroupID: groupID, UserID: "telegram:20"}
	otherKey := InputKey{GroupID: groupID, UserID: "telegram:21"}
	if _, err := runtime.inputs.Start(key, InputState{Operation: "edit"}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.inputs.Start(otherKey, InputState{Operation: "edit"}); err != nil {
		t.Fatal(err)
	}
	departure := &models.Update{ID: 10, ChatMember: &models.ChatMemberUpdated{
		Date:          int(now.Unix()),
		OldChatMember: *testMember(models.ChatMemberTypeMember, false),
		NewChatMember: models.ChatMember{Type: models.ChatMemberTypeLeft, Left: &models.ChatMemberLeft{User: &models.User{ID: 20}}},
	}}
	runtime.handleUpdate(ctx, groupID, departure)
	if _, exists := session.FindSubmissionByUserID("telegram:20"); !exists {
		t.Fatal("uncertain departure removed current member's submission")
	}

	departure.ID = 11
	departure.ChatMember.Date = int(now.Unix()) + 1
	runtime.handleUpdate(ctx, groupID, departure)
	if _, exists := session.FindSubmissionByUserID("telegram:20"); exists {
		t.Fatal("fresh departure did not remove submission")
	}
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatalf("departing user's input remains: %v", err)
	}
	if _, err := runtime.inputs.Get(otherKey); err != nil {
		t.Fatalf("another user's input was removed: %v", err)
	}
	if len(messenger.messages) != 2 {
		t.Fatalf("departure notifications = %d", len(messenger.messages))
	}
	runtime.handleUpdate(ctx, groupID, departure)
	if len(messenger.messages) != 2 {
		t.Fatal("duplicate departure produced a notification")
	}

	botRemoval := &models.ChatMemberUpdated{
		Date:          int(now.Unix()) + 1,
		OldChatMember: *testMember(models.ChatMemberTypeAdministrator, false),
		NewChatMember: *testMember(models.ChatMemberTypeLeft, false),
	}
	runtime.handleBotMembership(ctx, groupID, &models.Update{ID: 12, MyChatMember: botRemoval}, 11)
	if runtime.recovery.status(groupID) == recoveryReady {
		t.Fatal("removed bot left group ready")
	}
	if _, err := runtime.inputs.Get(otherKey); !errors.Is(err, ErrInputNotFound) {
		t.Fatalf("bot removal did not clear group input: %v", err)
	}

	botRestored := &models.ChatMemberUpdated{
		Date:          int(now.Unix()) + 1,
		OldChatMember: *testMember(models.ChatMemberTypeMember, false),
		NewChatMember: *testMember(models.ChatMemberTypeAdministrator, false),
	}
	runtime.handleBotMembership(ctx, groupID, &models.Update{ID: 13, MyChatMember: botRestored}, 12)
	if runtime.recovery.status(groupID) != recoveryReady {
		t.Fatal("restored bot privileges did not trigger recovery")
	}

	if len(messenger.messages) != 3 || messenger.messages[2].ReplyMarkup == nil {
		t.Fatal("restored administrator access did not show the menu")
	}

	runtime.notifyDeparture(ctx, ChatGroup{GroupID: groupID, NotificationMode: NotificationOff})
	if len(messenger.messages) != 3 {
		t.Fatal("disabled notifications produced a message")
	}
}

type blockingRecoveryLookup struct {
	blocked chan struct{}
	release chan struct{}
}

func (lookup *blockingRecoveryLookup) GetChatMember(
	ctx context.Context,
	params *bot.GetChatMemberParams,
) (*models.ChatMember, error) {
	if params.ChatID == int64(-10) {
		select {
		case lookup.blocked <- struct{}{}:
		default:
		}
		select {
		case <-lookup.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return testMember(models.ChatMemberTypeAdministrator, false), nil
}

func TestRecoveryUsesGroupExecutorWithoutBlockingOtherGroups(t *testing.T) {
	ctx := context.Background()
	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: "telegram:-10", CurrentChatID: -10},
		-20: {GroupID: "telegram:-20", CurrentChatID: -20},
	}}
	lookup := &blockingRecoveryLookup{blocked: make(chan struct{}, 1), release: make(chan struct{})}
	service, err := scheduling.NewService(&recoveryTestRepository{}, time.Now, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{
		chats:      chats,
		authorizer: &authorizer{chats: chats, members: lookup, botID: 1},
		inputs:     NewInputStateManager(),
		scheduling: service,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	executor := newUpdateExecutor(2, 4, 4, runtime.handleUpdate)
	runtime.recovery = newGroupRecovery(runtime, executor, ctx)
	defer func() {
		if err := executor.shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()

	if err := executor.submitInternal(ctx, "telegram:-10", func(ctx context.Context) {
		runtime.recovery.recover(ctx, "telegram:-10")
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lookup.blocked:
	case <-time.After(time.Second):
		t.Fatal("first group did not begin recovery")
	}
	if err := executor.submitInternal(ctx, "telegram:-20", func(ctx context.Context) {
		runtime.recovery.recover(ctx, "telegram:-20")
	}); err != nil {
		close(lookup.release)
		t.Fatal(err)
	}

	deadline := time.After(time.Second)
	for runtime.recovery.status("telegram:-20") != recoveryReady {
		select {
		case <-deadline:
			close(lookup.release)
			t.Fatal("second group was blocked by first group's recovery")
		case <-time.After(time.Millisecond):
		}
	}
	if runtime.recovery.status("telegram:-10") == recoveryReady {
		close(lookup.release)
		t.Fatal("blocked group became ready before verification")
	}
	close(lookup.release)
}

func TestExecutorInternalWorkOrderingAndUpdateDeduplication(t *testing.T) {
	ctx := context.Background()
	started := make(chan string, 4)
	release := make(chan struct{})
	executor := newUpdateExecutor(2, 2, 1, func(_ context.Context, _ string, update *models.Update) {
		started <- strconv.FormatInt(update.ID, 10)
	})

	if err := executor.submitInternal(ctx, "group", func(context.Context) {
		started <- "recovery"
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	if item := <-started; item != "recovery" {
		t.Fatalf("first work = %s", item)
	}
	if err := executor.submit(ctx, "group", &models.Update{ID: 1}); err != nil {
		t.Fatal(err)
	}
	admitted := make(chan error, 1)
	go func() {
		admitted <- executor.submitInternal(ctx, "other", func(context.Context) { started <- "other" })
	}()
	select {
	case <-admitted:
		t.Fatal("internal work bypassed bounded admission")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if err := <-admitted; err != nil {
		t.Fatal(err)
	}
	for count := 0; count < 2; count++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("queued work did not run")
		}
	}
	if err := executor.submit(ctx, "group", &models.Update{ID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := executor.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case item := <-started:
		t.Fatalf("internal work evicted update deduplication: %s", item)
	default:
	}
}

func TestBotMembershipFreshnessAndRetryCancellation(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	groupID := "telegram:-10"
	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: groupID, CurrentChatID: -10},
	}}
	lookup := &testMemberLookup{members: map[int64]*models.ChatMember{
		1: testMember(models.ChatMemberTypeAdministrator, false),
	}}
	service, err := scheduling.NewService(&recoveryTestRepository{}, time.Now, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{
		chats:      chats,
		authorizer: &authorizer{chats: chats, members: lookup, botID: 1},
		inputs:     NewInputStateManager(),
		scheduling: service,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		startedAt:  now,
	}
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer func() {
		runtime.recovery.cancel()
		runtime.recovery.workers.Wait()
	}()
	runtime.recovery.setStatus(groupID, recoveryReady)
	key := InputKey{GroupID: groupID, UserID: "telegram:20"}
	if _, err := runtime.inputs.Start(key, InputState{Operation: "edit"}); err != nil {
		t.Fatal(err)
	}

	removal := &models.Update{ID: 10, MyChatMember: &models.ChatMemberUpdated{
		Date:          int(now.Unix()),
		OldChatMember: *testMember(models.ChatMemberTypeAdministrator, false),
		NewChatMember: *testMember(models.ChatMemberTypeLeft, false),
	}}
	runtime.handleBotMembership(ctx, groupID, removal, 0)
	if runtime.recovery.status(groupID) != recoveryReady {
		t.Fatal("stale removal changed readiness despite current administrator status")
	}
	if _, err := runtime.inputs.Get(key); err != nil {
		t.Fatalf("stale removal cleared current input: %v", err)
	}
	if len(lookup.calls) != 2 {
		t.Fatalf("stale bot event and recovery made %d membership checks", len(lookup.calls))
	}

	lookup.errors = map[int64]error{1: errors.New("temporary failure")}
	runtime.handleBotMembership(ctx, groupID, removal, 0)
	if runtime.recovery.status(groupID) != recoveryWaiting {
		t.Fatal("unverified bot status did not schedule retry")
	}
	if _, err := runtime.inputs.Get(key); err != nil {
		t.Fatal("failed bot lookup cleared group input")
	}
	lookup.errors = nil
	runtime.recovery.recover(ctx, groupID)
	runtime.recovery.workers.Wait()
	if runtime.recovery.status(groupID) != recoveryReady || len(runtime.recovery.retries) != 0 {
		t.Fatal("successful recovery did not cancel the pending retry")
	}

	removal.ID = 11
	removal.MyChatMember.Date = int(now.Unix()) + 1
	runtime.handleBotMembership(ctx, groupID, removal, 10)
	if runtime.recovery.status(groupID) != recoveryBlocked || len(runtime.recovery.retries) != 0 {
		t.Fatal("bot removal did not wait for an external state change")
	}
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("fresh bot removal did not clear group input")
	}

	lookup.errors = map[int64]error{1: bot.ErrorForbidden}
	runtime.recovery.recover(ctx, groupID)
	if runtime.recovery.status(groupID) != recoveryWaiting {
		t.Fatal("forbidden bot lookup should remain unverified and retry")
	}

	lookup.errors[1] = fmt.Errorf("%w, Forbidden: bot was kicked from the group chat", bot.ErrorForbidden)
	removal.MyChatMember.Date = int(now.Unix())
	runtime.handleBotMembership(ctx, groupID, removal, 10)
	if runtime.recovery.status(groupID) != recoveryBlocked || len(runtime.recovery.retries) != 0 {
		t.Fatal("confirmed removal during stale-event verification did not cancel retry")
	}
}

func TestRecoveryBlocksConfirmedBotRemovalAndResumes(t *testing.T) {
	ctx := context.Background()
	groupID := "telegram:-10"
	start := time.Now().Add(time.Hour)
	timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}

	session, err := scheduling.NewSession("session", groupID, "Meeting", "telegram:20")
	if err != nil {
		t.Fatal(err)
	}

	if err := session.SubmitAvailability("telegram:20", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	repository := &recoveryTestRepository{
		session: session,
	}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "new" })
	if err != nil {
		t.Fatal(err)
	}

	group := ChatGroup{
		GroupID:          groupID,
		CurrentChatID:    -10,
		Language:         LanguageKorean,
		NotificationMode: NotificationOff,
	}
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-10: group,
		},
	}
	lookup := &testMemberLookup{
		members: map[int64]*models.ChatMember{
			1:  testMember(models.ChatMemberTypeAdministrator, false),
			20: testMember(models.ChatMemberTypeMember, false),
		},
		errors: map[int64]error{
			1: fmt.Errorf("%w, Forbidden: bot was kicked from the supergroup chat", bot.ErrorForbidden),
		},
	}
	var logs bytes.Buffer
	runtime := &Runtime{
		chats: chats,
		authorizer: &authorizer{
			chats:   chats,
			members: lookup,
			botID:   1,
		},
		inputs:     NewInputStateManager(),
		scheduling: service,
		logger:     slog.New(slog.NewTextHandler(&logs, nil)),
		startedAt:  time.Now(),
	}
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer func() {
		runtime.recovery.cancel()
		runtime.recovery.workers.Wait()
	}()

	runtime.recovery.recover(ctx, groupID)
	if runtime.recovery.status(groupID) != recoveryBlocked || len(runtime.recovery.retries) != 0 {
		t.Fatal("confirmed removal did not block recovery without retry")
	}

	if strings.Contains(logs.String(), "bot was kicked") {
		t.Fatal("recovery logged raw Telegram response text")
	}

	if _, exists := session.FindSubmissionByUserID("telegram:20"); !exists || repository.updates != 0 {
		t.Fatal("bot removal changed a Session submission")
	}

	storedGroup, err := chats.FindByGroupID(ctx, groupID)
	if err != nil || storedGroup != group {
		t.Fatalf("group settings changed: %+v, %v", storedGroup, err)
	}

	delete(lookup.errors, 1)
	added := &models.Update{
		ID: 1,
		MyChatMember: &models.ChatMemberUpdated{
			Date:          int(runtime.startedAt.Unix()) + 1,
			OldChatMember: *testMember(models.ChatMemberTypeLeft, false),
			NewChatMember: *testMember(models.ChatMemberTypeAdministrator, false),
		},
	}

	runtime.handleBotMembership(ctx, groupID, added, 0)
	if runtime.recovery.status(groupID) != recoveryReady || len(runtime.recovery.retries) != 0 {
		t.Fatal("bot re-addition did not resume and complete reconciliation")
	}

	if _, exists := session.FindSubmissionByUserID("telegram:20"); !exists {
		t.Fatal("recovery after re-addition removed a current member's submission")
	}
}

func TestRecoveryRetriesUnverifiedForbiddenLookups(t *testing.T) {
	for _, testCase := range []struct {
		name     string
		userID   int64
		response error
	}{
		{
			name:     "generic bot forbidden",
			userID:   1,
			response: bot.ErrorForbidden,
		},
		{
			name:     "other bot forbidden",
			userID:   1,
			response: fmt.Errorf("%w, Forbidden: insufficient rights", bot.ErrorForbidden),
		},
		{
			name:     "submitter forbidden",
			userID:   20,
			response: fmt.Errorf("%w, Forbidden: bot was kicked from the supergroup chat", bot.ErrorForbidden),
		},
		{
			name:     "transient failure",
			userID:   1,
			response: context.DeadlineExceeded,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			runtime, repository, _, key, _ := availabilityTestRuntime(t)
			lookup := runtime.authorizer.members.(*testMemberLookup)
			lookup.errors = map[int64]error{
				testCase.userID: testCase.response,
			}

			start := time.Now().Add(time.Hour)
			timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}

			availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
			if err != nil {
				t.Fatal(err)
			}

			if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
				t.Fatal(err)
			}

			runtime.recovery.recover(context.Background(), key.GroupID)
			if runtime.recovery.status(key.GroupID) != recoveryWaiting {
				t.Fatal("unverified lookup failure did not schedule a retry")
			}

			if _, exists := repository.session.FindSubmissionByUserID(key.UserID); !exists {
				t.Fatal("unverified lookup failure removed a submission")
			}

			runtime.recovery.cancel()
			runtime.recovery.workers.Wait()
		})
	}
}

type blockingRecoveryRepository struct {
	*recoveryTestRepository
	started chan struct{}
}

func (repository *blockingRecoveryRepository) FindOpenSessionRecoveryTargets(
	ctx context.Context,
) ([]scheduling.OpenSessionRecoveryTarget, error) {
	close(repository.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

type startupTestPoller struct {
	started chan struct{}
}

func (poller *startupTestPoller) getUpdates(ctx context.Context, _ int64) ([]json.RawMessage, error) {
	close(poller.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestRuntimeReceivesWhileStartupRecoveryDiscoveryIsBlocked(t *testing.T) {
	repository := &blockingRecoveryRepository{
		recoveryTestRepository: &recoveryTestRepository{},
		started:                make(chan struct{}),
	}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}
	poller := &startupTestPoller{started: make(chan struct{})}
	runtime := &Runtime{
		poller:     poller,
		scheduling: service,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		authorizer: &authorizer{
			botID: 1,
		},
		getMe: testBotIdentity,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- runtime.Run(ctx) }()

	for _, started := range []<-chan struct{}{repository.started, poller.started} {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("polling or recovery discovery did not start")
		}
	}
	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("runtime shutdown = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("runtime did not wait for cancelled recovery discovery")
	}
}

func TestAuthorizedRequestRecoversBlockedGroup(t *testing.T) {
	ctx := context.Background()
	groupID := "telegram:-10"
	now := time.Now()
	session, err := scheduling.NewSession("session", groupID, "Meeting", "telegram:20")
	if err != nil {
		t.Fatal(err)
	}
	timeRange, err := scheduling.NewTimeRange(now.Add(time.Hour), now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}
	if err := session.SubmitAvailability("telegram:21", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	service, err := scheduling.NewService(
		&recoveryTestRepository{session: session}, time.Now, func() string { return "new" },
	)
	if err != nil {
		t.Fatal(err)
	}
	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: groupID, CurrentChatID: -10, NotificationMode: NotificationOff},
	}}
	lookup := &testMemberLookup{members: map[int64]*models.ChatMember{
		1:  testMember(models.ChatMemberTypeAdministrator, false),
		20: testMember(models.ChatMemberTypeLeft, false),
		21: testMember(models.ChatMemberTypeLeft, false),
	}}
	messenger := &recoveryTestMessenger{}
	runtime := &Runtime{
		chats:      chats,
		authorizer: &authorizer{chats: chats, members: lookup, botID: 1},
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  messenger,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer runtime.recovery.cancel()
	runtime.recovery.setStatus(groupID, recoveryBlocked)

	update := &models.Update{ID: 1, CallbackQuery: &models.CallbackQuery{
		ID:   "callback",
		From: models.User{ID: 20},
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{
			Chat: models.Chat{ID: -10, Type: models.ChatTypeGroup},
		}},
	}}
	runtime.handleUpdate(ctx, groupID, update)
	if runtime.recovery.status(groupID) != recoveryBlocked {
		t.Fatal("unauthorized requester triggered recovery")
	}
	if _, exists := session.FindSubmissionByUserID("telegram:21"); !exists {
		t.Fatal("unauthorized request removed a submission")
	}

	lookup.members[20] = testMember(models.ChatMemberTypeMember, false)
	update.ID++
	runtime.handleUpdate(ctx, groupID, update)
	if runtime.recovery.status(groupID) != recoveryReady {
		t.Fatal("authorized request did not restore readiness")
	}
	if _, exists := session.FindSubmissionByUserID("telegram:21"); exists {
		t.Fatal("group became ready without reconciling its submitters")
	}
	if len(messenger.callbacks) != 2 || messenger.callbacks[1].Text != "This action is unavailable." {
		t.Fatalf("callback responses = %+v", messenger.callbacks)
	}
}

func TestUncertainBotInterruptionReconcilesReadyGroup(t *testing.T) {
	ctx := context.Background()
	groupID := "telegram:-10"
	now := time.Now()
	session, err := scheduling.NewSession("session", groupID, "Meeting", "telegram:20")
	if err != nil {
		t.Fatal(err)
	}
	timeRange, err := scheduling.NewTimeRange(now.Add(time.Hour), now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}
	if err := session.SubmitAvailability("telegram:21", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	service, err := scheduling.NewService(
		&recoveryTestRepository{session: session}, time.Now, func() string { return "new" },
	)
	if err != nil {
		t.Fatal(err)
	}
	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: groupID, CurrentChatID: -10, NotificationMode: NotificationOff},
	}}
	lookup := &testMemberLookup{members: map[int64]*models.ChatMember{
		1:  testMember(models.ChatMemberTypeAdministrator, false),
		21: testMember(models.ChatMemberTypeLeft, false),
	}}
	messenger := &recoveryTestMessenger{}
	runtime := &Runtime{
		chats:      chats,
		authorizer: &authorizer{chats: chats, members: lookup, botID: 1},
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  messenger,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		startedAt:  now,
	}
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer runtime.recovery.cancel()
	runtime.recovery.setStatus(groupID, recoveryReady)

	update := &models.Update{ID: 1, MyChatMember: &models.ChatMemberUpdated{
		Date:          int(now.Unix()),
		OldChatMember: *testMember(models.ChatMemberTypeAdministrator, false),
		NewChatMember: *testMember(models.ChatMemberTypeLeft, false),
	}}
	runtime.handleBotMembership(ctx, groupID, update, 0)
	if runtime.recovery.status(groupID) != recoveryReady {
		t.Fatal("group did not become ready after reconciliation")
	}
	if _, exists := session.FindSubmissionByUserID("telegram:21"); exists {
		t.Fatal("uncertain interruption did not reconcile the ready group")
	}
	if len(messenger.messages) != 0 {
		t.Fatal("uncertain bot event produced a welcome or disabled notification")
	}
}

type screenTestRepository struct {
	*recoveryTestRepository
	sessions   []*scheduling.Session
	groupReads int
}

func (repository *screenTestRepository) FindByGroup(_ context.Context, groupID string) ([]*scheduling.Session, error) {
	repository.groupReads++

	var sessions []*scheduling.Session
	for _, session := range repository.sessions {
		if session.GroupID() == groupID {
			sessions = append(sessions, session)
		}
	}
	return sessions, nil
}

func (repository *screenTestRepository) FindOpenByGroup(_ context.Context, groupID string) (*scheduling.Session, error) {
	for _, session := range repository.sessions {
		if session.GroupID() == groupID && session.Status() == scheduling.SessionOpen {
			return session, nil
		}
	}
	return nil, nil
}

func (repository *screenTestRepository) Get(_ context.Context, id string) (*scheduling.Session, error) {
	for _, session := range repository.sessions {
		if session.ID() == id {
			return session, nil
		}
	}
	return nil, &scheduling.Error{Kind: scheduling.NotFound}
}

func testBotIdentity(context.Context) (*models.BotFullInfo, error) {
	return &models.BotFullInfo{
		ID:       1,
		Username: "SyncUpBot",
	}, nil
}

func TestSessionScreensNavigationAndAuthorization(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2030, time.January, 10, 12, 0, 0, 0, time.UTC)
	groupID := "telegram:-10"
	open, err := scheduling.NewSession("COMPACTSESSIONID", groupID, "Planning", "telegram:20")
	if err != nil {
		t.Fatal(err)
	}
	repository := &screenTestRepository{recoveryTestRepository: &recoveryTestRepository{}}
	repository.sessions = append(repository.sessions, open)
	foreign, err := scheduling.NewSession("another-group-session", "telegram:-20", "Private", "telegram:30")
	if err != nil {
		t.Fatal(err)
	}
	repository.sessions = append(repository.sessions, foreign)
	for index, title := range []string{"Past", "Upcoming", "Ongoing"} {
		session, err := scheduling.NewSession(title, groupID, title, "telegram:20")
		if err != nil {
			t.Fatal(err)
		}
		start := []time.Time{now.Add(-2 * time.Hour), now.Add(time.Hour), now.Add(-time.Hour)}[index]
		rangeValue, err := scheduling.NewTimeRange(start, start.Add(2*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		availability, err := scheduling.NewAvailability([]scheduling.TimeRange{rangeValue})
		if err != nil {
			t.Fatal(err)
		}
		for _, user := range []string{"telegram:20", "telegram:21"} {
			if err := session.SubmitAvailability(user, "Asia/Seoul", availability); err != nil {
				t.Fatal(err)
			}
		}
		if err := session.Confirm(rangeValue, start.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		repository.sessions = append(repository.sessions, session)
	}
	service, err := scheduling.NewService(repository, func() time.Time { return now }, func() string { return "new" })
	if err != nil {
		t.Fatal(err)
	}
	chats := &testRuntimeChats{groups: map[int64]ChatGroup{
		-10: {GroupID: groupID, CurrentChatID: -10, Language: LanguageKorean, NotificationMode: NotificationOff},
	}}
	lookup := &testMemberLookup{members: map[int64]*models.ChatMember{
		1:  testMember(models.ChatMemberTypeAdministrator, false),
		20: testMember(models.ChatMemberTypeMember, false),
	}}
	messenger := &recoveryTestMessenger{}
	runtime := &Runtime{
		chats:      chats,
		authorizer: &authorizer{chats: chats, members: lookup, botID: 1},
		inputs:     NewInputStateManager(), scheduling: service, messenger: messenger,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer runtime.recovery.cancel()
	runtime.recovery.setStatus(groupID, recoveryReady)
	inputKey := InputKey{GroupID: groupID, UserID: "telegram:20"}
	otherKey := InputKey{GroupID: groupID, UserID: "telegram:21"}
	if _, err := runtime.inputs.Start(inputKey, InputState{Operation: "edit"}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.inputs.Start(otherKey, InputState{Operation: "edit"}); err != nil {
		t.Fatal(err)
	}
	update := testGroupMessage(-10, 20)
	update.Message.Text = "/menu"
	runtime.handleUpdate(ctx, groupID, update)
	if len(messenger.messages) != 1 || !strings.Contains(messenger.messages[0].Text, "Planning") {
		t.Fatalf("menu response = %+v", messenger.messages)
	}
	if messenger.messages[0].DisableNotification {
		t.Fatal("notification off suppressed or silenced explicit response")
	}
	if _, err := runtime.inputs.Get(inputKey); err != nil {
		t.Fatal("menu cancelled active input")
	}
	update.Message.Text = "/cancel"
	runtime.handleUpdate(ctx, groupID, update)
	if _, err := runtime.inputs.Get(inputKey); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("cancel did not clear the requester's input")
	}
	if _, err := runtime.inputs.Get(otherKey); err != nil {
		t.Fatal("cancel cleared another user's input")
	}
	markup := messenger.messages[0].ReplyMarkup.(*models.InlineKeyboardMarkup)
	if data := markup.InlineKeyboard[0][0].CallbackData; len(data) > 64 {
		t.Fatalf("callback exceeds limit: %q", data)
	}

	callback := &models.Update{ID: 2, CallbackQuery: &models.CallbackQuery{
		ID: "list", From: models.User{ID: 20}, Data: "list:0",
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: 7, Chat: models.Chat{ID: -10, Type: models.ChatTypeGroup}}},
	}}
	runtime.handleUpdate(ctx, groupID, callback)
	if len(messenger.edits) != 1 || len(messenger.callbacks) != 1 {
		t.Fatal("list callback was not edited and acknowledged")
	}
	listText := messenger.edits[0].Text
	if !(strings.Index(listText, "Planning") < strings.Index(listText, "Ongoing") &&
		strings.Index(listText, "Ongoing") < strings.Index(listText, "Upcoming")) || strings.Contains(listText, "Past") {
		t.Fatalf("first page ordering = %q", listText)
	}
	callback.ID++
	callback.CallbackQuery.Data = "list:1"
	runtime.handleUpdate(ctx, groupID, callback)
	if !strings.Contains(messenger.edits[1].Text, "Past") {
		t.Fatalf("second page = %q", messenger.edits[1].Text)
	}
	callback.ID++
	callback.CallbackQuery.Data = detailCallback("Ongoing", 0, -1)
	readsBeforeDetail := repository.groupReads
	runtime.handleUpdate(ctx, groupID, callback)
	if repository.groupReads != readsBeforeDetail {
		t.Fatal("direct session callback scanned the group's sessions")
	}
	detail := messenger.edits[2].Text
	if !strings.Contains(detail, "Ongoing") || !strings.Contains(detail, "Asia/Seoul") ||
		!strings.Contains(detail, "2030.01.10") {
		t.Fatalf("confirmed detail = %q", detail)
	}
	callback.ID++
	callback.CallbackQuery.Data = detailCallback(open.ID(), 0, -1)
	runtime.handleUpdate(ctx, groupID, callback)
	if !strings.Contains(messenger.edits[3].Text, "Planning") {
		t.Fatal("session ID could not be opened")
	}
	callback.ID++
	callback.CallbackQuery.Data = detailCallback("missing", 0, -1)
	runtime.handleUpdate(ctx, groupID, callback)
	missingResponse := messenger.callbacks[len(messenger.callbacks)-1].Text
	callback.ID++
	callback.CallbackQuery.Data = detailCallback("another-group-session", 0, -1)
	runtime.handleUpdate(ctx, groupID, callback)
	if missingResponse == "" || messenger.callbacks[len(messenger.callbacks)-1].Text != missingResponse {
		t.Fatal("inaccessible and missing sessions produced different responses")
	}
	callback.ID++
	callback.CallbackQuery.Data = strings.Repeat("x", 65)
	runtime.handleUpdate(ctx, groupID, callback)
	if len(messenger.edits) != 4 || messenger.callbacks[len(messenger.callbacks)-1].Text == "" {
		t.Fatal("oversized callback was not rejected and acknowledged")
	}

	lookup.members[1] = testMember(models.ChatMemberTypeMember, false)
	callback.ID++
	callback.CallbackQuery.Data = "menu"
	runtime.handleUpdate(ctx, groupID, callback)
	if runtime.recovery.status(groupID) != recoveryBlocked {
		t.Fatal("authorization failure did not close readiness")
	}
	if len(messenger.edits) != 4 {
		t.Fatal("unauthorized callback edited the screen")
	}
	if len(messenger.callbacks) != 8 {
		t.Fatal("unauthorized callback was not acknowledged")
	}
	update.Message.Text = "/menu"
	runtime.handleUpdate(ctx, groupID, update)
	if runtime.recovery.status(groupID) != recoveryBlocked {
		t.Fatal("unauthorized command did not keep readiness closed")
	}
}

func TestCommandAddressingAndSessionCallbacks(t *testing.T) {
	runtime := &Runtime{
		usernames: []string{"SyncUpBot", "SyncUpAlias"},
	}

	cases := []struct {
		text string
		want string
	}{
		{text: "/menu", want: "menu"},
		{text: "/menu@syncupbot", want: "menu"},
		{text: "/start@SYNCUPALIAS", want: "start"},
		{text: "/cancel@AnotherBot", want: ""},
		{text: "/menu@SyncUpBot@AnotherBot", want: ""},
	}

	for _, testCase := range cases {
		if got := runtime.messageCommand(testCase.text); got != testCase.want {
			t.Errorf("command %q = %q, want %q", testCase.text, got, testCase.want)
		}
	}

	if data := detailCallback("COMPACTSESSIONID", 0, -1); data != "detail:COMPACTSESSIONID:0" {
		t.Fatalf("compact session callback = %q", data)
	}

	longID := strings.Repeat("long-id", 40)
	if data := detailCallback(longID, 0, -1); data != "" {
		t.Fatalf("oversized session callback = %q", data)
	}

	maximumID := strings.Repeat("a", 55)
	if data := detailCallback(maximumID, 0, -1); len(data) != 64 {
		t.Fatalf("maximum-length callback = %q", data)
	}

	for _, invalidID := range []string{"", "invalid:id", maximumID + "a"} {
		if data := detailCallback(invalidID, 0, -1); data != "" {
			t.Fatalf("invalid session ID %q produced callback %q", invalidID, data)
		}
	}

	invalidSession := &scheduling.SessionDetailsDTO{
		SessionID: longID,
		Title:     "Meeting",
	}
	view := renderMainMenu(ChatGroup{}, invalidSession)
	if validKeyboard(view.keyboard) {
		t.Fatal("menu accepted an oversized session callback")
	}
}

func TestCommandsAddressedToAnotherBotAreNotAdmitted(t *testing.T) {
	ctx := context.Background()
	chats := &testRuntimeChats{
		groups: make(map[int64]ChatGroup),
	}
	runtime := &Runtime{
		chats:     chats,
		usernames: []string{"SyncUpBot"},
	}
	updates := make(chan int64, 1)
	executor := newUpdateExecutor(1, 2, 2, func(_ context.Context, _ string, update *models.Update) {
		updates <- update.ID
	})

	update := testGroupMessage(-10, 20)
	update.ID = 1
	update.Message.Text = "/menu@AnotherBot"
	if err := runtime.admit(ctx, executor, update); err != nil {
		t.Fatal(err)
	}

	if len(chats.groups) != 0 {
		t.Fatal("command for another bot registered a group")
	}

	update = testGroupMessage(-10, 20)
	update.ID = 2
	update.Message.Text = "/menu@SyncUpBot"
	if err := runtime.admit(ctx, executor, update); err != nil {
		t.Fatal(err)
	}
	if err := executor.shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	if len(updates) != 1 || <-updates != 2 {
		t.Fatal("executor did not admit only the command addressed to this bot")
	}
}

func TestConfirmedDetailUsesTruthfulTimezoneFallback(t *testing.T) {
	start := time.Date(2030, time.January, 10, 12, 0, 0, 0, time.UTC)
	confirmed := scheduling.TimeRangeDTO{
		Start: start,
		End:   start.Add(time.Hour),
	}
	details := scheduling.SessionDetailsDTO{
		SessionID:     "session",
		Title:         "Meeting",
		Status:        string(scheduling.SessionConfirmed),
		ConfirmedTime: &confirmed,
		Submissions: []scheduling.AvailabilitySubmissionDTO{
			{
				UserID:   "telegram:20",
				TimeZone: "Invalid/Zone",
				Ranges:   []scheduling.TimeRangeDTO{confirmed},
			},
		},
	}
	view := renderSessionDetail(ChatGroup{}, details, 0, 0)

	if !strings.Contains(view.text, "UTC: 2030.01.10 12:00") || strings.Contains(view.text, "Invalid/Zone:") {
		t.Fatalf("time zone fallback = %q", view.text)
	}
	if strings.Contains(view.text, "telegram:20") {
		t.Fatalf("session detail exposed Task 17 submission details: %q", view.text)
	}
}

func TestSettingsAuthorizationLocalizationAndDelivery(t *testing.T) {
	ctx := context.Background()
	groupID := "telegram:-10"
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-10: {
				GroupID:          groupID,
				CurrentChatID:    -10,
				Language:         LanguageEnglish,
				NotificationMode: NotificationDefault,
			},
			-20: {
				GroupID:          "telegram:-20",
				CurrentChatID:    -20,
				Language:         LanguageEnglish,
				NotificationMode: NotificationDefault,
			},
		},
	}
	lookup := &testMemberLookup{
		members: map[int64]*models.ChatMember{
			1:  testMember(models.ChatMemberTypeAdministrator, false),
			20: testMember(models.ChatMemberTypeAdministrator, false),
			21: testMember(models.ChatMemberTypeMember, false),
		},
	}
	service, err := scheduling.NewService(&recoveryTestRepository{}, time.Now, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}

	messenger := &recoveryTestMessenger{}
	runtime := &Runtime{
		chats: chats,
		authorizer: &authorizer{
			chats:   chats,
			members: lookup,
			botID:   1,
		},
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  messenger,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer runtime.recovery.cancel()
	runtime.recovery.setStatus(groupID, recoveryReady)

	command := testGroupMessage(-10, 21)
	command.Message.Text = "/language"
	runtime.handleUpdate(ctx, groupID, command)
	if !strings.Contains(messenger.messages[0].Text, "Only group administrators") {
		t.Fatalf("member settings response = %q", messenger.messages[0].Text)
	}

	command.Message.From.ID = 20
	runtime.handleUpdate(ctx, groupID, command)
	if !strings.Contains(messenger.messages[1].Text, "Group language") {
		t.Fatalf("language screen = %q", messenger.messages[1].Text)
	}

	command.Message.Text = "/notifications"
	runtime.handleUpdate(ctx, groupID, command)
	if !strings.Contains(messenger.messages[2].Text, "Group notifications") {
		t.Fatalf("notification screen = %q", messenger.messages[2].Text)
	}

	callback := &models.Update{
		ID: 1,
		CallbackQuery: &models.CallbackQuery{
			ID:   "settings",
			From: models.User{ID: 21},
			Data: "settings:language:ko",
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{
					ID: 4,
					Chat: models.Chat{
						ID:   -10,
						Type: models.ChatTypeGroup,
					},
				},
			},
		},
	}
	runtime.handleUpdate(ctx, groupID, callback)
	group, err := chats.FindByGroupID(ctx, groupID)
	if err != nil || group.Language != LanguageEnglish || len(messenger.edits) != 0 {
		t.Fatal("ordinary member changed group language")
	}

	callback.ID++
	callback.CallbackQuery.From.ID = 20
	runtime.handleUpdate(ctx, groupID, callback)
	group, err = chats.FindByGroupID(ctx, groupID)
	if err != nil || group.Language != LanguageKorean {
		t.Fatal("administrator's language selection was not saved")
	}
	if len(messenger.edits) != 1 || !strings.Contains(messenger.edits[0].Text, "그룹 언어") {
		t.Fatal("language selection did not render in the new language")
	}

	otherGroup, err := chats.FindByGroupID(ctx, "telegram:-20")
	if err != nil || otherGroup.Language != LanguageEnglish {
		t.Fatal("language change affected another group")
	}

	callback.ID++
	callback.CallbackQuery.Data = "menu"
	runtime.handleUpdate(ctx, groupID, callback)
	if !strings.Contains(messenger.edits[len(messenger.edits)-1].Text, "메인 메뉴") {
		t.Fatal("existing menu callback did not use the current language")
	}

	lookup.members[20] = testMember(models.ChatMemberTypeMember, false)
	callback.ID++
	callback.CallbackQuery.Data = "settings:notifications:off"
	runtime.handleUpdate(ctx, groupID, callback)
	group, _ = chats.FindByGroupID(ctx, groupID)
	if group.NotificationMode != NotificationDefault {
		t.Fatal("administrator demotion was not rechecked")
	}

	lookup.members[20] = testMember(models.ChatMemberTypeAdministrator, false)
	callback.ID++
	callback.CallbackQuery.Data = "settings:notifications:silent"
	runtime.handleUpdate(ctx, groupID, callback)
	group, _ = chats.FindByGroupID(ctx, groupID)
	if group.NotificationMode != NotificationSilent {
		t.Fatal("silent mode was not saved")
	}

	command.Message.Text = "/menu"
	runtime.handleUpdate(ctx, groupID, command)
	if !messenger.messages[len(messenger.messages)-1].DisableNotification {
		t.Fatal("silent mode did not silence requested group message")
	}

	messenger.editError = errors.New("temporary edit failure")
	writesBefore := chats.settingWrites
	callback.ID++
	callback.CallbackQuery.Data = "settings:notifications:off"
	runtime.handleUpdate(ctx, groupID, callback)
	group, _ = chats.FindByGroupID(ctx, groupID)
	if group.NotificationMode != NotificationOff {
		t.Fatal("failed screen refresh lost the successful settings change")
	}
	if chats.settingWrites != writesBefore+1 {
		t.Fatal("failed screen refresh repeated the settings change")
	}
	if !strings.Contains(messenger.callbacks[len(messenger.callbacks)-1].Text, "변경") {
		t.Fatal("failed screen refresh did not acknowledge the successful change")
	}

	messageCount := len(messenger.messages)
	runtime.notifyDeparture(ctx, group)
	if len(messenger.messages) != messageCount {
		t.Fatal("off mode did not suppress automatic notification")
	}

	runtime.handleUpdate(ctx, groupID, command)
	if len(messenger.messages) != messageCount+1 {
		t.Fatal("off mode suppressed an explicitly requested menu")
	}

	messenger.editError = nil
	writesBefore = chats.settingWrites
	callback.ID++
	callback.CallbackQuery.Data = "settings:notifications:invalid"
	runtime.handleUpdate(ctx, groupID, callback)
	if chats.settingWrites != writesBefore {
		t.Fatal("invalid notification mode reached persistence")
	}

	chats.settingsError = errors.New("database unavailable")
	callback.ID++
	callback.CallbackQuery.Data = "settings:notifications:default"
	runtime.handleUpdate(ctx, groupID, callback)
	group, _ = chats.FindByGroupID(ctx, groupID)
	if group.NotificationMode != NotificationOff {
		t.Fatal("failed settings write changed notification mode")
	}

	chats.settingsError = nil
	callback.ID++
	callback.CallbackQuery.Data = "settings:notifications:default"
	runtime.handleUpdate(ctx, groupID, callback)
	group, _ = chats.FindByGroupID(ctx, groupID)
	if group.NotificationMode != NotificationDefault {
		t.Fatal("default notification mode was not restored")
	}
}

func TestLocalizationFallsBackToEnglishAndFormatsValues(t *testing.T) {
	if got := message(Language("unknown"), msgCurrentSetting, "Silent"); got != "Current: Silent" {
		t.Fatalf("default language fallback = %q", got)
	}

	if got := message(LanguageKorean, msgMenuSession, "Meeting", 3); got != "\nMeeting\n제출: 3" {
		t.Fatalf("localized dynamic message = %q", got)
	}

	for key := range messageResources[LanguageEnglish] {
		if _, exists := messageResources[LanguageKorean][key]; !exists {
			t.Errorf("missing Korean translation for %q", key)
		}
	}

	missing := message(LanguageEnglish, messageKey("missing_test_key"))
	if missing != "[missing translation: missing_test_key]" {
		t.Fatalf("missing translation was hidden: %q", missing)
	}
}

func TestLanguageChoicesUseSupportedNativeNames(t *testing.T) {
	for _, language := range []Language{LanguageEnglish, LanguageKorean} {
		group := ChatGroup{
			Language: language,
		}
		view := renderSettings(group, "language")
		choices := view.keyboard[0]

		if len(choices) != len(supportedLanguages) {
			t.Fatalf("language %s has %d choices", language, len(choices))
		}

		for index, supported := range supportedLanguages {
			if !supported.language.IsSupported() {
				t.Fatalf("language %s is not accepted", supported.language)
			}

			if choices[index].Text != supported.nativeName ||
				choices[index].CallbackData != "settings:language:"+string(supported.language) {
				t.Fatalf("language choice = %+v", choices[index])
			}
		}

		if choices[0].Text != "English" || choices[1].Text != "한국어" {
			t.Fatalf("language names are not native: %+v", choices)
		}
	}

	if Language("unsupported").IsSupported() {
		t.Fatal("unsupported language was accepted")
	}
}

func TestSessionCreationRenameAndDeletionFlows(t *testing.T) {
	ctx := context.Background()
	groupID := "telegram:-10"
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-10: {
				GroupID:          groupID,
				CurrentChatID:    -10,
				Language:         LanguageEnglish,
				NotificationMode: NotificationOff,
			},
		},
	}
	lookup := &testMemberLookup{
		members: map[int64]*models.ChatMember{
			1:  testMember(models.ChatMemberTypeAdministrator, false),
			20: testMember(models.ChatMemberTypeMember, false),
			21: testMember(models.ChatMemberTypeMember, false),
		},
	}
	repository := &recoveryTestRepository{}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "session-id" })
	if err != nil {
		t.Fatal(err)
	}

	messenger := &recoveryTestMessenger{}
	runtime := &Runtime{
		chats: chats,
		authorizer: &authorizer{
			chats:   chats,
			members: lookup,
			botID:   1,
		},
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  messenger,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer runtime.recovery.cancel()
	runtime.recovery.setStatus(groupID, recoveryReady)

	callback := &models.Update{
		ID: 1,
		CallbackQuery: &models.CallbackQuery{
			ID: "callback",
			From: models.User{
				ID:        20,
				FirstName: "😀 J",
			},
			Data: "create",
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{
					ID: 50,
					Chat: models.Chat{
						ID:   -10,
						Type: models.ChatTypeGroup,
					},
				},
			},
		},
	}
	runtime.handleUpdate(ctx, groupID, callback)
	key := InputKey{
		GroupID: groupID,
		UserID:  "telegram:20",
	}
	state, err := runtime.inputs.Get(key)
	if err != nil || state.Operation != flowCreate || state.PromptMessageID == 0 {
		t.Fatalf("creation flow = %+v, %v", state, err)
	}
	forceReply, ok := messenger.messages[0].ReplyMarkup.(*models.ForceReply)
	if !ok || !forceReply.Selective {
		t.Fatal("title prompt did not request a reply")
	}

	entities := messenger.messages[0].Entities
	if len(entities) != 1 || entities[0].Type != models.MessageEntityTypeTextMention ||
		entities[0].User == nil || entities[0].User.ID != 20 || entities[0].Length != 4 {
		t.Fatalf("title prompt did not target its owner: %+v", entities)
	}

	reply := testGroupMessage(-10, 21)
	reply.Message.Text = "other user"
	reply.Message.ReplyToMessage = &models.Message{ID: int(state.PromptMessageID)}
	runtime.handleUpdate(ctx, groupID, reply)
	if repository.session != nil {
		t.Fatal("another user's reply created a session")
	}

	reply.Message.From.ID = 20
	reply.Message.ReplyToMessage.ID++
	runtime.handleUpdate(ctx, groupID, reply)
	if repository.session != nil {
		t.Fatal("uncorrelated reply created a session")
	}

	reply.Message.ReplyToMessage.ID = int(state.PromptMessageID)
	reply.Message.Text = strings.Repeat("가", 51)
	runtime.handleUpdate(ctx, groupID, reply)
	if repository.session != nil {
		t.Fatal("invalid title created a session")
	}

	reply.Message.Text = "  팀 회의  "
	runtime.handleUpdate(ctx, groupID, reply)
	if repository.session == nil || repository.session.Title() != "팀 회의" {
		t.Fatal("trimmed Unicode title was not created")
	}
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("completed creation input remained active")
	}

	callback.ID++
	callback.CallbackQuery.Data = "rename:session-id"
	runtime.handleUpdate(ctx, groupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil || state.Operation != flowRename {
		t.Fatal("rename flow did not start")
	}
	originalPrompt := state.PromptMessageID

	callback.ID++
	callback.CallbackQuery.Data = "delete:session-id"
	runtime.handleUpdate(ctx, groupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil || state.Step != stepTitle || state.PromptMessageID != originalPrompt {
		t.Fatal("replacement prompt changed the original input")
	}
	pendingPrompt := int64(len(messenger.messages))
	if _, err := runtime.inputs.GetReplacement(key, state.FlowID, pendingPrompt); err != nil {
		t.Fatal("starting another flow did not ask for replacement")
	}

	callback.ID++
	callback.CallbackQuery.Data = "flow:replace_no:" + state.FlowID
	callback.CallbackQuery.Message.Message.ID = int(pendingPrompt)
	runtime.handleUpdate(ctx, groupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil || state.Step != stepTitle || state.PromptMessageID != originalPrompt {
		t.Fatal("declining replacement did not restore the original flow")
	}

	reply.Message.Text = " Renamed "
	reply.Message.ReplyToMessage.ID = int(originalPrompt)
	messenger.sendError = errors.New("delivery unavailable")
	runtime.handleUpdate(ctx, groupID, reply)
	if repository.session.Title() != "Renamed" {
		t.Fatal("rename was not saved")
	}

	messenger.sendError = nil
	writesAfterRename := repository.updates
	runtime.handleUpdate(ctx, groupID, reply)
	if repository.updates != writesAfterRename {
		t.Fatal("failed result delivery caused rename to be repeated")
	}

	callback.ID++
	callback.CallbackQuery.Data = "delete:session-id"
	callback.CallbackQuery.Message.Message.ID = 50
	runtime.handleUpdate(ctx, groupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil || state.Operation != flowDelete {
		t.Fatal("deletion flow did not start")
	}

	otherKey := InputKey{
		GroupID: groupID,
		UserID:  "telegram:21",
	}
	_, err = runtime.inputs.Start(otherKey, InputState{
		Operation: "edit",
		SessionID: "session-id",
	})
	if err != nil {
		t.Fatal(err)
	}

	callback.ID++
	callback.CallbackQuery.Data = "flow:delete:" + state.FlowID
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	callback.CallbackQuery.From.ID = 21
	runtime.handleUpdate(ctx, groupID, callback)
	if repository.session == nil {
		t.Fatal("another user confirmed deletion")
	}

	callback.CallbackQuery.From.ID = 20
	callback.CallbackQuery.Message.Message.ID++
	runtime.handleUpdate(ctx, groupID, callback)
	if repository.session == nil {
		t.Fatal("outdated screen confirmed deletion")
	}

	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	messenger.sendError = errors.New("delivery unavailable")
	runtime.handleUpdate(ctx, groupID, callback)
	if repository.session != nil {
		t.Fatal("deletion did not remove the session")
	}
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgDeletionDone) {
		t.Fatal("failed result delivery concealed the successful deletion")
	}

	messenger.sendError = nil
	if _, err := runtime.inputs.Get(otherKey); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("deletion did not invalidate other input targeting the session")
	}

	runtime.handleUpdate(ctx, groupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("replayed deletion was not rejected")
	}

	confirmed, err := scheduling.NewSession("confirmed", groupID, "Confirmed", "telegram:20")
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now().Add(time.Hour)
	timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}
	if err := confirmed.SubmitAvailability("telegram:20", "UTC", availability); err != nil {
		t.Fatal(err)
	}
	if err := confirmed.Confirm(timeRange, time.Now()); err != nil {
		t.Fatal(err)
	}

	repository.session = confirmed
	callback.CallbackQuery.Message.Message.ID = 50
	callback.CallbackQuery.Data = "rename:confirmed"
	runtime.handleUpdate(ctx, groupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgSessionClosed) {
		t.Fatal("confirmed session allowed a rename flow")
	}

	callback.CallbackQuery.Data = "delete:confirmed"
	runtime.handleUpdate(ctx, groupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil || state.SessionID != "confirmed" {
		t.Fatal("confirmed session deletion flow did not start")
	}

	callback.CallbackQuery.Data = "flow:delete:" + state.FlowID
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	runtime.handleUpdate(ctx, groupID, callback)
	if repository.session != nil {
		t.Fatal("confirmed session was not deleted")
	}
}

func TestSessionFlowReplacementExpiryAndDeliveryPolicy(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC)
	groupID := "telegram:-10"
	group := ChatGroup{
		GroupID:          groupID,
		CurrentChatID:    -10,
		Language:         LanguageEnglish,
		NotificationMode: NotificationDefault,
	}
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{-10: group},
	}
	lookup := &testMemberLookup{
		members: map[int64]*models.ChatMember{
			1:  testMember(models.ChatMemberTypeAdministrator, false),
			20: testMember(models.ChatMemberTypeMember, false),
		},
	}
	repository := &recoveryTestRepository{}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}

	messenger := &recoveryTestMessenger{}
	runtime := &Runtime{
		chats: chats,
		authorizer: &authorizer{
			chats:   chats,
			members: lookup,
			botID:   1,
		},
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  messenger,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	runtime.inputs.now = func() time.Time { return now }
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer runtime.recovery.cancel()
	runtime.recovery.setStatus(groupID, recoveryReady)

	callback := &models.Update{
		ID: 1,
		CallbackQuery: &models.CallbackQuery{
			ID:   "callback",
			From: models.User{ID: 20},
			Data: "create",
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{
					ID:   10,
					Chat: models.Chat{ID: -10, Type: models.ChatTypeGroup},
				},
			},
		},
	}
	runtime.handleUpdate(ctx, groupID, callback)
	key := InputKey{
		GroupID: groupID,
		UserID:  "telegram:20",
	}
	original, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	now = now.Add(29 * time.Minute)
	messenger.sendError = errors.New("prompt delivery failed")
	runtime.handleUpdate(ctx, groupID, callback)
	active, err := runtime.inputs.Get(key)
	if err != nil || !active.LastActivity.Equal(now) || runtime.inputs.HasReplacement(key, original.FlowID) {
		t.Fatal("valid replacement request did not renew input after failed prompt delivery")
	}

	messenger.sendError = nil
	now = now.Add(29 * time.Minute)
	runtime.handleUpdate(ctx, groupID, callback)
	pending, err := runtime.inputs.GetReplacement(key, original.FlowID, int64(len(messenger.messages)))
	if err != nil || pending.Operation != flowCreate {
		t.Fatal("replacement confirmation was not created")
	}

	current, err := runtime.inputs.Get(key)
	if err != nil || current.FlowID != original.FlowID || current.Step != original.Step ||
		current.SessionID != original.SessionID || current.PromptMessageID != original.PromptMessageID ||
		!current.LastActivity.Equal(now) {
		t.Fatal("pending replacement changed the active input")
	}

	callback.CallbackQuery.Data = "flow:replace_yes:" + pending.FlowID
	callback.CallbackQuery.Message.Message.ID = int(pending.PromptMessageID)
	runtime.handleUpdate(ctx, groupID, callback)
	replacement, err := runtime.inputs.Get(key)
	if err != nil || replacement.FlowID == original.FlowID || replacement.Step != stepTitle {
		t.Fatal("replacement did not create a new flow")
	}

	runtime.handleUpdate(ctx, groupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("old replacement confirmation remained valid")
	}

	now = now.Add(30 * time.Minute)
	reply := testGroupMessage(-10, 20)
	reply.Message.Text = "Late title"
	reply.Message.ReplyToMessage = &models.Message{
		ID: int(replacement.PromptMessageID),
	}
	count := len(messenger.messages)
	runtime.handleUpdate(ctx, groupID, reply)
	if len(messenger.messages) != count+1 || messenger.messages[count].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("expired title reply did not receive an expiration response")
	}

	callback.CallbackQuery.Data = "create"
	callback.CallbackQuery.Message.Message.ID = 10
	runtime.handleUpdate(ctx, groupID, callback)
	active, err = runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(ctx, groupID, callback)
	pendingID := int64(len(messenger.messages))
	if _, err := runtime.inputs.GetReplacement(key, active.FlowID, pendingID); err != nil {
		t.Fatal("replacement confirmation was not created")
	}

	reply.Message.Text = "Original remains usable"
	reply.Message.ReplyToMessage.ID = int(active.PromptMessageID)
	runtime.handleUpdate(ctx, groupID, reply)
	if repository.session == nil || repository.session.Title() != "Original remains usable" {
		t.Fatal("original prompt stopped working while replacement was pending")
	}

	callback.CallbackQuery.Data = "flow:replace_yes:" + active.FlowID
	callback.CallbackQuery.Message.Message.ID = int(pendingID)
	runtime.handleUpdate(ctx, groupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("replacement remained valid after the original flow completed")
	}

	for _, testCase := range []struct {
		mode          NotificationMode
		defaultSilent bool
		wantSilent    bool
	}{
		{mode: NotificationDefault, defaultSilent: false, wantSilent: false},
		{mode: NotificationDefault, defaultSilent: true, wantSilent: true},
		{mode: NotificationSilent, defaultSilent: false, wantSilent: true},
		{mode: NotificationOff, defaultSilent: true, wantSilent: false},
	} {
		group.NotificationMode = testCase.mode
		before := len(messenger.messages)
		runtime.sendMutationResponse(ctx, group, "result", nil, testCase.defaultSilent)
		if len(messenger.messages) != before+1 || messenger.messages[before].DisableNotification != testCase.wantSilent {
			t.Fatalf("result delivery for %s: %+v", testCase.mode, messenger.messages[before:])
		}
	}
}

func TestDeletingPendingReplacementPreservesOriginalInput(t *testing.T) {
	manager := NewInputStateManager()
	key := InputKey{
		GroupID: "group",
		UserID:  "user",
	}
	state, err := manager.Start(key, InputState{
		Operation:       flowRename,
		SessionID:       "original",
		Step:            stepTitle,
		PromptMessageID: 10,
	})
	if err != nil {
		t.Fatal(err)
	}

	pending := inputReplacement{
		FlowID:          state.FlowID,
		PromptMessageID: 20,
		Operation:       flowDelete,
		SessionID:       "deleted",
	}
	if err := manager.SetReplacement(key, pending); err != nil {
		t.Fatal(err)
	}

	manager.InvalidateSession("group", "deleted")
	current, err := manager.Get(key)
	if err != nil || current.SessionID != "original" || current.Step != stepTitle || current.PromptMessageID != 10 {
		t.Fatalf("original input after deletion = %+v, %v", current, err)
	}
	if manager.HasReplacement(key, state.FlowID) {
		t.Fatal("deleted replacement target remained pending")
	}

	if err := manager.SetReplacement(key, pending); err != nil {
		t.Fatal(err)
	}

	current.Step = "next"
	if _, err := manager.Update(key, current.FlowID, current); err != nil {
		t.Fatal(err)
	}
	if manager.HasReplacement(key, state.FlowID) {
		t.Fatal("replacement remained valid after the active screen changed")
	}
}

func TestUnrelatedRepliesDoNotAuthorizeOrStartRecovery(t *testing.T) {
	ctx := context.Background()
	groupID := "telegram:-10"
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-10: {
				GroupID:       groupID,
				CurrentChatID: -10,
			},
		},
	}
	lookup := &testMemberLookup{
		members: map[int64]*models.ChatMember{
			1:  testMember(models.ChatMemberTypeAdministrator, false),
			20: testMember(models.ChatMemberTypeMember, false),
		},
	}
	service, err := scheduling.NewService(&recoveryTestRepository{}, time.Now, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}

	messenger := &recoveryTestMessenger{}
	runtime := &Runtime{
		chats: chats,
		authorizer: &authorizer{
			chats:   chats,
			members: lookup,
			botID:   1,
		},
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  messenger,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer runtime.recovery.cancel()

	key := InputKey{
		GroupID: groupID,
		UserID:  "telegram:20",
	}
	_, err = runtime.inputs.Start(key, InputState{
		Operation:       flowCreate,
		Step:            stepTitle,
		PromptMessageID: 42,
	})
	if err != nil {
		t.Fatal(err)
	}

	reply := testGroupMessage(-10, 20)
	reply.Message.Text = "unrelated conversation"
	reply.Message.ReplyToMessage = &models.Message{
		ID: 41,
	}
	runtime.handleUpdate(ctx, groupID, reply)
	if len(lookup.calls) != 0 || len(messenger.messages) != 0 ||
		runtime.recovery.status(groupID) != recoveryUnknown {
		t.Fatal("unrelated reply triggered authorization, recovery, or a response")
	}

	reply.Message.ReplyToMessage.ID = 42
	reply.Message.Text = strings.Repeat("x", 51)
	runtime.handleUpdate(ctx, groupID, reply)
	if len(lookup.calls) == 0 || len(messenger.messages) != 1 {
		t.Fatal("matching reply did not reach authorized input handling")
	}
}

func TestTitleFlowInvalidationDependsOnFailure(t *testing.T) {
	ctx := context.Background()
	groupID := "telegram:-10"
	session, err := scheduling.NewSession("session", groupID, "Original", "telegram:20")
	if err != nil {
		t.Fatal(err)
	}

	repository := &recoveryTestRepository{
		session: session,
	}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "new" })
	if err != nil {
		t.Fatal(err)
	}

	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-10: {
				GroupID:       groupID,
				CurrentChatID: -10,
			},
		},
	}
	lookup := &testMemberLookup{
		members: map[int64]*models.ChatMember{
			1:  testMember(models.ChatMemberTypeAdministrator, false),
			20: testMember(models.ChatMemberTypeMember, false),
		},
	}
	runtime := &Runtime{
		chats: chats,
		authorizer: &authorizer{
			chats:   chats,
			members: lookup,
			botID:   1,
		},
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  &recoveryTestMessenger{},
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer runtime.recovery.cancel()
	runtime.recovery.setStatus(groupID, recoveryReady)

	key := InputKey{
		GroupID: groupID,
		UserID:  "telegram:20",
	}
	_, err = runtime.inputs.Start(key, InputState{
		Operation:       flowRename,
		SessionID:       "session",
		Step:            stepTitle,
		PromptMessageID: 42,
	})
	if err != nil {
		t.Fatal(err)
	}

	reply := testGroupMessage(-10, 20)
	reply.Message.Text = "New title"
	reply.Message.ReplyToMessage = &models.Message{
		ID: 42,
	}
	repository.updateError = &scheduling.Error{
		Kind: scheduling.Internal,
	}
	runtime.handleUpdate(ctx, groupID, reply)
	if _, err := runtime.inputs.Get(key); err != nil {
		t.Fatal("temporary error discarded the input")
	}

	repository.updateError = &scheduling.Error{
		Kind: scheduling.InvalidState,
	}
	runtime.handleUpdate(ctx, groupID, reply)
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("invalid session state did not discard the input")
	}

	_, err = runtime.inputs.Start(key, InputState{
		Operation:       flowRename,
		SessionID:       "session",
		Step:            stepTitle,
		PromptMessageID: 42,
	})
	if err != nil {
		t.Fatal(err)
	}

	repository.updateError = nil
	repository.session = nil
	runtime.handleUpdate(ctx, groupID, reply)
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("deleted session did not invalidate the rename input")
	}

	_, err = runtime.inputs.Start(key, InputState{
		Operation:       flowCreate,
		Step:            stepTitle,
		PromptMessageID: 42,
	})
	if err != nil {
		t.Fatal(err)
	}

	repository.session = session
	runtime.handleUpdate(ctx, groupID, reply)
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("competing open session did not invalidate creation input")
	}
}

func TestReplacementActivityExtendsInputTimeout(t *testing.T) {
	manager := NewInputStateManager()
	now := time.Date(2030, time.January, 1, 12, 0, 0, 0, time.UTC)
	manager.now = func() time.Time { return now }

	key := InputKey{
		GroupID: "group",
		UserID:  "user",
	}
	original, err := manager.Start(key, InputState{
		Operation:       flowRename,
		SessionID:       "session",
		Step:            stepTitle,
		PromptMessageID: 10,
	})
	if err != nil {
		t.Fatal(err)
	}

	now = now.Add(29 * time.Minute)
	pending := inputReplacement{
		FlowID:          original.FlowID,
		PromptMessageID: 20,
		Operation:       flowDelete,
		SessionID:       "session",
	}
	if err := manager.SetReplacement(key, pending); err != nil {
		t.Fatal(err)
	}

	state, err := manager.Get(key)
	if err != nil || !state.LastActivity.Equal(now) || state.Step != original.Step ||
		state.PromptMessageID != original.PromptMessageID {
		t.Fatalf("replacement request activity = %+v, %v", state, err)
	}

	lastValidActivity := now
	now = now.Add(20 * time.Minute)
	if _, err := manager.GetReplacementForAction(key, original.FlowID, 21); !errors.Is(err, ErrInputOutdated) {
		t.Fatalf("wrong screen = %v", err)
	}
	if err := manager.CancelReplacement(key, "other-flow", 20); !errors.Is(err, ErrInputOutdated) {
		t.Fatalf("wrong flow = %v", err)
	}
	if err := manager.RecordActivity(key, "other-flow"); !errors.Is(err, ErrInputOutdated) {
		t.Fatalf("wrong flow activity = %v", err)
	}
	if err := manager.SetReplacement(key, pending); !errors.Is(err, ErrInputAlreadyActive) {
		t.Fatalf("duplicate replacement = %v", err)
	}

	state, err = manager.Get(key)
	if err != nil || !state.LastActivity.Equal(lastValidActivity) {
		t.Fatalf("invalid actions extended input = %+v, %v", state, err)
	}

	now = lastValidActivity.Add(29 * time.Minute)
	if _, err := manager.GetReplacementForAction(key, original.FlowID, 20); err != nil {
		t.Fatal(err)
	}

	state, err = manager.Get(key)
	if err != nil || !state.LastActivity.Equal(now) {
		t.Fatalf("valid confirmation activity = %+v, %v", state, err)
	}

	now = now.Add(29 * time.Minute)
	if err := manager.CancelReplacement(key, original.FlowID, 20); err != nil {
		t.Fatal(err)
	}

	cancelledAt := now
	state, err = manager.Get(key)
	if err != nil || !state.LastActivity.Equal(cancelledAt) {
		t.Fatalf("valid cancellation activity = %+v, %v", state, err)
	}

	now = cancelledAt.Add(29 * time.Minute)
	if _, err := manager.Get(key); err != nil {
		t.Fatalf("input expired before renewed deadline: %v", err)
	}

	now = cancelledAt.Add(30 * time.Minute)
	if _, err := manager.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatalf("input did not expire at renewed deadline: %v", err)
	}
}

func TestReplacementConfirmationRenewsAndRejectsExpiredInputs(t *testing.T) {
	manager := NewInputStateManager()
	now := time.Date(2030, time.January, 1, 12, 0, 0, 0, time.UTC)
	manager.now = func() time.Time { return now }

	key := InputKey{
		GroupID: "group",
		UserID:  "user",
	}
	state, err := manager.Start(key, InputState{
		Operation: "first",
	})
	if err != nil {
		t.Fatal(err)
	}

	pending := inputReplacement{
		FlowID:          state.FlowID,
		PromptMessageID: 10,
		Operation:       "second",
	}
	if err := manager.SetReplacement(key, pending); err != nil {
		t.Fatal(err)
	}

	now = now.Add(29 * time.Minute)
	next, err := manager.ConfirmReplacement(key, state.FlowID, 10, InputState{
		Operation: "second",
	})
	if err != nil || !next.LastActivity.Equal(now) || next.FlowID == state.FlowID {
		t.Fatalf("confirmed replacement = %+v, %v", next, err)
	}

	pending = inputReplacement{
		FlowID:          next.FlowID,
		PromptMessageID: 11,
		Operation:       "third",
	}
	if err := manager.SetReplacement(key, pending); err != nil {
		t.Fatal(err)
	}

	now = now.Add(30 * time.Minute)
	if _, err := manager.GetReplacementForAction(key, next.FlowID, 11); !errors.Is(err, ErrInputOutdated) {
		t.Fatalf("expired confirmation = %v", err)
	}
	if _, err := manager.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatalf("expired input was revived: %v", err)
	}
}

func TestAvailabilityWithdrawalFlow(t *testing.T) {
	ctx := context.Background()
	currentTime := time.Now()
	groupID := "telegram:-10"
	session, err := scheduling.NewSession("session", groupID, "Meeting", "telegram:20")
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now().Add(time.Hour)
	timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}
	if err := session.SubmitAvailability("telegram:20", "Asia/Seoul", availability); err != nil {
		t.Fatal(err)
	}
	if err := session.SubmitAvailability("telegram:21", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	repository := &recoveryTestRepository{
		session: session,
	}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "new" })
	if err != nil {
		t.Fatal(err)
	}

	group := ChatGroup{
		GroupID:          groupID,
		CurrentChatID:    -10,
		Language:         LanguageEnglish,
		NotificationMode: NotificationDefault,
	}
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{-10: group},
	}
	lookup := &testMemberLookup{
		members: map[int64]*models.ChatMember{
			1:  testMember(models.ChatMemberTypeAdministrator, false),
			20: testMember(models.ChatMemberTypeMember, false),
			21: testMember(models.ChatMemberTypeMember, false),
			22: testMember(models.ChatMemberTypeMember, false),
		},
	}
	messenger := &recoveryTestMessenger{}
	runtime := &Runtime{
		chats: chats,
		authorizer: &authorizer{
			chats:   chats,
			members: lookup,
			botID:   1,
		},
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  messenger,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	runtime.recovery = newGroupRecovery(runtime, nil, ctx)
	defer runtime.recovery.cancel()
	runtime.recovery.setStatus(groupID, recoveryReady)
	runtime.inputs.now = func() time.Time { return currentTime }

	open, err := service.GetOpenSession(ctx, groupID)
	if err != nil {
		t.Fatal(err)
	}
	menu := renderMainMenu(group, open)
	details, err := service.GetSession(ctx, "session", groupID)
	if err != nil {
		t.Fatal(err)
	}
	detail := renderSessionDetail(group, details, 0, 0)
	for _, view := range []screen{menu, detail} {
		found := false
		for _, row := range view.keyboard {
			for _, item := range row {
				if item.CallbackData == "withdraw:session" {
					found = true
				}
			}
		}
		if !found {
			t.Fatal("withdrawal was not exposed on an open session screen")
		}
	}

	callback := &models.Update{
		ID: 1,
		CallbackQuery: &models.CallbackQuery{
			ID:   "callback",
			From: models.User{ID: 22},
			Data: "withdraw:session",
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{
					ID: 50,
					Chat: models.Chat{
						ID:   -10,
						Type: models.ChatTypeGroup,
					},
				},
			},
		},
	}
	runtime.handleUpdate(ctx, groupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgNoAvailability) {
		t.Fatal("member without a submission was not told withdrawal is unavailable")
	}

	key := InputKey{
		GroupID: groupID,
		UserID:  "telegram:20",
	}
	editing, err := runtime.inputs.Start(key, InputState{
		Operation:       "edit_availability",
		SessionID:       "session",
		Step:            "editing",
		PromptMessageID: 70,
	})
	if err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.From.ID = 20
	runtime.handleUpdate(ctx, groupID, callback)
	pendingPrompt := int64(len(messenger.messages))
	if _, err := runtime.inputs.GetReplacement(key, editing.FlowID, pendingPrompt); err != nil {
		t.Fatal("withdrawal did not request confirmation before replacing an edit")
	}
	current, err := runtime.inputs.Get(key)
	if err != nil || current.FlowID != editing.FlowID || current.Step != "editing" {
		t.Fatal("withdrawal changed an edit before replacement was confirmed")
	}

	callback.CallbackQuery.Data = "flow:replace_yes:" + editing.FlowID
	callback.CallbackQuery.Message.Message.ID = int(pendingPrompt)
	runtime.handleUpdate(ctx, groupID, callback)
	state, err := runtime.inputs.Get(key)
	if err != nil || state.Operation != flowWithdraw || state.Step != stepWithdraw {
		t.Fatalf("withdrawal input = %+v, %v", state, err)
	}
	if !strings.Contains(messenger.messages[len(messenger.messages)-1].Text, "time zone") {
		t.Fatal("confirmation did not explain the entire withdrawal")
	}

	otherKey := InputKey{
		GroupID: groupID,
		UserID:  "telegram:21",
	}
	_, err = runtime.inputs.Start(otherKey, InputState{
		Operation: "edit_availability",
		SessionID: "session",
	})
	if err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "flow:withdraw:" + state.FlowID
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	callback.CallbackQuery.From.ID = 21
	runtime.handleUpdate(ctx, groupID, callback)
	if _, exists := session.FindSubmissionByUserID("telegram:20"); !exists {
		t.Fatal("another member withdrew the owner's availability")
	}

	callback.CallbackQuery.From.ID = 20
	callback.CallbackQuery.Message.Message.ID++
	runtime.handleUpdate(ctx, groupID, callback)
	if _, exists := session.FindSubmissionByUserID("telegram:20"); !exists {
		t.Fatal("an outdated confirmation withdrew availability")
	}

	removed, err := service.WithdrawAvailability(ctx, "session", groupID, "telegram:20")
	if err != nil || !removed {
		t.Fatalf("concurrent withdrawal = %v, %v", removed, err)
	}

	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	messageCount := len(messenger.messages)
	runtime.handleUpdate(ctx, groupID, callback)
	if len(messenger.messages) != messageCount ||
		messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgNoAvailability) {
		t.Fatal("no-op withdrawal produced a false announcement")
	}

	if err := session.SubmitAvailability("telegram:20", "Asia/Seoul", availability); err != nil {
		t.Fatal(err)
	}
	callback.CallbackQuery.Data = "withdraw:session"
	callback.CallbackQuery.Message.Message.ID = 50
	runtime.handleUpdate(ctx, groupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "flow:cancel:" + state.FlowID
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	runtime.handleUpdate(ctx, groupID, callback)
	if _, exists := session.FindSubmissionByUserID("telegram:20"); !exists {
		t.Fatal("cancelling withdrawal removed availability")
	}

	callback.CallbackQuery.Data = "withdraw:session"
	callback.CallbackQuery.Message.Message.ID = 50
	runtime.handleUpdate(ctx, groupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	currentTime = currentTime.Add(29 * time.Minute)
	otherState, err := runtime.inputs.Get(otherKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.inputs.Update(otherKey, otherState.FlowID, otherState); err != nil {
		t.Fatal(err)
	}

	currentTime = currentTime.Add(time.Minute)
	callback.CallbackQuery.Data = "flow:withdraw:" + state.FlowID
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	runtime.handleUpdate(ctx, groupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("expired withdrawal confirmation was accepted")
	}
	if _, exists := session.FindSubmissionByUserID("telegram:20"); !exists {
		t.Fatal("expired confirmation removed availability")
	}

	callback.CallbackQuery.Data = "withdraw:session"
	callback.CallbackQuery.Message.Message.ID = 50
	runtime.handleUpdate(ctx, groupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "flow:withdraw:" + state.FlowID
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	messageCount = len(messenger.messages)
	runtime.handleUpdate(ctx, groupID, callback)
	if len(messenger.messages) != messageCount+1 || !messenger.messages[messageCount].DisableNotification {
		t.Fatal("successful withdrawal did not send one silent result")
	}

	mine, err := service.GetMyAvailability(ctx, "session", groupID, "telegram:20")
	if err != nil || mine != nil {
		t.Fatalf("withdrawal retained availability or time zone: %+v, %v", mine, err)
	}
	other, err := service.GetMyAvailability(ctx, "session", groupID, "telegram:21")
	if err != nil || other == nil {
		t.Fatal("withdrawal removed another member's submission")
	}
	if _, err := runtime.inputs.Get(otherKey); err != nil {
		t.Fatal("withdrawal cleared another member's editing state")
	}

	runtime.handleUpdate(ctx, groupID, callback)
	if len(messenger.messages) != messageCount+1 {
		t.Fatal("replayed withdrawal sent another result")
	}

	if err := session.SubmitAvailability("telegram:20", "UTC", availability); err != nil {
		t.Fatal(err)
	}
	callback.CallbackQuery.Data = "withdraw:session"
	callback.CallbackQuery.Message.Message.ID = 50
	runtime.handleUpdate(ctx, groupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	messenger.sendError = errors.New("result delivery failed")
	callback.CallbackQuery.Data = "flow:withdraw:" + state.FlowID
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	runtime.handleUpdate(ctx, groupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgWithdrawalDone) {
		t.Fatal("failed result delivery concealed the successful withdrawal")
	}
	if _, exists := session.FindSubmissionByUserID("telegram:20"); exists {
		t.Fatal("failed result delivery prevented withdrawal")
	}

	messenger.sendError = nil
	writesAfterWithdrawal := repository.updates
	runtime.handleUpdate(ctx, groupID, callback)
	if repository.updates != writesAfterWithdrawal {
		t.Fatal("failed result delivery caused withdrawal to be repeated")
	}

	if err := session.SubmitAvailability("telegram:20", "UTC", availability); err != nil {
		t.Fatal(err)
	}
	callback.CallbackQuery.Data = "withdraw:session"
	callback.CallbackQuery.Message.Message.ID = 50
	runtime.handleUpdate(ctx, groupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	if err := session.Confirm(timeRange, time.Now()); err != nil {
		t.Fatal(err)
	}
	callback.CallbackQuery.Data = "flow:withdraw:" + state.FlowID
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	messageCount = len(messenger.messages)
	runtime.handleUpdate(ctx, groupID, callback)
	if len(messenger.messages) != messageCount ||
		messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgSessionClosed) {
		t.Fatal("confirmed session allowed or announced withdrawal")
	}
	if _, exists := session.FindSubmissionByUserID("telegram:20"); !exists {
		t.Fatal("withdrawal changed a confirmed session")
	}
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("confirmed session left the withdrawal input active")
	}
}

func availabilityTestRuntime(t *testing.T) (*Runtime, *recoveryTestRepository, *recoveryTestMessenger, InputKey, *models.Update) {
	t.Helper()

	groupID := "telegram:-10"
	session, err := scheduling.NewSession("session", groupID, "Meeting", "telegram:20")
	if err != nil {
		t.Fatal(err)
	}

	repository := &recoveryTestRepository{
		session: session,
	}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "new" })
	if err != nil {
		t.Fatal(err)
	}

	searcher, err := timezone.New()
	if err != nil {
		t.Fatal(err)
	}

	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-10: {
				GroupID:          groupID,
				CurrentChatID:    -10,
				Language:         LanguageEnglish,
				NotificationMode: NotificationDefault,
			},
		},
	}
	lookup := &testMemberLookup{
		members: map[int64]*models.ChatMember{
			1:  testMember(models.ChatMemberTypeAdministrator, false),
			20: testMember(models.ChatMemberTypeMember, false),
			21: testMember(models.ChatMemberTypeMember, false),
		},
	}
	messenger := &recoveryTestMessenger{}
	runtime := &Runtime{
		chats: chats,
		authorizer: &authorizer{
			chats:   chats,
			members: lookup,
			botID:   1,
		},
		inputs:     NewInputStateManager(),
		scheduling: service,
		messenger:  messenger,
		timeZones:  searcher,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	runtime.recovery = newGroupRecovery(runtime, nil, context.Background())
	t.Cleanup(runtime.recovery.cancel)
	runtime.recovery.setStatus(groupID, recoveryReady)

	key := InputKey{
		GroupID: groupID,
		UserID:  "telegram:20",
	}
	callback := &models.Update{
		ID: 1,
		CallbackQuery: &models.CallbackQuery{
			ID: "availability",
			From: models.User{
				ID:        20,
				FirstName: "Member",
			},
			Data: "availability:session",
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{
					ID: 50,
					Chat: models.Chat{
						ID:   -10,
						Type: models.ChatTypeGroup,
					},
				},
			},
		},
	}
	return runtime, repository, messenger, key, callback
}

func availabilityTestAction(
	t *testing.T,
	runtime *Runtime,
	key InputKey,
	callback *models.Update,
	action string,
	argument string,
) string {
	t.Helper()

	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil {
		t.Fatal(err)
	}

	data := availabilityCallback(state.FlowID, snapshot.revision, action, argument)
	callback.ID++
	callback.CallbackQuery.Data = data
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	return data
}

func TestAvailabilityNewSubmissionFlow(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	ctx := context.Background()
	runtime.handleUpdate(ctx, key.GroupID, callback)

	state, err := runtime.inputs.Get(key)
	if err != nil || state.Step != availabilityZoneInput {
		t.Fatalf("new availability state = %+v, %v", state, err)
	}
	if !strings.Contains(messenger.messages[0].Text, "GeoNames") ||
		!strings.Contains(messenger.messages[0].Text, "creativecommons.org") {
		t.Fatal("time zone search prompt omitted attribution")
	}

	reply := testGroupMessage(-10, 20)
	reply.Message.Text = "Etc/UTC"
	reply.Message.ReplyToMessage = &models.Message{
		ID: int(state.PromptMessageID),
	}
	runtime.handleUpdate(ctx, key.GroupID, reply)

	state, err = runtime.inputs.Get(key)
	if err != nil || state.Step != availabilityScreen {
		t.Fatal("search results did not open an input screen")
	}
	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil || snapshot.view != "zones" {
		t.Fatal("time zone search results were not retained")
	}

	zoneIndex := -1
	for index, result := range snapshot.results {
		if result.TimeZone == "Etc/UTC" {
			zoneIndex = index
			break
		}
	}
	if zoneIndex < 0 {
		t.Fatal("UTC search result was missing")
	}
	if zoneIndex/availabilityPageSize > 0 {
		availabilityTestAction(t, runtime, key, callback, "page", strconv.Itoa(zoneIndex/availabilityPageSize))
	}
	availabilityTestAction(t, runtime, key, callback, "pick", strconv.Itoa(zoneIndex))
	availabilityTestAction(t, runtime, key, callback, "save", "")
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgAvailabilityEmptySubmit) {
		t.Fatal("empty submission was accepted")
	}
	if repository.updates != 0 {
		t.Fatal("empty editor changed persisted availability")
	}

	availabilityTestAction(t, runtime, key, callback, "dateinput", "")
	state, err = runtime.inputs.Get(key)
	if err != nil || state.Step != availabilityDateInput {
		t.Fatal("date input prompt did not open")
	}
	date := time.Now().UTC().AddDate(0, 0, 1)
	reply.Message.Text = date.Format("2006.01.02")
	reply.Message.ReplyToMessage.ID = int(state.PromptMessageID)
	runtime.handleUpdate(ctx, key.GroupID, reply)

	state, _ = runtime.inputs.Get(key)
	snapshot, err = runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil || snapshot.view != "slots" || len(snapshot.slots) == 0 {
		t.Fatal("date reply did not generate slots")
	}

	callback.CallbackQuery.From.ID = 21
	availabilityTestAction(t, runtime, key, callback, "slot", "0")
	callback.CallbackQuery.From.ID = 20
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("another member operated the availability editor")
	}

	staleButton := availabilityTestAction(t, runtime, key, callback, "slot", "0")
	state, _ = runtime.inputs.Get(key)
	snapshot, _ = runtime.availabilitySnapshot(key, state.FlowID)
	if snapshot.selections[0] != SlotFullySelected || len(snapshot.ranges) != 1 {
		t.Fatal("slot was not selected in the editor")
	}
	if repository.updates != 0 {
		t.Fatal("editing wrote to the repository before submission")
	}

	callback.CallbackQuery.Data = staleButton
	runtime.handleUpdate(ctx, key.GroupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("old screen button remained valid")
	}

	availabilityTestAction(t, runtime, key, callback, "slot", "0")
	state, _ = runtime.inputs.Get(key)
	snapshot, _ = runtime.availabilitySnapshot(key, state.FlowID)
	if snapshot.selections[0] != SlotUnselected || len(snapshot.ranges) != 0 {
		t.Fatal("fully selected slot was not removed")
	}
	availabilityTestAction(t, runtime, key, callback, "slot", "0")

	availabilityTestAction(t, runtime, key, callback, "summary", "")
	state, _ = runtime.inputs.Get(key)
	beforeResume := state.PromptMessageID
	command := testGroupMessage(-10, 20)
	command.Message.Text = "/resume"
	runtime.handleUpdate(ctx, key.GroupID, command)
	state, _ = runtime.inputs.Get(key)
	if state.PromptMessageID == beforeResume {
		t.Fatal("resume did not issue a new editor screen")
	}

	messageCount := len(messenger.messages)
	availabilityTestAction(t, runtime, key, callback, "save", "")
	if repository.updates != 1 || len(messenger.messages) != messageCount+1 ||
		!messenger.messages[messageCount].DisableNotification {
		t.Fatal("new availability did not produce one silent result")
	}
	stored, err := runtime.scheduling.GetMyAvailability(ctx, "session", key.GroupID, key.UserID)
	if err != nil || stored == nil || stored.TimeZone != "Etc/UTC" || len(stored.Ranges) != 1 {
		t.Fatalf("stored availability = %+v, %v", stored, err)
	}
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("submitted editor remained active")
	}

	markup := messenger.messages[messageCount].ReplyMarkup.(*models.InlineKeyboardMarkup)
	withdraw := markup.InlineKeyboard[0][1].CallbackData
	if withdraw != "withdraw:session" {
		t.Fatalf("saved result withdrawal action = %q", withdraw)
	}

	callback.CallbackQuery.Data = withdraw
	runtime.handleUpdate(ctx, key.GroupID, callback)
	state, err = runtime.inputs.Get(key)
	if err != nil || state.Operation != flowWithdraw || state.Step != stepWithdraw {
		t.Fatalf("withdrawal after submission = %+v, %v", state, err)
	}

	if strings.Contains(messenger.messages[len(messenger.messages)-1].Text, message(LanguageEnglish, msgReplacePrompt)) {
		t.Fatal("withdrawal after submission requested input replacement")
	}
}

func TestAvailabilityEditingPreservesExactRangesAndTimeZoneChanges(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	ctx := context.Background()
	tomorrow := time.Now().UTC().AddDate(0, 0, 1)
	dayStart := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 0, 0, 0, 0, time.UTC)

	past, err := scheduling.NewTimeRange(time.Now().Add(-3*time.Hour), time.Now().Add(-2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	partial, err := scheduling.NewTimeRange(dayStart.Add(9*time.Hour+10*time.Minute), dayStart.Add(9*time.Hour+20*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	initial, err := scheduling.NewAvailability([]scheduling.TimeRange{past, partial})
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.session.SubmitAvailability(key.UserID, "UTC", initial); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(ctx, key.GroupID, callback)
	state, err := runtime.inputs.Get(key)
	if err != nil || state.Step != availabilityScreen {
		t.Fatal("existing availability did not open an editor")
	}
	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil || snapshot.zone != "UTC" || !snapshot.hadSubmission || len(snapshot.ranges) != 2 {
		t.Fatalf("existing selection = %+v, %v", snapshot, err)
	}

	availabilityTestAction(t, runtime, key, callback, "dateinput", "")
	state, _ = runtime.inputs.Get(key)
	reply := testGroupMessage(-10, 20)
	reply.Message.Text = tomorrow.Format("2006-01-02")
	reply.Message.ReplyToMessage = &models.Message{
		ID: int(state.PromptMessageID),
	}
	runtime.handleUpdate(ctx, key.GroupID, reply)
	state, _ = runtime.inputs.Get(key)
	snapshot, err = runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil {
		t.Fatal(err)
	}

	slotIndex := -1
	for index, slot := range snapshot.slots {
		if slot.StartUTC.Equal(dayStart.Add(9 * time.Hour)) {
			slotIndex = index
			break
		}
	}
	if slotIndex < 0 || snapshot.selections[slotIndex] != SlotPartiallySelected {
		t.Fatal("non-aligned range was not shown as a partial slot")
	}

	page := slotIndex / availabilityPageSize
	availabilityTestAction(t, runtime, key, callback, "page", strconv.Itoa(page))
	availabilityTestAction(t, runtime, key, callback, "slot", strconv.Itoa(slotIndex))
	state, _ = runtime.inputs.Get(key)
	snapshot, _ = runtime.availabilitySnapshot(key, state.FlowID)
	if snapshot.selections[slotIndex] != SlotFullySelected || len(snapshot.ranges) != 2 ||
		!snapshot.ranges[0].Start().Equal(past.Start()) ||
		!snapshot.ranges[1].Start().Equal(dayStart.Add(9*time.Hour)) ||
		!snapshot.ranges[1].End().Equal(dayStart.Add(9*time.Hour+30*time.Minute)) {
		t.Fatalf("partial selection changed exact ranges incorrectly: %+v", snapshot.ranges)
	}

	stored, err := runtime.scheduling.GetMyAvailability(ctx, "session", key.GroupID, key.UserID)
	if err != nil || stored == nil || len(stored.Ranges) != 2 || !stored.Ranges[1].Start.Equal(partial.Start()) {
		t.Fatal("editing changed persisted availability before submission")
	}

	availabilityTestAction(t, runtime, key, callback, "summary", "")
	availabilityTestAction(t, runtime, key, callback, "zone", "")
	state, _ = runtime.inputs.Get(key)
	reply.Message.Text = "Asia/Seoul"
	reply.Message.ReplyToMessage.ID = int(state.PromptMessageID)
	runtime.handleUpdate(ctx, key.GroupID, reply)
	state, _ = runtime.inputs.Get(key)
	snapshot, _ = runtime.availabilitySnapshot(key, state.FlowID)

	zoneIndex := -1
	for index, result := range snapshot.results {
		if result.TimeZone == "Asia/Seoul" {
			zoneIndex = index
			break
		}
	}
	if zoneIndex < 0 {
		t.Fatal("Seoul time zone was missing")
	}
	if zoneIndex/availabilityPageSize > 0 {
		availabilityTestAction(t, runtime, key, callback, "page", strconv.Itoa(zoneIndex/availabilityPageSize))
	}
	availabilityTestAction(t, runtime, key, callback, "pick", strconv.Itoa(zoneIndex))
	state, _ = runtime.inputs.Get(key)
	snapshot, _ = runtime.availabilitySnapshot(key, state.FlowID)
	if snapshot.zone != "Asia/Seoul" || !snapshot.ranges[0].Start().Equal(past.Start()) ||
		!snapshot.ranges[1].Start().Equal(dayStart.Add(9*time.Hour)) {
		t.Fatal("changing time zone shifted existing UTC instants")
	}

	availabilityTestAction(t, runtime, key, callback, "remove", "0")
	state, _ = runtime.inputs.Get(key)
	snapshot, _ = runtime.availabilitySnapshot(key, state.FlowID)
	if len(snapshot.ranges) != 2 || !snapshot.ranges[0].Start().Equal(past.Start()) {
		t.Fatal("hidden past availability was removed")
	}

	messagesBefore := len(messenger.messages)
	editsBefore := len(messenger.edits)
	availabilityTestAction(t, runtime, key, callback, "save", "")
	if len(messenger.messages) != messagesBefore || len(messenger.edits) != editsBefore+1 {
		t.Fatal("editing an existing submission sent an automatic announcement")
	}
	stored, err = runtime.scheduling.GetMyAvailability(ctx, "session", key.GroupID, key.UserID)
	if err != nil || stored == nil || stored.TimeZone != "Asia/Seoul" || len(stored.Ranges) != 2 ||
		!stored.Ranges[0].Start.Equal(past.Start()) ||
		!stored.Ranges[1].Start.Equal(dayStart.Add(9*time.Hour)) {
		t.Fatalf("stored edited submission = %+v, %v", stored, err)
	}
}

func TestAvailabilityEmptyEditCancellationAndExpiry(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	ctx := context.Background()
	now := time.Now()
	runtime.inputs.now = func() time.Time { return now }

	start := now.Add(time.Hour)
	timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(ctx, key.GroupID, callback)
	availabilityTestAction(t, runtime, key, callback, "remove", "0")
	availabilityTestAction(t, runtime, key, callback, "save", "")
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgAvailabilityEmptySubmit) {
		t.Fatal("empty edit did not direct the user to withdrawal")
	}

	stored, err := runtime.scheduling.GetMyAvailability(ctx, "session", key.GroupID, key.UserID)
	if err != nil || stored == nil || len(stored.Ranges) != 1 {
		t.Fatal("empty edit changed persisted availability")
	}

	command := testGroupMessage(-10, 20)
	command.Message.Text = "/cancel"
	runtime.handleUpdate(ctx, key.GroupID, command)
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("cancel did not discard the temporary editor")
	}
	stored, err = runtime.scheduling.GetMyAvailability(ctx, "session", key.GroupID, key.UserID)
	if err != nil || stored == nil || !stored.Ranges[0].Start.Equal(start) {
		t.Fatal("cancelling changed persisted availability")
	}

	callback.CallbackQuery.Data = "availability:session"
	callback.CallbackQuery.Message.Message.ID = 50
	runtime.handleUpdate(ctx, key.GroupID, callback)
	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil {
		t.Fatal(err)
	}
	stale := availabilityCallback(state.FlowID, snapshot.revision, "save", "")

	now = now.Add(inputStateTimeout)
	callback.CallbackQuery.Data = stale
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	runtime.handleUpdate(ctx, key.GroupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("expired availability callback remained valid")
	}
	if repository.updates != 0 {
		t.Fatal("expired editor wrote to the repository")
	}
}

func TestAvailabilityEditorRejectsConfirmedSession(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	ctx := context.Background()
	start := time.Now().Add(time.Hour)
	timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(ctx, key.GroupID, callback)
	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.session.Confirm(timeRange, time.Now()); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = availabilityCallback(state.FlowID, snapshot.revision, "save", "")
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	runtime.handleUpdate(ctx, key.GroupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgSessionClosed) {
		t.Fatal("editor did not reject a confirmed session")
	}
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("confirmed session did not invalidate the editor")
	}
	if repository.updates != 0 {
		t.Fatal("confirmed session editor attempted a write")
	}
}

func TestAvailabilityResumeAfterScreenDeliveryFailure(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	ctx := context.Background()
	start := time.Now().Add(time.Hour)
	timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(ctx, key.GroupID, callback)
	messenger.editError = errors.New("screen update failed")
	oldButton := availabilityTestAction(t, runtime, key, callback, "remove", "0")
	if !strings.Contains(messenger.callbacks[len(messenger.callbacks)-1].Text, "/resume") {
		t.Fatal("screen update failure did not explain how to resume")
	}

	messenger.editError = nil
	command := testGroupMessage(-10, 20)
	command.Message.Text = "/resume"
	runtime.handleUpdate(ctx, key.GroupID, command)
	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil || len(snapshot.ranges) != 0 {
		t.Fatal("resume lost the temporary selection")
	}

	callback.CallbackQuery.Data = oldButton
	runtime.handleUpdate(ctx, key.GroupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("the earlier screen remained valid after resumption")
	}

	stored, err := runtime.scheduling.GetMyAvailability(ctx, "session", key.GroupID, key.UserID)
	if err != nil || stored == nil || len(stored.Ranges) != 1 {
		t.Fatal("temporary edit or resume changed persisted data")
	}
}

func TestAvailabilitySlotScreenDistinguishesRepeatedTimes(t *testing.T) {
	date := LocalDate{
		Year:  2030,
		Month: time.November,
		Day:   3,
	}
	slots, err := GenerateTimeSlots(date, "America/New_York", time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	snapshot := availabilitySnapshot{
		view:       "slots",
		date:       date,
		slots:      slots,
		selections: make([]SlotSelection, len(slots)),
	}

	for index := range slots {
		snapshot.visibleSlots = append(snapshot.visibleSlots, index)
	}

	var labels []string
	for page := 0; page*availabilityPageSize < len(slots); page++ {
		snapshot.page = page
		view := renderAvailability(ChatGroup{}, "flow", snapshot)
		for _, row := range view.keyboard {
			for _, item := range row {
				labels = append(labels, item.Text)
			}
		}
	}

	joined := strings.Join(labels, "\n")
	if !strings.Contains(joined, "01:00 -04:00") || !strings.Contains(joined, "01:00 -05:00") {
		t.Fatalf("repeated slots are not distinguishable: %s", joined)
	}
}

func TestAvailabilitySelectedSlotMatchesSubmittedLocalTime(t *testing.T) {
	runtime, _, messenger, key, callback := availabilityTestRuntime(t)
	ctx := context.Background()
	runtime.handleUpdate(ctx, key.GroupID, callback)

	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	day := time.Now().UTC().AddDate(0, 0, 2)
	date := LocalDate{
		Year:  day.Year(),
		Month: day.Month(),
		Day:   day.Day(),
	}
	slots, err := GenerateTimeSlots(date, "America/Toronto", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	slotIndex := -1
	for index, slot := range slots {
		if slot.LocalStart.Hour() == 9 && slot.LocalStart.Minute() == 0 {
			slotIndex = index
			break
		}
	}

	if slotIndex < 0 {
		t.Fatal("09:00 slot missing")
	}

	if label := formatSlot(slots[slotIndex]); label != "09:00 ~ 09:30" {
		t.Fatalf("local slot label = %q", label)
	}

	err = runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		flow := data.(*availabilityFlow)
		flow.editor.setValidatedTimeZone("America/Toronto")
		flow.date = date
		flow.slots = slots
		flow.view = "slots"
		return flow, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	state.Step = availabilityScreen
	if _, err := runtime.inputs.Update(key, state.FlowID, state); err != nil {
		t.Fatal(err)
	}

	availabilityTestAction(t, runtime, key, callback, "page", strconv.Itoa(slotIndex/availabilityPageSize))
	availabilityTestAction(t, runtime, key, callback, "slot", strconv.Itoa(slotIndex))
	availabilityTestAction(t, runtime, key, callback, "summary", "")
	availabilityTestAction(t, runtime, key, callback, "save", "")

	stored, err := runtime.scheduling.GetMyAvailability(ctx, "session", key.GroupID, key.UserID)
	if err != nil || stored == nil || stored.TimeZone != "America/Toronto" || len(stored.Ranges) != 1 {
		t.Fatalf("submitted availability = %+v, %v", stored, err)
	}

	if !stored.Ranges[0].Start.Equal(slots[slotIndex].StartUTC) ||
		!stored.Ranges[0].End.Equal(slots[slotIndex].EndUTC) {
		t.Fatalf("selected slot and submitted range differ: %+v, %+v", slots[slotIndex], stored.Ranges[0])
	}

	result := messenger.messages[len(messenger.messages)-1].Text
	if !strings.Contains(result, "09:00") || !strings.Contains(result, "09:30") ||
		strings.Contains(result, "-05:00") {
		t.Fatalf("submitted local time = %q", result)
	}
}

func TestAvailabilitySubmissionIsNotRepeatedAfterResultFailure(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	ctx := context.Background()
	start := time.Now().Add(time.Hour)
	timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(ctx, key.GroupID, callback)
	messenger.editError = errors.New("result update failed")
	button := availabilityTestAction(t, runtime, key, callback, "save", "")
	if repository.updates != 1 || messenger.callbacks[len(messenger.callbacks)-1].Text !=
		message(LanguageEnglish, msgAvailabilityUpdatedShort) {
		t.Fatal("failed result refresh concealed the successful submission")
	}

	messenger.editError = nil
	callback.CallbackQuery.Data = button
	runtime.handleUpdate(ctx, key.GroupID, callback)
	if repository.updates != 1 || messenger.callbacks[len(messenger.callbacks)-1].Text !=
		message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("failed result refresh allowed the submission to be repeated")
	}
}

func TestAvailabilityInitialSubmissionNotificationModes(t *testing.T) {
	for _, testCase := range []struct {
		name        string
		mode        NotificationMode
		wantMessage bool
	}{
		{
			name:        "default",
			mode:        NotificationDefault,
			wantMessage: true,
		},
		{
			name:        "silent",
			mode:        NotificationSilent,
			wantMessage: true,
		},
		{
			name: "off",
			mode: NotificationOff,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
			group := runtime.chats.(*testRuntimeChats).groups[-10]
			group.NotificationMode = testCase.mode
			runtime.chats.(*testRuntimeChats).groups[-10] = group

			runtime.handleUpdate(context.Background(), key.GroupID, callback)
			state, err := runtime.inputs.Get(key)
			if err != nil {
				t.Fatal(err)
			}

			start := time.Now().Add(time.Hour)
			slot, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}

			selection, err := scheduling.NewAvailability([]scheduling.TimeRange{slot})
			if err != nil {
				t.Fatal(err)
			}

			err = runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
				flow := data.(*availabilityFlow)
				flow.editor.setValidatedTimeZone("UTC")
				flow.editor.availability = selection
				flow.view = "summary"
				return flow, nil
			})
			if err != nil {
				t.Fatal(err)
			}

			state.Step = availabilityScreen
			if _, err := runtime.inputs.Update(key, state.FlowID, state); err != nil {
				t.Fatal(err)
			}

			messagesBefore := len(messenger.messages)
			editsBefore := len(messenger.edits)
			availabilityTestAction(t, runtime, key, callback, "save", "")
			if repository.updates != 1 {
				t.Fatal("submission was not saved")
			}

			if len(messenger.edits) != editsBefore+1 ||
				!strings.Contains(messenger.edits[editsBefore].Text, "Availability submitted") {
				t.Fatal("successful submission left the editor screen active")
			}

			if testCase.wantMessage {
				if len(messenger.messages) != messagesBefore+1 || !messenger.messages[messagesBefore].DisableNotification {
					t.Fatal("initial result was not sent as one silent announcement")
				}
			} else if len(messenger.messages) != messagesBefore {
				t.Fatal("notification off did not update the requested screen without an announcement")
			}
		})
	}
}

func TestAvailabilityHiddenRangesKeepTheirRemovalIdentity(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	now := time.Now()
	past, err := scheduling.NewTimeRange(now.Add(-4*time.Hour), now.Add(-3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	future, err := scheduling.NewTimeRange(now.Add(time.Hour), now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	selection, err := scheduling.NewAvailability([]scheduling.TimeRange{past, future})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", selection); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	view := messenger.messages[len(messenger.messages)-1]
	if strings.Contains(view.Text, past.Start().UTC().Format("2006.01.02 15:04")) {
		t.Fatal("editor displayed a past range")
	}

	availabilityTestAction(t, runtime, key, callback, "remove", "1")
	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil || len(snapshot.ranges) != 1 || !snapshot.ranges[0].Start().Equal(past.Start()) {
		t.Fatal("removing the visible range changed the hidden range")
	}

	stored, err := runtime.scheduling.GetMyAvailability(context.Background(), "session", key.GroupID, key.UserID)
	if err != nil || len(stored.Ranges) != 2 {
		t.Fatal("editor changed persistence before submission")
	}
}

func TestAvailabilityEditingDismissesPendingReplacement(t *testing.T) {
	runtime, repository, _, key, callback := availabilityTestRuntime(t)
	start := time.Now().Add(time.Hour)
	timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	selection, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", selection); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	pending := inputReplacement{
		FlowID:          state.FlowID,
		PromptMessageID: 99,
		Operation:       flowCreate,
	}
	if err := runtime.inputs.SetReplacement(key, pending); err != nil {
		t.Fatal(err)
	}

	availabilityTestAction(t, runtime, key, callback, "remove", "0")
	if runtime.inputs.HasReplacement(key, state.FlowID) {
		t.Fatal("continuing the original flow left its replacement confirmation active")
	}

	replacement := InputState{
		Operation: flowCreate,
	}
	if _, err := runtime.inputs.ConfirmReplacement(key, state.FlowID, 99, replacement); err == nil {
		t.Fatal("an obsolete confirmation replaced the edited flow")
	}
}

func TestAvailabilityZoneChangeResetsCalendar(t *testing.T) {
	runtime, repository, _, key, callback := availabilityTestRuntime(t)
	start := time.Now().Add(time.Hour)
	timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	selection, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", selection); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	availabilityTestAction(t, runtime, key, callback, "calendar", "")
	availabilityTestAction(t, runtime, key, callback, "month", "1")
	availabilityTestAction(t, runtime, key, callback, "summary", "")
	availabilityTestAction(t, runtime, key, callback, "zone", "")

	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	reply := testGroupMessage(-10, 20)
	reply.Message.Text = "Asia/Seoul"
	reply.Message.ReplyToMessage = &models.Message{
		ID: int(state.PromptMessageID),
	}
	runtime.handleUpdate(context.Background(), key.GroupID, reply)
	state, _ = runtime.inputs.Get(key)
	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil {
		t.Fatal(err)
	}

	index := -1
	for i, result := range snapshot.results {
		if result.TimeZone == "Asia/Seoul" {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatal("missing time zone result")
	}

	if index/availabilityPageSize > 0 {
		availabilityTestAction(t, runtime, key, callback, "page", strconv.Itoa(index/availabilityPageSize))
	}
	availabilityTestAction(t, runtime, key, callback, "pick", strconv.Itoa(index))
	availabilityTestAction(t, runtime, key, callback, "calendar", "")

	state, _ = runtime.inputs.Get(key)
	snapshot, err = runtime.availabilitySnapshot(key, state.FlowID)
	location, locationError := time.LoadLocation("Asia/Seoul")
	if err != nil || locationError != nil {
		t.Fatal("unable to inspect calendar")
	}

	now := time.Now().In(location)
	if snapshot.month.Year() != now.Year() || snapshot.month.Month() != now.Month() {
		t.Fatalf("calendar retained the previous time zone's navigation: %v", snapshot.month)
	}
}

func TestAvailabilityDeliveryFailuresOfferResume(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	start := time.Now().Add(time.Hour)
	timeRange, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	selection, err := scheduling.NewAvailability([]scheduling.TimeRange{timeRange})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", selection); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	messenger.sendError = errors.New("delivery failed")
	availabilityTestAction(t, runtime, key, callback, "zone", "")
	if !strings.Contains(messenger.callbacks[len(messenger.callbacks)-1].Text, "/resume") {
		t.Fatal("failed input prompt omitted resume guidance")
	}

	command := testGroupMessage(-10, 20)
	command.Message.Text = "/resume"
	runtime.handleUpdate(context.Background(), key.GroupID, command)
	if !strings.Contains(messenger.messages[len(messenger.messages)-1].Text, "/resume") {
		t.Fatal("failed resume omitted resume guidance")
	}

	messenger.sendError = nil
	runtime.handleUpdate(context.Background(), key.GroupID, command)
	state, err := runtime.inputs.Get(key)
	if err != nil || state.Step != availabilityZoneInput {
		t.Fatal("resume did not restore the time zone prompt")
	}

	reply := testGroupMessage(-10, 20)
	reply.Message.Text = "UTC"
	reply.Message.ReplyToMessage = &models.Message{
		ID: int(state.PromptMessageID),
	}
	messenger.sendError = errors.New("delivery failed")
	runtime.handleUpdate(context.Background(), key.GroupID, reply)
	if !strings.Contains(messenger.messages[len(messenger.messages)-1].Text, "/resume") {
		t.Fatal("failed search results omitted resume guidance")
	}

	messenger.sendError = nil
	runtime.handleUpdate(context.Background(), key.GroupID, command)
	state, err = runtime.inputs.Get(key)
	if err != nil || state.Step != availabilityScreen {
		t.Fatal("search results could not be resumed")
	}
}

func TestAvailabilityViewsHidePastPortions(t *testing.T) {
	now := time.Now().UTC()
	pastStart := now.Add(-48 * time.Hour)
	pastEnd := now.Add(-47 * time.Hour)
	ongoingStart := now.Add(-24 * time.Hour)
	ongoingEnd := now.Add(time.Hour)

	past, err := scheduling.NewTimeRange(pastStart, pastEnd)
	if err != nil {
		t.Fatal(err)
	}

	ongoing, err := scheduling.NewTimeRange(ongoingStart, ongoingEnd)
	if err != nil {
		t.Fatal(err)
	}

	snapshot := availabilitySnapshot{
		zone:          "UTC",
		ranges:        []scheduling.TimeRange{past, ongoing},
		visibleRanges: []int{1},
		observedAt:    now,
	}
	view := renderAvailability(ChatGroup{}, "flow", snapshot)
	result := formatAvailabilityRanges("UTC", []scheduling.TimeRangeDTO{
		{
			Start: pastStart,
			End:   pastEnd,
		},
		{
			Start: ongoingStart,
			End:   ongoingEnd,
		},
	})

	for _, text := range []string{view.text, result} {
		if strings.Contains(text, pastStart.Format("2006.01.02 15:04")) ||
			strings.Contains(text, ongoingStart.Format("2006.01.02 15:04")) {
			t.Fatalf("view included past availability: %s", text)
		}

		if !strings.Contains(text, ongoingEnd.Format("2006.01.02 15:04")) {
			t.Fatalf("view omitted the remaining ongoing range: %s", text)
		}
	}

	if !snapshot.ranges[1].Start().Equal(ongoingStart) {
		t.Fatal("rendering changed the stored boundary")
	}
}

func TestAvailabilityCallbacksUseRenderedRangePage(t *testing.T) {
	for _, action := range []string{"page", "remove"} {
		t.Run(action, func(t *testing.T) {
			runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
			now := time.Now()
			past, err := scheduling.NewTimeRange(now.Add(-2*time.Minute), now.Add(-time.Minute))
			if err != nil {
				t.Fatal(err)
			}

			ranges := []scheduling.TimeRange{past}
			for index := 0; index < 6; index++ {
				start := now.Add(time.Duration(index+1) * time.Hour)
				selected, err := scheduling.NewTimeRange(start, start.Add(30*time.Minute))
				if err != nil {
					t.Fatal(err)
				}

				ranges = append(ranges, selected)
			}

			selection, err := scheduling.NewAvailability(ranges)
			if err != nil {
				t.Fatal(err)
			}

			if err := repository.session.SubmitAvailability(key.UserID, "UTC", selection); err != nil {
				t.Fatal(err)
			}

			runtime.handleUpdate(context.Background(), key.GroupID, callback)
			state, err := runtime.inputs.Get(key)
			if err != nil {
				t.Fatal(err)
			}

			err = runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
				flow := data.(*availabilityFlow)
				flow.observedAt = now.Add(-3 * time.Minute)
				if action == "remove" {
					flow.page = 1
				}

				return flow, nil
			})
			if err != nil {
				t.Fatal(err)
			}

			snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
			if err != nil || len(snapshot.visibleRanges) != 7 {
				t.Fatal("rendered screen did not include the formerly visible range")
			}

			argument := "1"
			if action == "remove" {
				argument = "6"
			}

			view := renderAvailability(ChatGroup{}, state.FlowID, snapshot)
			buttonData := availabilityCallback(state.FlowID, snapshot.revision, action, argument)
			found := false
			for _, row := range view.keyboard {
				for _, item := range row {
					if item.CallbackData == buttonData {
						found = true
					}
				}
			}

			if !found {
				t.Fatal("expected action was not present on the rendered page")
			}

			availabilityTestAction(t, runtime, key, callback, action, argument)
			if messenger.callbacks[len(messenger.callbacks)-1].Text != "" {
				t.Fatal("time passage invalidated a button on the rendered page")
			}

			state, _ = runtime.inputs.Get(key)
			snapshot, err = runtime.availabilitySnapshot(key, state.FlowID)
			if err != nil || len(snapshot.visibleRanges) > 6 {
				t.Fatal("updated screen did not hide the expired range")
			}

			if action == "remove" && (len(snapshot.ranges) != 6 ||
				!snapshot.ranges[0].Start().Equal(past.Start()) ||
				!snapshot.ranges[5].Start().Equal(ranges[5].Start())) {
				t.Fatal("removal did not target the range shown on the original page")
			}

			stored, err := runtime.scheduling.GetMyAvailability(context.Background(), "session", key.GroupID, key.UserID)
			if err != nil || len(stored.Ranges) != 7 {
				t.Fatal("screen navigation changed persisted availability")
			}
		})
	}
}

func TestAvailabilityElapsedSlotRefreshesWithoutChangingSelection(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	now := time.Now().UTC()
	pastStart := now.Add(-time.Minute)
	futureStart := now.Add(time.Hour)

	past, err := scheduling.NewTimeRange(pastStart, pastStart.Add(timeSlotDuration))
	if err != nil {
		t.Fatal(err)
	}

	selection, err := scheduling.NewAvailability([]scheduling.TimeRange{past})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", selection); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	slots := []TimeSlot{
		{
			StartUTC:   pastStart,
			EndUTC:     pastStart.Add(timeSlotDuration),
			LocalStart: pastStart,
			LocalEnd:   pastStart.Add(timeSlotDuration),
		},
		{
			StartUTC:   futureStart,
			EndUTC:     futureStart.Add(timeSlotDuration),
			LocalStart: futureStart,
			LocalEnd:   futureStart.Add(timeSlotDuration),
		},
	}

	err = runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		flow := data.(*availabilityFlow)
		flow.view = "slots"
		flow.slots = slots
		flow.observedAt = now.Add(-2 * time.Minute)
		return flow, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	oldButton := availabilityTestAction(t, runtime, key, callback, "slot", "0")
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgAvailabilityPast) {
		t.Fatal("elapsed slot was not rejected")
	}

	state, _ = runtime.inputs.Get(key)
	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil || len(snapshot.visibleSlots) != 1 || snapshot.visibleSlots[0] != 1 ||
		len(snapshot.ranges) != 1 || !snapshot.ranges[0].Start().Equal(pastStart) {
		t.Fatal("refresh failed to hide the elapsed slot while preserving the selected range")
	}

	callback.CallbackQuery.Data = oldButton
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("the old slot button remained valid after refresh")
	}

	availabilityTestAction(t, runtime, key, callback, "slot", "1")
	state, _ = runtime.inputs.Get(key)
	snapshot, err = runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil || len(snapshot.ranges) != 2 || !snapshot.ranges[0].Start().Equal(pastStart) {
		t.Fatal("future slot selection changed the existing past range")
	}
}

func TestDisplayNamesCacheAndLookupFailures(t *testing.T) {
	member := testMember(models.ChatMemberTypeMember, false)
	member.Member.User = &models.User{
		ID:        20,
		FirstName: "Ada",
		LastName:  "Lovelace",
		Username:  "ada",
	}
	lookup := &testMemberLookup{
		members: map[int64]*models.ChatMember{
			20: member,
		},
		errors: map[int64]error{
			21: errors.New("not available"),
		},
	}
	cache := newDisplayNameCache(lookup)
	now := time.Now()
	cache.now = func() time.Time { return now }
	group := ChatGroup{
		GroupID:       "telegram:-10",
		CurrentChatID: -10,
	}

	name := cache.resolve(context.Background(), group, "telegram:20")
	if name != "Ada Lovelace (@ada)" || len(lookup.calls) != 1 {
		t.Fatalf("display name = %q, lookups = %d", name, len(lookup.calls))
	}

	member.Member.User.FirstName = "Updated"
	if cache.resolve(context.Background(), group, "telegram:20") != name || len(lookup.calls) != 1 {
		t.Fatal("cached display name was not reused")
	}

	now = now.Add(displayNameLifetime)
	if cache.resolve(context.Background(), group, "telegram:20") != "Updated Lovelace (@ada)" || len(lookup.calls) != 2 {
		t.Fatal("expired display name was not refreshed")
	}

	if cache.resolve(context.Background(), group, "telegram:21") != "telegram:21" {
		t.Fatal("failed lookup did not use the identifier")
	}

	callsAfterFailure := len(lookup.calls)
	if cache.resolve(context.Background(), group, "telegram:21") != "telegram:21" ||
		len(lookup.calls) != callsAfterFailure {
		t.Fatal("a failed lookup was retried before its short cache lifetime elapsed")
	}

	now = now.Add(displayNameFailureLifetime)
	cache.pruneExpired()
	if len(cache.entries) != 1 {
		t.Fatal("expired fallback was not removed while the successful entry remained")
	}

	delete(lookup.errors, 21)
	lookup.members[21] = testMember(models.ChatMemberTypeMember, false)
	lookup.members[21].Member.User = &models.User{
		ID:        21,
		FirstName: "Recovered",
	}
	if cache.resolve(context.Background(), group, "telegram:21") != "Recovered" {
		t.Fatal("lookup did not recover after the fallback expired")
	}

	now = now.Add(displayNameLifetime)
	cache.pruneExpired()
	if len(cache.entries) != 0 {
		t.Fatal("expired display names remained in the cache")
	}

	if cache.resolve(context.Background(), group, "other:20") != "other:20" {
		t.Fatal("non-Telegram identifier was used as a Telegram user")
	}
}

func TestSubmittedAvailabilityViewing(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	lookup := runtime.authorizer.members.(*testMemberLookup)
	lookup.members[20].Member.User = &models.User{
		ID:        20,
		FirstName: "Ada",
	}
	lookup.errors = map[int64]error{
		21: errors.New("former member unavailable"),
	}
	runtime.displayNames = newDisplayNameCache(lookup)

	futureStart := time.Date(2030, time.January, 2, 0, 15, 1, 123000000, time.UTC)
	future, err := scheduling.NewTimeRange(futureStart, futureStart.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	past, err := scheduling.NewTimeRange(time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	futureAvailability, err := scheduling.NewAvailability([]scheduling.TimeRange{future})
	if err != nil {
		t.Fatal(err)
	}

	pastAvailability, err := scheduling.NewAvailability([]scheduling.TimeRange{past})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "Asia/Seoul", futureAvailability); err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability("telegram:21", "UTC", pastAvailability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "sub:session:-1:0"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	if len(messenger.edits) != 1 {
		t.Fatal("submission callback did not show a screen")
	}

	text := messenger.edits[0].Text
	if !strings.Contains(text, "Ada — Asia/Seoul") ||
		!strings.Contains(text, "2030.01.02 09:15:01.123") {
		t.Fatalf("submission view = %q", text)
	}

	callback.CallbackQuery.Data = "sub:session:-1:1"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	text = messenger.edits[1].Text
	if !strings.Contains(text, "telegram:21 — UTC") ||
		!strings.Contains(text, message(LanguageEnglish, msgNoFutureSubmission)) {
		t.Fatalf("past-only submission view = %q", text)
	}

	if strings.Contains(text, past.Start().UTC().Format("2006.01.02 15:04")) {
		t.Fatal("past range was displayed")
	}

	if err := repository.session.SubmitAvailability("telegram:21", "UTC", futureAvailability); err != nil {
		t.Fatal(err)
	}

	if err := repository.session.Confirm(future, time.Now()); err != nil {
		t.Fatal(err)
	}

	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	if len(messenger.edits) != 3 || !strings.Contains(messenger.edits[2].Text, "telegram:21") {
		t.Fatal("historical submitters could not be viewed after confirmation")
	}
}

func TestCommonAvailabilityViewPolicies(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	group := ChatGroup{
		GroupID:       key.GroupID,
		CurrentChatID: -10,
		Language:      LanguageEnglish,
	}
	ctx := context.Background()

	view, err := runtime.commonAvailability(ctx, group, "session", -1, 0)
	if err != nil || !strings.Contains(view.text, message(LanguageEnglish, msgNoSubmissions)) {
		t.Fatal("missing submissions were not distinguished")
	}

	start := time.Date(2030, time.January, 1, 23, 45, 0, 0, time.UTC)
	short, err := scheduling.NewTimeRange(start, start.Add(20*time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	shortSelection, err := scheduling.NewAvailability([]scheduling.TimeRange{short})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability("telegram:20", "UTC", shortSelection); err != nil {
		t.Fatal(err)
	}

	view, err = runtime.commonAvailability(ctx, group, "session", -1, 0)
	if err != nil || !strings.Contains(view.text, message(LanguageEnglish, msgNoQualifyingCommon)) {
		t.Fatal("sub-30-minute common availability was not distinguished")
	}

	long, err := scheduling.NewTimeRange(start, start.Add(45*time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	longSelection, err := scheduling.NewAvailability([]scheduling.TimeRange{long})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability("telegram:20", "UTC", longSelection); err != nil {
		t.Fatal(err)
	}
	if err := repository.session.SubmitAvailability("telegram:21", "Asia/Seoul", longSelection); err != nil {
		t.Fatal(err)
	}

	view, err = runtime.commonAvailability(ctx, group, "session", -1, 0)
	if err != nil || !strings.Contains(view.text, "Submissions included: 2") ||
		!strings.Contains(view.text, "45m") ||
		!strings.Contains(view.text, "2030.01.01 23:45") ||
		!strings.Contains(view.text, "2030.01.02 08:45") {
		t.Fatalf("common availability = %q, %v", view.text, err)
	}

	callback.CallbackQuery.Data = "common:session:-1:0"
	runtime.handleUpdate(ctx, key.GroupID, callback)
	if len(messenger.edits) != 1 || !strings.Contains(messenger.edits[0].Text, "Submissions included: 2") {
		t.Fatal("common availability callback did not render the result")
	}

	other, err := scheduling.NewTimeRange(start.Add(3*time.Hour), start.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	otherSelection, err := scheduling.NewAvailability([]scheduling.TimeRange{other})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability("telegram:21", "Asia/Seoul", otherSelection); err != nil {
		t.Fatal(err)
	}

	view, err = runtime.commonAvailability(ctx, group, "session", -1, 0)
	if err != nil || !strings.Contains(view.text, message(LanguageEnglish, msgNoCommon)) {
		t.Fatal("non-overlapping submissions were not distinguished")
	}
}

func TestAvailabilityViewPaginationAndOffsets(t *testing.T) {
	text := strings.Repeat("가능 시간 2030-01-01 00:00 +00:00\n", 400)
	pages := textPages(text)
	if len(pages) < 2 || strings.Join(pages, "") != text {
		t.Fatal("pagination lost content")
	}

	for _, page := range pages {
		if len(page) > 3200 || !utf8.ValidString(page) {
			t.Fatal("pagination created an invalid message")
		}
	}

	view := renderAvailabilityView(ChatGroup{}, "sub", "session", 2, 1, len(pages), pages[1])
	if !validKeyboard(view.keyboard) || view.text != pages[1] {
		t.Fatal("pagination did not render a valid requested page")
	}

	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}

	start := time.Date(2030, time.November, 3, 5, 30, 0, 0, time.UTC)
	formatted := formatLocalRange(start, start.Add(time.Hour), location)
	if !strings.Contains(formatted, "01:30 -04:00") || !strings.Contains(formatted, "01:30 -05:00") {
		t.Fatalf("repeated local times lack distinct offsets: %s", formatted)
	}
}

func TestAvailabilityViewAuthorizationIgnoresCachedNames(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	lookup := runtime.authorizer.members.(*testMemberLookup)
	lookup.members[20].Member.User = &models.User{
		ID:        20,
		FirstName: "Member",
	}
	runtime.displayNames = newDisplayNameCache(lookup)

	start := time.Now().Add(time.Hour)
	selected, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "sub:session:-1:0"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	if len(messenger.edits) != 1 {
		t.Fatal("authorized user could not view submissions")
	}

	lookup.members[20] = testMember(models.ChatMemberTypeLeft, false)
	callback.CallbackQuery.Data = "common:session:-1:0"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	if len(messenger.edits) != 1 ||
		messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgMembershipRequired) {
		t.Fatal("cached display name bypassed current membership authorization")
	}
}

func TestAvailabilityViewsConcealInaccessibleSessions(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	other, err := scheduling.NewSession("other", "telegram:-99", "Private", "telegram:20")
	if err != nil {
		t.Fatal(err)
	}

	for _, kind := range []string{"sub", "common"} {
		repository.session = other
		callback.CallbackQuery.Data = kind + ":other:-1:0"
		runtime.handleUpdate(context.Background(), key.GroupID, callback)
		inaccessible := messenger.callbacks[len(messenger.callbacks)-1].Text

		callback.CallbackQuery.Data = kind + ":missing:-1:0"
		runtime.handleUpdate(context.Background(), key.GroupID, callback)
		missing := messenger.callbacks[len(messenger.callbacks)-1].Text
		if inaccessible != missing || missing != message(LanguageEnglish, msgSessionUnavailable) {
			t.Fatal("view disclosed whether a session exists in another group")
		}
	}
}

func TestSubmittedAvailabilityResolvesOnlyDisplayedSubmitter(t *testing.T) {
	runtime, repository, _, key, _ := availabilityTestRuntime(t)
	lookup := runtime.authorizer.members.(*testMemberLookup)
	runtime.displayNames = newDisplayNameCache(lookup)
	group := ChatGroup{
		GroupID:       key.GroupID,
		CurrentChatID: -10,
		Language:      LanguageEnglish,
	}

	start := time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC)
	var ranges []scheduling.TimeRange
	for index := 0; index < 8; index++ {
		begin := start.Add(time.Duration(index) * time.Hour)
		selected, err := scheduling.NewTimeRange(begin, begin.Add(30*time.Minute))
		if err != nil {
			t.Fatal(err)
		}

		ranges = append(ranges, selected)
	}

	selection, err := scheduling.NewAvailability(ranges)
	if err != nil {
		t.Fatal(err)
	}

	for identifier := int64(100); identifier < 120; identifier++ {
		userID := "telegram:" + strconv.FormatInt(identifier, 10)
		if err := repository.session.SubmitAvailability(userID, "UTC", selection); err != nil {
			t.Fatal(err)
		}

		member := testMember(models.ChatMemberTypeMember, false)
		member.Member.User = &models.User{
			ID:        identifier,
			FirstName: "User" + strconv.FormatInt(identifier, 10),
		}
		lookup.members[identifier] = member
	}

	first, err := runtime.submittedAvailability(context.Background(), group, "session", -1, 0)
	if err != nil || len(lookup.calls) != 1 || !strings.Contains(first.text, "User100 — UTC") {
		t.Fatal("first page looked up more than its displayed submitter")
	}

	second, err := runtime.submittedAvailability(context.Background(), group, "session", -1, 1)
	if err != nil || len(lookup.calls) != 1 || !strings.Contains(second.text, "User100 — UTC") ||
		!strings.Contains(second.text, "2030.01.01 06:00") {
		t.Fatal("continuation page lost its submitter or re-queried the name")
	}

	third, err := runtime.submittedAvailability(context.Background(), group, "session", -1, 2)
	if err != nil || len(lookup.calls) != 2 || !strings.Contains(third.text, "User101 — UTC") {
		t.Fatal("next submitter was not resolved only when its page was requested")
	}
}

func TestCommonAvailabilityPaginationKeepsRangeContext(t *testing.T) {
	runtime, repository, _, key, _ := availabilityTestRuntime(t)
	group := ChatGroup{
		GroupID:       key.GroupID,
		CurrentChatID: -10,
		Language:      LanguageEnglish,
	}
	start := time.Date(2030, time.January, 1, 23, 0, 0, 0, time.UTC)
	selected, err := scheduling.NewTimeRange(start, start.Add(90*time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	selection, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	zones := []string{
		"America/Chicago",
		"America/Los_Angeles",
		"America/New_York",
		"Asia/Kolkata",
		"Asia/Seoul",
		"Asia/Tokyo",
		"Australia/Sydney",
		"Europe/London",
	}
	for index, zone := range zones {
		userID := "telegram:" + strconv.Itoa(index+100)
		if err := repository.session.SubmitAvailability(userID, zone, selection); err != nil {
			t.Fatal(err)
		}
	}

	first, err := runtime.commonAvailability(context.Background(), group, "session", -1, 0)
	if err != nil || !strings.Contains(first.text, "Duration: 1h 30m") ||
		!strings.Contains(first.text, "2030.01.01 23:00") {
		t.Fatal("first common page omitted its range context")
	}

	second, err := runtime.commonAvailability(context.Background(), group, "session", -1, 1)
	if err != nil || !strings.Contains(second.text, "Duration: 1h 30m") ||
		!strings.Contains(second.text, "2030.01.01 23:00") ||
		!strings.Contains(second.text, "Europe/London") {
		t.Fatal("continued time zones lost the common range context")
	}

	if !validKeyboard(first.keyboard) || !validKeyboard(second.keyboard) {
		t.Fatal("common availability navigation has invalid callbacks")
	}
}

func TestTimePresentationKeepsPrecisionAndReadableDurations(t *testing.T) {
	instant := time.Date(2030, time.January, 1, 12, 30, 0, 0, time.UTC)
	if formatLocalInstant(instant, time.UTC) != "2030.01.01 12:30" {
		t.Fatal("minute-aligned time included unnecessary seconds")
	}

	precise := instant.Add(1500 * time.Millisecond)
	if formatLocalInstant(precise, time.UTC) != "2030.01.01 12:30:01.5" {
		t.Fatal("sub-minute precision was lost")
	}

	location := time.FixedZone("historic", 9*60+21)
	if offsetLayout(instant.In(location)) != " -07:00:00" {
		t.Fatal("historical offset seconds were omitted from the offset layout")
	}

	if formatRangeDuration(instant, instant.Add(90*time.Minute)) != "1h 30m" || formatRangeDuration(instant, instant.Add(45*time.Minute)) != "45m" ||
		formatRangeDuration(instant, instant.Add(time.Minute+1500*time.Millisecond)) != "1m 1.5s" {
		t.Fatal("duration formatting was not readable or lost precision")
	}
}

func TestDisplayNameCleanupExpiresIdleEntriesAndStops(t *testing.T) {
	cache := newDisplayNameCache(nil)
	cache.entries[displayNameKey{
		groupID: "group",
		userID:  "telegram:20",
	}] = displayNameEntry{
		name:    "Expired",
		expires: time.Now().Add(-time.Minute),
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		cache.runCleanup(ctx, time.Millisecond)
	}()

	t.Cleanup(func() {
		cancel()
		<-done
	})

	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for {
		cache.mutex.Lock()
		remaining := len(cache.entries)
		cache.mutex.Unlock()
		if remaining == 0 {
			break
		}

		select {
		case <-deadline.C:
			t.Fatal("idle expired cache entry was not removed")
		case <-time.After(time.Millisecond):
		}
	}
}

func confirmationTestAction(
	t *testing.T,
	runtime *Runtime,
	key InputKey,
	callback *models.Update,
	action, argument string,
) string {
	t.Helper()

	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := runtime.confirmationSnapshot(key, state.FlowID)
	if err != nil {
		t.Fatal(err)
	}

	data := confirmationCallback(state.FlowID, snapshot.revision, action, argument)
	callback.ID++
	callback.CallbackQuery.Data = data
	callback.CallbackQuery.Message.Message.ID = int(state.PromptMessageID)
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	return data
}

func TestConfirmationWholeRangeAndNotifications(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		mode   NotificationMode
		silent bool
	}{
		{
			name: "default",
			mode: NotificationDefault,
		},
		{
			name:   "silent",
			mode:   NotificationSilent,
			silent: true,
		},
		{
			name: "off",
			mode: NotificationOff,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
			group := runtime.chats.(*testRuntimeChats).groups[-10]
			group.NotificationMode = testCase.mode
			runtime.chats.(*testRuntimeChats).groups[-10] = group

			start := time.Date(2030, time.January, 2, 10, 10, 15, 123000000, time.UTC)
			selected, err := scheduling.NewTimeRange(start, start.Add(95*time.Minute))
			if err != nil {
				t.Fatal(err)
			}

			availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
			if err != nil {
				t.Fatal(err)
			}

			if err := repository.session.SubmitAvailability("telegram:20", "Asia/Seoul", availability); err != nil {
				t.Fatal(err)
			}

			otherKey := InputKey{
				GroupID: key.GroupID,
				UserID:  "telegram:20",
			}
			otherState := InputState{
				Operation: flowAvailability,
				SessionID: "session",
			}
			if _, err := runtime.inputs.Start(otherKey, otherState); err != nil {
				t.Fatal(err)
			}

			key.UserID = "telegram:21"
			callback.CallbackQuery.From.ID = 21
			callback.CallbackQuery.Data = "confirm:session"
			runtime.handleUpdate(context.Background(), key.GroupID, callback)
			confirmationTestAction(t, runtime, key, callback, "range", "")
			confirmationTestAction(t, runtime, key, callback, "whole", "")

			review := messenger.edits[len(messenger.edits)-1].Text
			if !strings.Contains(review, "irreversible") || !strings.Contains(review, "Submissions included: 1") ||
				!strings.Contains(review, "Asia/Seoul") || !strings.Contains(review, "1h 35m") {
				t.Fatalf("confirmation review omitted information: %q", review)
			}

			callback.CallbackQuery.From.ID = 20
			confirmationTestAction(t, runtime, key, callback, "approve", "")
			callback.CallbackQuery.From.ID = 21
			if repository.session.Status() != scheduling.SessionOpen {
				t.Fatal("another member confirmed the input flow")
			}

			messagesBefore := len(messenger.messages)
			editsBefore := len(messenger.edits)
			approval := confirmationTestAction(t, runtime, key, callback, "approve", "")
			confirmed, exists := repository.session.ConfirmedTime()
			if !exists || !confirmed.Start().Equal(start) || !confirmed.End().Equal(selected.End()) {
				t.Fatal("entire non-aligned range was not confirmed exactly")
			}

			if testCase.mode == NotificationOff {
				if len(messenger.messages) != messagesBefore || len(messenger.edits) != editsBefore+1 ||
					!strings.Contains(messenger.edits[editsBefore].Text, "Session confirmed") {
					t.Fatal("notification off did not update the requested confirmation result")
				}
			} else if len(messenger.messages) != messagesBefore+1 ||
				messenger.messages[messagesBefore].DisableNotification != testCase.silent {
				t.Fatal("confirmation result did not follow the notification policy")
			}

			if _, err := runtime.inputs.Get(otherKey); !errors.Is(err, ErrInputNotFound) {
				t.Fatal("confirmation did not invalidate another user's session input")
			}

			writes := repository.updates
			callback.CallbackQuery.Data = approval
			runtime.handleUpdate(context.Background(), key.GroupID, callback)
			if repository.updates != writes {
				t.Fatal("replaying confirmation repeated the mutation")
			}

			created, err := runtime.scheduling.CreateSession(context.Background(), key.GroupID, key.UserID, "Next")
			if err != nil || created.SessionID != "new" {
				t.Fatal("confirmation did not allow a new Open Session")
			}
		})
	}
}

func TestConfirmationPartialRangeUsesExactAnchoredBoundaries(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	start := time.Date(2030, time.January, 2, 10, 10, 15, 123000000, time.UTC)
	selected, err := scheduling.NewTimeRange(start, start.Add(95*time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "confirm:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	confirmationTestAction(t, runtime, key, callback, "range", "")
	confirmationTestAction(t, runtime, key, callback, "part", "")
	confirmationTestAction(t, runtime, key, callback, "start", "1")
	confirmationTestAction(t, runtime, key, callback, "end", "4")

	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := runtime.confirmationSnapshot(key, state.FlowID)
	if err != nil || !snapshot.selected.Start.Equal(start.Add(30*time.Minute)) ||
		!snapshot.selected.End.Equal(selected.End()) {
		t.Fatal("partial selection rounded or shifted its anchored boundaries")
	}

	confirmationTestAction(t, runtime, key, callback, "approve", "")
	confirmed, exists := repository.session.ConfirmedTime()
	if !exists || !confirmed.Start().Equal(start.Add(30*time.Minute)) || !confirmed.End().Equal(selected.End()) {
		t.Fatal("selected exact end was not persisted")
	}

	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgConfirmCompletedShort) {
		t.Fatal("confirmation was not acknowledged")
	}
}

func TestConfirmationRejectsChangedAvailability(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	start := time.Now().Add(24 * time.Hour)
	selected, err := scheduling.NewTimeRange(start, start.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "confirm:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	confirmationTestAction(t, runtime, key, callback, "range", "")
	confirmationTestAction(t, runtime, key, callback, "whole", "")

	shorter, err := scheduling.NewTimeRange(start.Add(time.Hour), start.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	changed, err := scheduling.NewAvailability([]scheduling.TimeRange{shorter})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", changed); err != nil {
		t.Fatal(err)
	}

	confirmationTestAction(t, runtime, key, callback, "approve", "")
	if repository.session.Status() != scheduling.SessionOpen ||
		messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgConfirmOutdated) {
		t.Fatal("stale selection was confirmed")
	}

	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("outdated confirmation remained active")
	}

	if !strings.Contains(messenger.edits[len(messenger.edits)-1].Text, "Availability has changed") {
		t.Fatal("outdated confirmation did not direct the user to fresh results")
	}
}

func TestConfirmationBoundariesCoverLargeIntervals(t *testing.T) {
	selected := scheduling.TimeRangeDTO{
		Start: time.Date(1, time.January, 1, 0, 0, 1, 123, time.UTC),
		End:   time.Date(9999, time.December, 31, 23, 59, 59, 456, time.UTC),
	}
	last := boundaryLast(selected)
	if last < 100000000 || !boundaryAt(selected, last).Equal(selected.End) {
		t.Fatal("large range lost its exact final boundary")
	}

	index := lastConfirmationStart(selected)
	if boundaryAt(selected, index).Add(30 * time.Minute).After(selected.End) {
		t.Fatal("last start boundary permits less than 30 minutes")
	}
}

func TestConfirmationReplacesInputOnlyAfterApproval(t *testing.T) {
	runtime, repository, _, key, callback := availabilityTestRuntime(t)
	start := time.Now().Add(24 * time.Hour)
	selected, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "availability:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	original, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "confirm:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	pendingID := int64(2)
	pending, err := runtime.inputs.GetReplacement(key, original.FlowID, pendingID)
	if err != nil || pending.Operation != flowConfirm {
		t.Fatal("confirmation did not request replacement of the existing editor")
	}

	current, err := runtime.inputs.Get(key)
	if err != nil || current.FlowID != original.FlowID || current.Operation != flowAvailability {
		t.Fatal("replacement request changed the existing editor")
	}

	callback.CallbackQuery.Data = "flow:replace_yes:" + original.FlowID
	callback.CallbackQuery.Message.Message.ID = int(pendingID)
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	current, err = runtime.inputs.Get(key)
	if err != nil || current.Operation != flowConfirm || current.FlowID == original.FlowID {
		t.Fatal("approved replacement did not start confirmation")
	}
}

func TestConfirmationResumeAfterScreenFailure(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	start := time.Now().Add(24 * time.Hour)
	selected, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "confirm:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	messenger.editError = errors.New("delivery failed")
	oldButton := confirmationTestAction(t, runtime, key, callback, "range", "")
	if !strings.Contains(messenger.callbacks[len(messenger.callbacks)-1].Text, "/resume") {
		t.Fatal("failed confirmation screen did not explain how to resume")
	}

	messenger.editError = nil
	command := testGroupMessage(-10, 20)
	command.Message.Text = "/resume"
	runtime.handleUpdate(context.Background(), key.GroupID, command)
	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := runtime.confirmationSnapshot(key, state.FlowID)
	if err != nil || snapshot.view != "choice" {
		t.Fatal("resume did not restore confirmation selection")
	}

	callback.CallbackQuery.Data = oldButton
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) {
		t.Fatal("old confirmation button remained valid after resume")
	}
}

func TestConfirmationFinalFailureCanBeRetried(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	start := time.Now().Add(24 * time.Hour)
	selected, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "confirm:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	confirmationTestAction(t, runtime, key, callback, "range", "")
	confirmationTestAction(t, runtime, key, callback, "whole", "")

	repository.updateError = errors.New("database unavailable")
	before := len(messenger.messages)
	confirmationTestAction(t, runtime, key, callback, "approve", "")
	if repository.session.Status() != scheduling.SessionOpen || len(messenger.messages) != before {
		t.Fatal("failed confirmation mutated or announced a result")
	}

	if _, err := runtime.inputs.Get(key); err != nil {
		t.Fatal("temporary persistence failure discarded confirmation")
	}

	repository.updateError = nil
	confirmationTestAction(t, runtime, key, callback, "approve", "")
	if repository.session.Status() != scheduling.SessionConfirmed {
		t.Fatal("confirmation could not be retried")
	}
}

func TestConfirmationSelectionEnforcesMinimumAndPage(t *testing.T) {
	start := time.Date(2030, time.January, 1, 12, 7, 30, 0, time.UTC)
	selected := scheduling.TimeRangeDTO{
		Start: start,
		End:   start.Add(55 * time.Minute),
	}
	flow := &confirmationFlow{
		view: "start",
		common: scheduling.CommonAvailabilityDTO{
			Ranges: []scheduling.TimeRangeDTO{selected},
		},
	}

	if lastConfirmationStart(selected) != 0 || boundaryLast(selected) != 2 {
		t.Fatal("incomplete final slot produced an invalid start")
	}

	err := changeConfirmation(
		flow,
		"start",
		"1",
		scheduling.TimeRangeDTO{},
		scheduling.CommonAvailabilityDTO{},
	)
	if err == nil {
		t.Fatal("start leaving less than 30 minutes was accepted")
	}

	err = changeConfirmation(
		flow,
		"start",
		"0",
		scheduling.TimeRangeDTO{},
		scheduling.CommonAvailabilityDTO{},
	)
	if err != nil {
		t.Fatal(err)
	}

	snapshot := confirmationSnapshot{
		view:       flow.view,
		page:       flow.page,
		common:     flow.common,
		startIndex: flow.startIndex,
	}
	result, err := confirmationSelection(snapshot, "end", "2")
	if err != nil || !result.Start.Equal(start) || !result.End.Equal(selected.End) {
		t.Fatal("exact unaligned end was not offered")
	}

	if _, err := confirmationSelection(snapshot, "end", "7"); err == nil {
		t.Fatal("an end boundary absent from the current page was accepted")
	}
}

func TestConfirmationRechecksMembershipAtApproval(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	start := time.Now().Add(24 * time.Hour)
	selected, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "confirm:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	confirmationTestAction(t, runtime, key, callback, "range", "")
	confirmationTestAction(t, runtime, key, callback, "whole", "")

	lookup := runtime.authorizer.members.(*testMemberLookup)
	lookup.members[20] = testMember(models.ChatMemberTypeLeft, false)
	confirmationTestAction(t, runtime, key, callback, "approve", "")
	if repository.session.Status() != scheduling.SessionOpen ||
		messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgMembershipRequired) {
		t.Fatal("confirmation did not recheck current membership")
	}
}

func TestConfirmationReviewPaginatesTimeZonesWithWarning(t *testing.T) {
	start := time.Date(2030, time.January, 1, 23, 0, 0, 0, time.UTC)
	snapshot := confirmationSnapshot{
		revision: 1,
		view:     "review",
		page:     1,
		title:    "Meeting",
		selected: scheduling.TimeRangeDTO{
			Start: start,
			End:   start.Add(90 * time.Minute),
		},
		common: scheduling.CommonAvailabilityDTO{
			SubmissionCount: 7,
			TimeZones: []string{
				"America/Chicago",
				"America/Los_Angeles",
				"America/New_York",
				"Asia/Kolkata",
				"Asia/Seoul",
				"Asia/Tokyo",
				"Europe/London",
			},
		},
	}
	view := renderConfirmation(ChatGroup{}, "flow", snapshot)
	if !strings.Contains(view.text, "Meeting") || !strings.Contains(view.text, "Submissions included: 7") ||
		!strings.Contains(view.text, "Europe/London") || !strings.Contains(view.text, "1h 30m") ||
		!strings.Contains(view.text, "irreversible") || !validKeyboard(view.keyboard) {
		t.Fatalf("confirmation continuation omitted context: %q", view.text)
	}
}

func TestConfirmationPreservesDeletionAndPendingReplacements(t *testing.T) {
	manager := NewInputStateManager()

	deleteKey := InputKey{
		GroupID: "group",
		UserID:  "delete",
	}
	deleteState, err := manager.Start(deleteKey, InputState{
		Operation: flowDelete,
		SessionID: "session",
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := manager.SetReplacement(deleteKey, inputReplacement{
		FlowID:          deleteState.FlowID,
		PromptMessageID: 10,
		Operation:       flowRename,
		SessionID:       "session",
	}); err != nil {
		t.Fatal(err)
	}

	editKey := InputKey{
		GroupID: "group",
		UserID:  "editor",
	}
	editState, err := manager.Start(editKey, InputState{
		Operation: flowAvailability,
		SessionID: "session",
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := manager.SetReplacement(editKey, inputReplacement{
		FlowID:          editState.FlowID,
		PromptMessageID: 20,
		Operation:       flowDelete,
		SessionID:       "session",
	}); err != nil {
		t.Fatal(err)
	}

	validKey := InputKey{
		GroupID: "group",
		UserID:  "valid",
	}
	validState, err := manager.Start(validKey, InputState{
		Operation: flowDelete,
		SessionID: "session",
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := manager.SetReplacement(validKey, inputReplacement{
		FlowID:          validState.FlowID,
		PromptMessageID: 30,
		Operation:       flowDelete,
		SessionID:       "session",
	}); err != nil {
		t.Fatal(err)
	}

	manager.InvalidateSessionOperations("group", "session", flowAvailability, flowRename, flowWithdraw, flowConfirm)
	preserved, err := manager.Get(deleteKey)
	if err != nil || preserved.FlowID != deleteState.FlowID || preserved.Operation != flowDelete {
		t.Fatal("valid deletion input was invalidated")
	}

	if manager.HasReplacement(deleteKey, deleteState.FlowID) {
		t.Fatal("invalid pending rename was retained")
	}

	if _, err := manager.Get(editKey); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("invalid availability input was retained")
	}

	if _, err := manager.GetReplacementForAction(editKey, editState.FlowID, 20); !errors.Is(err, ErrInputOutdated) {
		t.Fatal("pending deletion outlived the invalidated editor")
	}

	newState, err := manager.ConfirmReplacement(validKey, validState.FlowID, 30, InputState{
		Operation: flowDelete,
		SessionID: "session",
	})
	if err != nil || newState.Operation != flowDelete || newState.FlowID == validState.FlowID {
		t.Fatal("valid pending replacement of a valid deletion flow was lost")
	}
}

func TestConfirmationDiscardsPendingDeletionWithInvalidEditor(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	start := time.Now().Add(24 * time.Hour)
	selected, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "availability:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	original, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "delete:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	pendingID := int64(len(messenger.messages))

	otherKey := InputKey{
		GroupID: key.GroupID,
		UserID:  "telegram:21",
	}
	callback.CallbackQuery.From.ID = 21
	callback.CallbackQuery.Data = "confirm:session"
	runtime.handleUpdate(context.Background(), otherKey.GroupID, callback)
	confirmationTestAction(t, runtime, otherKey, callback, "range", "")
	confirmationTestAction(t, runtime, otherKey, callback, "whole", "")
	confirmationTestAction(t, runtime, otherKey, callback, "approve", "")

	callback.CallbackQuery.From.ID = 20
	callback.CallbackQuery.Data = "flow:replace_yes:" + original.FlowID
	callback.CallbackQuery.Message.Message.ID = int(pendingID)
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) ||
		messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgFlowUnavailable) ||
		repository.session.Status() != scheduling.SessionConfirmed {
		t.Fatal("pending deletion remained actionable after its editor was invalidated")
	}
}

func TestConfirmationResultUsesPersistedSession(t *testing.T) {
	for _, testCase := range []struct {
		name         string
		refreshError bool
	}{
		{
			name: "renamed session",
		},
		{
			name:         "refresh failure",
			refreshError: true,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
			start := time.Now().Add(24 * time.Hour)
			selected, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}

			availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
			if err != nil {
				t.Fatal(err)
			}

			if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
				t.Fatal(err)
			}

			callback.CallbackQuery.Data = "confirm:session"
			runtime.handleUpdate(context.Background(), key.GroupID, callback)
			confirmationTestAction(t, runtime, key, callback, "range", "")
			confirmationTestAction(t, runtime, key, callback, "whole", "")

			if err := repository.session.SetTitle("Updated title"); err != nil {
				t.Fatal(err)
			}
			if testCase.refreshError {
				repository.confirmedGetError = errors.New("refresh failed")
			}

			before := len(messenger.messages)
			confirmationTestAction(t, runtime, key, callback, "approve", "")
			if len(messenger.messages) != before+1 {
				t.Fatal("confirmation result was not delivered")
			}

			text := messenger.messages[before].Text
			if strings.Contains(text, "Meeting") {
				t.Fatalf("result used stale input-state title: %q", text)
			}

			if !testCase.refreshError && (!strings.Contains(text, "Updated title") ||
				!strings.Contains(text, "Confirmed")) {
				t.Fatalf("result did not describe the confirmed session: %q", text)
			}

			if testCase.refreshError && text != message(LanguageEnglish, msgConfirmCompletedShort) {
				t.Fatalf("refresh failure did not use a neutral acknowledgement: %q", text)
			}
		})
	}
}

func TestConfirmationDiscardedReplacementCannotBeConfirmed(t *testing.T) {
	manager := NewInputStateManager()
	key := InputKey{
		GroupID: "group",
		UserID:  "user",
	}
	state, err := manager.Start(key, InputState{
		Operation: flowRename,
		SessionID: "session",
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := manager.SetReplacement(key, inputReplacement{
		FlowID:          state.FlowID,
		PromptMessageID: 5,
		Operation:       flowDelete,
		SessionID:       "session",
	}); err != nil {
		t.Fatal(err)
	}

	manager.InvalidateSessionOperations("group", "session", flowRename, flowConfirm, flowAvailability, flowWithdraw)
	if _, err := manager.GetReplacementForAction(key, state.FlowID, 5); !errors.Is(err, ErrInputOutdated) {
		t.Fatal("discarded pending replacement remained actionable")
	}

	if _, err := manager.ConfirmReplacement(key, state.FlowID, 5, InputState{
		Operation: flowDelete,
		SessionID: "session",
	}); !errors.Is(err, ErrInputOutdated) {
		t.Fatal("discarded pending replacement could still be confirmed")
	}

	if _, err := manager.Start(key, InputState{Operation: flowCreate}); err != nil {
		t.Fatal("discarded pending replacement blocked a new flow")
	}
}

func TestConfirmationCancellationDescribesInputOnly(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	start := time.Now().Add(24 * time.Hour)
	selected, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "confirm:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := runtime.confirmationSnapshot(key, state.FlowID)
	if err != nil {
		t.Fatal(err)
	}

	view := renderConfirmation(ChatGroup{}, state.FlowID, snapshot)
	found := false
	for _, row := range view.keyboard {
		for _, item := range row {
			if item.Text == message(LanguageEnglish, msgConfirmCancel) {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("confirmation cancellation button did not describe the process")
	}

	confirmationTestAction(t, runtime, key, callback, "cancel", "")
	if messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgConfirmCancelled) ||
		repository.session.Status() != scheduling.SessionOpen {
		t.Fatal("cancelling input implied or performed a session cancellation")
	}
}

func TestConfirmationOffAcknowledgesFailedResultEdit(t *testing.T) {
	runtime, repository, messenger, key, callback := availabilityTestRuntime(t)
	group := runtime.chats.(*testRuntimeChats).groups[-10]
	group.NotificationMode = NotificationOff
	runtime.chats.(*testRuntimeChats).groups[-10] = group

	start := time.Now().Add(24 * time.Hour)
	selected, err := scheduling.NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := scheduling.NewAvailability([]scheduling.TimeRange{selected})
	if err != nil {
		t.Fatal(err)
	}

	if err := repository.session.SubmitAvailability(key.UserID, "UTC", availability); err != nil {
		t.Fatal(err)
	}

	callback.CallbackQuery.Data = "confirm:session"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	confirmationTestAction(t, runtime, key, callback, "range", "")
	confirmationTestAction(t, runtime, key, callback, "whole", "")

	messenger.editError = errors.New("result edit failed")
	before := len(messenger.messages)
	button := confirmationTestAction(t, runtime, key, callback, "approve", "")
	if repository.session.Status() != scheduling.SessionConfirmed || len(messenger.messages) != before ||
		messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgConfirmCompletedShort) {
		t.Fatal("failed result edit concealed confirmation or sent an announcement")
	}

	writes := repository.updates
	callback.CallbackQuery.Data = button
	runtime.handleUpdate(context.Background(), key.GroupID, callback)
	if repository.updates != writes {
		t.Fatal("failed result edit allowed confirmation to be repeated")
	}
}

func TestPendingDeletionIsRemovedWhenSessionIsDeleted(t *testing.T) {
	manager := NewInputStateManager()
	key := InputKey{
		GroupID: "group",
		UserID:  "user",
	}
	state, err := manager.Start(key, InputState{
		Operation: flowAvailability,
		SessionID: "session",
	})
	if err != nil {
		t.Fatal(err)
	}

	err = manager.SetReplacement(key, inputReplacement{
		FlowID:          state.FlowID,
		PromptMessageID: 10,
		Operation:       flowDelete,
		SessionID:       "session",
	})
	if err != nil {
		t.Fatal(err)
	}

	manager.InvalidateSession("group", "session")
	if manager.HasReplacement(key, state.FlowID) {
		t.Fatal("deletion retained a pending replacement for the deleted session")
	}
}

func TestTelegramErrorInterpretationAndInputRetention(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		err        error
		scope      errorScope
		message    messageKey
		invalidate bool
	}{
		{
			name: "session missing",
			err: &scheduling.Error{
				Kind: scheduling.NotFound,
			},
			message:    msgSessionUnavailable,
			invalidate: true,
		},
		{
			name: "session forbidden",
			err: &scheduling.Error{
				Kind: scheduling.Forbidden,
			},
			message:    msgSessionUnavailable,
			invalidate: true,
		},
		{
			name: "invalid input",
			err: &scheduling.Error{
				Kind: scheduling.InvalidInput,
			},
			message: msgInvalidInput,
		},
		{
			name: "closed session",
			err: &scheduling.Error{
				Kind: scheduling.InvalidState,
			},
			message:    msgSessionClosed,
			invalidate: true,
		},
		{
			name: "conflict",
			err: &scheduling.Error{
				Kind: scheduling.Conflict,
			},
			message: msgSessionConflict,
		},
		{
			name: "internal failure",
			err: &scheduling.Error{
				Kind: scheduling.Internal,
			},
			message: msgActionFailed,
		},
		{
			name:    "expired input",
			err:     ErrInputExpired,
			message: msgFlowUnavailable,
		},
		{
			name:       "stale session lookup",
			err:        errSessionNotAvailable,
			message:    msgSessionUnavailable,
			invalidate: true,
		},
		{
			name:    "invalid callback",
			err:     errInvalidCallback,
			message: msgActionUnavailable,
		},
		{
			name:    "group membership",
			err:     ErrGroupMembershipRequired,
			scope:   accessError,
			message: msgMembershipRequired,
		},
		{
			name:    "unverified authorization",
			err:     fmt.Errorf("%w: %w", ErrAuthorizationUnavailable, bot.ErrorForbidden),
			scope:   accessError,
			message: msgAccessUnavailable,
		},
		{
			name:    "past slot",
			err:     ErrPastAvailabilitySlot,
			message: msgAvailabilityPast,
		},
		{
			name:    "cancelled work",
			err:     context.Canceled,
			message: msgActionFailed,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			for _, language := range []Language{LanguageEnglish, LanguageKorean} {
				if got := errorMessage(language, testCase.scope, testCase.err); got != message(language, testCase.message) {
					t.Fatalf("message = %q", got)
				}
			}

			if invalidatesFlow(flowAvailability, testCase.err) != testCase.invalidate {
				t.Fatal("incorrect input invalidation decision")
			}
		})
	}

	conflict := &scheduling.Error{
		Kind: scheduling.Conflict,
	}
	if !invalidatesFlow(flowCreate, conflict) || invalidatesFlow(flowRename, conflict) {
		t.Fatal("creation conflict did not use the operation-specific policy")
	}
}

func TestTelegramErrorsLogOnceWithoutSensitiveDetails(t *testing.T) {
	var output bytes.Buffer
	runtime := &Runtime{
		logger: slog.New(slog.NewTextHandler(&output, nil)),
	}
	group := ChatGroup{
		GroupID:  "group",
		Language: LanguageEnglish,
	}
	secret := "token-and-personal-data"
	err := fmt.Errorf("transport failure: %s", secret)
	if got := runtime.errorResponse(group, flowConfirm, operationError, err); got != message(LanguageEnglish, msgActionFailed) {
		t.Fatalf("unexpected user response: %s", got)
	}

	logText := output.String()
	if strings.Contains(logText, secret) || !strings.Contains(logText, "group_id=group") ||
		!strings.Contains(logText, "operation=confirm") || strings.Count(logText, "telegram request failed") != 1 {
		t.Fatalf("unsafe or insufficient error log: %q", logText)
	}

	output.Reset()
	_ = runtime.errorResponse(group, flowRename, operationError, &scheduling.Error{
		Kind: scheduling.NotFound,
	})
	_ = runtime.errorResponse(group, flowRename, operationError, context.Canceled)
	if output.Len() != 0 {
		t.Fatal("expected or cancelled requests produced unexpected failure logs")
	}
}

func TestTelegramReadRetriesTransientFailuresOnly(t *testing.T) {
	attempts := 0
	err := retryTelegramRead(context.Background(), func() error {
		attempts++
		if attempts == 1 {
			return &net.DNSError{
				Err:       "timeout",
				IsTimeout: true,
			}
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("transient read: %d attempts, %v", attempts, err)
	}

	attempts = 0
	err = retryTelegramRead(context.Background(), func() error {
		attempts++
		if attempts == 1 {
			return errors.New("error response from telegram for method getChatMember, 503 unavailable")
		}

		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("server failure: %d attempts, %v", attempts, err)
	}

	attempts = 0
	err = retryTelegramRead(context.Background(), func() error {
		attempts++
		return &net.DNSError{
			Err:       "timeout",
			IsTimeout: true,
		}
	})
	if err == nil || attempts != 3 {
		t.Fatalf("transient read was not bounded: %d attempts, %v", attempts, err)
	}

	attempts = 0
	err = retryTelegramRead(context.Background(), func() error {
		attempts++
		return bot.ErrorForbidden
	})
	if !errors.Is(err, bot.ErrorForbidden) || attempts != 1 {
		t.Fatalf("permanent read: %d attempts, %v", attempts, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	attempts = 0
	err = retryTelegramRead(ctx, func() error {
		attempts++
		return &bot.TooManyRequestsError{
			RetryAfter: 1,
		}
	})
	if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 {
		t.Fatalf("rate limit did not respect cancellation: %d attempts, %v", attempts, err)
	}

	attempts = 0
	err = retryRateLimit(context.Background(), func() error {
		attempts++
		return &net.DNSError{
			Err:       "timeout",
			IsTimeout: true,
		}
	})
	if err == nil || attempts != 1 {
		t.Fatal("uncertain message delivery was retried")
	}
}

func TestMembershipLossClearsOnlyRequestersInput(t *testing.T) {
	for _, request := range []string{"command", "callback", "reply"} {
		runtime, _, _, key, callback := availabilityTestRuntime(t)
		other := InputKey{
			GroupID: key.GroupID,
			UserID:  "telegram:21",
		}
		for _, inputKey := range []InputKey{key, other} {
			if _, err := runtime.inputs.Start(inputKey, InputState{
				Operation:       flowCreate,
				PromptMessageID: 10,
			}); err != nil {
				t.Fatal(err)
			}
		}

		lookup := runtime.authorizer.members.(*testMemberLookup)
		lookup.members[20] = testMember(models.ChatMemberTypeLeft, false)
		switch request {
		case "callback":
			callback.CallbackQuery.Data = "menu"
			runtime.handleUpdate(context.Background(), key.GroupID, callback)
		case "command":
			update := testGroupMessage(-10, 20)
			update.Message.Text = "/menu"
			runtime.handleUpdate(context.Background(), key.GroupID, update)
		case "reply":
			update := testGroupMessage(-10, 20)
			update.Message.Text = "reply"
			update.Message.ReplyToMessage = &models.Message{
				ID: 10,
			}
			runtime.handleUpdate(context.Background(), key.GroupID, update)
		}

		if _, err := runtime.inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
			t.Fatal("departed requester's input was retained")
		}
		if _, err := runtime.inputs.Get(other); err != nil {
			t.Fatal("another user's input was cleared")
		}
	}
}

type drainingTestPoller struct {
	polling chan struct{}
}

func (poller *drainingTestPoller) getUpdates(ctx context.Context, offset int64) ([]json.RawMessage, error) {
	if offset == 0 {
		return []json.RawMessage{
			json.RawMessage(`{"update_id":1,"message":{"message_id":1,"chat":{"id":42,"type":"private"},"text":"/start"}}`),
			json.RawMessage(`{"update_id":2,"message":{"message_id":2,"chat":{"id":43,"type":"private"},"text":"/start"}}`),
		}, nil
	}

	close(poller.polling)
	<-ctx.Done()
	return nil, ctx.Err()
}

type drainingTestMessenger struct {
	started chan struct{}
	release chan struct{}
}

func (messenger *drainingTestMessenger) SendMessage(ctx context.Context, _ *bot.SendMessageParams) (*models.Message, error) {
	messenger.started <- struct{}{}
	select {
	case <-messenger.release:
		return &models.Message{
			ID: 1,
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (*drainingTestMessenger) AnswerCallbackQuery(context.Context, *bot.AnswerCallbackQueryParams) (bool, error) {
	return true, nil
}

func (*drainingTestMessenger) EditMessageText(context.Context, *bot.EditMessageTextParams) (*models.Message, error) {
	return &models.Message{}, nil
}

func TestRuntimeShutdownDrainsWorkAndClearsTemporaryState(t *testing.T) {
	repository := &recoveryTestRepository{}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}

	poller := &drainingTestPoller{
		polling: make(chan struct{}),
	}
	messenger := &drainingTestMessenger{
		started: make(chan struct{}, 2),
		release: make(chan struct{}),
	}
	inputs := NewInputStateManager()
	key := InputKey{
		GroupID: "group",
		UserID:  "user",
	}
	if _, err := inputs.Start(key, InputState{
		Operation: flowCreate,
	}); err != nil {
		t.Fatal(err)
	}

	names := newDisplayNameCache(nil)
	names.store(displayNameKey{
		groupID: "group",
		userID:  "user",
	}, "Name", displayNameLifetime)
	runtime := &Runtime{
		inputs:       inputs,
		displayNames: names,
		poller:       poller,
		scheduling:   service,
		messenger:    messenger,
		logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		authorizer: &authorizer{
			botID: 1,
		},
		getMe: testBotIdentity,
	}

	ctx, cancel := context.WithCancel(context.Background())
	var release sync.Once
	t.Cleanup(func() {
		cancel()
		release.Do(func() { close(messenger.release) })
	})

	result := make(chan error, 1)
	go func() { result <- runtime.Run(ctx) }()
	for index := 0; index < 2; index++ {
		select {
		case <-messenger.started:
		case <-time.After(time.Second):
			t.Fatal("accepted work did not begin")
		}
	}

	select {
	case <-poller.polling:
	case <-time.After(time.Second):
		t.Fatal("polling did not resume after admitting the batch")
	}

	cancel()
	select {
	case err := <-result:
		t.Fatalf("runtime returned before accepted work finished: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	release.Do(func() { close(messenger.release) })
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("runtime shutdown failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("runtime did not finish after work drained")
	}

	if _, err := inputs.Get(key); !errors.Is(err, ErrInputNotFound) || len(names.entries) != 0 ||
		runtime.lastUpdate != nil || runtime.recovery != nil {
		t.Fatal("shutdown retained temporary runtime state")
	}
}

func TestExecutorWaitsForWorkerAfterShutdownDeadline(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	release := make(chan struct{})
	var releaseWorker sync.Once
	t.Cleanup(func() {
		releaseWorker.Do(func() { close(release) })
	})

	executor := newUpdateExecutor(1, 2, 2, func(ctx context.Context, _ string, _ *models.Update) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-release
	})

	if err := executor.submit(context.Background(), "group", &models.Update{
		ID: 1,
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := executor.submit(context.Background(), "group", &models.Update{
		ID: 2,
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- executor.shutdown(ctx) }()

	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("running work was not cancelled after the deadline")
	}

	select {
	case err := <-result:
		t.Fatalf("shutdown returned before the worker stopped: %v", err)
	default:
	}

	releaseWorker.Do(func() { close(release) })
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("shutdown error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown did not finish after the worker stopped")
	}
}

type delayedRecoveryRepository struct {
	*recoveryTestRepository
	started   chan struct{}
	cancelled chan struct{}
	release   chan struct{}
}

func (repository *delayedRecoveryRepository) FindOpenSessionRecoveryTargets(
	ctx context.Context,
) ([]scheduling.OpenSessionRecoveryTarget, error) {
	close(repository.started)
	<-ctx.Done()
	close(repository.cancelled)
	<-repository.release
	return nil, ctx.Err()
}

func TestRuntimeWaitsForRecoveryBeforeReturning(t *testing.T) {
	repository := &delayedRecoveryRepository{
		recoveryTestRepository: &recoveryTestRepository{},
		started:                make(chan struct{}),
		cancelled:              make(chan struct{}),
		release:                make(chan struct{}),
	}
	service, err := scheduling.NewService(repository, time.Now, func() string { return "session" })
	if err != nil {
		t.Fatal(err)
	}

	poller := &startupTestPoller{
		started: make(chan struct{}),
	}
	runtime := &Runtime{
		poller:     poller,
		scheduling: service,
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		authorizer: &authorizer{
			botID: 1,
		},
		getMe: testBotIdentity,
	}

	ctx, cancel := context.WithCancel(context.Background())
	var release sync.Once
	t.Cleanup(func() {
		cancel()
		release.Do(func() { close(repository.release) })
	})

	result := make(chan error, 1)
	go func() { result <- runtime.Run(ctx) }()
	select {
	case <-repository.started:
	case <-time.After(time.Second):
		t.Fatal("recovery did not start")
	}

	cancel()
	select {
	case <-repository.cancelled:
	case <-time.After(time.Second):
		t.Fatal("recovery did not receive shutdown cancellation")
	}

	select {
	case err := <-result:
		t.Fatalf("runtime returned before recovery stopped: %v", err)
	default:
	}

	release.Do(func() { close(repository.release) })
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("runtime shutdown failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("runtime did not wait for recovery to stop")
	}
}

func TestRuntimeStartupCancellationClearsInput(t *testing.T) {
	inputs := NewInputStateManager()
	key := InputKey{
		GroupID: "group",
		UserID:  "user",
	}
	_, err := inputs.Start(key, InputState{
		Operation: flowCreate,
	})
	if err != nil {
		t.Fatal(err)
	}

	runtime := &Runtime{
		inputs: inputs,
		authorizer: &authorizer{
			botID: 1,
		},
		getMe: func(ctx context.Context) (*models.BotFullInfo, error) {
			return nil, ctx.Err()
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := runtime.Run(ctx); err != nil {
		t.Fatalf("cancelled startup returned an error: %v", err)
	}
	if _, err := inputs.Get(key); !errors.Is(err, ErrInputNotFound) {
		t.Fatal("cancelled startup retained temporary input")
	}

	deadlineContext, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	if err := runtime.Run(deadlineContext); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("startup deadline was not propagated: %v", err)
	}
}

type failingPollingTransport struct {
	err error
}

func (transport *failingPollingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, transport.err
}

func TestPollingTimeoutDoesNotExposeToken(t *testing.T) {
	secret := "sensitive-token"
	poller := &updatePoller{
		client: &http.Client{
			Transport: &failingPollingTransport{
				err: &net.DNSError{
					Err:       "timeout",
					IsTimeout: true,
				},
			},
		},
		endpoint: "https://example.invalid/bot" + secret + "/getUpdates",
	}

	_, err := poller.getUpdates(context.Background(), 0)
	if !errors.Is(err, context.DeadlineExceeded) || failureClass(err) != "timeout" ||
		strings.Contains(err.Error(), secret) {
		t.Fatalf("unsafe or unclassified polling timeout: %v", err)
	}
}

func TestInvalidCallbackDoesNotInvalidateInput(t *testing.T) {
	runtime, _, messenger, key, callback := availabilityTestRuntime(t)
	state, err := runtime.inputs.Start(key, InputState{
		Operation: flowRename,
		SessionID: "session",
	})
	if err != nil {
		t.Fatal(err)
	}

	runtime.invalidateFailedFlow(key, state, errInvalidCallback)
	callback.CallbackQuery.Data = "invalid:callback"
	runtime.handleUpdate(context.Background(), key.GroupID, callback)

	remaining, err := runtime.inputs.Get(key)
	if err != nil || remaining.FlowID != state.FlowID ||
		messenger.callbacks[len(messenger.callbacks)-1].Text != message(LanguageEnglish, msgActionUnavailable) {
		t.Fatal("a rejected callback invalidated the active input")
	}
}

func TestDiagnosticLogsDistinguishInternalAndExternalFailures(t *testing.T) {
	var output bytes.Buffer
	runtime := &Runtime{
		logger: slog.New(slog.NewTextHandler(&output, nil)),
	}
	group := ChatGroup{
		GroupID:  "group",
		Language: LanguageEnglish,
	}
	secret := "private-token-and-title"
	repositoryError := &scheduling.Error{
		Kind:    scheduling.Internal,
		Op:      "Repository.Update",
		Message: "transaction failed",
		Cause:   errors.New(secret),
	}
	internal := &scheduling.Error{
		Kind:    scheduling.Internal,
		Op:      "Service.ConfirmSession",
		Message: "session repository failed",
		Cause:   repositoryError,
	}

	_ = runtime.errorResponse(group, flowConfirm, operationError, internal)
	logText := output.String()
	if !strings.Contains(logText, "level=ERROR") ||
		!strings.Contains(logText, "Service.ConfirmSession") ||
		!strings.Contains(logText, "Repository.Update") ||
		!strings.Contains(logText, "transaction failed") ||
		strings.Contains(logText, secret) {
		t.Fatalf("internal diagnostics lost context or exposed data: %q", logText)
	}

	output.Reset()
	external := fmt.Errorf("%w: %w", ErrAuthorizationUnavailable, context.DeadlineExceeded)
	_ = runtime.errorResponse(group, "authorization", accessError, external)
	if logText := output.String(); !strings.Contains(logText, "level=WARN") ||
		!strings.Contains(logText, "timeout") {
		t.Fatalf("transient external failure used the wrong log level: %q", logText)
	}

	output.Reset()
	unknownKind := &scheduling.Error{
		Kind: scheduling.ErrorKind(secret),
	}
	_ = runtime.errorResponse(group, flowConfirm, operationError, unknownKind)
	if strings.Contains(output.String(), secret) || !strings.Contains(output.String(), "scheduling:unknown") {
		t.Fatal("an unrecognized error kind was not safely classified")
	}

	output.Reset()
	newOperation := &scheduling.Error{
		Kind:    scheduling.Internal,
		Op:      "Service.RenamedOperation",
		Message: "new safe diagnostic stage",
		Cause:   errors.New(secret),
	}
	_ = runtime.errorResponse(group, flowConfirm, operationError, newOperation)
	if logText := output.String(); !strings.Contains(logText, "Service.RenamedOperation") ||
		!strings.Contains(logText, "new safe diagnostic stage") ||
		strings.Contains(logText, secret) {
		t.Fatalf("scheduling diagnostics were missing or unsafe: %q", logText)
	}

	output.Reset()
	repeatedText := &scheduling.Error{
		Kind:    scheduling.Internal,
		Op:      "Service.Update",
		Message: "transaction failed",
		Cause:   errors.New("failed"),
	}
	_ = runtime.errorResponse(group, flowConfirm, operationError, repeatedText)
	if !strings.Contains(output.String(), "transaction failed") {
		t.Fatal("code-defined diagnostic message was omitted")
	}

	output.Reset()
	telegramError := fmt.Errorf("%w: %w", errTelegramDelivery, &scheduling.Error{
		Kind:    scheduling.Internal,
		Op:      "Service." + secret,
		Message: secret,
		Cause:   errors.New("external failure"),
	})
	logFailure(runtime.logger, "telegram delivery failed", telegramError, false)
	if strings.Contains(output.String(), secret) {
		t.Fatal("Telegram API failure exposed untrusted diagnostic text")
	}

	output.Reset()
	telegramAPIError := fmt.Errorf("https://api.example/bot%s: %w", secret, bot.ErrorForbidden)
	logFailure(runtime.logger, "telegram lookup failed", telegramAPIError, false)
	if strings.Contains(output.String(), secret) || !strings.Contains(output.String(), "telegram:forbidden") {
		t.Fatal("Telegram API error context was not safely handled")
	}

	output.Reset()
	urlError := &url.Error{
		Op:  "Post",
		URL: secret,
		Err: errors.New("network failure"),
	}
	logFailure(runtime.logger, "telegram request failed", urlError, false)
	if strings.Contains(output.String(), secret) {
		t.Fatal("network error exposed its request URL")
	}

	output.Reset()
	cause := fmt.Errorf("read telegram group: %w", errors.New(secret))
	repository := fmt.Errorf("%w: %w: %w", ErrAuthorizationUnavailable, errChatRepositoryFailure, cause)
	_ = runtime.errorResponse(group, "authorization", accessError, repository)
	if logText := output.String(); !strings.Contains(logText, "level=ERROR") ||
		!strings.Contains(logText, "repository:chat") ||
		strings.Contains(logText, "read telegram group") || strings.Contains(logText, secret) {
		t.Fatalf("repository failure was not safely classified: %q", logText)
	}
}

func TestWelcomeReflectsAdministratorStatusAndRecovery(t *testing.T) {
	runtime, _, messenger, key, _ := availabilityTestRuntime(t)
	runtime.usernames = []string{"SyncUpBot"}
	lookup := runtime.authorizer.members.(*testMemberLookup)
	lookup.members[1] = testMember(models.ChatMemberTypeMember, false)
	runtime.startedAt = time.Now().Add(-time.Minute)

	added := &models.Update{
		ID: 1,
		MyChatMember: &models.ChatMemberUpdated{
			Date:          int(time.Now().Unix()),
			OldChatMember: *testMember(models.ChatMemberTypeLeft, false),
			NewChatMember: *testMember(models.ChatMemberTypeMember, false),
		},
	}

	runtime.handleBotMembership(context.Background(), key.GroupID, added, 0)
	if runtime.recovery.status(key.GroupID) != recoveryBlocked || len(messenger.messages) != 1 {
		t.Fatal("non-administrator welcome did not block scheduling")
	}

	markup, ok := messenger.messages[0].ReplyMarkup.(*models.InlineKeyboardMarkup)
	wantURL := "https://t.me/SyncUpBot?startgroup&admin=manage_chat+restrict_members"
	if !ok || markup.InlineKeyboard[0][0].URL != wantURL ||
		!strings.Contains(messenger.messages[0].Text, "group settings") {
		t.Fatal("welcome did not provide administrator setup and manual instructions")
	}

	lookup.members[1] = testMember(models.ChatMemberTypeAdministrator, false)
	promoted := &models.Update{
		ID: 2,
		MyChatMember: &models.ChatMemberUpdated{
			Date:          int(time.Now().Unix()),
			OldChatMember: *testMember(models.ChatMemberTypeMember, false),
			NewChatMember: *testMember(models.ChatMemberTypeAdministrator, false),
		},
	}

	runtime.handleBotMembership(context.Background(), key.GroupID, promoted, 1)
	if runtime.recovery.status(key.GroupID) != recoveryReady || len(messenger.messages) != 2 {
		t.Fatal("administrator promotion did not reconcile and display the menu")
	}

	markup, ok = messenger.messages[1].ReplyMarkup.(*models.InlineKeyboardMarkup)
	if !ok || markup.InlineKeyboard[0][0].CallbackData == "" ||
		!strings.Contains(messenger.messages[1].Text, message(LanguageEnglish, msgMenuTitle)) {
		t.Fatal("ready welcome did not contain the main menu")
	}

	runtime.recovery.setStatus(key.GroupID, recoveryWaiting)
	group := runtime.chats.(*testRuntimeChats).groups[-10]
	runtime.sendWelcome(context.Background(), group, true)
	if messenger.messages[2].Text != message(LanguageEnglish, msgGroupRecovering) ||
		messenger.messages[2].ReplyMarkup != nil {
		t.Fatal("welcome exposed the menu before recovery completed")
	}
}

func TestStartOffersAdministratorSetup(t *testing.T) {
	runtime, _, messenger, key, _ := availabilityTestRuntime(t)
	lookup := runtime.authorizer.members.(*testMemberLookup)
	lookup.members[1] = testMember(models.ChatMemberTypeMember, false)

	command := testGroupMessage(-10, 20)
	command.Message.Text = "/start"
	runtime.handleUpdate(context.Background(), key.GroupID, command)

	if len(messenger.messages) != 1 || messenger.messages[0].ReplyMarkup != nil ||
		!strings.Contains(messenger.messages[0].Text, "group settings") {
		t.Fatal("start did not provide a manual setup fallback without a bot username")
	}
}

func TestWelcomeForBotAddedAsAdministrator(t *testing.T) {
	runtime, _, messenger, key, _ := availabilityTestRuntime(t)
	runtime.startedAt = time.Now().Add(-time.Minute)

	added := &models.Update{
		ID: 1,
		MyChatMember: &models.ChatMemberUpdated{
			Date:          int(time.Now().Unix()),
			OldChatMember: *testMember(models.ChatMemberTypeLeft, false),
			NewChatMember: *testMember(models.ChatMemberTypeAdministrator, false),
		},
	}

	runtime.handleBotMembership(context.Background(), key.GroupID, added, 0)
	if len(messenger.messages) != 1 || runtime.recovery.status(key.GroupID) != recoveryReady ||
		!strings.Contains(messenger.messages[0].Text, message(LanguageEnglish, msgMenuTitle)) {
		t.Fatal("bot added as administrator did not show the ready menu")
	}
}

func TestCitySearchGuidance(t *testing.T) {
	searcher, err := timezone.New()
	if err != nil {
		t.Fatal(err)
	}

	for _, example := range []struct {
		language Language
		city     string
	}{
		{
			language: LanguageEnglish,
			city:     "Seoul",
		},
		{
			language: LanguageKorean,
			city:     "서울",
		},
	} {
		prompt := message(example.language, msgAvailabilitySearch)
		if !strings.Contains(prompt, example.city) || strings.Contains(prompt, "IANA") {
			t.Fatalf("city search prompt = %q", prompt)
		}

		results, err := searcher.Search(example.city, string(example.language))
		foundCity := false
		for _, result := range results {
			foundCity = foundCity || result.CityID != ""
		}

		if err != nil || !foundCity {
			t.Fatalf("city search for %s returned %+v, %v", example.city, results, err)
		}
	}
}

func TestAvailabilitySearchPrefersCities(t *testing.T) {
	runtime, _, _, key, callback := availabilityTestRuntime(t)
	runtime.handleUpdate(context.Background(), key.GroupID, callback)

	state, err := runtime.inputs.Get(key)
	if err != nil {
		t.Fatal(err)
	}

	reply := testGroupMessage(-10, 20)
	reply.Message.Text = "Seoul"
	reply.Message.ReplyToMessage = &models.Message{
		ID: int(state.PromptMessageID),
	}
	runtime.handleUpdate(context.Background(), key.GroupID, reply)

	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil || snapshot.view != "zones" || len(snapshot.results) == 0 {
		t.Fatalf("city search results = %+v, %v", snapshot.results, err)
	}

	for _, result := range snapshot.results {
		if result.CityID == "" {
			t.Fatalf("city search included a standalone time zone: %+v", result)
		}
	}
}

func TestCalendarLabelsAndInputGuidance(t *testing.T) {
	for _, language := range []Language{LanguageEnglish, LanguageKorean} {
		snapshot := availabilitySnapshot{
			view:  "calendar",
			month: time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC),
		}
		group := ChatGroup{
			Language: language,
		}
		view := renderAvailability(group, "flow", snapshot)

		if len(view.keyboard) < 3 || view.keyboard[0][1].Text != "2030.01" ||
			len(view.keyboard[1]) != 7 || view.keyboard[2][1].Text != "1" {
			t.Fatalf("calendar labels do not align with date buttons: %+v", view.keyboard)
		}

		for _, command := range []string{"/resume:", "/back:", "/cancel:"} {
			if !strings.Contains(view.text, command) {
				t.Fatalf("calendar guidance is missing %s: %q", command, view.text)
			}
		}

		if !validKeyboard(view.keyboard) {
			t.Fatal("calendar keyboard has invalid callbacks")
		}
	}

	if message(LanguageKorean, msgTitlePrompt) != "세션 제목을 입력하세요." {
		t.Fatal("Korean session title prompt was not simplified")
	}
}

type deadlineMemberLookup struct {
	members   map[int64]*models.ChatMember
	deadlines []time.Time
	err       error
}

func (lookup *deadlineMemberLookup) GetChatMember(
	ctx context.Context,
	params *bot.GetChatMemberParams,
) (*models.ChatMember, error) {
	deadline, _ := ctx.Deadline()
	lookup.deadlines = append(lookup.deadlines, deadline)
	if lookup.err != nil {
		return nil, lookup.err
	}

	return lookup.members[params.UserID], nil
}

func TestTelegramLookupBudgetsAndDisplayNameFallback(t *testing.T) {
	lookup := &deadlineMemberLookup{
		members: map[int64]*models.ChatMember{
			1:  testMember(models.ChatMemberTypeAdministrator, false),
			20: testMember(models.ChatMemberTypeMember, false),
		},
	}
	chats := &testRuntimeChats{
		groups: map[int64]ChatGroup{
			-10: {
				GroupID:       "telegram:-10",
				CurrentChatID: -10,
			},
		},
	}
	authorization := &authorizer{
		chats:   chats,
		members: lookup,
		botID:   1,
	}
	started := time.Now()
	_, err := authorization.authorize(context.Background(), testGroupMessage(-10, 20), false)
	if err != nil || len(lookup.deadlines) != 2 || !lookup.deadlines[0].Equal(lookup.deadlines[1]) ||
		lookup.deadlines[0].After(started.Add(authorizationLookupBudget+100*time.Millisecond)) {
		t.Fatal("authorization lookups did not share a bounded deadline")
	}

	nameLookup := &deadlineMemberLookup{
		err: &bot.TooManyRequestsError{
			RetryAfter: 30,
		},
	}
	cache := newDisplayNameCache(nameLookup)
	group := ChatGroup{
		GroupID:       "telegram:-10",
		CurrentChatID: -10,
	}
	started = time.Now()
	name := cache.resolve(context.Background(), group, "telegram:20")
	if name != "telegram:20" || len(nameLookup.deadlines) != 1 ||
		nameLookup.deadlines[0].After(started.Add(displayNameLookupBudget+100*time.Millisecond)) {
		t.Fatal("display name lookup did not use a single short-budget attempt")
	}

	_ = cache.resolve(context.Background(), group, "telegram:20")
	if len(nameLookup.deadlines) != 1 {
		t.Fatal("failed display name lookup was retried before its cache expired")
	}

	rateLimited := &deadlineMemberLookup{
		err: &bot.TooManyRequestsError{
			RetryAfter: 30,
		},
	}
	authorization.members = rateLimited
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = authorization.getMember(ctx, -10, 20)
	if !errors.Is(err, ErrAuthorizationUnavailable) || !errors.Is(err, context.DeadlineExceeded) ||
		len(rateLimited.deadlines) != 1 {
		t.Fatal("rate-limited lookup exceeded its caller's deadline or retried early")
	}
}
