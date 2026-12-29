package telegram

import (
	"context"
	"errors"
	"strconv"

	"github.com/go-telegram/bot/models"
)

func (runtime *Runtime) uncertainMembershipEvent(updateID, previousID int64, date int) bool {
	return int64(date) <= runtime.startedAt.Unix() || updateID <= previousID
}

func (runtime *Runtime) handleBotMembership(
	ctx context.Context,
	groupID string,
	update *models.Update,
	previousID int64,
) {
	event := update.MyChatMember
	if !validChatMember(&event.OldChatMember) || !validChatMember(&event.NewChatMember) {
		runtime.recovery.setStatus(groupID, recoveryBlocked)
		runtime.recovery.schedule(groupID)
		return
	}

	wasMember := isCurrentChatMember(&event.OldChatMember)
	isMember := isCurrentChatMember(&event.NewChatMember)
	wasAdmin := isChatAdministrator(&event.OldChatMember)
	isAdmin := isChatAdministrator(&event.NewChatMember)
	possibleInterruption := !wasMember || !isMember || !wasAdmin || !isAdmin
	uncertain := runtime.uncertainMembershipEvent(update.ID, previousID, event.Date)
	if uncertain {
		group, err := runtime.chats.FindByGroupID(ctx, groupID)
		if err != nil {
			runtime.recovery.schedule(groupID)
			return
		}
		current, err := runtime.authorizer.getMember(ctx, group.CurrentChatID, runtime.authorizer.botID)
		if err != nil {
			if errors.Is(err, errBotRemoved) {
				runtime.recovery.setStatus(groupID, recoveryBlocked)
				return
			}

			runtime.recovery.schedule(groupID)
			return
		}
		isMember = isCurrentChatMember(current)
		isAdmin = isChatAdministrator(current)
		// A replayed addition is not evidence of a new addition.
		wasMember = isMember
		wasAdmin = isAdmin
	}

	if !isMember {
		runtime.recovery.setStatus(groupID, recoveryBlocked)
		runtime.inputs.ClearGroup(groupID)
		return
	}
	if !isAdmin {
		runtime.recovery.setStatus(groupID, recoveryBlocked)
		if !wasMember {
			group, err := runtime.chats.FindByGroupID(ctx, groupID)
			if err == nil {
				runtime.sendWelcome(ctx, group, false)
			}
		}
		return
	}
	if !wasAdmin || (uncertain && possibleInterruption) ||
		runtime.recovery.status(groupID) != recoveryReady {
		runtime.recovery.recover(ctx, groupID)
	}

	if !wasMember || !wasAdmin {
		group, err := runtime.chats.FindByGroupID(ctx, groupID)
		if err == nil {
			runtime.sendWelcome(ctx, group, true)
		}
	}
}

func (runtime *Runtime) handleMembership(
	ctx context.Context,
	groupID string,
	update *models.Update,
	previousID int64,
) {
	event := update.ChatMember
	if !validChatMember(&event.OldChatMember) || !validChatMember(&event.NewChatMember) {
		runtime.recovery.setStatus(groupID, recoveryBlocked)
		runtime.recovery.schedule(groupID)
		return
	}
	if !isCurrentChatMember(&event.OldChatMember) || isCurrentChatMember(&event.NewChatMember) {
		return
	}

	user := chatMemberUser(&event.NewChatMember)
	if user == nil || user.ID <= 0 {
		runtime.recovery.setStatus(groupID, recoveryBlocked)
		runtime.recovery.schedule(groupID)
		return
	}
	if user.IsBot {
		return
	}

	group, err := runtime.chats.FindByGroupID(ctx, groupID)
	if err != nil {
		runtime.recovery.setStatus(groupID, recoveryBlocked)
		runtime.recovery.schedule(groupID)
		return
	}

	if runtime.uncertainMembershipEvent(update.ID, previousID, event.Date) {
		member, err := runtime.authorizer.getMember(ctx, group.CurrentChatID, user.ID)
		if err != nil {
			runtime.recovery.setStatus(groupID, recoveryBlocked)
			runtime.recovery.schedule(groupID)
			return
		}
		if isCurrentChatMember(member) {
			return
		}
	}

	userID := "telegram:" + strconv.FormatInt(user.ID, 10)
	runtime.inputs.ClearUser(InputKey{GroupID: groupID, UserID: userID})
	removed, err := runtime.scheduling.HandleMemberDeparture(ctx, groupID, userID)
	if err != nil {
		runtime.recovery.setStatus(groupID, recoveryBlocked)
		runtime.recovery.schedule(groupID)
		logFailure(runtime.logger, "telegram departure handling failed", err, false, "group_id", groupID)
		return
	}
	if removed {
		runtime.notifyDeparture(ctx, group)
	}
}
