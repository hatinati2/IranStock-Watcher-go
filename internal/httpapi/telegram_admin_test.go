package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	"github.com/hatinati2/IranStock-Watcher-go/internal/telegram"
)

const adminTestBotToken = "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"

func TestTelegramConnectionCheckVerifiesSavedTokenWithoutSendingMessage(t *testing.T) {
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet || r.URL.Path != "/bot"+adminTestBotToken+"/getMe" {
			t.Fatalf("unexpected Telegram request: %s %s", r.Method, r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"id":987654321,"is_bot":true,"first_name":"Iran Watcher","username":"iran_watcher_bot"}}`)
	}))
	defer upstream.Close()

	server := newTestServer(t, "/panel")
	server.telegramClient = telegram.NewClient(upstream.Client(), upstream.URL)
	if err := server.store.SaveSettings(context.Background(), map[string]string{
		"telegram_token": adminTestBotToken,
	}); err != nil {
		t.Fatal(err)
	}
	cookie := loginAsAdmin(t, server)
	form := url.Values{"csrf": {settingsCSRF(t, server, cookie)}}
	req := httptest.NewRequest(http.MethodPost, "/panel/settings/telegram/test", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "@iran_watcher_bot") {
		t.Fatalf("connection check response=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), adminTestBotToken) || requests != 1 {
		t.Fatalf("token leaked or unexpected requests: requests=%d", requests)
	}
}

func TestTelegramConnectionCheckShowsRejectedToken(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
	}))
	defer upstream.Close()

	server := newTestServer(t, "/panel")
	server.telegramClient = telegram.NewClient(upstream.Client(), upstream.URL)
	if err := server.store.SaveSettings(context.Background(), map[string]string{
		"telegram_token": adminTestBotToken,
	}); err != nil {
		t.Fatal(err)
	}
	cookie := loginAsAdmin(t, server)
	form := url.Values{"csrf": {settingsCSRF(t, server, cookie)}}
	req := httptest.NewRequest(http.MethodPost, "/panel/settings/telegram/test", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Unauthorized") {
		t.Fatalf("expected visible Telegram auth error, status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), adminTestBotToken) {
		t.Fatal("bot token leaked into settings test result")
	}
}

func TestFailedDeliveryDetailsAndManualRetryFromMessagesPage(t *testing.T) {
	ctx := context.Background()
	server := newTestServer(t, "/panel")
	_, _, err := server.store.EnqueueMessage(ctx, storage.Message{
		Source: "tsetmc", ExternalID: "admin-retry-test", Symbol: "فولاد", Title: "توقف نماد",
	}, []string{"telegram:@market_room"})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := server.store.ClaimDueDeliveries(ctx, time.Now(), time.Minute, 10)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: items=%#v err=%v", claimed, err)
	}
	if err := server.store.ScheduleDeliveryRetry(ctx, claimed[0].ID, time.Now(), "Telegram API error 403: bot is not an administrator", true); err != nil {
		t.Fatal(err)
	}

	cookie := loginAsAdmin(t, server)
	get := httptest.NewRequest(http.MethodGet, "/panel/messages", nil)
	get.AddCookie(cookie)
	page := httptest.NewRecorder()
	server.Handler().ServeHTTP(page, get)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "bot is not an administrator") ||
		!strings.Contains(page.Body.String(), "telegram:@market_room") {
		t.Fatalf("failure details not rendered: status=%d body=%s", page.Code, page.Body.String())
	}

	form := url.Values{
		"csrf":        {csrfFromHTML(t, page.Body.String())},
		"delivery_id": {fmt.Sprint(claimed[0].ID)},
	}
	post := httptest.NewRequest(http.MethodPost, "/panel/messages/retry", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	retry := httptest.NewRecorder()
	server.Handler().ServeHTTP(retry, post)
	if retry.Code != http.StatusSeeOther || retry.Header().Get("Location") != "/panel/messages?retry=success" {
		t.Fatalf("manual retry response=%d location=%q body=%s", retry.Code, retry.Header().Get("Location"), retry.Body.String())
	}
	pending, sending, failed, err := server.store.DeliveryCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 1 || sending != 0 || failed != 0 {
		t.Fatalf("manual retry queue state: pending=%d sending=%d failed=%d", pending, sending, failed)
	}
}

func settingsCSRF(t *testing.T, server *Server, cookie *http.Cookie) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/panel/settings", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings page status %d", rec.Code)
	}
	return csrfFromHTML(t, rec.Body.String())
}
