package telegram

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

type chatMemberLookup interface {
	GetChatMember(context.Context, *bot.GetChatMemberParams) (*models.ChatMember, error)
}

// authorizedMember contains identities derived from the Telegram update and
// verified against current membership. Callers must not construct it from UI data.
type authorizedMember struct {
	GroupID string
	UserID  string
	ChatID  int64
}

type authorizer struct {
	chats   ChatRepository
	members chatMemberLookup
	botID   int64
}

const authorizationLookupBudget = 5 * time.Second

// authorize verifies actual sender identity, current group scope, the bot's
// administrator status, and the sender's membership on every request.
func (authorization *authorizer) authorize(
	ctx context.Context,
	update *models.Update,
	adminRequired bool,
) (authorizedMember, error) {
	chat, sender, err := requestIdentity(update)
	if err != nil {
		return authorizedMember{}, err
	}

	group, err := authorization.chats.FindByChatID(ctx, chat.ID)
	if err != nil {
		return authorizedMember{}, fmt.Errorf("%w: %w: %w", ErrAuthorizationUnavailable, errChatRepositoryFailure, err)
	}
	if group.GroupID == "" || group.CurrentChatID >= 0 || authorization.botID <= 0 {
		return authorizedMember{}, ErrAuthorizationUnavailable
	}

	lookupContext, cancel := context.WithTimeout(ctx, authorizationLookupBudget)
	defer cancel()

	botMember, err := authorization.getMember(lookupContext, group.CurrentChatID, authorization.botID)
	if err != nil {
		return authorizedMember{}, err
	}
	if !isChatAdministrator(botMember) {
		return authorizedMember{}, ErrBotAdminRequired
	}

	requester, err := authorization.getMember(lookupContext, group.CurrentChatID, sender.ID)
	if err != nil {
		return authorizedMember{}, err
	}
	if !isCurrentChatMember(requester) {
		return authorizedMember{}, ErrGroupMembershipRequired
	}
	if adminRequired && !isChatAdministrator(requester) {
		return authorizedMember{}, ErrGroupAdminRequired
	}

	return authorizedMember{
		GroupID: group.GroupID,
		UserID:  "telegram:" + strconv.FormatInt(sender.ID, 10),
		ChatID:  group.CurrentChatID,
	}, nil
}

func (authorization *authorizer) getMember(
	ctx context.Context,
	chatID, userID int64,
) (*models.ChatMember, error) {
	lookupContext, cancel := context.WithTimeout(ctx, authorizationLookupBudget)
	defer cancel()

	var member *models.ChatMember

	err := retryTelegramRead(lookupContext, func() error {
		var lookupError error
		member, lookupError = authorization.members.GetChatMember(lookupContext, &bot.GetChatMemberParams{
			ChatID: chatID,
			UserID: userID,
		})
		return lookupError
	})
	if err != nil {
		if userID == authorization.botID && telegramBotRemoved(err) {
			return nil, fmt.Errorf("%w: %w: %w", ErrBotAdminRequired, errBotRemoved, err)
		}

		return nil, fmt.Errorf("%w: %w", ErrAuthorizationUnavailable, err)
	}

	if !validChatMember(member) {
		return nil, ErrAuthorizationUnavailable
	}

	return member, nil
}

// The client wraps Telegram's description with ErrorForbidden. Match only
// known self-membership removal responses; other 403 errors remain unverified.
func telegramBotRemoved(err error) bool {
	if !errors.Is(err, bot.ErrorForbidden) {
		return false
	}

	for current := err; current != nil; current = errors.Unwrap(current) {
		switch current.Error() {
		case "forbidden, Forbidden: bot was kicked from the group chat",
			"forbidden, Forbidden: bot was kicked from the supergroup chat":
			return true
		}
	}

	return false
}

func validChatMember(member *models.ChatMember) bool {
	if member == nil {
		return false
	}

	switch member.Type {
	case models.ChatMemberTypeOwner:
		return member.Owner != nil
	case models.ChatMemberTypeAdministrator:
		return member.Administrator != nil
	case models.ChatMemberTypeMember:
		return member.Member != nil
	case models.ChatMemberTypeRestricted:
		return member.Restricted != nil
	case models.ChatMemberTypeLeft:
		return member.Left != nil
	case models.ChatMemberTypeBanned:
		return member.Banned != nil
	default:
		return false
	}
}

func requestIdentity(update *models.Update) (*models.Chat, *models.User, error) {
	if update == nil {
		return nil, nil, ErrIdentityUnavailable
	}

	var chat *models.Chat
	var sender *models.User

	if update.CallbackQuery != nil {
		message := update.CallbackQuery.Message
		if message.Message != nil {
			chat = &message.Message.Chat
		} else if message.InaccessibleMessage != nil {
			chat = &message.InaccessibleMessage.Chat
		}
		sender = &update.CallbackQuery.From
	} else if update.Message != nil && update.Message.SenderChat == nil {
		chat = &update.Message.Chat
		sender = update.Message.From
	}

	if chat == nil || (chat.Type != models.ChatTypeGroup && chat.Type != models.ChatTypeSupergroup) ||
		chat.ID >= 0 || sender == nil || sender.ID <= 0 || sender.IsBot {
		return nil, nil, ErrIdentityUnavailable
	}

	return chat, sender, nil
}

func isChatAdministrator(member *models.ChatMember) bool {
	if member == nil {
		return false
	}

	switch member.Type {
	case models.ChatMemberTypeOwner:
		return member.Owner != nil
	case models.ChatMemberTypeAdministrator:
		return member.Administrator != nil
	default:
		return false
	}
}

func isCurrentChatMember(member *models.ChatMember) bool {
	if isChatAdministrator(member) {
		return true
	}
	if member == nil {
		return false
	}

	switch member.Type {
	case models.ChatMemberTypeMember:
		return member.Member != nil
	case models.ChatMemberTypeRestricted:
		return member.Restricted != nil && member.Restricted.IsMember
	default:
		return false
	}
}
