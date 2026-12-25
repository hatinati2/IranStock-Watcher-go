package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/telegram"
)

const adminAlertTestToken = "654321:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"

func TestAlertsPageRequiresAuthenticationAndHidesToken(t *testing.T) {
	server := newTestServer(t, "/panel")
	anonymous := httptest.NewRecorder()
	server.Handler().ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/panel/alerts", nil))
	if anonymous.Code != http.StatusSeeOther || anonymous.Header().Get("Location") != "/panel/login" {
		t.Fatalf("anonymous alerts page = %d %q", anonymous.Code, anonymous.Header().Get("Location"))
	}
	if err := server.store.SaveSettings(context.Background(), map[string]string{
		"alerts_enabled":          "1",
		"alerts_telegram_token":   adminAlertTestToken,
		"alerts_telegram_chat_id": "@ops_alerts",
	}); err != nil {
		t.Fatal(err)
	}
	cookie := loginAsAdmin(t, server)
	req := httptest.NewRequest(http.MethodGet, "/panel/alerts", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "هشدارهای مدیریتی") ||
		!strings.Contains(rec.Body.String(), "@ops_alerts") {
		t.Fatalf("alerts page failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), adminAlertTestToken) {
		t.Fatal("alert bot token leaked in HTML")
	}
}

func TestAlertsSettingsSaveSeparateBotConfiguration(t *testing.T) {
	server := newTestServer(t, "/panel")
	if err := server.store.SaveSettings(context.Background(), map[string]string{
		"telegram_token": "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef",
	}); err != nil {
		t.Fatal(err)
	}
	cookie := loginAsAdmin(t, server)
	get := httptest.NewRequest(http.MethodGet, "/panel/alerts", nil)
	get.AddCookie(cookie)
	gr := httptest.NewRecorder()
	server.Handler().ServeHTTP(gr, get)

	form := url.Values{
		"csrf":                    {csrfFromHTML(t, gr.Body.String())},
		"alerts_telegram_token":   {adminAlertTestToken},
		"alerts_telegram_chat_id": {"-1001234567890"},
		"alerts_enabled":          {"1"},
	}
	post := httptest.NewRequest(http.MethodPost, "/panel/alerts/save", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, post)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/panel/alerts?result=saved" {
		t.Fatalf("alert settings save = %d %q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	values, err := server.store.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if values["alerts_enabled"] != "1" || values["alerts_telegram_token"] != adminAlertTestToken ||
		values["alerts_telegram_chat_id"] != "-1001234567890" {
		t.Fatalf("alert bot configuration not saved: enabled=%q chat=%q", values["alerts_enabled"], values["alerts_telegram_chat_id"])
	}
	if values["telegram_token"] != "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef" {
		t.Fatal("saving alert bot settings changed the market notification bot")
	}
}

func TestAlertsSettingsRejectReusingMarketBotToken(t *testing.T) {
	server := newTestServer(t, "/panel")
	const sharedToken = "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"
	if err := server.store.SaveSettings(context.Background(), map[string]string{"telegram_token": sharedToken}); err != nil {
		t.Fatal(err)
	}
	cookie := loginAsAdmin(t, server)
	get := httptest.NewRequest(http.MethodGet, "/panel/alerts", nil)
	get.AddCookie(cookie)
	gr := httptest.NewRecorder()
	server.Handler().ServeHTTP(gr, get)
	form := url.Values{
		"csrf":                    {csrfFromHTML(t, gr.Body.String())},
		"alerts_telegram_token":   {sharedToken},
		"alerts_telegram_chat_id": {"@ops_alerts"},
		"alerts_enabled":          {"1"},
	}
	post := httptest.NewRequest(http.MethodPost, "/panel/alerts/save", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, post)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "ربات هشدار باید توکنی جدا") {
		t.Fatalf("shared market bot token was not rejected: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAlertsTestPOSTSendsRealTestMessageOnlyOnExplicitRequest(t *testing.T) {
	var sends int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends++
		if r.Method != http.MethodPost || r.URL.Path != "/bot"+adminAlertTestToken+"/sendMessage" {
			t.Fatalf("unexpected Telegram request: %s %s", r.Method, r.URL.Path)
		}
		var payload struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.ChatID != "@ops_alerts" || !strings.Contains(payload.Text, "اتصال ربات هشدار") {
			t.Fatalf("unexpected test message payload: %#v", payload)
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":88}}`)
	}))
	defer upstream.Close()

	server := newTestServer(t, "/panel")
	server.telegramClient = telegram.NewClient(upstream.Client(), upstream.URL)
	if err := server.store.SaveSettings(context.Background(), map[string]string{
		"alerts_telegram_token":   adminAlertTestToken,
		"alerts_telegram_chat_id": "@ops_alerts",
	}); err != nil {
		t.Fatal(err)
	}
	cookie := loginAsAdmin(t, server)
	get := httptest.NewRequest(http.MethodGet, "/panel/alerts", nil)
	get.AddCookie(cookie)
	gr := httptest.NewRecorder()
	server.Handler().ServeHTTP(gr, get)
	form := url.Values{"csrf": {csrfFromHTML(t, gr.Body.String())}}
	post := httptest.NewRequest(http.MethodPost, "/panel/alerts/test", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, post)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/panel/alerts?result=tested" || sends != 1 {
		t.Fatalf("test send response=%d location=%q requests=%d body=%s", rec.Code, rec.Header().Get("Location"), sends, rec.Body.String())
	}
}
