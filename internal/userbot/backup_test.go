package userbot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

const pythonMembersBackup = "{\"created_at\":\"2026-12-26T12:00:00+00:00\",\"format\":\"iranstock-user-bot-members\",\"users\":[{\"chat_id\":10101,\"created_at\":\"2026-12-26T10:00:00+00:00\",\"first_name\":\"Member\",\"symbols\":[{\"flow\":\"بورس\",\"ins_code\":\"ins-a\",\"name\":\"فولاد مبارکه\",\"symbol\":\"فولاد\"}],\"telegram_user_id\":10101,\"username\":\"member\"}],\"users_sha256\":\"e187e84a7b1ec652ac5c673ba9c6a4cd5e11c57b6cc9a6708958f4a852266ed9\",\"version\":1}"

func TestExportMembersBackupMatchesPythonVersionOneContract(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "user-bot.sqlite3")
	store, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.UpsertUser(ctx, User{
		TelegramUserID: 10101, ChatID: 10101, Username: "member", FirstName: "Member",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		"UPDATE user_bot_users SET created_at=? WHERE telegram_user_id=10101",
		"2026-12-26T10:00:00+00:00",
	); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMembership(ctx, 10101, "@required", "member", true, float64(time.Now().Add(time.Hour).Unix()), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, 10101, Symbol{
		InsCode: "ins-a", Symbol: "فولاد", Name: "فولاد مبارکه", Flow: "بورس",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetUserState(ctx, 10101, "pending_action", "search_symbol"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		"INSERT INTO user_bot_state(key,value) VALUES('telegram_proxy','socks5://backup-secret')",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		"INSERT INTO user_bot_messages(source,external_id,ins_code,symbol,title,body,published_at,url,published_epoch,created_at) "+
			"VALUES('tsetmc','history-1','ins-a','فولاد','گزارش','','','',?,?)",
		time.Now().Unix(), "2026-12-26T10:00:00+00:00",
	); err != nil {
		t.Fatal(err)
	}

	payload, err := store.ExportMembersBackup(ctx, time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["format"] != UserBotBackupFormat || decoded["version"] != float64(1) {
		t.Fatalf("backup header = %#v", decoded)
	}
	if decoded["users_sha256"] != "e187e84a7b1ec652ac5c673ba9c6a4cd5e11c57b6cc9a6708958f4a852266ed9" {
		t.Fatalf("Python-compatible users hash = %v", decoded["users_sha256"])
	}
	if !bytes.Contains(payload, []byte("\"symbol\": \"فولاد\"")) {
		t.Fatalf("Persian text was not exported as UTF-8: %s", payload)
	}
	for _, secret := range []string{"backup-secret", "pending_action", "history-1", "telegram_proxy", "membership"} {
		if bytes.Contains(bytes.ToLower(payload), []byte(strings.ToLower(secret))) {
			t.Fatalf("backup leaked excluded runtime data %q: %s", secret, payload)
		}
	}
}

func TestRestoreMembersBackupMergesAndResetsOnlyImportedUsers(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "user-bot.sqlite3")
	store, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.UpsertUser(ctx, User{TelegramUserID: 30303, ChatID: 30303, Username: "keep-me", FirstName: "Existing"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, 30303, Symbol{InsCode: "keep", Symbol: "شستا", Name: "شستا"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertUser(ctx, User{TelegramUserID: 10101, ChatID: 10101, Username: "old-target", FirstName: "Old Target"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		"UPDATE user_bot_users SET created_at=?,access_state='active' WHERE telegram_user_id=10101",
		"2025-01-02T03:04:05+00:00",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, 10101, Symbol{InsCode: "old-extra", Symbol: "نماد اضافی", Name: "قدیمی"}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMembership(ctx, 10101, "@old_channel", "member", true, float64(time.Now().Add(time.Hour).Unix()), 0); err != nil {
		t.Fatal(err)
	}
	if err := store.SetUserState(ctx, 10101, "pending_action", "search_symbol"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		"INSERT INTO user_bot_symbol_candidates(telegram_user_id,ins_code,symbol,name,flow,expires_at) "+
			"VALUES(10101,'candidate','نماد','شرکت','بورس',?)",
		time.Now().Add(time.Hour).Unix(),
	); err != nil {
		t.Fatal(err)
	}
	messageResult, err := store.db.ExecContext(ctx,
		"INSERT INTO user_bot_messages(source,external_id,ins_code,symbol,title,body,published_at,url,published_epoch,created_at) "+
			"VALUES('tsetmc','queued-before-restore','old-extra','نماد اضافی','قدیمی','','','',?,?)",
		time.Now().Unix(), "2026-12-26T10:00:00+00:00",
	)
	if err != nil {
		t.Fatal(err)
	}
	messageID, err := messageResult.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		"INSERT INTO user_bot_deliveries(message_id,telegram_user_id,status) VALUES(10101,10101,'pending')",
	); err == nil {
		t.Fatal("delivery should not accept a missing message ID foreign key")
	}
	if _, err := store.db.ExecContext(ctx,
		"INSERT INTO user_bot_deliveries(message_id,telegram_user_id,status) VALUES(?,10101,'pending')",
		messageID,
	); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 26, 13, 30, 0, 0, time.UTC)
	result, err := store.RestoreMembersBackup(ctx, []byte(pythonMembersBackup), now)
	if err != nil {
		t.Fatal(err)
	}
	if result != (UserBotBackupResult{Users: 1, Symbols: 1}) {
		t.Fatalf("restore result = %#v", result)
	}

	symbols, err := store.UserSymbols(ctx, 10101)
	if err != nil {
		t.Fatal(err)
	}
	if len(symbols) != 1 || symbols[0].Symbol != "فولاد" || symbols[0].InsCode != "ins-a" ||
		symbols[0].AddedAt != now.Format("2006-01-02T15:04:05+00:00") {
		t.Fatalf("restored watchlist = %#v", symbols)
	}
	otherSymbols, err := store.UserSymbols(ctx, 30303)
	if err != nil || len(otherSymbols) != 1 || otherSymbols[0].Symbol != "شستا" {
		t.Fatalf("unlisted target user changed: symbols=%#v err=%v", otherSymbols, err)
	}

	var accessState, createdAt string
	if err := store.db.QueryRowContext(ctx,
		"SELECT access_state,created_at FROM user_bot_users WHERE telegram_user_id=10101",
	).Scan(&accessState, &createdAt); err != nil {
		t.Fatal(err)
	}
	if accessState != "pending" || createdAt != "2025-01-02T03:04:05+00:00" {
		t.Fatalf("restored existing user = access %q created %q", accessState, createdAt)
	}
	for _, table := range []string{"user_bot_memberships", "user_bot_user_state", "user_bot_symbol_candidates"} {
		var count int
		if err := store.db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM "+table+" WHERE telegram_user_id=10101",
		).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s still has %d rows for restored user", table, count)
		}
	}
	var deliveryStatus, lastError string
	var attempts int
	if err := store.db.QueryRowContext(ctx,
		"SELECT status,attempts,last_error FROM user_bot_deliveries WHERE telegram_user_id=10101",
	).Scan(&deliveryStatus, &attempts, &lastError); err != nil {
		t.Fatal(err)
	}
	if deliveryStatus != "skipped" || attempts != 1 || !strings.Contains(lastError, "suppressed") {
		t.Fatalf("pending delivery was not suppressed: %q %d %q", deliveryStatus, attempts, lastError)
	}
	var messageCount int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_bot_messages").Scan(&messageCount); err != nil {
		t.Fatal(err)
	}
	if messageCount != 1 {
		t.Fatalf("restore should not import or delete message history; count=%d", messageCount)
	}
}

func TestRestoreMembersBackupRejectsCorruptionWithoutPartialChanges(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	tampered := bytes.Replace([]byte(pythonMembersBackup), []byte("فولاد مبارکه"), []byte("دستکاری"), 1)
	if _, err := store.RestoreMembersBackup(ctx, tampered, time.Now()); err == nil {
		t.Fatal("tampered backup was accepted")
	}
	var count int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_bot_users").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("invalid backup partially inserted %d users", count)
	}
	if _, err := store.RestoreMembersBackup(ctx, bytes.Repeat([]byte("x"), MaxUserBotBackupBytes+1), time.Now()); err == nil {
		t.Fatal("oversized backup was accepted")
	}
}

func TestRestoreMembersBackupRejectsDuplicateUserIDsAndChatMismatch(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	user := map[string]any{
		"telegram_user_id": int64(90001),
		"chat_id":          int64(90001),
		"username":         "",
		"first_name":       "",
		"created_at":       "2026-12-26T10:00:00+00:00",
		"symbols":          []any{},
	}
	duplicate := validTestBackup(t, []any{user, user})
	if _, err := store.RestoreMembersBackup(ctx, duplicate, time.Now()); err == nil {
		t.Fatal("duplicate user IDs were accepted")
	}
	mismatch := map[string]any{
		"telegram_user_id": int64(90002),
		"chat_id":          int64(90003),
		"created_at":       "2026-12-26T10:00:00+00:00",
	}
	if _, err := store.RestoreMembersBackup(ctx, validTestBackup(t, []any{mismatch}), time.Now()); err == nil {
		t.Fatal("mismatched private chat ID was accepted")
	}
}

func validTestBackup(t *testing.T, users []any) []byte {
	t.Helper()
	canonical, err := marshalPythonJSON(users, "")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(canonical)
	payload := map[string]any{
		"created_at":   "2026-12-26T12:00:00+00:00",
		"format":       UserBotBackupFormat,
		"users":        users,
		"users_sha256": hex.EncodeToString(digest[:]),
		"version":      UserBotBackupVersion,
	}
	encoded, err := marshalPythonJSON(payload, "  ")
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestManagerBackupRestoreRejectsManagerDatabaseAliasAndRunningBot(t *testing.T) {
	ctx := context.Background()
	managerStorePath := filepath.Join(t.TempDir(), "manager.sqlite3")
	managerStore, err := storage.Open(ctx, managerStorePath)
	if err != nil {
		t.Fatal(err)
	}
	defer managerStore.Close()

	manager := NewManager(managerStore, filepath.Join(t.TempDir(), "user-bot.env"), managerStorePath, nil)
	if _, err := manager.ExportMembersBackup(ctx); err == nil {
		t.Fatal("backup accepted the manager database as user-bot storage")
	}
	manager.mu.Lock()
	manager.active = true
	manager.mu.Unlock()
	if _, err := manager.RestoreMembersBackup(ctx, []byte(pythonMembersBackup)); err == nil {
		t.Fatal("restore was allowed while the user bot was running")
	}
}
