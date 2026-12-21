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
	return formatLocalInstant(start, location) + " – " + formatLocalInstant(end, location)
}

func formatLocalInstant(instant time.Time, location *time.Location) string {
	local := instant.In(location)
	_, offset := local.Zone()
	layout := "2006-01-02 15:04"
	if local.Second() != 0 || local.Nanosecond() != 0 {
		layout += ":05.999999999"
	}

	if offset%60 != 0 {
		layout += " -07:00:00"
	} else {
		layout += " -07:00"
	}

	return local.Format(layout)
}

func formatDuration(duration time.Duration) string {
	hours := duration / time.Hour
	duration %= time.Hour
	minutes := duration / time.Minute
	duration %= time.Minute

	var parts []string
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%dh", hours))
	}

	if minutes > 0 {
		parts = append(parts, fmt.Sprintf("%dm", minutes))
	}

	if duration > 0 || len(parts) == 0 {
		parts = append(parts, duration.String())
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
