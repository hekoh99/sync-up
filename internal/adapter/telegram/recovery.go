package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot"
	"github.com/hekoh99/sync-up/internal/scheduling"
)

const recoveryRetryDelay = 5 * time.Second

type recoveryStatus uint8

const (
	recoveryUnknown recoveryStatus = iota
	recoveryReady
	recoveryWaiting
	recoveryBlocked
)

type groupRecovery struct {
	chats      ChatRepository
	authorizer *authorizer
	inputs     *InputStateManager
	scheduling *scheduling.Service
	logger     *slog.Logger
	notify     func(context.Context, ChatGroup)
	executor   *updateExecutor
	ctx        context.Context
	cancel     context.CancelFunc
	workers    sync.WaitGroup

	mutex   sync.Mutex
	states  map[string]recoveryStatus
	retries map[string]context.CancelFunc
}

func newGroupRecovery(runtime *Runtime, executor *updateExecutor, ctx context.Context) *groupRecovery {
	recoveryContext, cancel := context.WithCancel(ctx)
	return &groupRecovery{
		chats:      runtime.chats,
		authorizer: runtime.authorizer,
		inputs:     runtime.inputs,
		scheduling: runtime.scheduling,
		logger:     runtime.logger,
		notify:     runtime.notifyDeparture,
		executor:   executor,
		ctx:        recoveryContext,
		cancel:     cancel,
		states:     make(map[string]recoveryStatus),
		retries:    make(map[string]context.CancelFunc),
	}
}

func (recovery *groupRecovery) status(groupID string) recoveryStatus {
	recovery.mutex.Lock()
	defer recovery.mutex.Unlock()
	return recovery.states[groupID]
}

func (recovery *groupRecovery) setStatus(groupID string, status recoveryStatus) {
	recovery.mutex.Lock()
	defer recovery.mutex.Unlock()

	if cancel, exists := recovery.retries[groupID]; exists {
		cancel()
		delete(recovery.retries, groupID)
	}
	recovery.states[groupID] = status
}

// start discovers groups independently of polling. Limit startup work so a
// backlog of recoveries cannot consume the whole bounded executor.
func (recovery *groupRecovery) start() {
	if recovery.scheduling == nil {
		return
	}
	recovery.workers.Add(1)
	go func() {
		defer recovery.workers.Done()
		for {
			targets, err := recovery.scheduling.GetOpenSessionRecoveryTargets(recovery.ctx)
			if err == nil {
				permits := make(chan struct{}, 2)
				for _, target := range targets {
					select {
					case permits <- struct{}{}:
					case <-recovery.ctx.Done():
						return
					}
					groupID := target.GroupID
					err = recovery.executor.submitInternal(recovery.ctx, groupID, func(ctx context.Context) {
						defer func() { <-permits }()
						if recovery.ctx.Err() == nil && recovery.status(groupID) == recoveryUnknown {
							recovery.recover(ctx, groupID)
						}
					})
					if err != nil {
						return
					}
				}
				return
			}
			if recovery.ctx.Err() != nil {
				return
			}
			recovery.logger.Warn("telegram recovery target lookup failed; retrying", "error", err)
			if waitForRetry(recovery.ctx, recoveryRetryDelay) != nil {
				return
			}
		}
	}()
}

// schedule waits outside the group executor and cancels obsolete retries.
func (recovery *groupRecovery) schedule(groupID string) {
	recovery.mutex.Lock()
	if _, exists := recovery.retries[groupID]; exists || recovery.ctx.Err() != nil {
		recovery.mutex.Unlock()
		return
	}
	retryContext, cancel := context.WithCancel(recovery.ctx)
	recovery.retries[groupID] = cancel
	recovery.states[groupID] = recoveryWaiting
	recovery.workers.Add(1)
	recovery.mutex.Unlock()

	go func() {
		defer recovery.workers.Done()
		if waitForRetry(retryContext, recoveryRetryDelay) != nil {
			return
		}
		err := recovery.executor.submitInternal(retryContext, groupID, func(ctx context.Context) {
			if retryContext.Err() != nil {
				return
			}
			recovery.mutex.Lock()
			delete(recovery.retries, groupID)
			recovery.mutex.Unlock()
			cancel()
			recovery.recover(ctx, groupID)
		})
		if err != nil && retryContext.Err() == nil {
			recovery.logger.Error("telegram recovery admission failed", "group_id", groupID, "error", err)
		}
	}()
}

func (recovery *groupRecovery) recover(ctx context.Context, groupID string) {
	recovery.setStatus(groupID, recoveryUnknown)
	if err := recovery.reconcileGroup(ctx, groupID); err != nil {
		if errors.Is(err, ErrBotAdminRequired) || errors.Is(err, ErrChatNotFound) ||
			errors.Is(err, errInvalidRecoveryIdentity) {
			recovery.setStatus(groupID, recoveryBlocked)
			recovery.logger.Warn("telegram group recovery requires a state change", "group_id", groupID, "error", err)
			return
		}
		recovery.logger.Warn("telegram group recovery failed; retrying", "group_id", groupID, "error", err)
		recovery.schedule(groupID)
		return
	}
	recovery.setStatus(groupID, recoveryReady)
}

var errInvalidRecoveryIdentity = errors.New("invalid telegram submitter identity")

func (recovery *groupRecovery) reconcileGroup(ctx context.Context, groupID string) error {
	group, err := recovery.chats.FindByGroupID(ctx, groupID)
	if err != nil {
		return err
	}
	if group.CurrentChatID >= 0 {
		return ErrChatNotFound
	}

	botMember, err := recovery.authorizer.getMember(ctx, group.CurrentChatID, recovery.authorizer.botID)
	if err != nil {
		return err
	}
	if !isChatAdministrator(botMember) {
		return ErrBotAdminRequired
	}

	open, err := recovery.scheduling.GetOpenSession(ctx, groupID)
	if err != nil || open == nil {
		return err
	}

	for _, submission := range open.Submissions {
		userID, err := telegramUserID(submission.UserID)
		if err != nil {
			return err
		}

		member, err := recovery.authorizer.getMember(ctx, group.CurrentChatID, userID)
		if err != nil {
			return err
		}
		if isCurrentChatMember(member) {
			continue
		}
		recovery.inputs.ClearUser(InputKey{GroupID: groupID, UserID: submission.UserID})

		removed, err := recovery.scheduling.HandleMemberDepartureFromSession(
			ctx, open.SessionID, groupID, submission.UserID,
		)
		if err != nil {
			return err
		}
		if removed {
			recovery.notify(ctx, group)
		}
	}

	return nil
}

func telegramUserID(userID string) (int64, error) {
	value, found := strings.CutPrefix(userID, "telegram:")
	if !found {
		return 0, errInvalidRecoveryIdentity
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 {
		return 0, errInvalidRecoveryIdentity
	}
	return id, nil
}

func (runtime *Runtime) notifyDeparture(ctx context.Context, group ChatGroup) {
	if group.NotificationMode == NotificationOff {
		return
	}
	message := "A departing member's availability was removed."
	if group.Language == LanguageKorean {
		message = "그룹을 떠난 멤버의 가능 시간이 삭제되었습니다."
	}
	if err := runtime.sendGroupMessage(ctx, group.CurrentChatID, message, true); err != nil {
		runtime.logger.Warn("telegram departure notification failed", "group_id", group.GroupID)
	}
}

func (runtime *Runtime) sendWelcome(ctx context.Context, group ChatGroup) {
	message := "Thanks for adding SyncUp. Grant the bot administrator access to enable scheduling. " +
		"Scheduling features are under development."
	if group.Language == LanguageKorean {
		message = "SyncUp을 추가해 주셔서 감사합니다. 일정 관리를 위해 봇에 관리자 권한을 부여해 주세요. 일정 관리 기능은 개발 중입니다."
	}
	silent := group.NotificationMode == NotificationSilent
	if err := runtime.sendGroupMessage(ctx, group.CurrentChatID, message, silent); err != nil {
		runtime.logger.Warn("telegram welcome delivery failed", "group_id", group.GroupID)
	}
}

func (runtime *Runtime) sendGroupMessage(
	ctx context.Context,
	chatID int64,
	message string,
	silent bool,
) error {
	return retryRateLimit(ctx, func() error {
		_, err := runtime.messenger.SendMessage(ctx, &bot.SendMessageParams{
			ChatID:              chatID,
			Text:                message,
			DisableNotification: silent,
		})
		if err != nil {
			return fmt.Errorf("send telegram group message: %w", err)
		}
		return nil
	})
}
