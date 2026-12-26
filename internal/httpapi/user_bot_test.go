package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/userbot"
)

func TestUserBotSettingsPageAndConfigSaveUseAuthenticatedCSRFForms(t *testing.T) {
	server := newTestServer(t, "/panel")
	configPath := filepath.Join(t.TempDir(), "user-bot.env")
	manager := userbot.NewManager(
		server.store, configPath, filepath.Join(t.TempDir(), "user-bot.sqlite3"),
		marketdata.NewTSETMCClient(nil, ""),
	)
	server.SetUserBotManager(manager)

	cookie, csrf := loginTestAdmin(t, server)
	get := httptest.NewRequest(http.MethodGet, "/panel/user-bot/settings", nil)
	get.AddCookie(cookie)
	getResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(getResponse, get)
	if getResponse.Code != http.StatusOK || !strings.Contains(getResponse.Body.String(), "ربات مستقل کاربران تلگرام") {
		t.Fatalf("user-bot page status=%d body=%s", getResponse.Code, getResponse.Body.String())
	}
	if strings.Contains(getResponse.Body.String(), "abcdefGHIJKLMNOPQRSTUVWXYZ") {
		t.Fatal("user-bot token was exposed in HTML")
	}

	form := url.Values{
		"csrf": {csrf}, "token": {"123456:abcdefGHIJKLMNOPQRSTUVWXYZ_123456"},
		"required_channel": {"@market_channel"}, "join_url": {"https://t.me/market_channel"},
		"tsetmc_interval": {"45"}, "tsetmc_state_interval": {"60"}, "codal_interval": {"180"},
	}
	post := httptest.NewRequest(http.MethodPost, "/panel/user-bot/settings", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	postResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(postResponse, post)
	if postResponse.Code != http.StatusSeeOther || postResponse.Header().Get("Location") != "/panel/user-bot/settings?result=saved" {
		t.Fatalf("settings POST status=%d location=%q body=%s", postResponse.Code, postResponse.Header().Get("Location"), postResponse.Body.String())
	}
	saved, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "USER_BOT_TOKEN=") {
		t.Fatal("configuration file did not store the independent bot token")
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("configuration mode=%o, want 600", info.Mode().Perm())
	}

	noCSRF := httptest.NewRequest(http.MethodPost, "/panel/user-bot/service/enable", strings.NewReader(""))
	noCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noCSRF.AddCookie(cookie)
	noCSRFResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(noCSRFResponse, noCSRF)
	if noCSRFResponse.Code != http.StatusBadRequest {
		t.Fatalf("POST without CSRF status=%d, want 400", noCSRFResponse.Code)
	}
}

func TestUserBotServiceEnableAndDisablePersistAutostartState(t *testing.T) {
	server := newTestServer(t, "/panel")
	manager := userbot.NewManager(
		server.store, filepath.Join(t.TempDir(), "user-bot.env"),
		filepath.Join(t.TempDir(), "user-bot.sqlite3"), marketdata.NewTSETMCClient(nil, ""),
	)
	server.SetUserBotManager(manager)
	if _, err := manager.SaveConfig(userbot.ConfigInput{
		Token:           "123456:abcdefGHIJKLMNOPQRSTUVWXYZ_123456",
		RequiredChannel: "@market_channel", JoinURL: "https://t.me/market_channel",
	}); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginTestAdmin(t, server)

	for _, test := range []struct {
		action string
		want   bool
	}{
		{action: "enable", want: true},
		{action: "disable", want: false},
	} {
		form := url.Values{"csrf": {csrf}}
		req := httptest.NewRequest(http.MethodPost, "/panel/user-bot/service/"+test.action, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("%s status=%d body=%s", test.action, rec.Code, rec.Body.String())
		}
		status := manager.Status(req.Context())
		if status.Enabled != test.want {
			t.Fatalf("after %s enabled=%v, want %v", test.action, status.Enabled, test.want)
		}
	}
}

func TestUserBotManualBroadcastPageShowsIndependentQueueAndRequiresActiveService(t *testing.T) {
	server := newTestServer(t, "/panel")
	dbPath := filepath.Join(t.TempDir(), "user-bot.sqlite3")
	store, err := userbot.OpenStore(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertUser(context.Background(), userbot.User{TelegramUserID: 93001, ChatID: 93001}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	manager := userbot.NewManager(
		server.store, filepath.Join(t.TempDir(), "user-bot.env"), dbPath,
		marketdata.NewTSETMCClient(nil, ""),
	)
	if _, err := manager.SaveConfig(userbot.ConfigInput{
		Token:           "123456:manualBroadcastTestToken_123456",
		RequiredChannel: "@market_channel",
		JoinURL:         "https://t.me/market_channel",
	}); err != nil {
		t.Fatal(err)
	}
	server.SetUserBotManager(manager)
	cookie, csrf := loginTestAdmin(t, server)

	get := httptest.NewRequest(http.MethodGet, "/panel/user-bot/settings", nil)
	get.AddCookie(cookie)
	getResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(getResponse, get)
	if getResponse.Code != http.StatusOK ||
		!strings.Contains(getResponse.Body.String(), "ارسال پیام دستی به کاربران با عضویت تأییدنشده") ||
		!strings.Contains(getResponse.Body.String(), "تعداد گیرندگان فعلی") {
		t.Fatalf("manual broadcast admin page status=%d body=%s", getResponse.Code, getResponse.Body.String())
	}

	form := url.Values{"csrf": {csrf}, "manual_message": {"یادآوری عضویت"}}
	post := httptest.NewRequest(http.MethodPost, "/panel/user-bot/manual-broadcast", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	postResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(postResponse, post)
	if postResponse.Code != http.StatusBadRequest ||
		!strings.Contains(postResponse.Body.String(), "ابتدا سرویس ربات کاربران را روشن کن") {
		t.Fatalf("manual broadcast POST while service inactive status=%d body=%s", postResponse.Code, postResponse.Body.String())
	}
}
