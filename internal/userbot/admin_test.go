package userbot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdminUserAndLogOverviewsAreReadOnlyAndFilterable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "user-bot.sqlite3")
	store, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.UpsertUser(ctx, User{TelegramUserID: 12345678, ChatID: 12345678, Username: "market_user", FirstName: "کاربر بازار"}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMembership(ctx, 12345678, "@market_channel", "member", true, float64(time.Now().Add(time.Hour).Unix()), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, 12345678, Symbol{InsCode: "12345", Symbol: "فولاد", Name: "فولاد مبارکه", Flow: "بورس"}); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteStructuredLog(ctx, StructuredLog{
		Timestamp: time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC),
		Level:     "WARNING", Component: "tsetmc_collector", Event: "user-bot TSETMC symbol poll failed",
		Result: "warning", CorrelationID: "poll-1234", UserID: "12345678",
		Details: map[string]any{"symbol": "فولاد", "token": "never-display-this", "reason": "upstream timeout"},
	}); err != nil {
		t.Fatal(err)
	}

	users, err := store.GetAdminUserOverview(ctx, "فولاد")
	if err != nil {
		t.Fatal(err)
	}
	if !users.Available || users.TotalUsers != 1 || users.TotalSymbols != 1 || len(users.Users) != 1 {
		t.Fatalf("unexpected user overview: %#v", users)
	}
	user := users.Users[0]
	if user.TelegramUserID != 12345678 || !user.IsMember || user.MemberStatus != "member" ||
		user.SymbolCount != 1 || len(user.Symbols) != 1 || user.Symbols[0].Symbol != "فولاد" {
		t.Fatalf("unexpected admin user row: %#v", user)
	}
	filtered, err := store.GetAdminUserOverview(ctx, "not-found")
	if err != nil || len(filtered.Users) != 0 || filtered.TotalUsers != 1 {
		t.Fatalf("user filter = %#v, err=%v", filtered, err)
	}

	logs, err := store.GetAdminLogOverview(ctx, AdminLogFilter{Level: "warning", Component: "tsetmc", Query: "فولاد"})
	if err != nil {
		t.Fatal(err)
	}
	if !logs.Available || logs.TotalLogs != 1 || len(logs.Logs) != 1 {
		t.Fatalf("unexpected filtered log overview: %#v", logs)
	}
	if logs.Logs[0].UserRefMasked != "***5678" || !strings.Contains(logs.Logs[0].Details, "[REDACTED]") ||
		strings.Contains(logs.Logs[0].Details, "never-display-this") {
		t.Fatalf("log privacy policy not applied: %#v", logs.Logs[0])
	}
	if err := store.WriteStructuredLog(ctx, StructuredLog{Level: "TRACE"}); err == nil {
		t.Fatal("invalid log level was accepted")
	}

	reader, err := OpenReadOnlyStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := reader.db.ExecContext(ctx, "DELETE FROM user_bot_users"); err == nil {
		t.Fatal("read-only store accepted a write")
	}
}

func TestPersistentLogHandlerRedactsSensitiveAttributes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "user-bot.sqlite3")
	store, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var output bytes.Buffer
	logger := slog.New(newPersistentLogHandler(store, slog.NewTextHandler(&output, nil)))
	logger.Error("user-bot Telegram delivery failed",
		"user_id", int64(987654321),
		"token", "do-not-persist",
		"api_key", "do-not-persist-api-key",
		"private_key", "do-not-persist-private-key",
		"error", errors.New("do-not-persist-error"),
		"error_type", "telegram_api_error",
	)
	if strings.Contains(output.String(), "do-not-persist") {
		t.Fatalf("console logger leaked a sensitive attribute: %s", output.String())
	}
	overview, err := store.GetAdminLogOverview(ctx, AdminLogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(overview.Logs) != 1 {
		t.Fatalf("stored log count = %d, want 1", len(overview.Logs))
	}
	entry := overview.Logs[0]
	if entry.UserRefMasked != "***4321" || !strings.Contains(entry.Details, "[REDACTED]") ||
		strings.Contains(entry.Details, "do-not-persist") || !strings.Contains(entry.Details, "telegram_api_error") {
		t.Fatalf("persistent handler failed to protect log details: %#v", entry)
	}
	if entry.Component != "telegram_delivery" || entry.Result != "failed" {
		t.Fatalf("log classification = %#v", entry)
	}
}

func TestWriteStructuredLogPrunesOldestEntries(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO user_bot_logs(timestamp,level,component,event,result,correlation_id,user_ref_masked,details_json) VALUES(?,?,?,?,?,?,?,?)")
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	for i := 0; i < maxUserBotLogEntries; i++ {
		if _, err := stmt.ExecContext(ctx, "2026-12-26T10:00:00Z", "INFO", "retention_test",
			fmt.Sprintf("retention-%d", i), "ok", "", "", "{}"); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			t.Fatalf("seed log %d: %v", i, err)
		}
	}
	if err := stmt.Close(); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	if err := store.WriteStructuredLog(ctx, StructuredLog{
		Level: "INFO", Component: "retention_test", Event: "retention-newest", Result: "ok",
	}); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_bot_logs").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != maxUserBotLogEntries {
		t.Fatalf("retained log count = %d, want %d", count, maxUserBotLogEntries)
	}
	var oldest string
	if err := store.db.QueryRowContext(ctx, "SELECT event FROM user_bot_logs ORDER BY id ASC LIMIT 1").Scan(&oldest); err != nil {
		t.Fatal(err)
	}
	if oldest != "retention-1" {
		t.Fatalf("oldest retained event = %q, want retention-1", oldest)
	}
	var newest string
	if err := store.db.QueryRowContext(ctx, "SELECT event FROM user_bot_logs ORDER BY id DESC LIMIT 1").Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if newest != "retention-newest" {
		t.Fatalf("newest retained event = %q, want retention-newest", newest)
	}
}
