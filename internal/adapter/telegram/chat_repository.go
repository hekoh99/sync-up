package telegram

import (
	"context"
	"errors"
)

type Language string

const (
	LanguageEnglish Language = "en"
	LanguageKorean  Language = "ko"
)

type NotificationMode string

const (
	NotificationDefault NotificationMode = "default"
	NotificationSilent  NotificationMode = "silent"
	NotificationOff     NotificationMode = "off"
)

var (
	ErrChatNotFound        = errors.New("telegram group not found")
	ErrChatMappingConflict = errors.New("telegram chat mapping conflict")
	ErrInvalidChatSettings = errors.New("invalid telegram chat identity or settings")
)

// ChatGroup contains the stable Scheduling GroupID and current Telegram settings.
type ChatGroup struct {
	GroupID          string
	CurrentChatID    int64
	Language         Language
	NotificationMode NotificationMode
}

// ChatRepository stores Telegram group identity and settings. Implementations
// resolve both the initial and current Chat IDs to the stable GroupID.
type ChatRepository interface {
	RegisterChat(ctx context.Context, chatID int64) (ChatGroup, error)
	FindByChatID(ctx context.Context, chatID int64) (ChatGroup, error)
	FindByGroupID(ctx context.Context, groupID string) (ChatGroup, error)
	MigrateChat(ctx context.Context, oldChatID, newChatID int64) (ChatGroup, error)
	SetLanguage(ctx context.Context, groupID string, language Language) error
	SetNotificationMode(ctx context.Context, groupID string, mode NotificationMode) error
}
