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

func TestParticipantSubmissionAndTimeZone(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	p, err := NewParticipant("user", "America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Availability(); ok {
		t.Fatal("new participant already submitted")
	}
	for _, zone := range []string{"", "Local", "Not/A_Zone"} {
		if p.SetTimeZone(zone) == nil {
			t.Errorf("accepted invalid zone %q", zone)
		}
	}
	if p.TimeZone() != "America/Toronto" {
		t.Fatal("invalid zone changed participant")
	}
	past, _ := NewTimeRange(now.Add(-time.Hour), now.Add(time.Hour))
	future, _ := NewTimeRange(now, now.Add(2*time.Hour))
	pastAvailability, _ := NewAvailability([]TimeRange{past})
	good, _ := NewAvailability([]TimeRange{future})
	if err := p.SubmitAvailability(pastAvailability); err != nil {
		t.Fatalf("past availability should be accepted: %v", err)
	}
	stored, ok := p.Availability()
	if !ok || !stored.Ranges()[0].Start().Equal(past.Start()) {
		t.Fatal("past availability was not preserved")
	}
	if err := p.SubmitAvailability(good); err != nil {
		t.Fatal(err)
	}
	if err := p.SetTimeZone("Asia/Seoul"); err != nil {
		t.Fatal(err)
	}
	stored, ok = p.Availability()
	if !ok || !stored.Ranges()[0].Start().Equal(now) {
		t.Fatal("timezone changed instant")
	}
	clipped, ok := p.AvailabilityFrom(now.Add(time.Hour))
	if !ok || !clipped.Ranges()[0].Start().Equal(now.Add(time.Hour)) {
		t.Fatal("editing range not clipped")
	}
	if err := p.SubmitAvailability(Availability{}); err != nil {
		t.Fatal(err)
	}
	stored, ok = p.Availability()
	if !ok || len(stored.Ranges()) != 0 {
		t.Fatal("empty submission lost its status")
	}
}

func TestSessionAvailabilityAndLifecycle(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	session, err := NewSession("session", "Meeting", "a", "UTC")
	if err != nil {
		t.Fatal(err)
	}

	if err := session.Join("b", "Asia/Seoul"); err != nil {
		t.Fatal(err)
	}

	if err := session.Join("c", "UTC"); err != nil {
		t.Fatal(err)
	}

	if err := session.Join("b", "UTC"); err == nil {
		t.Fatal("duplicate participant accepted")
	}

	first, _ := NewTimeRange(now, now.Add(3*time.Hour))
	second, _ := NewTimeRange(now.Add(30*time.Minute), now.Add(2*time.Hour))
	firstAvailability, _ := NewAvailability([]TimeRange{first})
	secondAvailability, _ := NewAvailability([]TimeRange{second})

	if err := session.SubmitAvailability("a", firstAvailability); err != nil {
		t.Fatal(err)
	}

	if err := session.SubmitAvailability("b", secondAvailability); err != nil {
		t.Fatal(err)
	}

	common := session.CommonAvailability(now.Add(time.Hour))

	ranges := common.Ranges()
	if len(ranges) != 1 || !ranges[0].Start().Equal(now.Add(time.Hour)) || !ranges[0].End().Equal(now.Add(2*time.Hour)) {
		t.Fatalf("unexpected overlap: %v", ranges)
	}

	common = session.CommonAvailability(now.Add(90 * time.Minute))
	shortRanges := common.Ranges()
	if len(shortRanges) != 1 || !shortRanges[0].Start().Equal(now.Add(90*time.Minute)) || !shortRanges[0].End().Equal(now.Add(2*time.Hour)) {
		t.Fatalf("short overlap should be retained: %v", shortRanges)
	}

	selection, _ := NewTimeRange(now.Add(time.Hour), now.Add(90*time.Minute))
	if err := session.Confirm("outsider", selection, now); err == nil {
		t.Fatal("nonparticipant confirmed")
	}

	unsubmitted := session.UnsubmittedUserIDs()
	if len(unsubmitted) != 1 || unsubmitted[0] != "c" {
		t.Fatalf("unsubmitted: %v", unsubmitted)
	}

	if err := session.Confirm("b", selection, now); err != nil {
		t.Fatal(err)
	}

	if session.Status() != SessionConfirmed {
		t.Fatal("session not confirmed")
	}

	if err := session.Leave("a"); err == nil {
		t.Fatal("leave allowed while confirmed")
	}

	if err := session.SubmitAvailability("a", Availability{}); err == nil {
		t.Fatal("submission allowed while confirmed")
	}

	if err := session.RevokeConfirmation("c"); err != nil {
		t.Fatal(err)
	}

	if _, ok := session.ConfirmedTime(); ok {
		t.Fatal("revocation did not clear confirmation")
	}

	if err := session.SubmitAvailability("c", Availability{}); err != nil {
		t.Fatal(err)
	}

	common = session.CommonAvailability(now)
	if len(common.Ranges()) != 0 || len(session.UnsubmittedUserIDs()) != 0 {
		t.Fatal("empty submission must eliminate common availability")
	}

	if err := session.Leave("c"); err != nil {
		t.Fatal(err)
	}

	if err := session.Join("c", "UTC"); err != nil {
		t.Fatal(err)
	}

	if len(session.UnsubmittedUserIDs()) != 1 {
		t.Fatal("rejoining must reset submission")
	}

	if err := session.Cancel("a"); err != nil {
		t.Fatal(err)
	}

	if err := session.Join("d", "UTC"); err == nil {
		t.Fatal("cancelled session accepted participant")
	}

	if err := session.RevokeConfirmation("a"); err == nil {
		t.Fatal("cancelled session reactivated")
	}
}

func TestAvailabilityContains(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	makeRange := func(start, end int) TimeRange {
		r, err := NewTimeRange(base.Add(time.Duration(start)*time.Hour), base.Add(time.Duration(end)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}

		return r
	}

	availability, err := NewAvailability([]TimeRange{
		makeRange(1, 3),
		makeRange(5, 7),
	})
	if err != nil {
		t.Fatal(err)
	}

	if availability.IsEmpty() || !(Availability{}).IsEmpty() {
		t.Fatal("unexpected empty availability status")
	}

	tests := []struct {
		name     string
		selected TimeRange
		want     bool
	}{
		{
			name:     "exact boundaries",
			selected: makeRange(1, 3),
			want:     true,
		},
		{
			name:     "inside second range",
			selected: makeRange(6, 7),
			want:     true,
		},
		{
			name:     "spanning gap",
			selected: makeRange(2, 6),
			want:     false,
		},
		{
			name:     "touching boundary only",
			selected: makeRange(3, 4),
			want:     false,
		},
		{
			name:     "invalid",
			selected: TimeRange{},
			want:     false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := availability.Contains(tc.selected); got != tc.want {
				t.Errorf("Contains() = %v, want %v", got, tc.want)
			}
		})
	}

	if (Availability{}).Contains(makeRange(1, 2)) {
		t.Fatal("empty availability contains a range")
	}
}

func TestReconstituteSessionRejectsInvalidParticipants(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r, err := NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	availability, err := NewAvailability([]TimeRange{
		r,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, participant := range []Participant{
		{},
		{
			userID:       "user",
			timeZone:     "UTC",
			availability: availability,
		},
	} {
		_, err := ReconstituteSession(SessionState{
			ID:        "session",
			CreatorID: "creator",
			Status:    SessionOpen,
			Participants: []Participant{
				participant,
			},
		})

		requireErrorKind(t, err, InvalidInput)
	}
}
