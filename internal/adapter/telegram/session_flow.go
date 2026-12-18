package telegram

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/hekoh99/sync-up/internal/scheduling"
)

const (
	flowCreate = "create"
	flowRename = "rename"
	flowDelete = "delete"
	stepTitle  = "title"
	stepDelete = "delete"
)

func (runtime *Runtime) beginSessionFlow(
	ctx context.Context,
	group ChatGroup,
	member authorizedMember,
	user *models.User,
	operation string,
	sessionID string,
) string {
	if err := runtime.validateSessionFlow(ctx, group.GroupID, operation, sessionID); err != nil {
		return sessionFlowError(group.Language, err)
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
			return actionError(group.Language)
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
		return actionError(group.Language)
	}

	state := InputState{
		Operation: operation,
		Step:      stepTitle,
		SessionID: sessionID,
	}
	if operation == flowDelete {
		state.Step = stepDelete
	}

	state, err = runtime.inputs.Start(key, state)
	if err != nil {
		return actionError(group.Language)
	}

	if err := runtime.showSessionPrompt(ctx, group, key, state, user); err != nil {
		_ = runtime.inputs.Remove(key, state.FlowID)
		return sessionFlowError(group.Language, err)
	}
	return ""
}

func (runtime *Runtime) validateSessionFlow(ctx context.Context, groupID, operation, sessionID string) error {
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
	if operation != flowRename && operation != flowDelete {
		return errInvalidCallback
	}

	details, err := runtime.scheduling.GetSession(ctx, sessionID, groupID)
	if err != nil {
		return err
	}
	if operation == flowRename && details.Status != string(scheduling.SessionOpen) {
		return &scheduling.Error{
			Kind: scheduling.InvalidState,
		}
	}
	return nil
}

func (runtime *Runtime) showSessionPrompt(
	ctx context.Context,
	group ChatGroup,
	key InputKey,
	state InputState,
	user *models.User,
) error {
	if err := runtime.validateSessionFlow(ctx, group.GroupID, state.Operation, state.SessionID); err != nil {
		return err
	}

	text := message(group.Language, msgTitlePrompt)
	var keyboard [][]models.InlineKeyboardButton
	targetUser := user
	if state.Operation == flowRename || state.Operation == flowDelete {
		details, err := runtime.scheduling.GetSession(ctx, state.SessionID, group.GroupID)
		if err != nil {
			return err
		}

		if state.Operation == flowRename {
			text = message(group.Language, msgRenamePrompt, details.Title)
		} else {
			text = message(group.Language, msgDeletePrompt, details.Title)
			targetUser = nil
			keyboard = [][]models.InlineKeyboardButton{
				{
					button(message(group.Language, msgConfirmDelete), "flow:delete:"+state.FlowID),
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
		return nil, err
	}
	if sent == nil || sent.ID <= 0 {
		return nil, errors.New("telegram input prompt missing message ID")
	}
	return sent, nil
}

func (runtime *Runtime) handleTitleReply(ctx context.Context, groupID string, update *models.Update) {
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
		if errors.Is(err, ErrGroupMembershipRequired) {
			runtime.inputs.ClearUser(key)
		}
		runtime.sendRequested(ctx, group, update.Message.Chat.ID, requestError(group.Language, err), nil)
		return
	}

	state, err := runtime.inputs.GetForReply(key, int64(update.Message.ReplyToMessage.ID))
	if errors.Is(err, ErrInputExpired) {
		runtime.sendRequested(ctx, group, member.ChatID, message(group.Language, msgFlowUnavailable), nil)
		return
	}

	if err != nil || state.Step != stepTitle || (state.Operation != flowCreate && state.Operation != flowRename) {
		return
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
			runtime.sendRequested(ctx, group, member.ChatID, sessionFlowError(group.Language, err), nil)
			return
		}

		_ = runtime.inputs.Remove(key, state.FlowID)
		runtime.showMutationResult(ctx, group, created.SessionID, msgSessionCreated, title, false)
		return
	}

	err = runtime.scheduling.UpdateTitle(ctx, state.SessionID, groupID, title)
	if err != nil {
		runtime.invalidateFailedFlow(key, state, err)
		runtime.sendRequested(ctx, group, member.ChatID, sessionFlowError(group.Language, err), nil)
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
		if state.Step != stepDelete || state.Operation != flowDelete {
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
			return sessionFlowError(group.Language, err)
		}
		if err := runtime.scheduling.DeleteSession(ctx, state.SessionID, group.GroupID); err != nil {
			runtime.invalidateFailedFlow(key, state, err)
			return sessionFlowError(group.Language, err)
		}

		runtime.inputs.InvalidateSession(group.GroupID, state.SessionID)
		text := message(group.Language, msgSessionDeleted, details.Title)
		runtime.sendMutationResponse(ctx, group, text, nil, false)
		return message(group.Language, msgDeletionDone)
	default:
		return message(group.Language, msgFlowUnavailable)
	}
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

	err = runtime.validateSessionFlow(ctx, group.GroupID, pending.Operation, pending.SessionID)
	if err != nil {
		if invalidatesFlow(pending.Operation, err) {
			_ = runtime.inputs.CancelReplacement(key, parts[2], promptID)
		}

		return sessionFlowError(group.Language, err)
	}

	newState := InputState{
		Operation: pending.Operation,
		SessionID: pending.SessionID,
		Step:      stepTitle,
	}
	if newState.Operation == flowDelete {
		newState.Step = stepDelete
	}

	newState, err = runtime.inputs.ConfirmReplacement(key, parts[2], promptID, newState)
	if err != nil {
		return message(group.Language, msgFlowUnavailable)
	}

	if err := runtime.showSessionPrompt(ctx, group, key, newState, &callback.From); err != nil {
		_ = runtime.inputs.Remove(key, newState.FlowID)
		return sessionFlowError(group.Language, err)
	}

	return ""
}

func invalidatesFlow(operation string, err error) bool {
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

func sessionFlowError(language Language, err error) string {
	var classified *scheduling.Error
	if errors.As(err, &classified) {
		switch classified.Kind {
		case scheduling.NotFound, scheduling.Forbidden:
			return message(language, msgSessionUnavailable)
		case scheduling.Conflict:
			return message(language, msgSessionConflict)
		case scheduling.InvalidState:
			return message(language, msgSessionClosed)
		}
	}
	return actionError(language)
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
		runtime.logger.Warn("telegram session refresh failed", "group_id", group.GroupID, "error", err)
		runtime.sendMutationResponse(ctx, group, text, nil, silent)
	} else {
		view := renderSessionDetail(group, details, -1, 0)
		view.text = text + "\n\n" + view.text
		runtime.sendMutationResponse(ctx, group, view.text, view.keyboard, silent)
	}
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
	if err != nil {
		runtime.logger.Warn("telegram session result delivery failed", "group_id", group.GroupID)
	}
}
