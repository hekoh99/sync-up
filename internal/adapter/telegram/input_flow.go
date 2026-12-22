package telegram

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/hekoh99/sync-up/internal/scheduling"
)

func (runtime *Runtime) handleInputReply(ctx context.Context, groupID string, update *models.Update) {
	_, sender, err := requestIdentity(update)
	if err != nil {
		return
	}

	key := InputKey{
		GroupID: groupID,
		UserID:  "telegram:" + strconv.FormatInt(sender.ID, 10),
	}
	if !runtime.inputs.MatchesReply(key, int64(update.Message.ReplyToMessage.ID)) {
		return
	}

	group, member, err := runtime.requestAccess(ctx, groupID, update, false)
	if err != nil {
		response := runtime.errorResponse(group, "authorization", accessError, err)
		runtime.sendRequested(ctx, group, update.Message.Chat.ID, response, nil)
		return
	}

	state, err := runtime.inputs.GetForReply(key, int64(update.Message.ReplyToMessage.ID))
	if errors.Is(err, ErrInputExpired) {
		runtime.sendRequested(ctx, group, member.ChatID, message(group.Language, msgFlowUnavailable), nil)
		return
	}

	if err == nil && state.Operation == flowAvailability {
		runtime.handleAvailabilityReply(ctx, group, member, state, update)
		return
	}

	if err != nil || state.Step != stepTitle || (state.Operation != flowCreate && state.Operation != flowRename) {
		return
	}

	runtime.handleTitleReply(ctx, group, member, state, update)
}

func (runtime *Runtime) beginInputFlow(
	ctx context.Context,
	group ChatGroup,
	member authorizedMember,
	user *models.User,
	operation string,
	sessionID string,
) string {
	if err := runtime.validateInputFlow(ctx, group.GroupID, member.UserID, operation, sessionID); err != nil {
		return runtime.errorResponse(group, operation, operationError, err)
	}

	key := InputKey{
		GroupID: member.GroupID,
		UserID:  member.UserID,
	}

	current, err := runtime.inputs.Get(key)
	if err == nil {
		if runtime.inputs.HasReplacement(key, current.FlowID) {
			return message(group.Language, msgFlowUnavailable)
		}

		if err := runtime.inputs.RecordActivity(key, current.FlowID); err != nil {
			return message(group.Language, msgFlowUnavailable)
		}

		keyboard := [][]models.InlineKeyboardButton{
			{
				button(message(group.Language, msgReplaceYes), "flow:replace_yes:"+current.FlowID),
				button(message(group.Language, msgReplaceNo), "flow:replace_no:"+current.FlowID),
			},
		}

		prompt, sendError := runtime.sendInputMessage(ctx, group, message(group.Language, msgReplacePrompt), keyboard, nil)
		if sendError != nil {
			return runtime.errorResponse(group, operation, operationError, sendError)
		}

		replacement := inputReplacement{
			FlowID:          current.FlowID,
			PromptMessageID: int64(prompt.ID),
			Operation:       operation,
			SessionID:       sessionID,
		}

		if err := runtime.inputs.SetReplacement(key, replacement); err != nil {
			return message(group.Language, msgFlowUnavailable)
		}

		return ""
	}

	if !errors.Is(err, ErrInputNotFound) {
		return runtime.errorResponse(group, operation, operationError, err)
	}

	state := InputState{
		Operation: operation,
		Step:      stepTitle,
		SessionID: sessionID,
	}

	if operation == flowDelete {
		state.Step = stepDelete
	} else if operation == flowWithdraw {
		state.Step = stepWithdraw
	}

	state, err = runtime.inputs.Start(key, state)
	if err != nil {
		if errors.Is(err, ErrInputAlreadyActive) {
			return message(group.Language, msgFlowUnavailable)
		}

		return runtime.errorResponse(group, operation, operationError, err)
	}

	if err := runtime.showInputPrompt(ctx, group, key, state, user); err != nil {
		_ = runtime.inputs.Remove(key, state.FlowID)

		return runtime.errorResponse(group, operation, operationError, err)
	}

	return ""
}

func (runtime *Runtime) validateInputFlow(
	ctx context.Context,
	groupID string,
	userID string,
	operation string,
	sessionID string,
) error {
	if operation == flowCreate {
		open, err := runtime.scheduling.GetOpenSession(ctx, groupID)
		if err != nil {
			return err
		}

		if open != nil {
			return &scheduling.Error{
				Kind: scheduling.Conflict,
			}
		}

		return nil
	}

	if operation != flowRename && operation != flowDelete && operation != flowWithdraw &&
		operation != flowAvailability && operation != flowConfirm {
		return errInvalidCallback
	}

	details, err := runtime.scheduling.GetSession(ctx, sessionID, groupID)
	if err != nil {
		return err
	}

	if (operation == flowRename || operation == flowWithdraw || operation == flowAvailability || operation == flowConfirm) &&
		details.Status != string(scheduling.SessionOpen) {
		return &scheduling.Error{
			Kind: scheduling.InvalidState,
		}
	}

	if operation == flowWithdraw {
		submission, err := runtime.scheduling.GetMyAvailability(ctx, sessionID, groupID, userID)
		if err != nil {
			return err
		}

		if submission == nil {
			return errNoAvailability
		}
	}

	return nil
}

func (runtime *Runtime) showInputPrompt(
	ctx context.Context,
	group ChatGroup,
	key InputKey,
	state InputState,
	user *models.User,
) error {
	if state.Operation == flowAvailability {
		return runtime.startAvailability(ctx, group, key, state, user)
	}

	if state.Operation == flowConfirm {
		return runtime.startConfirmation(ctx, group, key, state)
	}

	if err := runtime.validateInputFlow(ctx, group.GroupID, key.UserID, state.Operation, state.SessionID); err != nil {
		return err
	}

	text := message(group.Language, msgTitlePrompt)
	var keyboard [][]models.InlineKeyboardButton
	targetUser := user

	if state.Operation == flowRename || state.Operation == flowDelete || state.Operation == flowWithdraw {
		details, err := runtime.scheduling.GetSession(ctx, state.SessionID, group.GroupID)
		if err != nil {
			return err
		}

		if state.Operation == flowRename {
			text = message(group.Language, msgRenamePrompt, details.Title)
		} else if state.Operation == flowDelete {
			text = message(group.Language, msgDeletePrompt, details.Title)
			targetUser = nil
			keyboard = [][]models.InlineKeyboardButton{
				{
					button(message(group.Language, msgConfirmDelete), "flow:delete:"+state.FlowID),
					button(message(group.Language, msgCancelFlow), "flow:cancel:"+state.FlowID),
				},
			}
		} else {
			text = message(group.Language, msgWithdrawPrompt, details.Title)
			targetUser = nil
			keyboard = [][]models.InlineKeyboardButton{
				{
					button(message(group.Language, msgConfirmWithdraw), "flow:withdraw:"+state.FlowID),
					button(message(group.Language, msgCancelFlow), "flow:cancel:"+state.FlowID),
				},
			}
		}
	}

	prompt, err := runtime.sendInputMessage(ctx, group, text, keyboard, targetUser)
	if err != nil {
		return err
	}

	state.PromptMessageID = int64(prompt.ID)
	_, err = runtime.inputs.Update(key, state.FlowID, state)

	return err
}

func (runtime *Runtime) sendInputMessage(
	ctx context.Context,
	group ChatGroup,
	text string,
	keyboard [][]models.InlineKeyboardButton,
	user *models.User,
) (*models.Message, error) {
	var markup models.ReplyMarkup
	var entities []models.MessageEntity

	if user != nil {
		name := strings.TrimSpace(user.FirstName)

		if name == "" {
			name = message(group.Language, msgUserFallback)
		}

		text = name + "\n" + text
		entities = []models.MessageEntity{
			{
				Type:   models.MessageEntityTypeTextMention,
				Offset: 0,
				Length: len(utf16.Encode([]rune(name))),
				User:   user,
			},
		}

		markup = &models.ForceReply{
			ForceReply: true,
			Selective:  true,
		}
	} else {
		markup = &models.InlineKeyboardMarkup{
			InlineKeyboard: keyboard,
		}
	}

	var sent *models.Message
	err := retryRateLimit(ctx, func() error {
		var sendError error
		sent, sendError = runtime.messenger.SendMessage(ctx, &bot.SendMessageParams{
			ChatID:              group.CurrentChatID,
			Text:                screenText(text),
			Entities:            entities,
			ReplyMarkup:         markup,
			DisableNotification: group.NotificationMode == NotificationSilent,
		})

		return sendError
	})

	if err != nil {
		return nil, fmt.Errorf("%w: %w", errTelegramDelivery, err)
	}

	if sent == nil || sent.ID <= 0 {
		return nil, errMissingPromptMessage
	}

	return sent, nil
}

func (runtime *Runtime) handleReplacement(
	ctx context.Context,
	group ChatGroup,
	key InputKey,
	callback *models.CallbackQuery,
	parts []string,
) string {
	promptID := int64(callback.Message.Message.ID)
	pending, err := runtime.inputs.GetReplacementForAction(key, parts[2], promptID)
	if err != nil {
		return message(group.Language, msgFlowUnavailable)
	}

	if parts[1] == "replace_no" {
		if err := runtime.inputs.CancelReplacement(key, parts[2], promptID); err != nil {
			return message(group.Language, msgFlowUnavailable)
		}

		return message(group.Language, msgFlowKept)
	}

	err = runtime.validateInputFlow(ctx, group.GroupID, key.UserID, pending.Operation, pending.SessionID)
	if err != nil {
		if invalidatesFlow(pending.Operation, err) {
			_ = runtime.inputs.CancelReplacement(key, parts[2], promptID)
		}

		return runtime.errorResponse(group, pending.Operation, operationError, err)
	}

	newState := InputState{
		Operation: pending.Operation,
		SessionID: pending.SessionID,
		Step:      stepTitle,
	}

	if newState.Operation == flowDelete {
		newState.Step = stepDelete
	} else if newState.Operation == flowWithdraw {
		newState.Step = stepWithdraw
	}

	newState, err = runtime.inputs.ConfirmReplacement(key, parts[2], promptID, newState)
	if err != nil {
		return message(group.Language, msgFlowUnavailable)
	}

	if err := runtime.showInputPrompt(ctx, group, key, newState, &callback.From); err != nil {
		_ = runtime.inputs.Remove(key, newState.FlowID)

		return runtime.errorResponse(group, pending.Operation, operationError, err)
	}

	return ""
}
