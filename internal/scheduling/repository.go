package scheduling

import "context"

// SessionRepository provides atomic session creation and updates.
type SessionRepository interface {
	// Create persists a new session without replacing an existing ID.
	// Duplicate IDs return Conflict.
	// The repository must not retain mutable caller state.
	Create(ctx context.Context, session *Session) error

	// Get returns an isolated snapshot of one consistent session state.
	// A missing ID returns NotFound; callers may not mutate stored state through it.
	Get(ctx context.Context, id string) (*Session, error)

	// FindByParticipant returns only sessions where userID is a current participant.
	// Each session is an isolated, consistent snapshot. The collection must not
	// contain nil sessions or duplicate session IDs. No ordering is guaranteed,
	// and an empty result is not an error.
	FindByParticipant(ctx context.Context, userID string) ([]*Session, error)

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
	// Callback errors retain their classifications and causes.
	Update(ctx context.Context, id string, change func(*Session) error) error
}
