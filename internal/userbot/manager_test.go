package userbot

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

const managerUserBotToken = "654321:zyxwvutsrqponmlkjihgfedcba_987654"
const managerMainBotToken = "654322:zyxwvutsrqponmlkjihgfedcba_987654"

func TestManagerRejectsManagerTokenAndTestsChannelAdmin(t *testing.T) {
	panelDB, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "manager.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer panelDB.Close()
	if err := panelDB.SaveSettings(context.Background(), map[string]string{
		"telegram_token": managerMainBotToken,
	}); err != nil {
		t.Fatal(err)
	}

	configPath := filepath.Join(t.TempDir(), "user-bot.env")
	manager := NewManager(panelDB, configPath, filepath.Join(t.TempDir(), "users.sqlite3"), marketdata.NewTSETMCClient(nil, ""))
	if _, err := manager.SaveConfig(ConfigInput{
		Token: managerMainBotToken, RequiredChannel: "@market_channel", JoinURL: "https://t.me/market_channel",
	}); err == nil {
		t.Fatal("same token as manager bot was accepted")
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatalf("rejected token unexpectedly created config file: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"id":987,"is_bot":true,"username":"users_bot"}}`)
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"status":"administrator","can_post_messages":true}}`)
		default:
			t.Fatalf("unexpected API method %s", r.URL.Path)
		}
	}))
	defer server.Close()
	manager.SetTelegramAPIForTesting(server.Client(), server.URL)
	if _, err := manager.SaveConfig(ConfigInput{
		Token: managerUserBotToken, RequiredChannel: "@market_channel", JoinURL: "https://t.me/market_channel",
	}); err != nil {
		t.Fatal(err)
	}
	info, err := manager.Test(context.Background())
	if err != nil || info.Username != "users_bot" {
		t.Fatalf("manager test info=%#v err=%v", info, err)
	}
}

func TestManagerStartStopUsesIndependentDatabaseAndAutostartState(t *testing.T) {
	panelDB, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "manager.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer panelDB.Close()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "user-bot.env")
	userDBPath := filepath.Join(dir, "user-bot.sqlite3")
	manager := NewManager(panelDB, configPath, userDBPath, marketdata.NewTSETMCClient(nil, ""))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"id":987,"is_bot":true,"username":"users_bot"}}`)
		case strings.HasSuffix(r.URL.Path, "/setMyCommands"), strings.HasSuffix(r.URL.Path, "/setChatMenuButton"):
			_, _ = fmt.Fprint(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			select {
			case <-r.Context().Done():
			case <-time.After(250 * time.Millisecond):
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"result":[]}`)
		default:
			t.Fatalf("unexpected API method %s", r.URL.Path)
		}
	}))
	defer server.Close()
	manager.SetTelegramAPIForTesting(server.Client(), server.URL)
	if _, err := manager.SaveConfig(ConfigInput{
		Token: managerUserBotToken, RequiredChannel: "@market_channel", JoinURL: "https://t.me/market_channel",
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if err := manager.StartIfEnabled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !manager.Status(context.Background()).Active {
		t.Fatal("user bot did not start")
	}
	if !manager.Status(context.Background()).Expected {
		t.Fatal("running user bot was not marked as expected")
	}
	if _, err := os.Stat(userDBPath); err != nil {
		t.Fatalf("separate user database was not created: %v", err)
	}
	manager.Stop()
	if manager.Status(context.Background()).Active {
		t.Fatal("user bot remained active after Stop")
	}
	if manager.Status(context.Background()).Expected {
		t.Fatal("intentional Stop did not clear expected runtime state")
	}
	enabled, err := manager.Enabled(context.Background())
	if err != nil || !enabled {
		t.Fatalf("stopping the process changed systemd-equivalent enabled state: enabled=%v err=%v", enabled, err)
	}
	if err := manager.SetEnabled(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := manager.StartIfEnabled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if manager.Status(context.Background()).Active {
		t.Fatal("disabled user bot auto-started")
	}
	// The long-poll request must be cancelled promptly when stopping.
	manager.Stop()
	time.Sleep(10 * time.Millisecond)
}

func TestManagerRejectsHardLinkToManagerDatabaseBeforeOpeningUserStore(t *testing.T) {
	dir := t.TempDir()
	panelPath := filepath.Join(dir, "manager.sqlite3")
	panelDB, err := storage.Open(context.Background(), panelPath)
	if err != nil {
		t.Fatal(err)
	}
	defer panelDB.Close()

	userDBPath := filepath.Join(dir, "alias.sqlite3")
	if err := os.Link(panelPath, userDBPath); err != nil {
		t.Skipf("hard links are unavailable: %v", err)
	}
	manager := NewManager(panelDB, filepath.Join(dir, "user-bot.env"), userDBPath,
		marketdata.NewTSETMCClient(nil, ""))
	if _, err := manager.SaveConfig(ConfigInput{
		Token: managerUserBotToken, RequiredChannel: "@market_channel",
		JoinURL: "https://t.me/market_channel",
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "hard link") {
		t.Fatalf("manager database alias was not rejected: %v", err)
	}
	checkDB, err := sql.Open("sqlite", panelPath)
	if err != nil {
		t.Fatal(err)
	}
	defer checkDB.Close()
	var count int
	if err := checkDB.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='user_bot_users'",
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("opening user-bot store modified the manager database")
	}
}

func TestManagerAlertLogsAfterBaselinesAndReadsOnlyNewSanitizedLogs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "user-bot.sqlite3")
	store, err := OpenStore(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteStructuredLog(ctx, StructuredLog{
		Timestamp: time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC),
		Level:     "ERROR", Component: "collector", Event: "old failure", Result: "failed",
		Details: map[string]any{"reason": "old timeout"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteStructuredLog(ctx, StructuredLog{
		Timestamp: time.Date(2026, 12, 26, 10, 1, 0, 0, time.UTC),
		Level:     "INFO", Component: "bot", Event: "started", Result: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	manager := NewManager(nil, filepath.Join(dir, "missing-user-bot.env"), dbPath, nil)
	available, latestID, logs, err := manager.AlertLogsAfter(ctx, 0, 0)
	if err != nil || !available || latestID != 2 || len(logs) != 0 {
		t.Fatalf("initial log baseline available=%v latest=%d logs=%#v err=%v", available, latestID, logs, err)
	}

	store, err = OpenStore(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.WriteStructuredLog(ctx, StructuredLog{
		Timestamp: time.Date(2026, 12, 26, 10, 2, 0, 0, time.UTC),
		Level:     "CRITICAL", Component: "codal", Event: "poll failed", Result: "failed",
		Details: map[string]any{"reason": "timeout", "api_key": "must-not-leak"},
	}); err != nil {
		t.Fatal(err)
	}

	available, latestID, logs, err = manager.AlertLogsAfter(ctx, 2, 250)
	if err != nil || !available || latestID != 3 || len(logs) != 1 {
		t.Fatalf("incremental logs available=%v latest=%d logs=%#v err=%v", available, latestID, logs, err)
	}
	if logs[0].ID != 3 || logs[0].Level != "CRITICAL" || logs[0].Event != "poll failed" {
		t.Fatalf("unexpected incremental log: %#v", logs[0])
	}
	if strings.Contains(logs[0].Details, "must-not-leak") || !strings.Contains(logs[0].Details, "REDACTED") {
		t.Fatalf("alert log details were not sanitized: %s", logs[0].Details)
	}
}
