package scheduling

import (
	"errors"
	"testing"
	"time"
)

// Shared error assertions.

func requireErrorKind(t *testing.T, err error, want ErrorKind) {
	t.Helper()

	var domainError *Error
	if !errors.As(err, &domainError) {
		t.Fatalf("expected scheduling error, got %v", err)
	}

	if domainError.Kind != want {
		t.Fatalf("error kind = %q, want %q", domainError.Kind, want)
	}
}

// Time ranges.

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

// Availability values.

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
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	valid, err := NewTimeRange(start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		ranges []TimeRange
	}{
		{name: "zero range", ranges: []TimeRange{{}}},
		{name: "valid then zero", ranges: []TimeRange{valid, {}}},
		{name: "zero then valid", ranges: []TimeRange{{}, valid}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewAvailability(tc.ranges)
			requireErrorKind(t, err, InvalidInput)
		})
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

// Availability submission validation.

func TestAvailabilitySubmissionValidation(t *testing.T) {
	start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	r, _ := NewTimeRange(start, start.Add(time.Hour))
	availability, _ := NewAvailability([]TimeRange{r})

	for _, tc := range []struct {
		name         string
		userID       string
		timeZone     string
		availability Availability
		valid        bool
		wantCause    bool
	}{
		{name: "past submission", userID: "user", timeZone: "America/Toronto", availability: availability, valid: true},
		{name: "UTC", userID: "user", timeZone: "UTC", availability: availability, valid: true},
		{name: "empty user", timeZone: "UTC", availability: availability},
		{name: "blank user", userID: " \t", timeZone: "UTC", availability: availability},
		{name: "empty zone", userID: "user", availability: availability},
		{name: "server local zone", userID: "user", timeZone: "Local", availability: availability},
		{name: "unknown zone", userID: "user", timeZone: "Invalid/Zone", availability: availability, wantCause: true},
		{name: "blank zone", userID: "user", timeZone: " ", availability: availability, wantCause: true},
		{name: "empty availability", userID: "user", timeZone: "UTC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := AvailabilitySubmissionState{
				UserID:       tc.userID,
				TimeZone:     tc.timeZone,
				Availability: tc.availability,
			}
			for _, constructor := range []struct {
				name string
				call func() (AvailabilitySubmission, error)
			}{
				{"create", func() (AvailabilitySubmission, error) {
					return NewAvailabilitySubmission(state.UserID, state.TimeZone, state.Availability)
				}},
				{"restore", func() (AvailabilitySubmission, error) {
					return ReconstituteAvailabilitySubmission(state)
				}},
			} {
				t.Run(constructor.name, func(t *testing.T) {
					submission, err := constructor.call()
					if !tc.valid {
						requireErrorKind(t, err, InvalidInput)
						if tc.wantCause && errors.Unwrap(err) == nil {
							t.Fatal("time zone lookup cause was lost")
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if submission.UserID() != tc.userID || submission.TimeZone() != tc.timeZone ||
						len(submission.Availability().Ranges()) != 1 || submission.Availability().Ranges()[0] != r {
						t.Fatal("creation or restoration changed submission data")
					}
				})
			}

			// Session restoration also validates supplied submission values.
			_, err := ReconstituteSession(SessionState{
				ID:        "session",
				GroupID:   "group",
				CreatorID: "creator",
				Title:     "Meeting",
				Status:    SessionOpen,
				Submissions: []AvailabilitySubmission{{
					userID:       tc.userID,
					timeZone:     tc.timeZone,
					availability: tc.availability,
				}},
			})
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				requireErrorKind(t, err, InvalidInput)
			}
		})
	}
}

// Session creation and lifecycle.

func TestNewSessionRequiresIdentityAndTitle(t *testing.T) {
	for _, tc := range []struct {
		name      string
		id        string
		groupID   string
		title     string
		creatorID string
	}{
		{name: "session ID", groupID: "group", title: "Meeting", creatorID: "creator"},
		{name: "group ID", id: "session", title: "Meeting", creatorID: "creator"},
		{name: "title", id: "session", groupID: "group", creatorID: "creator"},
		{name: "creator ID", id: "session", groupID: "group", title: "Meeting"},
		{name: "blank group ID", id: "session", groupID: " \t", title: "Meeting", creatorID: "creator"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewSession(tc.id, tc.groupID, tc.title, tc.creatorID)
			requireErrorKind(t, err, InvalidInput)
		})
	}
}

func TestSessionAvailabilityAndLifecycle(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	session, err := NewSession("session", "group", "Meeting", "creator")
	if err != nil {
		t.Fatal(err)
	}

	if session.GroupID() != "group" || session.CreatorID() != "creator" ||
		session.Status() != SessionOpen || session.SubmissionCount() != 0 {
		t.Fatal("new session must belong to its group without creating availability records")
	}

	if _, ok := session.ConfirmedTime(); ok {
		t.Fatal("new session has a confirmed time")
	}

	if err := session.SetTitle("Updated meeting"); err != nil {
		t.Fatal(err)
	}

	first, _ := NewTimeRange(now, now.Add(3*time.Hour))
	second, _ := NewTimeRange(now.Add(30*time.Minute), now.Add(2*time.Hour))
	firstAvailability, _ := NewAvailability([]TimeRange{first})
	secondAvailability, _ := NewAvailability([]TimeRange{second})

	if err := session.SubmitAvailability("a", "UTC", firstAvailability); err != nil {
		t.Fatal(err)
	}

	if err := session.SubmitAvailability("b", "Asia/Seoul", secondAvailability); err != nil {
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
	if err := session.Confirm(selection, now); err != nil {
		t.Fatal(err)
	}

	confirmed, ok := session.ConfirmedTime()
	if session.Status() != SessionConfirmed || !ok || confirmed != selection {
		t.Fatal("session did not retain its confirmed time")
	}

	requireErrorKind(t, session.SetTitle("Another title"), InvalidState)
	requireErrorKind(t, session.SetTimeZone("a", "Asia/Seoul"), InvalidState)
	requireErrorKind(t, session.SubmitAvailability("a", "UTC", Availability{}), InvalidState)
	requireErrorKind(t, session.Confirm(selection, now), InvalidState)

	if session.GroupID() != "group" || session.Title() != "Updated meeting" {
		t.Fatal("confirmation or failed edits changed session identity or title")
	}
}

// Session submissions, withdrawal, and temporal policies.

func TestSessionRejectsEmptySubmissions(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	session, err := NewSession("session", "group", "Meeting", "creator")
	if err != nil {
		t.Fatal(err)
	}

	selection, _ := NewTimeRange(now, now.Add(time.Hour))
	requireErrorKind(t, session.Confirm(selection, now), InvalidInput)

	availability, _ := NewAvailability([]TimeRange{selection})
	if err := session.SubmitAvailability("a", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, session.SubmitAvailability("b", "UTC", Availability{}), InvalidInput)
	if _, ok := session.FindSubmissionByUserID("b"); ok {
		t.Fatal("empty submission created a record")
	}
	if !session.CommonAvailability(now).Contains(selection) {
		t.Fatal("rejected submission changed common availability")
	}

	if err := session.SubmitAvailability("b", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	if session.SubmissionCount() != 2 || !session.CommonAvailability(now).Contains(selection) {
		t.Fatal("replacement changed record count or lost common availability")
	}

	requireErrorKind(t, session.SetTimeZone("missing", "UTC"), NotFound)
	requireErrorKind(t, session.SubmitAvailability("c", "Invalid/Zone", availability), InvalidInput)
	if session.SubmissionCount() != 2 {
		t.Fatal("invalid submission created a record")
	}
}

func TestSessionStoresPastAvailability(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name   string
		starts []time.Time
	}{
		{name: "entirely past", starts: []time.Time{now.Add(-2 * time.Hour)}},
		{name: "ongoing", starts: []time.Time{now.Add(-30 * time.Minute)}},
		{name: "future", starts: []time.Time{now.Add(time.Hour)}},
		{name: "mixed past and future", starts: []time.Time{now.Add(2 * time.Hour), now.Add(-2 * time.Hour)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, err := NewSession("session", "group", "Meeting", "creator")
			if err != nil {
				t.Fatal(err)
			}

			originalRange, _ := NewTimeRange(now.Add(4*time.Hour), now.Add(5*time.Hour))
			original, _ := NewAvailability([]TimeRange{originalRange})
			if err := session.SubmitAvailability("existing", "UTC", original); err != nil {
				t.Fatal(err)
			}

			var ranges []TimeRange
			for _, start := range tc.starts {
				r, _ := NewTimeRange(start, start.Add(time.Hour))
				ranges = append(ranges, r)
			}
			availability, _ := NewAvailability(ranges)

			for _, userID := range []string{"new", "existing"} {
				if err := session.SubmitAvailability(userID, "Asia/Seoul", availability); err != nil {
					t.Fatal(err)
				}
				stored, ok := session.FindSubmissionByUserID(userID)
				got := stored.Availability()
				if !ok || stored.TimeZone() != "Asia/Seoul" || len(got.Ranges()) != len(availability.Ranges()) {
					t.Fatal("complete submission was not stored")
				}
				for i, r := range got.Ranges() {
					if r != availability.Ranges()[i] {
						t.Fatal("submission changed selected instants")
					}
				}
			}
		})
	}
}

func TestSessionSchedulingExcludesStoredPastAvailability(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	session, err := NewSession("session", "group", "Meeting", "creator")
	if err != nil {
		t.Fatal(err)
	}

	past, _ := NewTimeRange(now.Add(-2*time.Hour), now.Add(-time.Hour))
	ongoing, _ := NewTimeRange(now.Add(-30*time.Minute), now.Add(time.Hour))
	availability, _ := NewAvailability([]TimeRange{past, ongoing})
	if err := session.SubmitAvailability("user", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	common := session.CommonAvailability(now).Ranges()
	if len(common) != 1 || !common[0].Start().Equal(now) || !common[0].End().Equal(ongoing.End()) {
		t.Fatalf("common availability included past time: %v", common)
	}

	requireErrorKind(t, session.Confirm(past, now), InvalidInput)
	requireErrorKind(t, session.Confirm(ongoing, now), InvalidInput)
	if session.Status() != SessionOpen {
		t.Fatal("invalid confirmation changed session state")
	}
	future, _ := NewTimeRange(now, ongoing.End())
	if err := session.Confirm(future, now); err != nil {
		t.Fatal(err)
	}

	stored, _ := session.FindSubmissionByUserID("user")
	got := stored.Availability()
	if len(got.Ranges()) != 2 || got.Ranges()[0] != past || got.Ranges()[1] != ongoing {
		t.Fatal("scheduling removed past time from the stored submission")
	}
}

func TestSessionSubmissionReplacementAndRemoval(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	session, err := NewSession("session", "group", "Meeting", "creator")
	if err != nil {
		t.Fatal(err)
	}

	wideRange, _ := NewTimeRange(now, now.Add(3*time.Hour))
	narrowRange, _ := NewTimeRange(now.Add(time.Hour), now.Add(2*time.Hour))
	wide, _ := NewAvailability([]TimeRange{wideRange})
	narrow, _ := NewAvailability([]TimeRange{narrowRange})
	if err := session.RemoveAvailability("missing"); err != nil {
		t.Fatal(err)
	}
	if !session.CommonAvailability(now).IsEmpty() {
		t.Fatal("session without submissions has common availability")
	}

	if err := session.SubmitAvailability("user", "UTC", wide); err != nil {
		t.Fatal(err)
	}
	if err := session.SubmitAvailability("user", "Asia/Seoul", narrow); err != nil {
		t.Fatal(err)
	}
	submission, ok := session.FindSubmissionByUserID("user")
	if !ok || session.SubmissionCount() != 1 || submission.TimeZone() != "Asia/Seoul" ||
		submission.Availability().Ranges()[0] != narrowRange {
		t.Fatal("resubmission did not replace the entire record")
	}

	for _, zone := range []string{"UTC", "Invalid/Zone"} {
		requireErrorKind(t, session.SubmitAvailability("user", zone, Availability{}), InvalidInput)
	}
	requireErrorKind(t, session.SubmitAvailability("user", "Invalid/Zone", wide), InvalidInput)
	stored, _ := session.FindSubmissionByUserID("user")
	if stored.TimeZone() != "Asia/Seoul" || stored.Availability().Ranges()[0] != narrowRange {
		t.Fatal("invalid replacement changed the original submission")
	}

	if err := session.SubmitAvailability("other", "UTC", wide); err != nil {
		t.Fatal(err)
	}
	if !session.CommonAvailability(now).Contains(narrowRange) || session.CommonAvailability(now).Contains(wideRange) {
		t.Fatal("intersection did not include every submission")
	}
	if err := session.RemoveAvailability("user"); err != nil {
		t.Fatal(err)
	}
	if _, ok := session.FindSubmissionByUserID("user"); ok {
		t.Fatal("withdrawal retained the user's record")
	}
	if !session.CommonAvailability(now).Contains(wideRange) {
		t.Fatal("removed submission still restricted common availability")
	}
	if err := session.RemoveAvailability("user"); err != nil {
		t.Fatal(err)
	}
	if err := session.RemoveAvailability("other"); err != nil {
		t.Fatal(err)
	}
	if session.SubmissionCount() != 0 || session.Status() != SessionOpen || !session.CommonAvailability(now).IsEmpty() {
		t.Fatal("removing the last submission changed the lifecycle or retained availability")
	}

	if err := session.SubmitAvailability("user", "America/Toronto", wide); err != nil {
		t.Fatal(err)
	}
	if err := session.SetTimeZone("user", "UTC"); err != nil {
		t.Fatal(err)
	}
	submissions := session.Submissions()
	ranges := submissions[0].Availability().Ranges()
	submissions[0] = AvailabilitySubmission{}
	ranges[0] = TimeRange{}
	stored, _ = session.FindSubmissionByUserID("user")
	if stored.TimeZone() != "UTC" || stored.Availability().Ranges()[0] != wideRange {
		t.Fatal("time zone update or returned-value mutation changed stored instants")
	}

	if err := session.Confirm(wideRange, now); err != nil {
		t.Fatal(err)
	}
	requireErrorKind(t, session.RemoveAvailability("user"), InvalidState)
	requireErrorKind(t, session.RemoveAvailability("missing"), InvalidState)
	requireErrorKind(t, session.SubmitAvailability("user", "Asia/Seoul", narrow), InvalidState)
	requireErrorKind(t, session.SetTimeZone("user", "Asia/Seoul"), InvalidState)
	stored, _ = session.FindSubmissionByUserID("user")
	if stored.TimeZone() != "UTC" || stored.Availability().Ranges()[0] != wideRange {
		t.Fatal("failed changes modified confirmed availability")
	}
}

// Session reconstitution.

func TestReconstituteSession(t *testing.T) {
	start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	confirmed, _ := NewTimeRange(start, start.Add(time.Hour))
	availability, _ := NewAvailability([]TimeRange{confirmed})
	submission, err := ReconstituteAvailabilitySubmission(AvailabilitySubmissionState{
		UserID:       "submitter",
		TimeZone:     "Asia/Seoul",
		Availability: availability,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, status := range []SessionStatus{SessionOpen, SessionConfirmed} {
		t.Run(string(status), func(t *testing.T) {
			state := SessionState{
				ID:          "session",
				GroupID:     "group",
				CreatorID:   "creator",
				Title:       "Meeting",
				Status:      status,
				Submissions: []AvailabilitySubmission{submission},
			}
			if status == SessionConfirmed {
				r := confirmed
				state.Confirmed = &r
			}

			session, err := ReconstituteSession(state)
			if err != nil {
				t.Fatal(err)
			}

			if session.ID() != state.ID || session.GroupID() != state.GroupID ||
				session.CreatorID() != state.CreatorID || session.Title() != state.Title ||
				session.Status() != status || session.SubmissionCount() != 1 {
				t.Fatal("reconstitution changed structural state")
			}

			if _, ok := session.FindSubmissionByUserID("creator"); ok {
				t.Fatal("reconstitution added creator availability")
			}

			state.Submissions[0] = AvailabilitySubmission{}
			if state.Confirmed != nil {
				*state.Confirmed = TimeRange{}
			}
			if session.SubmissionCount() != 1 || session.Submissions()[0].UserID() != "submitter" {
				t.Fatal("input mutation changed session records")
			}

			if status == SessionConfirmed {
				r, ok := session.ConfirmedTime()
				if !ok || r != confirmed {
					t.Fatal("historical confirmation was not retained independently of input")
				}
				requireErrorKind(t, session.SetTitle("Changed"), InvalidState)
				requireErrorKind(t, session.Confirm(confirmed, start), InvalidState)
			}
		})
	}
}

func TestReconstituteSessionRejectsInvalidSubmissions(t *testing.T) {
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

	for _, submission := range []AvailabilitySubmission{
		{},
		{
			userID:       "user",
			timeZone:     "Invalid/Zone",
			availability: availability,
		},
	} {
		_, err := ReconstituteSession(SessionState{
			ID:        "session",
			GroupID:   "group",
			Title:     "Meeting",
			CreatorID: "creator",
			Status:    SessionOpen,
			Submissions: []AvailabilitySubmission{
				submission,
			},
		})

		requireErrorKind(t, err, InvalidInput)
	}
}

func TestReconstituteSessionRejectsInvalidStructure(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	confirmed, _ := NewTimeRange(start, start.Add(time.Hour))
	availability, _ := NewAvailability([]TimeRange{confirmed})
	submission, _ := NewAvailabilitySubmission("user", "UTC", availability)

	for _, tc := range []struct {
		name   string
		change func(*SessionState)
	}{
		{"missing ID", func(s *SessionState) { s.ID = "" }},
		{"missing group", func(s *SessionState) { s.GroupID = "" }},
		{"blank group", func(s *SessionState) { s.GroupID = " \t" }},
		{"missing creator", func(s *SessionState) { s.CreatorID = "" }},
		{"missing title", func(s *SessionState) { s.Title = "" }},
		{"cancelled status", func(s *SessionState) { s.Status = "cancelled" }},
		{"unknown status", func(s *SessionState) { s.Status = "unknown" }},
		{"missing status", func(s *SessionState) { s.Status = "" }},
		{"open with confirmed time", func(s *SessionState) { s.Confirmed = &confirmed }},
		{"confirmed without time", func(s *SessionState) { s.Status = SessionConfirmed }},
		{"confirmed with invalid time", func(s *SessionState) {
			s.Status = SessionConfirmed
			s.Confirmed = &TimeRange{}
		}},
		{"duplicate records", func(s *SessionState) { s.Submissions = []AvailabilitySubmission{submission, submission} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := SessionState{
				ID:        "session",
				GroupID:   "group",
				CreatorID: "creator",
				Title:     "Meeting",
				Status:    SessionOpen,
			}
			tc.change(&state)
			_, err := ReconstituteSession(state)
			requireErrorKind(t, err, InvalidInput)
		})
	}
}

func TestReconstituteSessionWithoutAvailability(t *testing.T) {
	for _, status := range []SessionStatus{SessionOpen, SessionConfirmed} {
		state := SessionState{
			ID:        "session",
			GroupID:   "group",
			CreatorID: "creator",
			Title:     "Meeting",
			Status:    status,
		}
		if status == SessionConfirmed {
			start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
			r, _ := NewTimeRange(start, start.Add(time.Hour))
			state.Confirmed = &r
		}

		session, err := ReconstituteSession(state)
		if err != nil || session.GroupID() != "group" || session.SubmissionCount() != 0 {
			t.Fatalf("restore without submissions: %v, %v", session, err)
		}
	}
}

// Domain error classifications.

func TestDomainErrorKinds(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	_, err := NewTimeRange(now, now)
	requireErrorKind(t, err, InvalidInput)

	_, err = NewAvailability([]TimeRange{
		{},
	})
	requireErrorKind(t, err, InvalidInput)

	_, err = NewAvailabilitySubmission("", "UTC", Availability{})
	requireErrorKind(t, err, InvalidInput)

	_, err = NewAvailabilitySubmission("user", "Invalid/TimeZone", Availability{})
	requireErrorKind(t, err, InvalidInput)

	if errors.Unwrap(err) == nil {
		t.Fatal("time zone lookup cause was lost")
	}

	_, err = NewSession("id", "", "title", "user")
	requireErrorKind(t, err, InvalidInput)

	session, err := NewSession("id", "group", "title", "user")
	if err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, session.SetTitle(""), InvalidInput)
	requireErrorKind(t, session.Confirm(TimeRange{}, now), InvalidInput)

	r, _ := NewTimeRange(now, now.Add(time.Hour))
	availability, _ := NewAvailability([]TimeRange{r})
	if err := session.SubmitAvailability("another", "UTC", availability); err != nil {
		t.Fatal(err)
	}

	if err := session.Confirm(r, now); err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, session.SetTitle("new title"), InvalidState)
	requireErrorKind(t, session.SubmitAvailability("user", "UTC", availability), InvalidState)
	requireErrorKind(t, session.Confirm(r, now), InvalidState)
}
