package telegram

import (
	"errors"
	"fmt"
	"time"
	_ "time/tzdata"
)

const timeSlotDuration = 30 * time.Minute

var (
	ErrInvalidLocalDate = errors.New("invalid local date")
	ErrInvalidTimeZone  = errors.New("invalid IANA time zone")
	ErrDateOutOfRange   = errors.New("date is outside the supported UTC storage range")
)

// LocalDate identifies a calendar date independently of a time zone.
type LocalDate struct {
	Year  int
	Month time.Month
	Day   int
}

// TimeSlot represents a half-open interval in UTC and its local presentation.
// LocalStart and LocalEnd retain their offsets, including during DST transitions.
type TimeSlot struct {
	StartUTC   time.Time
	EndUTC     time.Time
	LocalStart time.Time
	LocalEnd   time.Time
}

type utcInterval struct {
	start time.Time
	end   time.Time
}

// GenerateTimeSlots returns complete 30-minute slots starting at or after now.
// A skipped local date returns an empty slice. Each UTC interval belonging to
// the date is anchored at its beginning; incomplete final intervals are omitted.
func GenerateTimeSlots(date LocalDate, timeZone string, now time.Time) ([]TimeSlot, error) {
	if date.Year < 0 || date.Year > 9999 {
		return nil, ErrDateOutOfRange
	}

	dateStart := time.Date(date.Year, date.Month, date.Day, 0, 0, 0, 0, time.UTC)
	if dateStart.Year() != date.Year || dateStart.Month() != date.Month || dateStart.Day() != date.Day {
		return nil, ErrInvalidLocalDate
	}

	if timeZone == "" || timeZone == "Local" {
		return nil, ErrInvalidTimeZone
	}

	location, err := time.LoadLocation(timeZone)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidTimeZone, timeZone)
	}

	dateEnd := dateStart.AddDate(0, 0, 1)
	intervals := localDateIntervals(dateStart, dateEnd, location)
	slots := make([]TimeSlot, 0)

	for _, interval := range intervals {
		if !validStorageInstant(interval.start) || !validStorageInstant(interval.end) {
			return nil, ErrDateOutOfRange
		}

		for start := interval.start; !start.Add(timeSlotDuration).After(interval.end); start = start.Add(timeSlotDuration) {
			if start.Before(now) {
				continue
			}

			end := start.Add(timeSlotDuration)
			slots = append(slots, TimeSlot{
				StartUTC:   start,
				EndUTC:     end,
				LocalStart: start.In(location),
				LocalEnd:   end.In(location),
			})
		}
	}

	return slots, nil
}

// localDateIntervals intersects each time-zone offset period with the UTC
// instants that map to the requested local date. This also handles transitions
// at midnight and dates skipped or repeated by political offset changes.
// DST뿐 아니라 자정에 발생하는 타임존 변경이나 정치적인 이유로 날짜 전체가 사라진 경우까지 처리
func localDateIntervals(dateStart, dateEnd time.Time, location *time.Location) []utcInterval {
	// IANA time zone offsets are within 24 hours of UTC; the wider window also
	// covers date-line changes on either side of the selected local date.
	windowStart := dateStart.Add(-72 * time.Hour)
	windowEnd := dateEnd.Add(72 * time.Hour)
	intervals := make([]utcInterval, 0, 1)

	for cursor := windowStart; cursor.Before(windowEnd); {
		localTime := cursor.In(location)
		_, offsetSeconds := localTime.Zone()
		_, zoneEnd := localTime.ZoneBounds()

		periodEnd := windowEnd
		if !zoneEnd.IsZero() && zoneEnd.Before(periodEnd) {
			periodEnd = zoneEnd.UTC()
		}

		offset := time.Duration(offsetSeconds) * time.Second
		start := dateStart.Add(-offset)
		end := dateEnd.Add(-offset)
		if start.Before(cursor) {
			start = cursor
		}
		if end.After(periodEnd) {
			end = periodEnd
		}

		if start.Before(end) {
			lastIndex := len(intervals) - 1
			if lastIndex >= 0 && intervals[lastIndex].end.Equal(start) {
				intervals[lastIndex].end = end
			} else {
				intervals = append(intervals, utcInterval{start: start, end: end})
			}
		}

		cursor = periodEnd
	}

	return intervals
}

func validStorageInstant(instant time.Time) bool {
	year := instant.UTC().Year()
	return year >= 0 && year <= 9999
}
