package telegram

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

const (
	flowAvailability = "availability"
	flowConfirm      = "confirm"
	flowCreate       = "create"
	flowRename       = "rename"
	flowDelete       = "delete"
	flowWithdraw     = "withdraw"
	stepTitle        = "title"
	stepDelete       = "delete"
	stepWithdraw     = "withdraw"
)

func (runtime *Runtime) handleTitleReply(
	ctx context.Context,
	group ChatGroup,
	member authorizedMember,
	state InputState,
	update *models.Update,
) {
	groupID := group.GroupID
	key := InputKey{
		GroupID: member.GroupID,
		UserID:  member.UserID,
	}

	title := strings.TrimSpace(update.Message.Text)
	if !utf8.ValidString(title) || title == "" || utf8.RuneCountInString(title) > 50 {
		runtime.sendRequested(ctx, group, member.ChatID, message(group.Language, msgTitleInvalid), nil)
		return
	}

	if state.Operation == flowCreate {
		created, err := runtime.scheduling.CreateSession(ctx, groupID, member.UserID, title)
		if err != nil {
			runtime.invalidateFailedFlow(key, state, err)

			response := runtime.errorResponse(group, state.Operation, operationError, err)
			runtime.sendRequested(ctx, group, member.ChatID, response, nil)
			return
		}

		_ = runtime.inputs.Remove(key, state.FlowID)
		runtime.showMutationResult(ctx, group, created.SessionID, msgSessionCreated, title, false)
		return
	}

	err := runtime.scheduling.UpdateTitle(ctx, state.SessionID, groupID, title)
	if err != nil {
		runtime.invalidateFailedFlow(key, state, err)

		response := runtime.errorResponse(group, state.Operation, operationError, err)
		runtime.sendRequested(ctx, group, member.ChatID, response, nil)
		return
	}

	_ = runtime.inputs.Remove(key, state.FlowID)
	runtime.showMutationResult(ctx, group, state.SessionID, msgSessionRenamed, title, true)
}

func (runtime *Runtime) handleFlowCallback(
	ctx context.Context,
	group ChatGroup,
	member authorizedMember,
	callback *models.CallbackQuery,
	parts []string,
) string {
	if len(parts) != 3 || callback.Message.Message == nil {
		return message(group.Language, msgFlowUnavailable)
	}

	key := InputKey{
		GroupID: member.GroupID,
		UserID:  member.UserID,
	}
	if parts[1] == "replace_no" || parts[1] == "replace_yes" {
		return runtime.handleReplacement(ctx, group, key, callback, parts)
	}

	state, err := runtime.inputs.Get(key)
	if err != nil || state.FlowID != parts[2] || state.PromptMessageID != int64(callback.Message.Message.ID) {
		return message(group.Language, msgFlowUnavailable)
	}

	switch parts[1] {
	case "cancel":
		if (state.Step != stepDelete || state.Operation != flowDelete) &&
			(state.Step != stepWithdraw || state.Operation != flowWithdraw) {
			return message(group.Language, msgFlowUnavailable)
		}
		if err := runtime.inputs.Remove(key, state.FlowID); err != nil {
			return message(group.Language, msgFlowUnavailable)
		}
		return message(group.Language, msgInputCancelled)
	case "delete":
		if state.Step != stepDelete || state.Operation != flowDelete {
			return message(group.Language, msgFlowUnavailable)
		}

		details, err := runtime.scheduling.GetSession(ctx, state.SessionID, group.GroupID)
		if err != nil {
			runtime.invalidateFailedFlow(key, state, err)
			return runtime.errorResponse(group, state.Operation, operationError, err)
		}
		if err := runtime.scheduling.DeleteSession(ctx, state.SessionID, group.GroupID); err != nil {
			runtime.invalidateFailedFlow(key, state, err)
			return runtime.errorResponse(group, state.Operation, operationError, err)
		}

		runtime.inputs.InvalidateSession(group.GroupID, state.SessionID)
		text := message(group.Language, msgSessionDeleted, details.Title)
		runtime.sendMutationResponse(ctx, group, text, nil, false)
		return message(group.Language, msgDeletionDone)
	case "withdraw":
		if state.Step != stepWithdraw || state.Operation != flowWithdraw {
			return message(group.Language, msgFlowUnavailable)
		}

		if err := runtime.inputs.RecordActivity(key, state.FlowID); err != nil {
			return message(group.Language, msgFlowUnavailable)
		}

		removed, err := runtime.scheduling.WithdrawAvailability(ctx, state.SessionID, group.GroupID, member.UserID)
		if err != nil {
			runtime.invalidateFailedFlow(key, state, err)
			return runtime.errorResponse(group, state.Operation, operationError, err)
		}

		_ = runtime.inputs.Remove(key, state.FlowID)
		if !removed {
			return message(group.Language, msgNoAvailability)
		}

		runtime.showWithdrawalResult(ctx, group, state.SessionID)
		return message(group.Language, msgWithdrawalDone)
	default:
		return message(group.Language, msgFlowUnavailable)
	}
}

func (runtime *Runtime) showMutationResult(
	ctx context.Context,
	group ChatGroup,
	sessionID string,
	key messageKey,
	title string,
	silent bool,
) {
	text := message(group.Language, key, title)
	details, err := runtime.scheduling.GetSession(ctx, sessionID, group.GroupID)
	if err != nil {
		logFailure(runtime.logger, "telegram session refresh failed", err, false, "group_id", group.GroupID)
		runtime.sendMutationResponse(ctx, group, text, nil, silent)
	} else {
		view := renderSessionDetail(group, details, -1, 0)
		view.text = text + "\n\n" + view.text
		runtime.sendMutationResponse(ctx, group, view.text, view.keyboard, silent)
	}
}

func (runtime *Runtime) showWithdrawalResult(ctx context.Context, group ChatGroup, sessionID string) {
	details, err := runtime.scheduling.GetSession(ctx, sessionID, group.GroupID)
	if err != nil {
		logFailure(runtime.logger, "telegram session refresh failed", err, false, "group_id", group.GroupID)
		runtime.sendMutationResponse(ctx, group, message(group.Language, msgWithdrawalDone), nil, true)
		return
	}

	view := renderSessionDetail(group, details, -1, 0)
	view.text = message(group.Language, msgWithdrawalResult, details.Title) + "\n\n" + view.text
	runtime.sendMutationResponse(ctx, group, view.text, view.keyboard, true)
}

func (runtime *Runtime) sendMutationResponse(
	ctx context.Context,
	group ChatGroup,
	text string,
	keyboard [][]models.InlineKeyboardButton,
	defaultSilent bool,
) {
	silent := group.NotificationMode == NotificationSilent ||
		(group.NotificationMode == NotificationDefault && defaultSilent)

	var markup models.ReplyMarkup
	if keyboard != nil && validKeyboard(keyboard) {
		markup = &models.InlineKeyboardMarkup{
			InlineKeyboard: keyboard,
		}
	}

	err := retryRateLimit(ctx, func() error {
		_, err := runtime.messenger.SendMessage(ctx, &bot.SendMessageParams{
			ChatID:              group.CurrentChatID,
			Text:                screenText(text),
			ReplyMarkup:         markup,
			DisableNotification: silent,
		})
		return err
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		logFailure(runtime.logger, "telegram session result delivery failed", err, true, "group_id", group.GroupID)
	}
}
