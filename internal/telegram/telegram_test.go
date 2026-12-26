package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

const testBotToken = "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"

func TestSendMessageUsesBotAPIAndPlainText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/bot"+testBotToken+"/sendMessage" {
			t.Fatalf("unexpected Telegram request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("unexpected Content-Type: %q", r.Header.Get("Content-Type"))
		}
		var payload sendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.ChatID != "-1001234567890" {
			t.Fatalf("chat ID = %q", payload.ChatID)
		}
		if !strings.Contains(payload.Text, "پیام ناظر بازار") || !strings.Contains(payload.Text, "فولاد") {
			t.Fatalf("unexpected message text: %q", payload.Text)
		}
		if strings.Contains(payload.Text, "<b>") {
			t.Fatal("plain-text message unexpectedly contains HTML markup")
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":123}}`)
	}))
	defer server.Close()

	client := NewClient(server.Client(), server.URL)
	err := client.SendMessage(context.Background(), testBotToken, "telegram:-1001234567890", storage.Message{
		Source: "tsetmc", Symbol: "فولاد", Title: "توقف نماد",
		Body: "متن <نمونه> & امن", PublishedAt: "۱۴۰۵/۱۰/۰۴",
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSendMessageClassifiesTelegramErrorsAndRetryAfter(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		header    string
		temporary bool
		retry     time.Duration
	}{
		{
			name: "rate limited", status: http.StatusTooManyRequests,
			body:      `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":31}}`,
			temporary: true, retry: 31 * time.Second,
		},
		{
			name: "rate limit header", status: http.StatusTooManyRequests,
			body:      `{"ok":false,"error_code":429,"description":"Too Many Requests"}`,
			header:    "19",
			temporary: true, retry: 19 * time.Second,
		},
		{
			name: "chat forbidden", status: http.StatusForbidden,
			body:      `{"ok":false,"error_code":403,"description":"bot was blocked by the user"}`,
			temporary: false,
		},
		{
			name: "upstream unavailable", status: http.StatusBadGateway,
			body:      `{"ok":false,"error_code":502,"description":"upstream unavailable"}`,
			temporary: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if test.header != "" {
					w.Header().Set("Retry-After", test.header)
				}
				w.WriteHeader(test.status)
				_, _ = fmt.Fprint(w, test.body)
			}))
			defer server.Close()

			err := NewClient(server.Client(), server.URL).SendMessage(
				context.Background(), testBotToken, "telegram:@market_room",
				storage.Message{Source: "codal", Symbol: "وبملت", Title: "گزارش"},
			)
			apiErr, ok := err.(*APIError)
			if !ok {
				t.Fatalf("expected APIError, got %T %v", err, err)
			}
			if apiErr.Temporary() != test.temporary || apiErr.RetryAfter != test.retry {
				t.Fatalf("unexpected API error classification: %#v", apiErr)
			}
		})
	}
}

func TestInvalidTokenAndDestinationAreRejectedWithoutLeakingToken(t *testing.T) {
	secret := "not-a-valid-token"
	err := NewClient(nil, "").SendMessage(
		context.Background(), secret, "telegram:@market_room",
		storage.Message{Symbol: "فولاد", Title: "گزارش"},
	)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("invalid token error should be safe, got %v", err)
	}
	if _, err := ParseDestination("https://example.com"); err == nil {
		t.Fatal("non-Telegram destination should be rejected")
	}
	if _, err := ParseDestination("telegram:bad chat id"); err == nil {
		t.Fatal("invalid chat ID should be rejected")
	}
	if got, err := ParseDestination("telegram:@valid_channel"); err != nil || got != "@valid_channel" {
		t.Fatalf("channel destination = %q, err=%v", got, err)
	}
}

func TestFormatMessageTruncatesAndDropsUnsafeLinks(t *testing.T) {
	longBody := strings.Repeat("ب", 5000)
	text := FormatMessage(storage.Message{
		Source: "codal", Symbol: "وبملت", Title: "گزارش", Body: longBody,
		URL: "https://evil.example/report",
	})
	if len([]rune(text)) != maxTelegramText {
		t.Fatalf("message length = %d, want %d", len([]rune(text)), maxTelegramText)
	}
	if strings.Contains(text, "javascript:") || strings.Contains(text, "evil.example") {
		t.Fatal("unsafe link was included in message text")
	}
}

func TestWorkerSendsQueuedDeliveryAndMarksItSent(t *testing.T) {
	var sent int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent++
		if r.URL.Path != "/bot"+testBotToken+"/sendMessage" {
			t.Fatalf("unexpected Bot API path %q", r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":987}}`)
	}))
	defer server.Close()

	ctx := context.Background()
	store := openTestStore(t)
	if err := store.SaveSettings(ctx, map[string]string{"telegram_token": testBotToken}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.EnqueueMessage(ctx, storage.Message{
		Source: "codal", ExternalID: "deliver-1", Symbol: "وبملت", Title: "اطلاعیه جدید",
	}, []string{"telegram:@market_room"}); err != nil {
		t.Fatal(err)
	}

	worker := NewWorker(store, NewClient(server.Client(), server.URL), nil)
	result, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Claimed != 1 || result.Sent != 1 || result.Failed != 0 || sent != 1 {
		t.Fatalf("unexpected delivery result: %#v, sent=%d", result, sent)
	}
	messages, err := store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].SentCount != 1 || messages[0].PendingCount != 0 || messages[0].DeliveryStatus != "ارسال شد" {
		t.Fatalf("delivery was not marked sent: %#v", messages)
	}
	var telegramError string
	if found, err := store.GetState(ctx, "telegram_last_error", &telegramError); err != nil || !found || telegramError != "" {
		t.Fatalf("successful Telegram cycle should clear last error: found=%v error=%q err=%v", found, telegramError, err)
	}
}

func TestWorkerSchedulesRateLimitedDeliveryForRetry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprint(w, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":45}}`)
	}))
	defer server.Close()

	ctx := context.Background()
	store := openTestStore(t)
	if err := store.SaveSettings(ctx, map[string]string{"telegram_token": testBotToken}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.EnqueueMessage(ctx, storage.Message{
		Source: "tsetmc", ExternalID: "retry-1", Symbol: "فولاد", Title: "پیام",
	}, []string{"telegram:@market_room"}); err != nil {
		t.Fatal(err)
	}

	worker := NewWorker(store, NewClient(server.Client(), server.URL), nil)
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	worker.now = func() time.Time { return now }
	result, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Retried != 1 || result.Failed != 0 {
		t.Fatalf("unexpected rate-limit handling: %#v", result)
	}
	var telegramError string
	if found, err := store.GetState(ctx, "telegram_last_error", &telegramError); err != nil || !found || !strings.Contains(telegramError, "429") {
		t.Fatalf("rate limit should persist Telegram error: found=%v error=%q err=%v", found, telegramError, err)
	}
	pending, sending, failed, err := store.DeliveryCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 1 || sending != 0 || failed != 0 {
		t.Fatalf("unexpected queue state: pending=%d sending=%d failed=%d", pending, sending, failed)
	}
	early, err := store.ClaimDueDeliveries(ctx, now.Add(44*time.Second), time.Minute, 10)
	if err != nil || len(early) != 0 {
		t.Fatalf("rate-limited item became due too early: %#v, err=%v", early, err)
	}
	due, err := store.ClaimDueDeliveries(ctx, now.Add(46*time.Second), time.Minute, 10)
	if err != nil || len(due) != 1 {
		t.Fatalf("rate-limited item not due after Retry-After: %#v, err=%v", due, err)
	}
}

func TestWorkerDoesNothingWithoutConfiguredToken(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)
	if _, _, err := store.EnqueueMessage(ctx, storage.Message{
		Source: "codal", ExternalID: "no-token", Symbol: "وبملت", Title: "خبر",
	}, []string{"telegram:@market_room"}); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(store, NewClient(nil, ""), nil)
	result, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Claimed != 0 {
		t.Fatalf("worker claimed delivery without a bot token: %#v", result)
	}
	pending, _, _, err := store.DeliveryCounts(ctx)
	if err != nil || pending != 1 {
		t.Fatalf("queue changed without token: pending=%d, err=%v", pending, err)
	}
}

func openTestStore(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.Open(context.Background(), t.TempDir()+"/telegram.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})
	return store
}

func TestWorkerMarksForbiddenDestinationAsTerminalFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"ok":false,"error_code":403,"description":"bot is not an administrator"}`)
	}))
	defer server.Close()

	ctx := context.Background()
	store := openTestStore(t)
	if err := store.SaveSettings(ctx, map[string]string{"telegram_token": testBotToken}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.EnqueueMessage(ctx, storage.Message{
		Source: "codal", ExternalID: "forbidden-1", Symbol: "وبملت", Title: "گزارش",
	}, []string{"telegram:@market_room"}); err != nil {
		t.Fatal(err)
	}

	worker := NewWorker(store, NewClient(server.Client(), server.URL), nil)
	result, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Failed != 1 || result.Retried != 0 {
		t.Fatalf("forbidden destination should be terminal: %#v", result)
	}
	pending, sending, failed, err := store.DeliveryCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 0 || sending != 0 || failed != 1 {
		t.Fatalf("unexpected terminal queue state: pending=%d sending=%d failed=%d", pending, sending, failed)
	}
	again, err := store.ClaimDueDeliveries(ctx, time.Now().Add(24*time.Hour), time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("terminal failed delivery was claimed again: %#v", again)
	}
}

func TestGetMeVerifiesBotWithoutSendingMessage(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet || r.URL.Path != "/bot"+testBotToken+"/getMe" {
			t.Fatalf("unexpected getMe request: %s %s", r.Method, r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"id":123456789,"is_bot":true,"first_name":"Iran Watcher","username":"iran_watcher_bot"}}`)
	}))
	defer server.Close()

	info, err := NewClient(server.Client(), server.URL).GetMe(context.Background(), testBotToken)
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != 123456789 || !info.IsBot || info.Username != "iran_watcher_bot" || requests != 1 {
		t.Fatalf("unexpected bot identity: %#v requests=%d", info, requests)
	}
}

func TestGetMeRejectsInvalidTokenAndDoesNotLeakIt(t *testing.T) {
	secret := "invalid-private-token"
	_, err := NewClient(nil, "").GetMe(context.Background(), secret)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("invalid-token error should be safe, got %v", err)
	}
}

func TestGetMeReportsTelegramAuthenticationErrorWithoutToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
	}))
	defer server.Close()

	_, err := NewClient(server.Client(), server.URL).GetMe(context.Background(), testBotToken)
	apiErr, ok := err.(*APIError)
	if !ok || apiErr.Code != http.StatusUnauthorized || apiErr.Temporary() {
		t.Fatalf("expected permanent 401 APIError, got %#v", err)
	}
	if strings.Contains(err.Error(), testBotToken) {
		t.Fatal("bot token leaked through API error")
	}
}
