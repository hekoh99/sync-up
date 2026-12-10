package scheduling

import (
	"time"
)

type TimeRange struct {
	start time.Time
	end   time.Time
}

func NewTimeRange(
	start time.Time,
	end time.Time,
) (TimeRange, error) {
	if !start.Before(end) {
		return TimeRange{}, newError(
			InvalidInput,
			"NewTimeRange",
			"start must be before end",
		)
	}

	return TimeRange{
		start: start.UTC(),
		end:   end.UTC(),
	}, nil
}

func (r TimeRange) IsValid() bool {
	return r.start.Before(r.end)
}

func (r TimeRange) Start() time.Time {
	return r.start
}

func (r TimeRange) End() time.Time {
	return r.end
}

func (r TimeRange) Duration() time.Duration {
	return r.end.Sub(r.start)
}

func (r TimeRange) Intersect(
	other TimeRange,
) (TimeRange, bool) {
	start := r.start
	if other.start.After(start) {
		start = other.start
	}

	end := r.end
	if other.end.Before(end) {
		end = other.end
	}

	if !start.Before(end) {
		return TimeRange{}, false
	}

	return TimeRange{
		start: start,
		end:   end,
	}, true
}
