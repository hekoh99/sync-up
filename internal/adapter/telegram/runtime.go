package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/hekoh99/sync-up/internal/scheduling"
	"github.com/hekoh99/sync-up/internal/timezone"
)

const (
	defaultWorkers       = 4
	defaultQueueCapacity = 256
	defaultRecentUpdates = 1024
	shutdownGrace        = 30 * time.Second
	maxPollingFailures   = 5
	startupLookupBudget  = 5 * time.Second
)

type telegramMessenger interface {
	SendMessage(context.Context, *bot.SendMessageParams) (*models.Message, error)
	AnswerCallbackQuery(context.Context, *bot.AnswerCallbackQueryParams) (bool, error)
	EditMessageText(context.Context, *bot.EditMessageTextParams) (*models.Message, error)
}

type updateSource interface {
	getUpdates(context.Context, int64) ([]json.RawMessage, error)
}

// Runtime receives ordered updates and dispatches group work.
type Runtime struct {
	chats        ChatRepository
	authorizer   *authorizer
	inputs       *InputStateManager
	scheduling   *scheduling.Service
	messenger    telegramMessenger
	poller       updateSource
	logger       *slog.Logger
	recovery     *groupRecovery
	updateMutex  sync.Mutex
	lastUpdate   map[string]int64
	startedAt    time.Time
	getMe        func(context.Context) (*models.BotFullInfo, error)
	usernames    []string
	timeZones    *timezone.Searcher
	displayNames *displayNameCache
	httpClient   *http.Client
}

// NewRuntime prepares the bot. The database and its repositories
// remain owned by the composition root.
func NewRuntime(
	token string,
	chats ChatRepository,
	service *scheduling.Service,
	logger *slog.Logger,
) (*Runtime, error) {
	if strings.TrimSpace(token) == "" || chats == nil || service == nil || logger == nil {
		return nil, errors.New("telegram runtime requires token, repositories, scheduling service, and logger")
	}

	client := &http.Client{Timeout: 35 * time.Second}
	messenger, err := bot.New(token, bot.WithSkipGetMe(), bot.WithHTTPClient(30*time.Second, client))
	if err != nil {
		return nil, errors.New("initialize telegram client")
	}
	if messenger.ID() <= 0 {
		return nil, errors.New("telegram bot token has an invalid user ID")
	}

	timeZones, err := timezone.New()
	if err != nil {
		return nil, fmt.Errorf("initialize time zone search: %w", err)
	}

	return &Runtime{
		chats: chats,
		authorizer: &authorizer{
			chats:   chats,
			members: messenger,
			botID:   messenger.ID(),
		},
		inputs:       NewInputStateManager(),
		scheduling:   service,
		messenger:    messenger,
		getMe:        messenger.GetMe,
		timeZones:    timeZones,
		displayNames: newDisplayNameCache(messenger),
		httpClient:   client,
		poller:       &updatePoller{client: client, endpoint: "https://api.telegram.org/bot" + token + "/getUpdates"},
		logger:       logger,
	}, nil
}

// Run stops receiving on cancellation and allows accepted work to drain before
// returning. The caller must close the shared database after Run returns.
func (runtime *Runtime) Run(ctx context.Context) error {
	defer runtime.clearState()
	if runtime.httpClient != nil {
		defer runtime.httpClient.CloseIdleConnections()
	}

	var identity *models.BotFullInfo
	lookupContext, cancelLookup := context.WithTimeout(ctx, startupLookupBudget)
	err := retryTelegramRead(lookupContext, func() error {
		var identityError error
		identity, identityError = runtime.getMe(lookupContext)
		return identityError
	})
	cancelLookup()
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		return fmt.Errorf("unable to verify telegram bot identity: %s", failureClass(err))
	}

	if identity == nil || identity.Username == "" || identity.ID != runtime.authorizer.botID {
		return errors.New("unable to verify telegram bot identity")
	}

	runtime.usernames = append([]string{identity.Username}, identity.ActiveUsernames...)

	if runtime.displayNames != nil {
		cleanupContext, cancelCleanup := context.WithCancel(context.Background())
		cleanupDone := make(chan struct{})
		go func() {
			defer close(cleanupDone)
			runtime.displayNames.runCleanup(cleanupContext, displayNameCleanupInterval)
		}()

		defer func() {
			cancelCleanup()
			<-cleanupDone
		}()
	}

	executor := newUpdateExecutor(defaultWorkers, defaultQueueCapacity, defaultRecentUpdates, runtime.handleUpdate)
	runtime.startedAt = time.Now()
	runtime.lastUpdate = make(map[string]int64)
	runtime.recovery = newGroupRecovery(runtime, executor, ctx)
	runtime.recovery.start()

	err = runtime.receive(ctx, executor)
	runtime.recovery.cancel()

	shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()

	shutdownError := executor.shutdown(shutdownContext)
	runtime.recovery.workers.Wait()
	if shutdownError != nil {
		shutdownFailure := fmt.Errorf("telegram shutdown: %w", shutdownError)
		if err != nil && !errors.Is(err, context.Canceled) {
			return errors.Join(err, shutdownFailure)
		}

		return shutdownFailure
	}
	if errors.Is(err, context.Canceled) {
		return nil
	}

	return err
}

func (runtime *Runtime) clearState() {
	if runtime.inputs != nil {
		runtime.inputs.Clear()
	}

	if runtime.displayNames != nil {
		runtime.displayNames.clear()
	}

	runtime.updateMutex.Lock()
	runtime.lastUpdate = nil
	runtime.updateMutex.Unlock()
	runtime.recovery = nil
}

func (runtime *Runtime) receive(ctx context.Context, executor *updateExecutor) error {
	var offset int64
	failures := 0

	for {
		updates, err := runtime.poller.getUpdates(ctx, offset)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			failures++

			var apiError *pollingError
			if errors.As(err, &apiError) && apiError.status >= 400 && apiError.status < 500 && apiError.status != 429 {
				return apiError
			}
			if failures >= maxPollingFailures {
				return fmt.Errorf("telegram polling failed after %d attempts: %w", failures, err)
			}

			delay := time.Duration(failures) * time.Second
			if apiError != nil && apiError.retryAfter > delay {
				delay = apiError.retryAfter
			}

			logFailure(runtime.logger, "telegram polling failed; retrying", err, true, "attempt", failures)
			if err := waitForRetry(ctx, delay); err != nil {
				return err
			}
			continue
		}
		failures = 0

		decoded := make([]models.Update, 0, len(updates))
		for _, raw := range updates {
			var update models.Update

			if err := json.Unmarshal(raw, &update); err != nil || update.ID <= 0 || update.ID == math.MaxInt64 {
				return errors.New("invalid telegram update received")
			}
			decoded = append(decoded, update)
		}

		sort.SliceStable(decoded, func(left, right int) bool {
			return decoded[left].ID < decoded[right].ID
		})

		for index := range decoded {
			update := &decoded[index]
			if update.ID < offset {
				continue
			}

			if err := runtime.admit(ctx, executor, update); err != nil {
				return fmt.Errorf("admit telegram update: %w", err)
			}
			offset = update.ID + 1
		}
	}
}

func (runtime *Runtime) admit(ctx context.Context, executor *updateExecutor, update *models.Update) error {
	chat := updateChat(update)
	if chat == nil {
		if update.CallbackQuery != nil {
			return executor.submit(ctx, "callback:"+update.CallbackQuery.ID, update)
		}
		return nil
	}

	if update.Message != nil {
		fields := strings.Fields(update.Message.Text)
		if len(fields) > 0 && strings.HasPrefix(fields[0], "/") &&
			strings.Contains(fields[0], "@") && runtime.messageCommand(update.Message.Text) == "" {
			return nil
		}
	}

	if chat.Type == models.ChatTypePrivate {
		command := ""
		if update.Message != nil {
			command = runtime.messageCommand(update.Message.Text)
		}
		if update.CallbackQuery != nil || supportedCommand(command) {
			return executor.submit(ctx, "private:"+strconv.FormatInt(chat.ID, 10), update)
		}
		return nil
	}

	if chat.Type != models.ChatTypeGroup && chat.Type != models.ChatTypeSupergroup {
		if update.CallbackQuery != nil {
			return executor.submit(ctx, "callback:"+update.CallbackQuery.ID, update)
		}
		return nil
	}

	if update.Message != nil {
		if update.Message.MigrateToChatID != 0 || update.Message.MigrateFromChatID != 0 {
			return runtime.admitMigration(ctx, executor, update)
		}
	}

	group, err := runtime.resolveChat(ctx, chat.ID)
	if err != nil {
		return err
	}
	if update.Message != nil {
		if command := runtime.messageCommand(update.Message.Text); !supportedCommand(command) && update.Message.ReplyToMessage == nil {
			return nil
		}
	}

	return executor.submit(ctx, group.GroupID, update)
}

func supportedCommand(command string) bool {
	switch command {
	case "start", "menu", "cancel", "language", "notifications", "resume", "back":
		return true
	default:
		return false
	}
}

func (runtime *Runtime) admitMigration(
	ctx context.Context,
	executor *updateExecutor,
	update *models.Update,
) error {
	message := update.Message
	oldChatID := message.MigrateFromChatID
	newChatID := message.Chat.ID
	if message.MigrateToChatID != 0 {
		oldChatID = message.Chat.ID
		newChatID = message.MigrateToChatID
	}

	group, err := runtime.chats.MigrateChat(ctx, oldChatID, newChatID)
	if errors.Is(err, ErrChatMappingConflict) {
		group, err = runtime.migrateEmptyDuplicate(ctx, executor, oldChatID, newChatID)
	}

	if err != nil {
		logFailure(runtime.logger, "telegram migration mapping failed", err, false,
			"old_chat_id", oldChatID,
			"new_chat_id", newChatID)
		return err
	}

	return executor.submit(ctx, group.GroupID, update)
}

func (runtime *Runtime) migrateEmptyDuplicate(
	ctx context.Context,
	executor *updateExecutor,
	oldChatID, newChatID int64,
) (ChatGroup, error) {
	if runtime.inputs == nil {
		return ChatGroup{}, ErrChatMappingConflict
	}

	duplicate, err := runtime.chats.FindByChatID(ctx, newChatID)
	if err != nil {
		return ChatGroup{}, err
	}

	if duplicate.GroupID != "telegram:"+strconv.FormatInt(newChatID, 10) ||
		duplicate.CurrentChatID != newChatID {
		return ChatGroup{}, ErrChatMappingConflict
	}

	original, err := runtime.chats.FindByChatID(ctx, oldChatID)
	if err != nil {
		return ChatGroup{}, err
	}

	if original.GroupID == duplicate.GroupID || original.CurrentChatID != oldChatID {
		return ChatGroup{}, ErrChatMappingConflict
	}

	if err := executor.reserveIdleGroup(ctx, duplicate.GroupID); err != nil {
		return ChatGroup{}, err
	}

	retired := false
	defer func() {
		executor.releaseGroup(duplicate.GroupID, retired)
	}()

	if !runtime.inputs.reserveEmptyGroup(duplicate.GroupID) {
		return ChatGroup{}, ErrChatMappingConflict
	}

	defer func() {
		runtime.inputs.releaseGroup(duplicate.GroupID, retired)
	}()

	group, err := runtime.chats.MigrateChatDiscardingEmptyDuplicate(ctx, oldChatID, newChatID)
	if err != nil {
		return ChatGroup{}, err
	}

	retired = true
	if runtime.recovery != nil {
		runtime.recovery.setStatus(duplicate.GroupID, recoveryBlocked)
	}

	return group, nil
}

func (runtime *Runtime) resolveChat(ctx context.Context, chatID int64) (ChatGroup, error) {
	group, err := runtime.chats.FindByChatID(ctx, chatID)
	if errors.Is(err, ErrChatNotFound) {
		return runtime.chats.RegisterChat(ctx, chatID)
	}
	return group, err
}

func updateChat(update *models.Update) *models.Chat {
	if update.Message != nil {
		return &update.Message.Chat
	}

	if update.MyChatMember != nil {
		return &update.MyChatMember.Chat
	}

	if update.ChatMember != nil {
		return &update.ChatMember.Chat
	}

	if update.CallbackQuery != nil {
		message := update.CallbackQuery.Message
		if message.Message != nil {
			return &message.Message.Chat
		}
		if message.InaccessibleMessage != nil {
			return &message.InaccessibleMessage.Chat
		}
	}

	return nil
}

func (runtime *Runtime) messageCommand(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}

	parts := strings.Split(fields[0], "@")
	if len(parts) > 2 {
		return ""
	}

	if len(parts) == 2 {
		matched := false
		for _, username := range runtime.usernames {
			if username != "" && strings.EqualFold(parts[1], username) {
				matched = true
				break
			}
		}
		if !matched {
			return ""
		}
	}

	command := parts[0]
	if !strings.HasPrefix(command, "/") {
		return ""
	}
	return strings.TrimPrefix(command, "/")
}

func (runtime *Runtime) recordGroupUpdate(groupID string, updateID int64) int64 {
	runtime.updateMutex.Lock()
	defer runtime.updateMutex.Unlock()

	if runtime.lastUpdate == nil {
		runtime.lastUpdate = make(map[string]int64)
	}
	previousID := runtime.lastUpdate[groupID]
	if updateID > previousID {
		runtime.lastUpdate[groupID] = updateID
	}
	return previousID
}

func (runtime *Runtime) handleUpdate(ctx context.Context, groupID string, update *models.Update) {
	previousID := runtime.recordGroupUpdate(groupID, update.ID)

	if update.MyChatMember != nil {
		runtime.handleBotMembership(ctx, groupID, update, previousID)
		return
	}
	if update.ChatMember != nil {
		runtime.handleMembership(ctx, groupID, update, previousID)
		return
	}

	if update.CallbackQuery != nil {
		runtime.handleCallback(ctx, groupID, update)
		return
	}

	if update.Message != nil && update.Message.Chat.Type == models.ChatTypePrivate {
		runtime.handlePrivateCommand(ctx, update.Message.Chat.ID)
		return
	}
	if update.Message != nil {
		if update.Message.ReplyToMessage != nil && !supportedCommand(runtime.messageCommand(update.Message.Text)) {
			runtime.handleInputReply(ctx, groupID, update)
			return
		}

		runtime.handleCommand(ctx, groupID, update)
	}
}

// A rate limit is an explicit rejection; other send failures may have an
// uncertain delivery outcome and are not retried.
func retryRateLimit(ctx context.Context, action func() error) error {
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		err := action()
		if err == nil {
			return nil
		}

		var rateLimit *bot.TooManyRequestsError
		if !errors.As(err, &rateLimit) || rateLimit.RetryAfter <= 0 || attempt == 2 {
			return err
		}
		if err := waitForRetry(ctx, time.Duration(rateLimit.RetryAfter)*time.Second); err != nil {
			return err
		}
	}
	return nil
}

// Read-only Telegram calls can retry transient transport failures safely.
func retryTelegramRead(ctx context.Context, action func() error) error {
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		err := action()
		if err == nil {
			return nil
		}

		var rateLimit *bot.TooManyRequestsError
		var networkError net.Error
		var delay time.Duration
		switch {
		case errors.As(err, &rateLimit) && rateLimit.RetryAfter > 0:
			delay = time.Duration(rateLimit.RetryAfter) * time.Second
		case errors.Is(err, context.DeadlineExceeded) ||
			(errors.As(err, &networkError) && (networkError.Timeout() || networkError.Temporary())):
			delay = time.Duration(attempt+1) * 100 * time.Millisecond
		case telegramServerFailure(err):
			delay = time.Duration(attempt+1) * 100 * time.Millisecond
		default:
			return err
		}

		if attempt == 2 {
			return err
		}

		if err := waitForRetry(ctx, delay); err != nil {
			return err
		}
	}

	return nil
}

func waitForRetry(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
