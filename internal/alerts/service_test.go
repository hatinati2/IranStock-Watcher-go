package alerts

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

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	"github.com/hatinati2/IranStock-Watcher-go/internal/telegram"
)

const testAlertBotToken = "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"

func TestReportAppliesCooldownAndQueuesRecovery(t *testing.T) {
	ctx := context.Background()
	store := openAlertStore(t)
	if err := store.SaveSettings(ctx, map[string]string{
		"alerts_enabled":          "1",
		"alerts_telegram_token":   testAlertBotToken,
		"alerts_telegram_chat_id": "-1001234567890",
	}); err != nil {
		t.Fatal(err)
	}
	service := New(store, nil, nil)
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }

	if err := service.Report(ctx, "collector.tsetmc", "خطای TSETMC", "timeout", "ERROR"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	if err := service.Report(ctx, "collector.tsetmc", "خطای TSETMC", "timeout again", "ERROR"); err != nil {
		t.Fatal(err)
	}
	items, err := store.Alerts(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Severity != "ERROR" {
		t.Fatalf("cooldown should keep a single alert, got %#v", items)
	}

	now = now.Add(11 * time.Minute)
	if err := service.Report(ctx, "collector.tsetmc", "خطای TSETMC", "still failing", "ERROR"); err != nil {
		t.Fatal(err)
	}
	if err := service.Resolve(ctx, "collector.tsetmc", "TSETMC recovered"); err != nil {
		t.Fatal(err)
	}
	items, err = store.Alerts(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || items[0].Severity != "RECOVERY" || items[2].Severity != "ERROR" {
		t.Fatalf("expected alert, cooldown reminder and recovery: %#v", items)
	}

	if err := service.Report(ctx, "collector.tsetmc", "خطای جدید", "new incident", "ERROR"); err != nil {
		t.Fatal(err)
	}
	items, err = store.Alerts(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("new incident after recovery should alert again, got %d", len(items))
	}
}

func TestAlertWorkerDispatchesOutboxMessage(t *testing.T) {
	ctx := context.Background()
	store := openAlertStore(t)
	if err := store.SaveSettings(ctx, map[string]string{
		"alerts_enabled":          "1",
		"alerts_telegram_token":   testAlertBotToken,
		"alerts_telegram_chat_id": "@ops_alerts",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnqueueAlert(ctx, storage.Alert{
		EventKey: "test.event", Severity: "CRITICAL",
		Title: "سرویس TSETMC متوقف است", Detail: "ارتباط upstream برقرار نشد",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	var sends int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends++
		if r.Method != http.MethodPost || r.URL.Path != "/bot"+testAlertBotToken+"/sendMessage" {
			t.Fatalf("unexpected Telegram request: %s %s", r.Method, r.URL.Path)
		}
		var payload struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.ChatID != "@ops_alerts" || !strings.Contains(payload.Text, "بحرانی") ||
			!strings.Contains(payload.Text, "سرویس TSETMC متوقف است") {
			t.Fatalf("unexpected alert message: %#v", payload)
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":44}}`)
	}))
	defer server.Close()

	worker := New(store, telegram.NewClient(server.Client(), server.URL), nil)
	if err := worker.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatalf("sent %d Telegram messages, want 1", sends)
	}
	counts, err := store.AlertSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Sent != 1 || counts.Pending != 0 || counts.Latest == nil || counts.Latest.Status != "sent" {
		t.Fatalf("unexpected alert outbox summary: %#v", counts)
	}
}

func TestAlertWorkerHonorsRateLimitRetryAfter(t *testing.T) {
	ctx := context.Background()
	store := openAlertStore(t)
	if err := store.SaveSettings(ctx, map[string]string{
		"alerts_enabled":          "1",
		"alerts_telegram_token":   testAlertBotToken,
		"alerts_telegram_chat_id": "@ops_alerts",
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	if _, err := store.EnqueueAlert(ctx, storage.Alert{
		EventKey: "rate-limit", Severity: "WARNING", Title: "Rate limited",
	}, now); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprint(w, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":33}}`)
	}))
	defer server.Close()

	worker := New(store, telegram.NewClient(server.Client(), server.URL), nil)
	worker.now = func() time.Time { return now }
	if err := worker.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	counts, err := store.AlertSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Pending != 1 || counts.Sending != 0 || counts.Failed != 0 {
		t.Fatalf("alert did not return to pending: %#v", counts)
	}
	early, err := store.ClaimDueAlerts(ctx, now.Add(32*time.Second), time.Minute)
	if err != nil || early != nil {
		t.Fatalf("alert claimed before Retry-After: %#v err=%v", early, err)
	}
	due, err := store.ClaimDueAlerts(ctx, now.Add(34*time.Second), time.Minute)
	if err != nil || due == nil {
		t.Fatalf("alert not claimable after Retry-After: %#v err=%v", due, err)
	}
}

func TestAlertDisabledDoesNotQueueOrDispatch(t *testing.T) {
	ctx := context.Background()
	store := openAlertStore(t)
	service := New(store, nil, nil)
	if err := service.Report(ctx, "disabled", "Disabled", "not queued", "ERROR"); err != nil {
		t.Fatal(err)
	}
	counts, err := store.AlertSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Latest != nil {
		t.Fatalf("disabled alert created an outbox item: %#v", counts)
	}
}

func TestSanitizeRedactsBotTokensAndCredentials(t *testing.T) {
	value := Sanitize("https://user:pass@example.com/path bot123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef token=secret")
	for _, secret := range []string{"user:pass", "bot123456:", "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef", "token=secret"} {
		if strings.Contains(value, secret) {
			t.Fatalf("sensitive content was not redacted: %q", value)
		}
	}
}

func openAlertStore(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "alerts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}
func TestResolveReadsPythonCompatibleAlertStateAndWritesRecoveryEpoch(t *testing.T) {
	ctx := context.Background()
	store := openAlertStore(t)
	if err := store.SaveSettings(ctx, map[string]string{
		"alerts_enabled":          "1",
		"alerts_telegram_token":   testAlertBotToken,
		"alerts_telegram_chat_id": "@ops_alerts",
	}); err != nil {
		t.Fatal(err)
	}
	service := New(store, nil, nil)
	now := time.Date(2026, 12, 25, 16, 0, 0, 0, time.UTC)
	firstSeen := now.Add(-95 * time.Minute)
	service.now = func() time.Time { return now }
	eventKey := "panel.full_backup.telegram"
	pythonState := map[string]any{
		"active":              true,
		"first_seen_epoch":    epochSeconds(firstSeen),
		"last_seen_epoch":     epochSeconds(now.Add(-time.Minute)),
		"last_notified_epoch": epochSeconds(now.Add(-5 * time.Minute)),
		"count":               3,
		"title":               "ارسال بک‌آپ ناموفق است",
		"detail":              "Telegram upload failed",
	}
	if err := store.SetState(ctx, stateKey(eventKey), pythonState); err != nil {
		t.Fatal(err)
	}

	if err := service.Resolve(ctx, eventKey, "ارسال بک‌آپ کامل دوباره موفق شد."); err != nil {
		t.Fatal(err)
	}
	items, err := store.Alerts(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].EventKey != eventKey+".recovered" ||
		items[0].Severity != "RECOVERY" || !strings.Contains(items[0].Detail, "95 دقیقه") {
		t.Fatalf("Python alert state was not recovered correctly: %#v", items)
	}
	var saved map[string]any
	if found, err := store.GetState(ctx, stateKey(eventKey), &saved); err != nil || !found {
		t.Fatalf("compat state missing after recovery: found=%v err=%v", found, err)
	}
	if saved["active"] != false || saved["resolved_epoch"] == nil {
		t.Fatalf("recovered Python state was not updated: %#v", saved)
	}
}

func TestResolveMigratesPreviousGoAlertStateKey(t *testing.T) {
	ctx := context.Background()
	store := openAlertStore(t)
	if err := store.SaveSettings(ctx, map[string]string{
		"alerts_enabled":          "1",
		"alerts_telegram_token":   testAlertBotToken,
		"alerts_telegram_chat_id": "@ops_alerts",
	}); err != nil {
		t.Fatal(err)
	}
	service := New(store, nil, nil)
	now := time.Date(2026, 12, 25, 17, 0, 0, 0, time.UTC)
	firstSeen := now.Add(-30 * time.Minute)
	service.now = func() time.Time { return now }
	eventKey := "legacy-go-alert"
	legacyState := map[string]any{
		"active":           true,
		"first_seen_at":    firstSeen,
		"last_seen_at":     now.Add(-time.Minute),
		"last_notified_at": now.Add(-5 * time.Minute),
		"count":            2,
		"title":            "Legacy Go failure",
		"detail":           "old state",
	}
	if err := store.SetState(ctx, legacyStateKey(eventKey), legacyState); err != nil {
		t.Fatal(err)
	}
	if err := service.Resolve(ctx, eventKey, "Legacy Go recovered"); err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if found, err := store.GetState(ctx, stateKey(eventKey), &saved); err != nil || !found {
		t.Fatalf("Python-compatible state key was not created: found=%v err=%v", found, err)
	}
	if saved["active"] != false {
		t.Fatalf("legacy state did not transition to recovered: %#v", saved)
	}
}
