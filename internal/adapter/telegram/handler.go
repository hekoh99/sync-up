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
) (ChatGroup, authorizedMember, error) {
	group, err := runtime.chats.FindByGroupID(ctx, groupID)
	if err != nil {
		return group, authorizedMember{}, ErrAuthorizationUnavailable
	}

	member, err := runtime.authorizer.authorize(ctx, update, false)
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
		return label(language, "This group is not ready yet. Please try again later.", "그룹을 준비 중입니다. 잠시 후 다시 시도해 주세요.")
	case errors.Is(err, ErrBotAdminRequired):
		return label(language,
			"A group administrator must grant the bot administrator access.",
			"그룹 관리자가 봇에 관리자 권한을 부여해야 합니다.")
	case errors.Is(err, ErrIdentityUnavailable):
		return label(language, "Your Telegram user identity could not be verified.", "텔레그램 사용자 신원을 확인할 수 없습니다.")
	case errors.Is(err, ErrGroupMembershipRequired):
		return label(language, "You must be a current group member to use this action.", "현재 그룹 멤버만 사용할 수 있습니다.")
	case errors.Is(err, ErrGroupAdminRequired):
		return label(language, "Only group administrators can change this setting.", "그룹 관리자만 설정을 변경할 수 있습니다.")
	default:
		return label(language, "Unable to verify access. Please try again.", "접근 권한을 확인할 수 없습니다. 다시 시도해 주세요.")
	}
}

func (runtime *Runtime) handleCommand(ctx context.Context, groupID string, update *models.Update) {
	command := runtime.messageCommand(update.Message.Text)
	if command != "start" && command != "menu" && command != "cancel" {
		return
	}

	group, member, err := runtime.requestAccess(ctx, groupID, update)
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
		message := label(group.Language, "You have no active input.", "진행 중인 입력이 없습니다.")
		if err == nil && runtime.inputs.Remove(key, state.FlowID) == nil {
			message = label(group.Language, "Your input was cancelled.", "입력을 취소했습니다.")
		}
		runtime.sendRequested(ctx, group, member.ChatID, message, nil)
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
		view.text = label(group.Language, "Welcome to SyncUp!\n\n", "SyncUp에 오신 것을 환영합니다!\n\n") + view.text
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
		response = "This action is unavailable."
		return
	}

	group, _, err := runtime.requestAccess(ctx, groupID, update)
	if err != nil {
		response = requestError(group.Language, err)
		return
	}

	if len(callback.Data) == 0 || len(callback.Data) > 64 ||
		!utf8.ValidString(callback.Data) || callback.Message.Message == nil {
		response = label(group.Language, "This action is unavailable.", "이 동작을 사용할 수 없습니다.")
		return
	}

	parts := strings.Split(callback.Data, ":")

	var view screen
	switch {
	case callback.Data == "menu":
		view, err = runtime.mainMenu(ctx, group)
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
	default:
		err = errInvalidCallback
	}

	if err != nil {
		if errors.Is(err, errInvalidCallback) {
			response = label(group.Language, "This action is unavailable.", "이 동작을 사용할 수 없습니다.")
		} else if errors.Is(err, errSessionNotAvailable) {
			response = label(group.Language, "This session is unavailable.", "이 세션을 사용할 수 없습니다.")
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

	err = retryRateLimit(ctx, func() error {
		_, err := runtime.messenger.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID:    group.CurrentChatID,
			MessageID: callback.Message.Message.ID,
			Text:      screenText(view.text),
			ReplyMarkup: &models.InlineKeyboardMarkup{
				InlineKeyboard: view.keyboard,
			},
		})
		return err
	})
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "message is not modified") {
		runtime.logger.Warn("telegram screen update failed", "group_id", groupID)
		response = actionError(group.Language)
	}
}

var (
	errInvalidCallback     = errors.New("invalid callback")
	errSessionNotAvailable = errors.New("session unavailable")
)

func actionError(language Language) string {
	return label(language, "Unable to complete this action. Please try again.", "요청을 처리할 수 없습니다. 다시 시도해 주세요.")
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
	details, err := runtime.scheduling.GetSession(ctx, sessionID, group.GroupID)
	if err != nil {
		var classified *scheduling.Error
		if errors.As(err, &classified) &&
			(classified.Kind == scheduling.NotFound || classified.Kind == scheduling.Forbidden) {
			return screen{}, errSessionNotAvailable
		}

		return screen{}, err
	}

	return renderSessionDetail(group, details, page, detailPage), nil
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
			Text:   "Add SyncUp to a Telegram group and use /menu there to view sessions.",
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
