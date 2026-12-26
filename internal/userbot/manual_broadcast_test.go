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

func TestManualBroadcastTargetsOnlyUnverifiedNonBlockedUsersAndPreventsOverlap(t *testing.T) {
	store, ctx, firstID := openDeliveryTestStore(t)
	if err := store.UpsertUser(ctx, User{TelegramUserID: 91002, ChatID: 91002, FirstName: "بدون بررسی"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertUser(ctx, User{TelegramUserID: 91003, ChatID: 91003, FirstName: "عضو"}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMembership(ctx, 91003, "@market_channel", "member", true,
		float64(time.Now().Add(time.Hour).Unix()), 0); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertUser(ctx, User{TelegramUserID: 91004, ChatID: 91004, FirstName: "مسدود"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE user_bot_users SET access_state='blocked' WHERE telegram_user_id=91004"); err != nil {
		t.Fatal(err)
	}

	message := "سلام؛ لطفاً عضویت کانال را بررسی و سپس ادامه بده."
	id, count, err := store.CreateManualUnverifiedBroadcast(ctx, message, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if id <= 0 || count != 2 {
		t.Fatalf("manual campaign id=%d target_count=%d; want 2 recipients", id, count)
	}
	var goOnlyColumns int
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM pragma_table_info('user_bot_manual_broadcasts') WHERE name NOT IN "+
			"('id','message','target','status','target_count','created_at','completed_at')").Scan(&goOnlyColumns); err != nil {
		t.Fatal(err)
	}
	if goOnlyColumns != 0 {
		t.Fatalf("manual campaign schema contains %d Python-incompatible columns", goOnlyColumns)
	}
	pending, err := store.GetPendingManualBroadcastDeliveries(ctx, 10, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[int64]bool, len(pending))
	for _, item := range pending {
		got[item.TelegramUserID] = item.Message == message && item.BroadcastID == id
	}
	if len(got) != 2 || !got[firstID] || !got[91002] {
		t.Fatalf("manual recipients=%v; want unverified IDs %d and 91002", got, firstID)
	}
	if _, _, err := store.CreateManualUnverifiedBroadcast(ctx, "ارسال تکراری", time.Now()); err == nil ||
		!strings.Contains(err.Error(), "یک ارسال دستی هنوز") {
		t.Fatalf("overlapping manual campaign was not rejected: %v", err)
	}
	overview, err := store.GetManualBroadcastOverview(ctx, 5)
	if err != nil {
		t.Fatal(err)
	}
	if !overview.Active || overview.UnverifiedCount != 2 || len(overview.Broadcasts) != 1 ||
		overview.Broadcasts[0].ID != id || overview.Broadcasts[0].PendingCount != 2 ||
		overview.Broadcasts[0].Status != "queued" {
		t.Fatalf("manual broadcast overview mismatch: %#v", overview)
	}
}

func TestDispatchManualBroadcastSendsPlainTextWithoutMembershipGate(t *testing.T) {
	store, ctx, userID := openDeliveryTestStore(t)
	const message = "یادآوری عضویت کانال"
	broadcastID, count, err := store.CreateManualUnverifiedBroadcast(ctx, message, time.Now())
	if err != nil || count != 1 {
		t.Fatalf("create manual campaign: id=%d count=%d err=%v", broadcastID, count, err)
	}

	var sends int
	api, closeServer := newDeliveryTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			t.Fatalf("manual broadcast must not query membership: unexpected Telegram method %s", r.URL.Path)
		}
		var payload struct {
			ChatID int64  `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.ChatID != userID || payload.Text != message {
			t.Fatalf("manual message payload: %#v", payload)
		}
		sends++
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":88}}`)
	})
	defer closeServer()

	bot := NewBot(Config{Token: testUserBotToken, RequiredChannel: "@market_channel"}, store, api, nil, nil)
	bot.SetDeliveryAPI(api)
	summary, err := bot.DispatchManualBroadcasts(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Checked != 1 || summary.Sent != 1 || summary.Retrying != 0 || summary.Failed != 0 || sends != 1 {
		t.Fatalf("manual dispatch summary=%#v sends=%d", summary, sends)
	}
	overview, err := store.GetManualBroadcastOverview(ctx, 5)
	if err != nil {
		t.Fatal(err)
	}
	if overview.Active || overview.Broadcasts[0].Status != "completed" ||
		overview.Broadcasts[0].SentCount != 1 || overview.Broadcasts[0].FailedCount != 0 ||
		overview.Broadcasts[0].PendingCount != 0 {
		t.Fatalf("manual broadcast completion mismatch: %#v", overview)
	}
}

func TestDispatchManualBroadcastUsesRetryAfterAndMarksPermanentErrors(t *testing.T) {
	t.Run("429 honors retry_after", func(t *testing.T) {
		store, ctx, _ := openDeliveryTestStore(t)
		id, _, err := store.CreateManualUnverifiedBroadcast(ctx, "پیام آزمایشی", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		api, closeServer := newDeliveryTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
				t.Fatalf("unexpected Telegram request: %s", r.URL.Path)
			}
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = fmt.Fprint(w, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":17}}`)
		})
		defer closeServer()
		bot := NewBot(Config{Token: testUserBotToken}, store, api, nil, nil)
		before := time.Now()
		summary, err := bot.DispatchManualBroadcasts(ctx, 5)
		if err != nil {
			t.Fatal(err)
		}
		if summary.Checked != 1 || summary.Retrying != 1 || summary.Failed != 0 {
			t.Fatalf("429 manual retry summary: %#v", summary)
		}
		var status string
		var attempts int
		var nextAttempt float64
		if err := store.db.QueryRowContext(ctx,
			"SELECT d.status,d.attempts,d.next_attempt FROM user_bot_manual_broadcast_deliveries d "+
				"JOIN user_bot_manual_broadcasts b ON b.id=d.broadcast_id WHERE b.id=?", id,
		).Scan(&status, &attempts, &nextAttempt); err != nil {
			t.Fatal(err)
		}
		if status != "pending" || attempts != 1 ||
			nextAttempt < float64(before.Add(16*time.Second).UnixNano())/float64(time.Second) {
			t.Fatalf("manual 429 retry state: status=%q attempts=%d next=%f", status, attempts, nextAttempt)
		}
		overview, err := store.GetManualBroadcastOverview(ctx, 5)
		if err != nil {
			t.Fatal(err)
		}
		if !overview.Active || overview.Broadcasts[0].PendingCount != 1 {
			t.Fatalf("429 campaign should stay active: %#v", overview)
		}
	})

	t.Run("403 is permanent", func(t *testing.T) {
		store, ctx, _ := openDeliveryTestStore(t)
		id, _, err := store.CreateManualUnverifiedBroadcast(ctx, "پیام آزمایشی", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		api, closeServer := newDeliveryTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
				t.Fatalf("unexpected Telegram request: %s", r.URL.Path)
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"ok":false,"error_code":403,"description":"bot was blocked by the user"}`)
		})
		defer closeServer()
		bot := NewBot(Config{Token: testUserBotToken}, store, api, nil, nil)
		summary, err := bot.DispatchManualBroadcasts(ctx, 5)
		if err != nil {
			t.Fatal(err)
		}
		if summary.Checked != 1 || summary.Failed != 1 || summary.Retrying != 0 {
			t.Fatalf("403 manual delivery summary: %#v", summary)
		}
		overview, err := store.GetManualBroadcastOverview(ctx, 5)
		if err != nil {
			t.Fatal(err)
		}
		if overview.Active || overview.Broadcasts[0].ID != id ||
			overview.Broadcasts[0].Status != "completed_with_errors" ||
			overview.Broadcasts[0].FailedCount != 1 {
			t.Fatalf("permanent failure campaign overview: %#v", overview)
		}
	})
}

func TestManagerQueuesManualBroadcastOnlyWhileUserBotServiceIsActive(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "user-bot.sqlite3")
	configPath := filepath.Join(t.TempDir(), "user-bot.env")
	store, err := OpenStore(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertUser(ctx, User{TelegramUserID: 92001, ChatID: 92001}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	manager := NewManager(nil, configPath, dbPath, nil)
	if _, err := manager.SaveConfig(ConfigInput{
		Token:           "123456:manualBroadcastTestToken_123456",
		RequiredChannel: "@market_channel",
		JoinURL:         "https://t.me/market_channel",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.CreateManualUnverifiedBroadcast(ctx, "یادآوری عضویت"); err == nil ||
		!strings.Contains(err.Error(), "ابتدا سرویس") {
		t.Fatalf("inactive service accepted manual broadcast: %v", err)
	}

	manager.mu.Lock()
	manager.active = true
	manager.mu.Unlock()
	id, count, err := manager.CreateManualUnverifiedBroadcast(ctx, "یادآوری عضویت")
	if err != nil || id <= 0 || count != 1 {
		t.Fatalf("active manager did not queue manual broadcast: id=%d count=%d err=%v", id, count, err)
	}
	overview, err := manager.AdminOverview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !overview.ManualBroadcast.Available || overview.ManualBroadcast.UnverifiedCount != 1 ||
		!overview.ManualBroadcast.Active || len(overview.ManualBroadcast.Broadcasts) != 1 ||
		overview.ManualBroadcast.Broadcasts[0].ID != id {
		t.Fatalf("manager admin overview mismatch: %#v", overview.ManualBroadcast)
	}
}
