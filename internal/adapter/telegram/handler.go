package telegram

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/hekoh99/sync-up/internal/scheduling"
)

func (runtime *Runtime) requestAccess(
	ctx context.Context,
	groupID string,
	update *models.Update,
	adminRequired bool,
) (ChatGroup, authorizedMember, error) {
	group, err := runtime.chats.FindByGroupID(ctx, groupID)
	if err != nil {
		return group, authorizedMember{}, ErrAuthorizationUnavailable
	}

	member, err := runtime.authorizer.authorize(ctx, update, adminRequired)
	if err != nil {
		if errors.Is(err, ErrBotAdminRequired) {
			runtime.recovery.setStatus(groupID, recoveryBlocked)
		}

		return group, authorizedMember{}, err
	}

	if member.GroupID != groupID {
		return group, authorizedMember{}, ErrAuthorizationUnavailable
	}

	status := runtime.recovery.status(groupID)
	if status == recoveryUnknown || status == recoveryBlocked {
		runtime.recovery.recover(ctx, groupID)
	}

	if runtime.recovery.status(groupID) != recoveryReady {
		return group, authorizedMember{}, errGroupNotReady
	}

	return group, member, nil
}

var errGroupNotReady = errors.New("group recovery is incomplete")

func requestError(language Language, err error) string {
	switch {
	case errors.Is(err, errGroupNotReady):
		return message(language, msgGroupNotReady)
	case errors.Is(err, ErrBotAdminRequired):
		return message(language, msgBotAdminRequired)
	case errors.Is(err, ErrIdentityUnavailable):
		return message(language, msgIdentityUnavailable)
	case errors.Is(err, ErrGroupMembershipRequired):
		return message(language, msgMembershipRequired)
	case errors.Is(err, ErrGroupAdminRequired):
		return message(language, msgAdminRequired)
	default:
		return message(language, msgAccessUnavailable)
	}
}

func (runtime *Runtime) handleCommand(ctx context.Context, groupID string, update *models.Update) {
	command := runtime.messageCommand(update.Message.Text)
	if !supportedCommand(command) {
		return
	}

	adminRequired := command == "language" || command == "notifications"
	group, member, err := runtime.requestAccess(ctx, groupID, update, adminRequired)
	if err != nil {
		runtime.sendRequested(ctx, group, update.Message.Chat.ID, requestError(group.Language, err), nil)
		return
	}

	if command == "cancel" {
		key := InputKey{
			GroupID: member.GroupID,
			UserID:  member.UserID,
		}
		state, err := runtime.inputs.Get(key)
		text := message(group.Language, msgNoActiveInput)
		if err == nil && runtime.inputs.Remove(key, state.FlowID) == nil {
			text = message(group.Language, msgInputCancelled)
			if state.Operation == flowConfirm {
				text = message(group.Language, msgConfirmCancelled)
			}
		} else if err != nil && runtime.inputs.CancelOrphanedReplacement(key) {
			text = message(group.Language, msgReplacementCancelled)
		}
		runtime.sendRequested(ctx, group, member.ChatID, text, nil)
		return
	}

	if command == "resume" || command == "back" {
		key := InputKey{
			GroupID: member.GroupID,
			UserID:  member.UserID,
		}
		state, stateError := runtime.inputs.Get(key)
		if stateError == nil && state.Operation == flowConfirm {
			runtime.resumeConfirmation(ctx, group, member, command == "back")
		} else {
			runtime.resumeAvailability(ctx, group, member, update.Message.From, command == "back")
		}
		return
	}

	if adminRequired {
		view := renderSettings(group, command)
		runtime.sendRequested(ctx, group, member.ChatID, view.text, view.keyboard)
		return
	}

	view, err := runtime.mainMenu(ctx, group)
	if err != nil {
		runtime.logger.Warn("telegram menu retrieval failed", "group_id", groupID, "error", err)
		runtime.sendRequested(ctx, group, member.ChatID, actionError(group.Language), nil)
		return
	}

	if !validKeyboard(view.keyboard) {
		runtime.logger.Warn("telegram menu contains an invalid callback", "group_id", groupID)
		runtime.sendRequested(ctx, group, member.ChatID, actionError(group.Language), nil)
		return
	}

	if command == "start" {
		view.text = message(group.Language, msgWelcome) + view.text
	}

	runtime.sendRequested(ctx, group, member.ChatID, view.text, view.keyboard)
}

func (runtime *Runtime) handleCallback(ctx context.Context, groupID string, update *models.Update) {
	callback := update.CallbackQuery
	response := ""
	defer func() {
		if err := runtime.answerCallback(ctx, callback.ID, response); err != nil {
			runtime.logger.Warn("telegram callback acknowledgement failed")
		}
	}()

	chat := updateChat(update)
	if chat == nil || (chat.Type != models.ChatTypeGroup && chat.Type != models.ChatTypeSupergroup) {
		response = message(LanguageEnglish, msgActionUnavailable)
		return
	}

	adminRequired := strings.HasPrefix(callback.Data, "settings:")
	group, member, err := runtime.requestAccess(ctx, groupID, update, adminRequired)
	if err != nil {
		response = requestError(group.Language, err)
		return
	}

	if len(callback.Data) == 0 || len(callback.Data) > 64 ||
		!utf8.ValidString(callback.Data) || callback.Message.Message == nil {
		response = message(group.Language, msgActionUnavailable)
		return
	}

	parts := strings.Split(callback.Data, ":")

	if callback.Data == "create" {
		response = runtime.beginInputFlow(ctx, group, member, &callback.From, flowCreate, "")
		return
	}

	if len(parts) == 2 && parts[1] != "" &&
		(parts[0] == flowRename || parts[0] == flowDelete || parts[0] == flowWithdraw || parts[0] == flowConfirm) {
		response = runtime.beginInputFlow(ctx, group, member, &callback.From, parts[0], parts[1])
		return
	}

	if len(parts) == 2 && parts[0] == flowAvailability && parts[1] != "" {
		response = runtime.beginInputFlow(ctx, group, member, &callback.From, flowAvailability, parts[1])
		return
	}

	if len(parts) >= 4 && parts[0] == "a" {
		response = runtime.handleAvailabilityCallback(ctx, group, member, callback, parts)
		return
	}

	if len(parts) >= 4 && parts[0] == "c" {
		response = runtime.handleConfirmationCallback(ctx, group, member, callback, parts)
		return
	}

	if len(parts) > 0 && parts[0] == "flow" {
		response = runtime.handleFlowCallback(ctx, group, member, callback, parts)
		return
	}

	var view screen
	updated := false
	switch {
	case callback.Data == "menu":
		view, err = runtime.mainMenu(ctx, group)
	case len(parts) >= 2 && len(parts) <= 3 && parts[0] == "settings":
		view, updated, err = runtime.handleSettings(ctx, group, parts)
		if updated {
			response = message(group.Language, msgSettingsSaved)
			if len(parts) == 3 && parts[1] == "language" {
				response = message(Language(parts[2]), msgSettingsSaved)
			}
		}
	case len(parts) == 2 && parts[0] == "list":
		var page int

		page, err = strconv.Atoi(parts[1])
		if err == nil && page >= 0 {
			view, err = runtime.sessionList(ctx, group, page)
		} else {
			err = errInvalidCallback
		}
	case (len(parts) == 3 || len(parts) == 4) && parts[0] == "detail":
		var page int
		var detailPage int

		page, err = strconv.Atoi(parts[2])
		if err == nil && len(parts) == 4 {
			detailPage, err = strconv.Atoi(parts[3])
		}

		if err == nil && page >= -1 && detailPage >= 0 && parts[1] != "" {
			view, err = runtime.sessionDetail(ctx, group, parts[1], page, detailPage)
		} else {
			err = errInvalidCallback
		}
	case len(parts) == 4 && (parts[0] == "sub" || parts[0] == "common"):
		var sessionPage int
		var page int

		sessionPage, err = strconv.Atoi(parts[2])
		if err == nil {
			page, err = strconv.Atoi(parts[3])
		}

		if err != nil || sessionPage < -1 || page < 0 || parts[1] == "" {
			err = errInvalidCallback
		} else if parts[0] == "sub" {
			view, err = runtime.submittedAvailability(ctx, group, parts[1], sessionPage, page)
		} else {
			view, err = runtime.commonAvailability(ctx, group, parts[1], sessionPage, page)
		}
	default:
		err = errInvalidCallback
	}

	if err != nil {
		if errors.Is(err, errInvalidCallback) {
			response = message(group.Language, msgActionUnavailable)
		} else if errors.Is(err, errSessionNotAvailable) {
			response = message(group.Language, msgSessionUnavailable)
		} else {
			runtime.logger.Warn("telegram screen retrieval failed", "group_id", groupID, "error", err)
			response = actionError(group.Language)
		}
		return
	}

	if !validKeyboard(view.keyboard) {
		runtime.logger.Warn("telegram screen contains an invalid callback", "group_id", groupID)
		response = actionError(group.Language)
		return
	}

	err = runtime.editScreen(ctx, group, callback.Message.Message.ID, view)
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "message is not modified") {
		runtime.logger.Warn("telegram screen update failed", "group_id", groupID)
		if updated {
			language := group.Language
			if len(parts) == 3 && parts[1] == "language" {
				language = Language(parts[2])
			}
			response = message(language, msgSettingsSavedRefreshFailed)
		} else {
			response = actionError(group.Language)
		}
	}
}

var (
	errInvalidCallback     = errors.New("invalid callback")
	errSessionNotAvailable = errors.New("session unavailable")
)

func actionError(language Language) string {
	return message(language, msgActionFailed)
}

func (runtime *Runtime) sendRequested(
	ctx context.Context,
	group ChatGroup,
	chatID int64,
	message string,
	keyboard [][]models.InlineKeyboardButton,
) {
	var markup models.ReplyMarkup
	if keyboard != nil {
		markup = &models.InlineKeyboardMarkup{
			InlineKeyboard: keyboard,
		}
	}

	err := retryRateLimit(ctx, func() error {
		_, err := runtime.messenger.SendMessage(ctx, &bot.SendMessageParams{
			ChatID:              chatID,
			Text:                screenText(message),
			ReplyMarkup:         markup,
			DisableNotification: group.NotificationMode == NotificationSilent,
		})
		return err
	})
	if err != nil {
		runtime.logger.Warn("telegram requested response failed", "group_id", group.GroupID)
	}
}

func (runtime *Runtime) mainMenu(ctx context.Context, group ChatGroup) (screen, error) {
	open, err := runtime.scheduling.GetOpenSession(ctx, group.GroupID)
	if err != nil {
		return screen{}, err
	}

	return renderMainMenu(group, open), nil
}

func (runtime *Runtime) sessionList(ctx context.Context, group ChatGroup, page int) (screen, error) {
	sessions, err := runtime.scheduling.GetGroupSessions(ctx, group.GroupID)
	if err != nil {
		return screen{}, err
	}

	return renderSessionList(group, sessions, page), nil
}

func (runtime *Runtime) sessionDetail(
	ctx context.Context,
	group ChatGroup,
	sessionID string,
	page int,
	detailPage int,
) (screen, error) {
	details, err := runtime.visibleSession(ctx, group, sessionID)
	if err != nil {
		return screen{}, err
	}

	return renderSessionDetail(group, details, page, detailPage), nil
}

func (runtime *Runtime) visibleSession(
	ctx context.Context,
	group ChatGroup,
	sessionID string,
) (scheduling.SessionDetailsDTO, error) {
	details, err := runtime.scheduling.GetSession(ctx, sessionID, group.GroupID)
	if err != nil {
		var classified *scheduling.Error
		if errors.As(err, &classified) &&
			(classified.Kind == scheduling.NotFound || classified.Kind == scheduling.Forbidden) {
			return scheduling.SessionDetailsDTO{}, errSessionNotAvailable
		}

		return scheduling.SessionDetailsDTO{}, err
	}

	return details, nil
}

func (runtime *Runtime) handlePrivateCommand(ctx context.Context, chatID int64) {
	if err := runtime.sendGuidance(ctx, chatID); err != nil {
		runtime.logger.Warn("telegram guidance delivery failed")
	}
}

func (runtime *Runtime) sendGuidance(ctx context.Context, chatID int64) error {
	err := retryRateLimit(ctx, func() error {
		_, err := runtime.messenger.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   message(LanguageEnglish, msgPrivateGuidance),
		})
		return err
	})
	if err != nil {
		return errors.New("telegram guidance delivery failed")
	}
	return nil
}

func (runtime *Runtime) answerCallback(ctx context.Context, callbackID, message string) error {
	err := retryRateLimit(ctx, func() error {
		_, err := runtime.messenger.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
			CallbackQueryID: callbackID,
			Text:            message,
		})
		return err
	})
	if err != nil {
		return errors.New("telegram callback acknowledgement failed")
	}

	return nil
}

func (runtime *Runtime) handleSettings(
	ctx context.Context,
	group ChatGroup,
	parts []string,
) (screen, bool, error) {
	setting := parts[1]
	if setting != "language" && setting != "notifications" {
		return screen{}, false, errInvalidCallback
	}

	if len(parts) == 2 {
		return renderSettings(group, setting), false, nil
	}

	switch setting {
	case "language":
		language := Language(parts[2])
		if !language.IsSupported() {
			return screen{}, false, errInvalidCallback
		}

		if err := runtime.chats.SetLanguage(ctx, group.GroupID, language); err != nil {
			return screen{}, false, err
		}

		group.Language = language
	case "notifications":
		mode := NotificationMode(parts[2])
		if mode != NotificationDefault && mode != NotificationSilent && mode != NotificationOff {
			return screen{}, false, errInvalidCallback
		}

		if err := runtime.chats.SetNotificationMode(ctx, group.GroupID, mode); err != nil {
			return screen{}, false, err
		}

		group.NotificationMode = mode
	}

	return renderSettings(group, setting), true, nil
}

func (runtime *Runtime) editScreen(ctx context.Context, group ChatGroup, messageID int, view screen) error {
	if !validKeyboard(view.keyboard) {
		return ErrInvalidInputState
	}

	keyboard := view.keyboard

	if keyboard == nil {
		keyboard = [][]models.InlineKeyboardButton{}
	}

	return retryRateLimit(ctx, func() error {
		_, err := runtime.messenger.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID:    group.CurrentChatID,
			MessageID: messageID,
			Text:      screenText(view.text),
			ReplyMarkup: &models.InlineKeyboardMarkup{
				InlineKeyboard: keyboard,
			},
		})

		return err
	})
}
