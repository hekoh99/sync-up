package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/hekoh99/sync-up/internal/adapter/telegram"
)

// ChatRepository persists Telegram identity and settings in SQLite.
// The database owner controls the lifetime of its borrowed connections.
type ChatRepository struct {
	writer *sql.DB
	reader *sql.DB
}

var _ telegram.ChatRepository = (*ChatRepository)(nil)

func NewChatRepository(database *Database) *ChatRepository {
	return &ChatRepository{writer: database.writeDB, reader: database.readDB}
}

func (repository *ChatRepository) RegisterChat(ctx context.Context, chatID int64) (telegram.ChatGroup, error) {
	if chatID >= 0 {
		return telegram.ChatGroup{}, telegram.ErrInvalidChatSettings
	}

	var group telegram.ChatGroup
	err := repository.writeChat(ctx, func(transaction *sql.Tx) error {
		var err error
		group, err = chatByID(ctx, transaction, chatID)
		if err == nil {
			return nil
		}
		if !errors.Is(err, telegram.ErrChatNotFound) {
			return err
		}

		group = telegram.ChatGroup{
			GroupID:          "telegram:" + strconv.FormatInt(chatID, 10),
			CurrentChatID:    chatID,
			Language:         telegram.LanguageEnglish,
			NotificationMode: telegram.NotificationDefault,
		}

		_, err = transaction.ExecContext(ctx, `
			INSERT INTO telegram_groups (group_id, initial_chat_id, current_chat_id, language, notification_mode)
			VALUES (?, ?, ?, ?, ?)`, group.GroupID, chatID, chatID, group.Language, group.NotificationMode)
		if err != nil {
			return fmt.Errorf("register telegram group: %w", err)
		}

		return nil
	})
	if err != nil {
		return telegram.ChatGroup{}, err
	}

	return group, nil
}

func (repository *ChatRepository) FindByChatID(ctx context.Context, chatID int64) (telegram.ChatGroup, error) {
	if chatID >= 0 {
		return telegram.ChatGroup{}, telegram.ErrInvalidChatSettings
	}

	return chatByID(ctx, repository.reader, chatID)
}

func (repository *ChatRepository) FindByGroupID(ctx context.Context, groupID string) (telegram.ChatGroup, error) {
	if groupID == "" {
		return telegram.ChatGroup{}, telegram.ErrInvalidChatSettings
	}

	row := repository.reader.QueryRowContext(ctx, `
		SELECT group_id, current_chat_id, language, notification_mode
		FROM telegram_groups WHERE group_id = ?`, groupID)

	return scanChatGroup(row)
}

// MigrateChat updates the current Chat ID while keeping the initial ID stable.
// A repeated migration to the current ID is a no-op; stale and conflicting
// transitions cannot overwrite the current mapping.
func (repository *ChatRepository) MigrateChat(
	ctx context.Context,
	oldChatID, newChatID int64,
) (telegram.ChatGroup, error) {
	return repository.migrateChat(ctx, oldChatID, newChatID, false)
}

// MigrateChatDiscardingEmptyDuplicate removes only an untouched duplicate
// before updating the original group in the same transaction.
func (repository *ChatRepository) MigrateChatDiscardingEmptyDuplicate(
	ctx context.Context,
	oldChatID, newChatID int64,
) (telegram.ChatGroup, error) {
	return repository.migrateChat(ctx, oldChatID, newChatID, true)
}

func (repository *ChatRepository) migrateChat(
	ctx context.Context,
	oldChatID, newChatID int64,
	discardEmptyDuplicate bool,
) (telegram.ChatGroup, error) {
	if oldChatID >= 0 || newChatID >= 0 || oldChatID == newChatID {
		return telegram.ChatGroup{}, telegram.ErrInvalidChatSettings
	}

	var group telegram.ChatGroup
	err := repository.writeChat(ctx, func(transaction *sql.Tx) error {
		var err error
		group, err = chatByID(ctx, transaction, oldChatID)
		if err != nil {
			return err
		}

		target, targetError := chatByID(ctx, transaction, newChatID)
		if targetError != nil && !errors.Is(targetError, telegram.ErrChatNotFound) {
			return targetError
		}
		if targetError == nil {
			if target.GroupID == group.GroupID && group.CurrentChatID == newChatID {
				return nil
			}

			if !discardEmptyDuplicate || group.CurrentChatID != oldChatID ||
				target.GroupID != "telegram:"+strconv.FormatInt(newChatID, 10) {
				return telegram.ErrChatMappingConflict
			}

			result, err := transaction.ExecContext(ctx, `
				DELETE FROM telegram_groups
				WHERE group_id = ? AND initial_chat_id = ? AND current_chat_id = ?
				  AND language = ? AND notification_mode = ?
				  AND NOT EXISTS (SELECT 1 FROM sessions WHERE group_id = ?)`,
				target.GroupID, newChatID, newChatID,
				telegram.LanguageEnglish, telegram.NotificationDefault, target.GroupID)
			if err != nil {
				return fmt.Errorf("remove empty duplicate telegram group: %w", err)
			}

			count, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("read duplicate telegram group removal result: %w", err)
			}

			if count != 1 {
				return telegram.ErrChatMappingConflict
			}
		}
		if group.CurrentChatID != oldChatID {
			return telegram.ErrChatMappingConflict
		}

		_, err = transaction.ExecContext(ctx, `
			UPDATE telegram_groups SET current_chat_id = ? WHERE group_id = ?`, newChatID, group.GroupID)
		if err != nil {
			return fmt.Errorf("update current telegram chat ID: %w", err)
		}

		group.CurrentChatID = newChatID
		return nil
	})
	if err != nil {
		return telegram.ChatGroup{}, err
	}

	return group, nil
}

func (repository *ChatRepository) SetLanguage(ctx context.Context, groupID string, language telegram.Language) error {
	if groupID == "" || !language.IsSupported() {
		return telegram.ErrInvalidChatSettings
	}

	query := `UPDATE telegram_groups SET language = ? WHERE group_id = ?`
	return repository.updateChatSetting(ctx, query, language, groupID)
}

func (repository *ChatRepository) SetNotificationMode(
	ctx context.Context,
	groupID string,
	mode telegram.NotificationMode,
) error {
	if groupID == "" || (mode != telegram.NotificationDefault &&
		mode != telegram.NotificationSilent && mode != telegram.NotificationOff) {
		return telegram.ErrInvalidChatSettings
	}

	query := `UPDATE telegram_groups SET notification_mode = ? WHERE group_id = ?`
	return repository.updateChatSetting(ctx, query, mode, groupID)
}

func (repository *ChatRepository) updateChatSetting(
	ctx context.Context,
	query string,
	value any,
	groupID string,
) error {
	return repository.writeChat(ctx, func(transaction *sql.Tx) error {
		result, err := transaction.ExecContext(ctx, query, value, groupID)
		if err != nil {
			return fmt.Errorf("update telegram group settings: %w", err)
		}

		count, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("read telegram settings update result: %w", err)
		}
		if count == 0 {
			return telegram.ErrChatNotFound
		}

		return nil
	})
}

type chatQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func chatByID(ctx context.Context, queryer chatQueryer, chatID int64) (telegram.ChatGroup, error) {
	row := queryer.QueryRowContext(ctx, `
		SELECT group_id, current_chat_id, language, notification_mode
		FROM telegram_groups WHERE initial_chat_id = ? OR current_chat_id = ?`, chatID, chatID)

	return scanChatGroup(row)
}

func scanChatGroup(row *sql.Row) (telegram.ChatGroup, error) {
	var group telegram.ChatGroup
	err := row.Scan(&group.GroupID, &group.CurrentChatID, &group.Language, &group.NotificationMode)
	if errors.Is(err, sql.ErrNoRows) {
		return telegram.ChatGroup{}, telegram.ErrChatNotFound
	}
	if err != nil {
		return telegram.ChatGroup{}, fmt.Errorf("read telegram group: %w", err)
	}

	return group, nil
}

func (repository *ChatRepository) writeChat(ctx context.Context, action func(*sql.Tx) error) error {
	transaction, err := repository.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin telegram transaction: %w", err)
	}
	defer transaction.Rollback()

	if err := action(transaction); err != nil {
		return err
	}

	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit telegram transaction: %w", err)
	}

	return nil
}
