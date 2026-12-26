package userbot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRestoredUserStartRechecksMembershipPreservesWatchlistAndSuppressesOldDeliveries(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const userID int64 = 10101
	if err := store.UpsertUser(ctx, User{
		TelegramUserID: userID, ChatID: userID, Username: "before-restore", FirstName: "Old",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		"UPDATE user_bot_users SET created_at=? WHERE telegram_user_id=?",
		"2025-01-02T03:04:05+00:00", userID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, userID, Symbol{
		InsCode: "old-symbol", Symbol: "نماد قدیمی", Name: "نباید باقی بماند",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMembership(ctx, userID, "@old-channel", "member", true,
		float64(time.Now().Add(time.Hour).Unix()), 0); err != nil {
		t.Fatal(err)
	}

	publishedAt := time.Now().UTC()
	messageResult, err := store.db.ExecContext(ctx,
		"INSERT INTO user_bot_messages(source,external_id,ins_code,symbol,title,body,published_at,url,published_epoch,created_at) "+
			"VALUES('codal','pre-restore-notice','ins-a','فولاد','گزارش قدیمی','','','https://www.codal.ir/',?,?)",
		float64(publishedAt.Unix()), publishedAt.Format(time.RFC3339Nano),
	)
	if err != nil {
		t.Fatal(err)
	}
	messageID, err := messageResult.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		"INSERT INTO user_bot_deliveries(message_id,telegram_user_id,status,eligible_after) VALUES(?,?,'pending',?)",
		messageID, userID, float64(publishedAt.Add(-time.Hour).Unix()),
	); err != nil {
		t.Fatal(err)
	}

	restored, err := store.RestoreMembersBackup(ctx, []byte(pythonMembersBackup), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if restored.Users != 1 || restored.Symbols != 1 {
		t.Fatalf("restore counts = %#v; want one user and one symbol", restored)
	}
	if hasAccess, err := store.HasValidMembership(ctx, userID, "@market_channel", float64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	} else if hasAccess {
		t.Fatal("restored user unexpectedly retained a valid membership cache")
	}
	symbols, err := store.UserSymbols(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(symbols) != 1 || symbols[0].InsCode != "ins-a" || symbols[0].Symbol != "فولاد" {
		t.Fatalf("restored watchlist = %#v; expected only the imported symbol", symbols)
	}
	var deliveryStatus string
	if err := store.db.QueryRowContext(ctx,
		"SELECT status FROM user_bot_deliveries WHERE message_id=? AND telegram_user_id=?",
		messageID, userID,
	).Scan(&deliveryStatus); err != nil {
		t.Fatal(err)
	}
	if deliveryStatus != "skipped" {
		t.Fatalf("pre-restore delivery status = %q; want skipped", deliveryStatus)
	}
	var createdAt string
	if err := store.db.QueryRowContext(ctx,
		"SELECT created_at FROM user_bot_users WHERE telegram_user_id=?", userID,
	).Scan(&createdAt); err != nil {
		t.Fatal(err)
	}
	if createdAt != "2025-01-02T03:04:05+00:00" {
		t.Fatalf("existing user's created_at changed during restore: %q", createdAt)
	}

	var membershipCalls int
	var notificationCalls int
	var sentTexts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			_, _ = fmt.Fprint(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			membershipCalls++
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"status":"member","is_member":true}}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var payload struct {
				Text string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode Telegram send payload: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			sentTexts = append(sentTexts, payload.Text)
			if strings.Contains(payload.Text, "اطلاعیه جدید") {
				notificationCalls++
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":77}}`)
		default:
			t.Errorf("unexpected Telegram request: %s", r.URL.Path)
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer server.Close()

	api := NewAPI(testUserBotToken, server.Client(), server.URL)
	bot := NewBot(Config{
		Token: testUserBotToken, RequiredChannel: "@market_channel",
		JoinURL: "https://t.me/market_channel",
	}, store, api, nil, nil)
	bot.SetDeliveryAPI(api)

	start := MessageUpdate{
		Chat: Chat{ID: userID, Type: "private"},
		From: UserIdentity{ID: userID, Username: "member", FirstName: "Member"},
		Text: "/start",
	}
	if err := bot.ProcessUpdate(ctx, Update{ID: 1, Message: &start}); err != nil {
		t.Fatal(err)
	}
	if membershipCalls != 0 {
		t.Fatalf("/start queried membership %d times; Python parity expects the prompt first", membershipCalls)
	}
	if len(sentTexts) != 1 || !strings.Contains(sentTexts[0], "ابتدا در کانال") {
		t.Fatalf("/start did not show the membership prompt: %#v", sentTexts)
	}

	check := CallbackQuery{
		ID:      "restore-membership-check",
		From:    UserIdentity{ID: userID, Username: "member", FirstName: "Member"},
		Message: MessageUpdate{ID: 77, Chat: Chat{ID: userID, Type: "private"}},
		Data:    "membership:check",
	}
	if err := bot.ProcessUpdate(ctx, Update{ID: 2, CallbackQuery: &check}); err != nil {
		t.Fatal(err)
	}
	if membershipCalls != 1 {
		t.Fatalf("membership verification calls = %d; want one after the explicit button", membershipCalls)
	}
	if len(sentTexts) != 2 || !strings.Contains(sentTexts[1], "عضویت شما تأیید شده است") {
		t.Fatalf("verified user did not receive the main menu: %#v", sentTexts)
	}

	symbolList := MessageUpdate{
		Chat: Chat{ID: userID, Type: "private"},
		From: UserIdentity{ID: userID, Username: "member", FirstName: "Member"},
		Text: "/symbols",
	}
	if err := bot.ProcessUpdate(ctx, Update{ID: 3, Message: &symbolList}); err != nil {
		t.Fatal(err)
	}
	if len(sentTexts) != 3 || !strings.Contains(sentTexts[2], "فولاد — فولاد مبارکه") {
		t.Fatalf("restored watchlist was not available after membership verification: %#v", sentTexts)
	}

	summary, err := bot.DispatchPending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Checked != 0 || summary.Sent != 0 || notificationCalls != 0 {
		t.Fatalf("pre-restore notice was sent after restore: summary=%#v notification_sends=%d", summary, notificationCalls)
	}
	var pending int
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_deliveries WHERE status='pending'",
	).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("pending deliveries remain after restore audit: %d", pending)
	}
}
