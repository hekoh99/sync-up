package telegram

import (
	"errors"

	"github.com/hekoh99/sync-up/internal/scheduling"
)

func authorizationMessage(err error) string {
	switch {
	case errors.Is(err, ErrBotAdminRequired):
		return "A group administrator must grant the bot administrator access."
	case errors.Is(err, ErrIdentityUnavailable):
		return "Your Telegram user identity could not be verified."
	case errors.Is(err, ErrGroupMembershipRequired):
		return "You must be a current group member to use this action."
	case errors.Is(err, ErrGroupAdminRequired):
		return "Only group administrators can change this setting."
	default:
		return "Unable to verify access. Please try again."
	}
}

// sessionErrorMessage keeps inaccessible and nonexistent Sessions indistinguishable.
func sessionErrorMessage(err error) string {
	var classified *scheduling.Error
	if errors.As(err, &classified) &&
		(classified.Kind == scheduling.NotFound || classified.Kind == scheduling.Forbidden) {
		return "This session is unavailable."
	}

	return "Unable to complete this action. Please try again."
}
