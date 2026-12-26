package userbot

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openDeliveryTestStore(t *testing.T) (*Store, context.Context, int64) {
	t.Helper()
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const userID int64 = 91001
	if err := store.UpsertUser(ctx, User{TelegramUserID: userID, ChatID: userID, Username: "delivery-test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, userID, Symbol{InsCode: "123456789", Symbol: "فولاد", Name: "فولاد مبارکه"}); err != nil {
		t.Fatal(err)
	}
	return store, ctx, userID
}

func enqueueDeliveryFixture(t *testing.T, store *Store, ctx context.Context, userID int64, source, externalID string) int64 {
	t.Helper()
	now := time.Now()
	published := float64(now.Add(20*time.Second).UnixNano()) / float64(time.Second)
	inserted, queued, err := store.EnqueueMarketMessageAt(ctx, MarketMessage{
		Source: source, ExternalID: externalID, InsCode: "123456789",
		Symbol: "فولاد", Title: "گزارش آزمایشی", Body: "شرح اطلاعیه",
		PublishedAt: "۱۴۰۵/۱۰/۰۵ ۰۹:۳۰:۰۰", URL: "https://www.codal.ir/",
		PublishedEpoch: &published,
	}, now)
	if err != nil || !inserted || queued != 1 {
		t.Fatalf("enqueue test delivery: inserted=%v queued=%d err=%v", inserted, queued, err)
	}
	var deliveryID int64
	if err := store.db.QueryRowContext(ctx,
		"SELECT id FROM user_bot_deliveries WHERE telegram_user_id=? ORDER BY id DESC LIMIT 1", userID,
	).Scan(&deliveryID); err != nil {
		t.Fatal(err)
	}
	return deliveryID
}

func newDeliveryTestAPI(t *testing.T, handler http.HandlerFunc) (*API, func()) {
	t.Helper()
	server := httptest.NewServer(handler)
	return NewAPI(testUserBotToken, server.Client(), server.URL), server.Close
}

func TestDispatchPendingSendsEligibleNotificationAfterMembershipCheck(t *testing.T) {
	store, ctx, userID := openDeliveryTestStore(t)
	deliveryID := enqueueDeliveryFixture(t, store, ctx, userID, "codal", "codal-1")
	var membershipCalls, sendCalls int
	var sentText string
	api, closeServer := newDeliveryTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			membershipCalls++
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"status":"member","is_member":true}}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			sendCalls++
			var payload struct {
				Text string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			sentText = payload.Text
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":77}}`)
		default:
			t.Fatalf("unexpected Telegram request: %s", r.URL.Path)
		}
	})
	defer closeServer()

	bot := NewBot(Config{Token: testUserBotToken, RequiredChannel: "@market_channel"}, store, api, nil, nil)
	bot.SetDeliveryAPI(api)
	summary, err := bot.DispatchPending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Checked != 1 || summary.Sent != 1 || summary.Skipped != 0 || summary.Retrying != 0 || summary.Failed != 0 {
		t.Fatalf("unexpected dispatch summary: %#v", summary)
	}
	if membershipCalls != 1 || sendCalls != 1 {
		t.Fatalf("Telegram calls: membership=%d send=%d", membershipCalls, sendCalls)
	}
	for _, expected := range []string{"📊 اطلاعیه جدید کدال", "نماد: فولاد", "عنوان: گزارش آزمایشی", "https://www.codal.ir/"} {
		if !strings.Contains(sentText, expected) {
			t.Fatalf("notification text is missing %q: %q", expected, sentText)
		}
	}
	var status string
	var attempts int
	if err := store.db.QueryRowContext(ctx,
		"SELECT status,attempts FROM user_bot_deliveries WHERE id=?", deliveryID,
	).Scan(&status, &attempts); err != nil {
		t.Fatal(err)
	}
	if status != "sent" || attempts != 1 {
		t.Fatalf("delivery state=%s attempts=%d; want sent/1", status, attempts)
	}
	stats, err := store.GetDeliveryStatistics(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Categories["codal"].Sent != 1 || stats.Total.Sent != 1 {
		t.Fatalf("delivery statistics not updated: %#v", stats)
	}
}

func TestDispatchPendingSkipsUsersWhoAreNotChannelMembers(t *testing.T) {
	store, ctx, userID := openDeliveryTestStore(t)
	deliveryID := enqueueDeliveryFixture(t, store, ctx, userID, "tsetmc", "message-2")
	var sendCalls int
	api, closeServer := newDeliveryTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"status":"left","is_member":false}}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			sendCalls++
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":78}}`)
		default:
			t.Fatalf("unexpected Telegram request: %s", r.URL.Path)
		}
	})
	defer closeServer()
	bot := NewBot(Config{Token: testUserBotToken, RequiredChannel: "@market_channel"}, store, api, nil, nil)
	summary, err := bot.DispatchPending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Checked != 1 || summary.Skipped != 1 || summary.Sent != 0 || sendCalls != 0 {
		t.Fatalf("non-member delivery was not skipped: summary=%#v sends=%d", summary, sendCalls)
	}
	var status string
	if err := store.db.QueryRowContext(ctx, "SELECT status FROM user_bot_deliveries WHERE id=?", deliveryID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "skipped" {
		t.Fatalf("delivery status=%q; want skipped", status)
	}
}

func TestDispatchPendingRetriesTemporaryMembershipFailureAfterSixtySeconds(t *testing.T) {
	store, ctx, userID := openDeliveryTestStore(t)
	deliveryID := enqueueDeliveryFixture(t, store, ctx, userID, "tsetmc", "message-3")
	api, closeServer := newDeliveryTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/getChatMember") {
			t.Fatalf("send must not happen after membership API failure: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprint(w, `{"ok":false,"error_code":500,"description":"temporary"}`)
	})
	defer closeServer()
	bot := NewBot(Config{Token: testUserBotToken, RequiredChannel: "@market_channel"}, store, api, nil, nil)
	before := time.Now()
	summary, err := bot.DispatchPending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Checked != 1 || summary.Retrying != 1 || summary.Failed != 0 {
		t.Fatalf("temporary membership failure was not retried: %#v", summary)
	}
	var status, lastError string
	var attempts int
	var nextAttempt float64
	if err := store.db.QueryRowContext(ctx,
		"SELECT status,attempts,next_attempt,last_error FROM user_bot_deliveries WHERE id=?", deliveryID,
	).Scan(&status, &attempts, &nextAttempt, &lastError); err != nil {
		t.Fatal(err)
	}
	if status != "pending" || attempts != 1 || nextAttempt < float64(before.Add(59*time.Second).UnixNano())/float64(time.Second) ||
		!strings.Contains(lastError, "Membership verification") {
		t.Fatalf("membership retry state: status=%q attempts=%d next=%f error=%q", status, attempts, nextAttempt, lastError)
	}
}

func TestDispatchPendingUsesTelegramRetryAfterAndFailsPermanentErrors(t *testing.T) {
	t.Run("429 honors retry_after", func(t *testing.T) {
		store, ctx, userID := openDeliveryTestStore(t)
		deliveryID := enqueueDeliveryFixture(t, store, ctx, userID, "codal", "codal-429")
		if err := store.RecordMembership(ctx, userID, "@market_channel", "member", true,
			float64(time.Now().Add(time.Hour).Unix()), 0); err != nil {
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
		bot := NewBot(Config{Token: testUserBotToken, RequiredChannel: "@market_channel"}, store, api, nil, nil)
		before := time.Now()
		summary, err := bot.DispatchPending(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if summary.Retrying != 1 || summary.Failed != 0 {
			t.Fatalf("429 did not schedule retry: %#v", summary)
		}
		var status string
		var attempts int
		var nextAttempt float64
		if err := store.db.QueryRowContext(ctx,
			"SELECT status,attempts,next_attempt FROM user_bot_deliveries WHERE id=?", deliveryID,
		).Scan(&status, &attempts, &nextAttempt); err != nil {
			t.Fatal(err)
		}
		if status != "pending" || attempts != 1 ||
			nextAttempt < float64(before.Add(16*time.Second).UnixNano())/float64(time.Second) {
			t.Fatalf("429 retry state: status=%q attempts=%d next=%f", status, attempts, nextAttempt)
		}
	})

	t.Run("403 is permanent", func(t *testing.T) {
		store, ctx, userID := openDeliveryTestStore(t)
		deliveryID := enqueueDeliveryFixture(t, store, ctx, userID, "tsetmc", "message-403")
		if err := store.RecordMembership(ctx, userID, "@market_channel", "member", true,
			float64(time.Now().Add(time.Hour).Unix()), 0); err != nil {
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
		bot := NewBot(Config{Token: testUserBotToken, RequiredChannel: "@market_channel"}, store, api, nil, nil)
		summary, err := bot.DispatchPending(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if summary.Failed != 1 || summary.Retrying != 0 {
			t.Fatalf("403 was not marked as permanent: %#v", summary)
		}
		var status string
		var attempts int
		if err := store.db.QueryRowContext(ctx,
			"SELECT status,attempts FROM user_bot_deliveries WHERE id=?", deliveryID,
		).Scan(&status, &attempts); err != nil {
			t.Fatal(err)
		}
		if status != "failed" || attempts != 1 {
			t.Fatalf("permanent failure state: status=%q attempts=%d", status, attempts)
		}
	})
}

func TestStoreExpiresOldAndPreSubscriptionDeliveries(t *testing.T) {
	store, ctx, userID := openDeliveryTestStore(t)
	_ = enqueueDeliveryFixture(t, store, ctx, userID, "codal", "codal-old")
	var deliveryID int64
	if err := store.db.QueryRowContext(ctx,
		"SELECT id FROM user_bot_deliveries ORDER BY id DESC LIMIT 1",
	).Scan(&deliveryID); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(73 * time.Hour)
	expired, err := store.ExpireStaleDeliveries(ctx, future)
	if err != nil {
		t.Fatal(err)
	}
	if expired != 1 {
		t.Fatalf("expired delivery count=%d; want 1", expired)
	}
	var status string
	if err := store.db.QueryRowContext(ctx, "SELECT status FROM user_bot_deliveries WHERE id=?", deliveryID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "skipped" {
		t.Fatalf("stale delivery status=%q; want skipped", status)
	}
}

func TestRecordBotSendAndDeliveryStatistics(t *testing.T) {
	store, ctx, _ := openDeliveryTestStore(t)
	now := time.Now()
	if err := store.RecordBotSend(ctx, "sent", "", now); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordBotSend(ctx, "failed", "*userbot.APIError", now); err != nil {
		t.Fatal(err)
	}
	stats, err := store.GetDeliveryStatistics(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Categories["bot"].Sent != 1 || stats.Categories["bot"].Failed != 1 ||
		stats.Total.Sent != 1 || stats.Total.Failed != 1 || stats.Timezone != "Asia/Tehran" {
		t.Fatalf("bot send statistics mismatch: %#v", stats)
	}
	var row sql.NullString
	if err := store.db.QueryRowContext(ctx, "SELECT error_type FROM user_bot_bot_sends WHERE status='failed'").Scan(&row); err != nil {
		t.Fatal(err)
	}
	if !row.Valid || row.String != "*userbot.APIError" {
		t.Fatalf("send error type=%v", row)
	}
}
