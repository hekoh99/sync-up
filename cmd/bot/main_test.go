package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfigFromFileAndEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	contents := "# Local development\nTELEGRAM_BOT_TOKEN='file-token'\nSYNCUP_DATABASE_PATH=./file.sqlite3\n"
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}

	for _, testCase := range []struct {
		name             string
		environment      map[string]string
		wantToken        string
		wantDatabasePath string
	}{
		{name: "file values", wantToken: "file-token", wantDatabasePath: "./file.sqlite3"},
		{
			name:             "environment takes precedence",
			environment:      map[string]string{"TELEGRAM_BOT_TOKEN": "environment-token", "SYNCUP_DATABASE_PATH": "./environment.sqlite3"},
			wantToken:        "environment-token",
			wantDatabasePath: "./environment.sqlite3",
		},
		{
			name:             "empty database environment uses default",
			environment:      map[string]string{"SYNCUP_DATABASE_PATH": ""},
			wantToken:        "file-token",
			wantDatabasePath: "sync-up.sqlite3",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			lookup := func(key string) (string, bool) {
				value, exists := testCase.environment[key]
				return value, exists
			}

			config, err := loadConfig(path, lookup)
			if err != nil {
				t.Fatal(err)
			}
			if config.token != testCase.wantToken || config.databasePath != testCase.wantDatabasePath {
				t.Fatal("configuration did not use the expected values")
			}
		})
	}
}

func TestLoadConfigMissingOrInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	lookup := func(key string) (string, bool) {
		if key == "TELEGRAM_BOT_TOKEN" {
			return "environment-token", true
		}
		return "", false
	}

	config, err := loadConfig(path, lookup)
	if err != nil || config.token != "environment-token" || config.databasePath != "sync-up.sqlite3" {
		t.Fatalf("missing optional .env: %v", err)
	}

	noEnvironment := func(string) (string, bool) { return "", false }
	if _, err := loadConfig(path, noEnvironment); err == nil || !strings.Contains(err.Error(), "TELEGRAM_BOT_TOKEN") {
		t.Fatalf("missing token error = %v", err)
	}

	if err := os.WriteFile(path, []byte("INVALID SECRET_FILE_TOKEN\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path, lookup); err == nil || strings.Contains(err.Error(), "SECRET_FILE_TOKEN") {
		t.Fatalf("invalid .env error exposed file contents or was missing: %v", err)
	}
}
