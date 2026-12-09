package scheduling

import (
	"errors"
	"sort"
)

// Availability는 참가자의 사용 가능한 범위의 정규화된 컬렉션. 0은 가능한 시간이 없다는 뜻(미제출과 구분)
type Availability struct {
	ranges []TimeRange
}

func NewAvailability(ranges []TimeRange) (Availability, error) {
	if len(ranges) == 0 {
		return Availability{}, nil
	}

	sorted := append([]TimeRange(nil), ranges...)
	for _, r := range sorted {
		if !r.IsValid() {
			return Availability{}, errors.New("availability contains an invalid time range")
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
