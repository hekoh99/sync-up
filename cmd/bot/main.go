package main

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hekoh99/sync-up/internal/adapter/telegram"
	"github.com/hekoh99/sync-up/internal/persistence/sqlite"
	"github.com/hekoh99/sync-up/internal/scheduling"
	"github.com/joho/godotenv"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("bot stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	config, err := loadConfig(".env", os.LookupEnv)
	if err != nil {
		return err
	}

	database, err := sqlite.Open(config.databasePath)
	if err != nil {
		return err
	}
	defer func() {
		if err := database.Close(); err != nil {
			logger.Error("failed to close SQLite database", "error", err)
		}
	}()

	sessions := sqlite.NewSessionRepository(database)
	chats := sqlite.NewChatRepository(database)
	service, err := scheduling.NewService(sessions, time.Now, rand.Text)
	if err != nil {
		return err
	}

	runtime, err := telegram.NewRuntime(config.token, chats, service, logger)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("telegram development bot starting")
	if err := runtime.Run(ctx); err != nil {
		return err
	}

	logger.Info("telegram development bot stopped")
	return nil
}

type botConfig struct {
	token        string
	databasePath string
}

// loadConfig reads an optional local file without modifying the process
// environment. Explicit environment variables take precedence over file values.
func loadConfig(path string, lookupEnvironment func(string) (string, bool)) (botConfig, error) {
	fileValues, err := godotenv.Read(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// Parse errors can contain file contents, including credentials.
		return botConfig{}, errors.New("cannot read .env file; check its permissions and syntax")
	}

	value := func(key string) string {
		if environmentValue, exists := lookupEnvironment(key); exists {
			return strings.TrimSpace(environmentValue)
		}
		return strings.TrimSpace(fileValues[key])
	}

	config := botConfig{
		token:        value("TELEGRAM_BOT_TOKEN"),
		databasePath: value("SYNCUP_DATABASE_PATH"),
	}
	if config.token == "" {
		return botConfig{}, errors.New("TELEGRAM_BOT_TOKEN is required")
	}
	if config.databasePath == "" {
		config.databasePath = "sync-up.sqlite3"
	}

	return config, nil
}
