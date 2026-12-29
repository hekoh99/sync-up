package scheduling

import "context"

// SessionRepository provides isolated reads and atomic Session writes.
// Callers must supply globally unique Session IDs and never reuse a deleted ID.
type SessionRepository interface {
	// Create persists a new session without replacing an existing ID.
	// Duplicate IDs and a second Open Session in the same Group return Conflict.
	// A Group may have any number of Confirmed Sessions.
	// The repository must not retain mutable caller state.
	Create(ctx context.Context, session *Session) error

	// Get returns an isolated snapshot of one consistent session state.
	// A missing ID returns NotFound; callers may not mutate stored state through it.
	Get(ctx context.Context, id string) (*Session, error)

	// FindByGroup returns all sessions in the group, including past confirmed meetings.
	// Each session is an isolated, consistent snapshot. The collection must not
	// contain nil sessions or duplicate session IDs. No ordering is guaranteed,
	// and an empty result is not an error.
	FindByGroup(ctx context.Context, groupID string) ([]*Session, error)

	// FindOpenByGroup returns an isolated snapshot of the Group's Open Session.
	// If no Open Session exists, it returns (nil, nil).
	FindOpenByGroup(ctx context.Context, groupID string) (*Session, error)

	// FindOpenSessionRecoveryTargets returns a consistent snapshot of all Open
	// Sessions and their submitter IDs, including Sessions without submissions.
	// Returned values are isolated from repository state.
	FindOpenSessionRecoveryTargets(ctx context.Context) ([]OpenSessionRecoveryTarget, error)

	// Delete permanently removes a Session and all its submissions atomically,
	// regardless of status or scheduled dates. A missing ID returns NotFound.
	// Deletion and concurrent updates must be equivalent to a valid sequential
	// execution: updates committed before deletion are removed with the Session;
	// updates executing after deletion return NotFound without invoking change.
	// A failure must leave the entire aggregate unchanged.
	Delete(ctx context.Context, id string) error

	// Update applies change to an isolated copy of the current session
	// and persists the result atomically.
	//
	// Concurrent updates to the same session must be equivalent
	// to a valid sequential execution.
	//
	// The callback may be invoked multiple times to resolve
	// concurrent modifications. It must not produce external
	// side effects or retain mutable session references.
	//
	// If the callback or persistence fails, no changes from
	// the failed update may be committed.
	//
	// The callback must not run after Update returns.
	// A missing ID returns NotFound.
	// Update must never insert or recreate a missing Session or target a different
	// Session when the Group's Open Session changes. Session and Group IDs cannot
	// change. Changes must preserve Group-level Open Session uniqueness; violations
	// return Conflict. Failed writes must not prevent later valid Group operations.
	// Callback errors retain their classifications and causes.
	Update(ctx context.Context, id string, change func(*Session) error) error
}
