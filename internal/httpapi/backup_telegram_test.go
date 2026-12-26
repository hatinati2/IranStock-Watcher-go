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

const backupAdminBotToken = "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"

func TestBackupTelegramSavePersistsPrivateChannelAndNeverRendersToken(t *testing.T) {
	server := newTestServer(t, "/panel")
	cookie, csrf := loginTestAdmin(t, server)
	form := url.Values{
		"csrf": {csrf}, "bot_token": {backupAdminBotToken},
		"channel_id":       {"https://t.me/c/1234567890/8080"},
		"interval_minutes": {"30"}, "enabled": {"on"},
	}
	request := httptest.NewRequest(http.MethodPost, "/panel/full-backup/telegram/save", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/panel/backup?telegram=saved" {
		t.Fatalf("save response=%d location=%q body=%s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
	pageRequest := httptest.NewRequest(http.MethodGet, "/panel/backup", nil)
	pageRequest.AddCookie(cookie)
	page := httptest.NewRecorder()
	server.Handler().ServeHTTP(page, pageRequest)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "-1001234567890") ||
		!strings.Contains(page.Body.String(), `value="30"`) || strings.Contains(page.Body.String(), backupAdminBotToken) {
		t.Fatalf("backup page does not safely render saved config: status=%d body=%s", page.Code, page.Body.String())
	}
}

func TestBackupTelegramVerificationChecksBotMembershipAndSendsTestMessage(t *testing.T) {
	requests := []string{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/bot" + backupAdminBotToken + "/getMe":
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"id":987654321,"is_bot":true,"first_name":"Backup","username":"backup_bot"}}`)
		case "/bot" + backupAdminBotToken + "/getChatMember":
			if r.URL.Query().Get("chat_id") != "@backup_channel" || r.URL.Query().Get("user_id") != "987654321" {
				t.Errorf("unexpected getChatMember query: %v", r.URL.Query())
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"status":"administrator","can_post_messages":true}}`)
		case "/bot" + backupAdminBotToken + "/sendMessage":
			var payload struct {
				ChatID string `json:"chat_id"`
				Text   string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode message: %v", err)
			}
			if payload.ChatID != "@backup_channel" || payload.Text != "✅ اتصال ربات اختصاصی بک‌آپ به کانال مقصد تأیید شد." {
				t.Errorf("unexpected test message: %#v", payload)
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":88}}`)
		default:
			http.Error(w, "unexpected Telegram method", http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	server := newTestServer(t, "/panel")
	server.backupTelegram.SetClient(telegram.NewClient(upstream.Client(), upstream.URL))
	if err := server.backupTelegram.Save(url.Values{
		"bot_token": {backupAdminBotToken}, "channel_id": {"@backup_channel"}, "interval_minutes": {"60"},
	}); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginTestAdmin(t, server)
	form := url.Values{"csrf": {csrf}}
	request := httptest.NewRequest(http.MethodPost, "/panel/full-backup/telegram/test", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/panel/backup?telegram=tested" {
		t.Fatalf("test response=%d location=%q body=%s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
	if strings.Join(requests, ",") != "/bot"+backupAdminBotToken+"/getMe,/bot"+backupAdminBotToken+"/getChatMember,/bot"+backupAdminBotToken+"/sendMessage" {
		t.Fatalf("unexpected Telegram verification requests: %v", requests)
	}
	if strings.Contains(response.Body.String(), backupAdminBotToken) {
		t.Fatal("bot token leaked into response")
	}
}

func TestBackupTelegramVerificationRejectsNonAdminAndManualSendQueues(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/bot" + backupAdminBotToken + "/getMe":
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"id":987654321,"is_bot":true}}`)
		case "/bot" + backupAdminBotToken + "/getChatMember":
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"status":"member"}}`)
		default:
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	server := newTestServer(t, "/panel")
	server.backupTelegram.SetClient(telegram.NewClient(upstream.Client(), upstream.URL))
	if err := server.backupTelegram.Save(url.Values{
		"bot_token": {backupAdminBotToken}, "channel_id": {"@backup_channel"}, "interval_minutes": {"60"},
	}); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginTestAdmin(t, server)
	form := url.Values{"csrf": {csrf}}
	request := httptest.NewRequest(http.MethodPost, "/panel/full-backup/telegram/test", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "ربات در کانال مقصد مدیر نیست") {
		t.Fatalf("non-admin verification response=%d body=%s", response.Code, response.Body.String())
	}

	queue := httptest.NewRequest(http.MethodPost, "/panel/full-backup/telegram/send-now", strings.NewReader(form.Encode()))
	queue.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	queue.AddCookie(cookie)
	queued := httptest.NewRecorder()
	server.Handler().ServeHTTP(queued, queue)
	if queued.Code != http.StatusSeeOther || queued.Header().Get("Location") != "/panel/backup?telegram=queued" {
		t.Fatalf("queue response=%d location=%q body=%s", queued.Code, queued.Header().Get("Location"), queued.Body.String())
	}
	var flag bool
	if found, err := server.store.GetState(context.Background(), "full_backup_manual_requested", &flag); err != nil || !found || !flag {
		t.Fatalf("manual queue not persisted: found=%v value=%v err=%v", found, flag, err)
	}
}
