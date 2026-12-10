package scheduling

import (
	"errors"
	"testing"
	"time"
)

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

func TestDomainErrorKinds(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	_, err := NewTimeRange(now, now)
	requireErrorKind(t, err, InvalidInput)

	_, err = NewAvailability([]TimeRange{
		{},
	})
	requireErrorKind(t, err, InvalidInput)

	_, err = NewParticipant("", "UTC")
	requireErrorKind(t, err, InvalidInput)

	_, err = NewParticipant("user", "Invalid/TimeZone")
	requireErrorKind(t, err, InvalidInput)

	if errors.Unwrap(err) == nil {
		t.Fatal("time zone lookup cause was lost")
	}

	_, err = NewSession("id", "title", "user", "Invalid/TimeZone")
	requireErrorKind(t, err, InvalidInput)

	if errors.Unwrap(err) == nil {
		t.Fatal("constructor did not preserve the time zone lookup cause")
	}

	session, err := NewSession("id", "title", "user", "UTC")
	if err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, session.Join("user", "UTC"), Conflict)
	requireErrorKind(t, session.SetTitle("outsider", "title"), Forbidden)
	requireErrorKind(t, session.SetTitle("user", ""), InvalidInput)
	requireErrorKind(t, session.Confirm("user", TimeRange{}, now), InvalidInput)
	requireErrorKind(t, session.RevokeConfirmation("user"), InvalidState)

	if err := session.Cancel("user"); err != nil {
		t.Fatal(err)
	}

	requireErrorKind(t, session.Join("another", "UTC"), InvalidState)
	requireErrorKind(t, session.SetTitle("user", "new title"), InvalidState)
	requireErrorKind(t, session.Cancel("user"), InvalidState)
}
