package scheduling

import (
	"sort"
	"time"
)

// Availability is a normalized collection of valid time ranges.
// Its zero value is a valid empty collection for calculations.
type Availability struct {
	ranges []TimeRange
}

// NewAvailability rejects invalid ranges and normalizes valid ones.
func NewAvailability(ranges []TimeRange) (Availability, error) {
	if len(ranges) == 0 {
		return Availability{}, nil
	}

	sorted := append([]TimeRange(nil), ranges...)
	for _, r := range sorted {
		if !r.IsValid() {
			return Availability{}, newError(
				InvalidInput,
				"NewAvailability",
				"availability contains an invalid time range",
			)
		}
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].start.Before(sorted[j].start)
	})

	merged := make([]TimeRange, 0, len(sorted))
	for _, current := range sorted {
		if len(merged) == 0 || current.start.After(merged[len(merged)-1].end) {
			merged = append(merged, current)
			continue
		}

		last := &merged[len(merged)-1]
		if current.end.After(last.end) {
			last.end = current.end
		}
	}
	return Availability{ranges: merged}, nil
}

func (a Availability) Ranges() []TimeRange {
	return append([]TimeRange(nil), a.ranges...)
}

// IsEmpty reports whether there are no available ranges.
func (a Availability) IsEmpty() bool {
	return len(a.ranges) == 0
}

// Contains reports whether the entire valid range is available.
func (a Availability) Contains(selected TimeRange) bool {
	if !selected.IsValid() {
		return false
	}

	for _, r := range a.ranges {
		if !selected.start.Before(r.start) && !selected.end.After(r.end) {
			return true
		}
	}

	return false
}

// From returns the availability at or after now.
func (a Availability) From(now time.Time) Availability {
	var result Availability

	for _, r := range a.ranges {
		if !r.end.After(now) {
			continue
		}

		if r.start.Before(now) {
			r.start = now.UTC()
		}

		result.ranges = append(result.ranges, r)
	}

	return result
}

// Intersect returns the ranges shared by both availabilities.
func (a Availability) Intersect(b Availability) Availability {
	var result Availability

	for i, j := 0, 0; i < len(a.ranges) && j < len(b.ranges); {
		left, right := a.ranges[i], b.ranges[j]

		if overlap, ok := left.Intersect(right); ok {
			result.ranges = append(result.ranges, overlap)
		}

		if left.end.Before(right.end) {
			i++
		} else {
			j++
		}
	}

	return result
}
