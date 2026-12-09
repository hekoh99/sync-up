package scheduling

import (
	"testing"
	"time"
)

func TestAvailabilityNormalizationAndIsolation(t *testing.T) {
	base := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	r := func(start, end int) TimeRange {
		value, err := NewTimeRange(base.Add(time.Duration(start)*time.Hour), base.Add(time.Duration(end)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	input := []TimeRange{r(8, 9), r(3, 5), r(1, 3), r(2, 4), r(3, 5), r(1, 2), r(5, 6), r(10, 11)}
	a, err := NewAvailability(input)
	if err != nil {
		t.Fatal(err)
	}
	input[0] = r(20, 21)
	got := a.Ranges()
	want := []TimeRange{r(1, 6), r(8, 9), r(10, 11)}
	if len(got) != len(want) {
		t.Fatalf("got %d ranges, want %d", len(got), len(want))
	}
	for i := range want {
		if !got[i].Start().Equal(want[i].Start()) || !got[i].End().Equal(want[i].End()) {
			t.Errorf("range %d = %v, want %v", i, got[i], want[i])
		}
	}
	got[0] = r(20, 21)
	if !a.Ranges()[0].Start().Equal(want[0].Start()) {
		t.Error("returned slice changed availability")
	}
}

func TestAvailabilityEmptyAndInvalid(t *testing.T) {
	for _, input := range [][]TimeRange{nil, {}} {
		a, err := NewAvailability(input)
		if err != nil || len(a.Ranges()) != 0 {
			t.Fatalf("empty availability: %v, %v", a, err)
		}
	}
	if len((Availability{}).Ranges()) != 0 {
		t.Fatal("zero availability must be empty")
	}
	if _, err := NewAvailability([]TimeRange{{}}); err == nil {
		t.Fatal("expected error for zero-value time range")
	}
}

func TestTimeRange(t *testing.T) {
	local := time.FixedZone("offset", 2*60*60)
	start := time.Date(2020, 1, 2, 12, 0, 0, 0, local)
	end := start.Add(2 * time.Hour)
	r, err := NewTimeRange(start, end)
	if err != nil {
		t.Fatal(err)
	}
	if r.Start().Location() != time.UTC || r.End().Location() != time.UTC || !r.Start().Equal(start) || !r.End().Equal(end) {
		t.Fatal("range must preserve instants and normalize to UTC")
	}
	if r.Duration() != 2*time.Hour {
		t.Errorf("duration = %v", r.Duration())
	}
	for _, invalidEnd := range []time.Time{start, start.Add(-time.Second)} {
		if _, err := NewTimeRange(start, invalidEnd); err == nil {
			t.Error("expected invalid range error")
		}
	}
}

func TestTimeRangeIntersection(t *testing.T) {
	base := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	makeRange := func(start, end int) TimeRange {
		r, err := NewTimeRange(base.Add(time.Duration(start)*time.Hour), base.Add(time.Duration(end)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, tc := range []struct {
		name       string
		a, b       TimeRange
		start, end int
		ok         bool
	}{
		{"partial", makeRange(1, 4), makeRange(3, 6), 3, 4, true},
		{"contained", makeRange(1, 6), makeRange(2, 3), 2, 3, true},
		{"identical", makeRange(1, 4), makeRange(1, 4), 1, 4, true},
		{"adjacent", makeRange(1, 2), makeRange(2, 3), 0, 0, false},
		{"disjoint", makeRange(1, 2), makeRange(3, 4), 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, pair := range [][2]TimeRange{{tc.a, tc.b}, {tc.b, tc.a}} {
				got, ok := pair[0].Intersect(pair[1])
				if ok != tc.ok {
					t.Fatalf("intersection exists = %v", ok)
				}
				if ok && (!got.Start().Equal(base.Add(time.Duration(tc.start)*time.Hour)) || !got.End().Equal(base.Add(time.Duration(tc.end)*time.Hour))) {
					t.Errorf("unexpected intersection: %v to %v", got.Start(), got.End())
				}
			}
		})
	}
}
