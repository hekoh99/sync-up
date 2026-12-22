package telegram

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

func displayLocation(zone string) (*time.Location, string) {
	location, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "Local" {
		return time.UTC, "UTC"
	}

	return location, zone
}

func formatLocalRange(start, end time.Time, location *time.Location) string {
	return formatLocalInstant(start, location) + " ~ " + formatLocalInstant(end, location)
}

func formatLocalInstant(instant time.Time, location *time.Location) string {
	local := instant.In(location)
	layout := "2006.01.02 15:04"
	if local.Second() != 0 || local.Nanosecond() != 0 {
		layout += ":05.999999999"
	}

	if ambiguousLocalTime(local) {
		layout += offsetLayout(local)
	}

	return local.Format(layout)
}

func offsetLayout(local time.Time) string {
	_, offset := local.Zone()
	if offset%60 != 0 {
		return " -07:00:00"
	}

	return " -07:00"
}

// ambiguousLocalTime checks whether a different UTC instant has the same local clock time.
func ambiguousLocalTime(local time.Time) bool {
	location := local.Location()
	_, currentOffset := local.Zone()
	windowEnd := local.Add(48 * time.Hour)

	for cursor := local.Add(-48 * time.Hour); cursor.Before(windowEnd); {
		period := cursor.In(location)
		_, candidateOffset := period.Zone()

		if candidateOffset != currentOffset {
			candidate := local.Add(time.Duration(currentOffset-candidateOffset) * time.Second).In(location)
			if candidate.Year() == local.Year() && candidate.YearDay() == local.YearDay() &&
				candidate.Hour() == local.Hour() && candidate.Minute() == local.Minute() &&
				candidate.Second() == local.Second() && candidate.Nanosecond() == local.Nanosecond() {
				return true
			}
		}

		_, end := period.ZoneBounds()
		if end.IsZero() || !end.After(cursor) {
			break
		}

		cursor = end
	}

	return false
}

func formatSlot(slot TimeSlot) string {
	startLayout := "15:04"
	endLayout := "15:04"

	if ambiguousLocalTime(slot.LocalStart) || ambiguousLocalTime(slot.LocalEnd) {
		startLayout += offsetLayout(slot.LocalStart)
		endLayout += offsetLayout(slot.LocalEnd)
	}

	return slot.LocalStart.Format(startLayout) + " ~ " + slot.LocalEnd.Format(endLayout)
}

func formatRangeDuration(start, end time.Time) string {
	seconds := end.Unix() - start.Unix()
	nanoseconds := end.Nanosecond() - start.Nanosecond()
	if nanoseconds < 0 {
		seconds--
		nanoseconds += int(time.Second)
	}

	hours := seconds / 3600
	minutes := seconds % 3600 / 60
	remaining := time.Duration(seconds%60)*time.Second + time.Duration(nanoseconds)

	var parts []string
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%dh", hours))
	}

	if minutes > 0 {
		parts = append(parts, fmt.Sprintf("%dm", minutes))
	}

	if remaining > 0 || len(parts) == 0 {
		parts = append(parts, remaining.String())
	}

	return strings.Join(parts, " ")
}

func limitDisplayText(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}

	return string(runes[:maxRunes-1]) + "…"
}

// textPages preserves every byte while keeping each page below Telegram's message limit.
func textPages(text string) []string {
	const pageSize = 3200
	var pages []string

	for len(text) > pageSize {
		end := pageSize
		for !utf8.ValidString(text[:end]) {
			end--
		}

		if newline := strings.LastIndexByte(text[:end], '\n'); newline > 0 {
			end = newline + 1
		}

		pages = append(pages, text[:end])
		text = text[end:]
	}

	return append(pages, text)
}
