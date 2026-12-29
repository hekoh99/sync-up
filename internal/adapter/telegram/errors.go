package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/hekoh99/sync-up/internal/scheduling"
)

var (
	ErrIdentityUnavailable      = errors.New("telegram user identity is unavailable")
	ErrBotAdminRequired         = errors.New("telegram bot administrator access is required")
	ErrGroupMembershipRequired  = errors.New("current telegram group membership is required")
	ErrGroupAdminRequired       = errors.New("telegram group administrator access is required")
	ErrAuthorizationUnavailable = errors.New("telegram authorization could not be verified")
)

var (
	ErrChatNotFound        = errors.New("telegram group not found")
	ErrChatMappingConflict = errors.New("telegram chat mapping conflict")
	ErrInvalidChatSettings = errors.New("invalid telegram chat identity or settings")
)

var (
	ErrInputAlreadyActive = errors.New("an input flow is already active")
	ErrInputNotFound      = errors.New("input flow is missing or expired")
	ErrInputExpired       = errors.New("input flow has expired")
	ErrInputOutdated      = errors.New("input flow is outdated")
	ErrInputReplyMismatch = errors.New("reply does not match the active prompt")
	ErrInvalidInputState  = errors.New("invalid input state")
)

var (
	ErrEmptyAvailabilitySelection = errors.New("availability selection is empty")
	ErrAvailabilityRangeNotFound  = errors.New("availability range is not in the editor")
	ErrInvalidAvailabilitySlot    = errors.New("invalid availability slot")
	ErrPastAvailabilitySlot       = errors.New("cannot add a slot that has already started")
)

var (
	ErrInvalidLocalDate = errors.New("invalid local date")
	ErrInvalidTimeZone  = errors.New("invalid IANA time zone")
	ErrDateOutOfRange   = errors.New("date is outside the supported UTC storage range")
)

var ErrExecutorStopped = errors.New("telegram executor stopped")

var errGroupRetired = errors.New("telegram group identity has been retired")

var errConfirmationOutdated = errors.New("common availability is outdated")

var errNoAvailability = errors.New("availability submission does not exist")

var errInvalidRecoveryIdentity = errors.New("invalid telegram submitter identity")

var errBotRemoved = errors.New("telegram bot was removed from the group")

var errGroupNotReady = errors.New("group recovery is incomplete")

var errPollingTransport = errors.New("telegram polling transport failed")

var errChatRepositoryFailure = errors.New("telegram chat repository failed")

var errTelegramDelivery = errors.New("telegram message delivery failed")

var errMissingPromptMessage = errors.New("telegram input prompt missing message ID")

var (
	errInvalidCallback     = errors.New("invalid callback")
	errSessionNotAvailable = errors.New("session unavailable")
)

type errorScope uint8

const (
	operationError errorScope = iota
	accessError
)

func classifyError(err error) (messageKey, bool) {
	switch {
	case errors.Is(err, errGroupNotReady):
		return msgGroupNotReady, true
	case errors.Is(err, ErrBotAdminRequired):
		return msgBotAdminRequired, true
	case errors.Is(err, ErrIdentityUnavailable):
		return msgIdentityUnavailable, true
	case errors.Is(err, ErrGroupMembershipRequired):
		return msgMembershipRequired, true
	case errors.Is(err, ErrGroupAdminRequired):
		return msgAdminRequired, true
	case errors.Is(err, ErrAuthorizationUnavailable):
		return msgAccessUnavailable, false
	case errors.Is(err, errSessionNotAvailable):
		return msgSessionUnavailable, true
	case errors.Is(err, errConfirmationOutdated):
		return msgConfirmOutdated, true
	case errors.Is(err, errNoAvailability):
		return msgNoAvailability, true
	case errors.Is(err, errInvalidCallback):
		return msgActionUnavailable, true
	case errors.Is(err, ErrInputNotFound), errors.Is(err, ErrInputExpired), errors.Is(err, ErrInputOutdated),
		errors.Is(err, ErrInputAlreadyActive), errors.Is(err, ErrInputReplyMismatch),
		errors.Is(err, ErrAvailabilityRangeNotFound), errors.Is(err, ErrInvalidAvailabilitySlot):
		return msgFlowUnavailable, true
	case errors.Is(err, ErrPastAvailabilitySlot):
		return msgAvailabilityPast, true
	case errors.Is(err, ErrInvalidTimeZone):
		return msgAvailabilityZoneRequired, true
	case errors.Is(err, ErrDateOutOfRange), errors.Is(err, ErrInvalidLocalDate):
		return msgAvailabilityUnavailableDate, true
	case errors.Is(err, ErrEmptyAvailabilitySelection):
		return msgAvailabilityEmptySubmit, true
	}

	var classified *scheduling.Error
	if errors.As(err, &classified) {
		switch classified.Kind {
		case scheduling.NotFound, scheduling.Forbidden:
			return msgSessionUnavailable, true
		case scheduling.Conflict:
			return msgSessionConflict, true
		case scheduling.InvalidState:
			return msgSessionClosed, true
		case scheduling.InvalidInput:
			return msgInvalidInput, true
		case scheduling.Internal:
			return msgActionFailed, false
		}
	}

	return "", false
}

func errorMessage(language Language, scope errorScope, err error) string {
	key, _ := classifyError(err)
	if key != "" {
		return message(language, key)
	}

	if scope == accessError {
		return message(language, msgAccessUnavailable)
	}

	return message(language, msgActionFailed)
}

// invalidatesFlow classifies terminal errors without changing input state.
func invalidatesFlow(operation string, err error) bool {
	if errors.Is(err, errNoAvailability) || errors.Is(err, errSessionNotAvailable) ||
		errors.Is(err, errConfirmationOutdated) {
		return true
	}

	var classified *scheduling.Error
	if !errors.As(err, &classified) {
		return false
	}

	switch classified.Kind {
	case scheduling.NotFound, scheduling.Forbidden, scheduling.InvalidState:
		return true
	case scheduling.Conflict:
		return operation == flowCreate
	default:
		return false
	}
}

func (runtime *Runtime) invalidateFailedFlow(key InputKey, state InputState, err error) {
	if invalidatesFlow(state.Operation, err) {
		_ = runtime.inputs.Remove(key, state.FlowID)
	}
}

func (runtime *Runtime) errorResponse(group ChatGroup, operation string, scope errorScope, err error) string {
	if unexpectedFailure(err) {
		logFailure(runtime.logger, "telegram request failed", err, false,
			"group_id", group.GroupID,
			"operation", operation)
	}

	return errorMessage(group.Language, scope, err)
}

func logFailure(logger *slog.Logger, text string, err error, external bool, fields ...any) {
	if logger == nil || err == nil || errors.Is(err, context.Canceled) {
		return
	}

	fields = append(fields, "error_class", failureClass(err))
	fields = append(fields, diagnosticFields(err, external)...)
	logger.Log(context.Background(), failureLevel(err, external), text, fields...)
}

func failureLevel(err error, external bool) slog.Level {
	var classified *scheduling.Error
	if errors.As(err, &classified) && classified.Kind == scheduling.Internal {
		return slog.LevelError
	}

	if errors.Is(err, errChatRepositoryFailure) || errors.Is(err, ErrInvalidInputState) ||
		errors.Is(err, errInvalidRecoveryIdentity) {
		return slog.LevelError
	}

	var networkError net.Error
	if external || errors.Is(err, errTelegramDelivery) || errors.Is(err, ErrAuthorizationUnavailable) ||
		errors.Is(err, ErrBotAdminRequired) || errors.Is(err, ErrChatNotFound) ||
		errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkError) ||
		telegramServerFailure(err) {
		return slog.LevelWarn
	}

	return slog.LevelError
}

func unexpectedFailure(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}

	_, expected := classifyError(err)
	return !expected
}

// failureClass avoids logging Telegram errors that may contain token-bearing URLs.
func failureClass(err error) string {
	var classified *scheduling.Error
	if errors.As(err, &classified) {
		switch classified.Kind {
		case scheduling.InvalidInput, scheduling.NotFound, scheduling.Forbidden,
			scheduling.InvalidState, scheduling.Conflict, scheduling.Internal:
			return "scheduling:" + string(classified.Kind)
		default:
			return "scheduling:unknown"
		}
	}

	var rateLimit *bot.TooManyRequestsError
	var polling *pollingError
	var networkError net.Error
	switch {
	case errors.As(err, &polling):
		return fmt.Sprintf("telegram:polling:%d", polling.status)
	case errors.As(err, &rateLimit):
		return "telegram:rate_limit"
	case errors.Is(err, bot.ErrorForbidden):
		return "telegram:forbidden"
	case errors.Is(err, bot.ErrorBadRequest):
		return "telegram:bad_request"
	case errors.Is(err, bot.ErrorUnauthorized):
		return "telegram:unauthorized"
	case errors.Is(err, bot.ErrorNotFound):
		return "telegram:not_found"
	case telegramServerFailure(err):
		return "telegram:server_error"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &networkError) && networkError.Timeout():
		return "timeout"
	case errors.Is(err, errChatRepositoryFailure):
		return "repository:chat"
	case errors.Is(err, ErrInvalidInputState):
		return "input:invalid_state"
	case errors.Is(err, ErrExecutorStopped):
		return "executor:stopped"
	case errors.Is(err, errMissingPromptMessage):
		return "telegram:missing_prompt_id"
	case errors.Is(err, ErrAuthorizationUnavailable):
		return "authorization_unavailable"
	case errors.Is(err, errTelegramDelivery):
		return "telegram:delivery"
	case errors.Is(err, ErrBotAdminRequired):
		return "bot_admin_required"
	case errors.Is(err, ErrChatNotFound):
		return "chat_not_found"
	case errors.Is(err, ErrChatMappingConflict):
		return "chat_mapping_conflict"
	case errors.Is(err, errInvalidRecoveryIdentity):
		return "invalid_recovery_identity"
	case errors.Is(err, errPollingTransport):
		return "telegram:polling_transport"
	default:
		return fmt.Sprintf("%T", err)
	}
}

// The Telegram client exposes 5xx responses as formatted errors rather than a
// typed status. Match its fixed prefix without logging the response text.
func telegramServerFailure(err error) bool {
	for err != nil {
		text, found := strings.CutPrefix(err.Error(), "error response from telegram for method ")
		if found {
			_, statusText, separated := strings.Cut(text, ", ")
			if separated {
				status, _, _ := strings.Cut(statusText, " ")
				code, parseError := strconv.Atoi(status)
				return parseError == nil && code >= 500 && code <= 599
			}
		}

		err = errors.Unwrap(err)
	}

	return false
}

// Scheduling errors contain code-defined operation and message fields. Raw
// causes and Telegram API error text may contain credentials or user data.
func diagnosticFields(err error, external bool) []any {
	if external || errors.Is(err, errTelegramDelivery) {
		return nil
	}

	var operations []string
	var messages []string
	for err != nil {
		var classified *scheduling.Error
		if !errors.As(err, &classified) {
			break
		}

		if classified.Op != "" {
			operations = append(operations, classified.Op)
		}

		if classified.Message != "" {
			messages = append(messages, classified.Message)
		}

		err = classified.Cause
	}

	var fields []any
	if len(operations) > 0 {
		fields = append(fields, "error_operations", operations)
	}

	if len(messages) > 0 {
		fields = append(fields, "error_messages", messages)
	}

	return fields
}
