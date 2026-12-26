package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/userbot"
)

func TestUserBotAdminPagesRequireAuthenticationAndRenderReadOnlyData(t *testing.T) {
	server := newTestServer(t, "/panel")
	dir := t.TempDir()
	userBotDB := filepath.Join(dir, "user-bot.sqlite3")
	manager := userbot.NewManager(server.store, filepath.Join(dir, "user-bot.env"), userBotDB, nil)
	server.SetUserBotManager(manager)

	ctx := context.Background()
	store, err := userbot.OpenStore(ctx, userBotDB)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertUser(ctx, userbot.User{
		TelegramUserID: 12345678, ChatID: 12345678, Username: "market_user", FirstName: "کاربر بازار",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMembership(ctx, 12345678, "@market_channel", "left", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, 12345678, userbot.Symbol{
		InsCode: "12345", Symbol: "فولاد", Name: "فولاد مبارکه", Flow: "بورس",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteStructuredLog(ctx, userbot.StructuredLog{
		Level: "ERROR", Component: "telegram_delivery", Event: "user-bot Telegram delivery failed",
		Result: "failed", UserID: "12345678", Details: map[string]any{"token": "admin-page-secret", "reason": "forbidden"},
	}); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/panel/user-bot/users", "/panel/user-bot/logs"} {
		anonymous := httptest.NewRecorder()
		server.Handler().ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, path, nil))
		if anonymous.Code != http.StatusSeeOther || anonymous.Header().Get("Location") != "/panel/login" {
			t.Fatalf("anonymous %s response = %d %q", path, anonymous.Code, anonymous.Header().Get("Location"))
		}
	}
	cookie := loginAsAdmin(t, server)

	usersRequest := httptest.NewRequest(http.MethodGet, "/panel/user-bot/users?q="+url.QueryEscape("فولاد"), nil)
	usersRequest.AddCookie(cookie)
	usersResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(usersResponse, usersRequest)
	usersBody := usersResponse.Body.String()
	if usersResponse.Code != http.StatusOK || !strings.Contains(usersBody, "کاربر بازار") ||
		!strings.Contains(usersBody, "فولاد مبارکه") || !strings.Contains(usersBody, "12345678") {
		t.Fatalf("user admin page failed: status=%d body=%s", usersResponse.Code, usersBody)
	}
	if strings.Contains(usersBody, "method=\"post\"") {
		t.Fatalf("user admin page must remain read-only: %s", usersBody)
	}

	logsRequest := httptest.NewRequest(http.MethodGet, "/panel/user-bot/logs?level=ERROR&component=telegram&q=forbidden", nil)
	logsRequest.AddCookie(cookie)
	logsResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(logsResponse, logsRequest)
	logsBody := logsResponse.Body.String()
	if logsResponse.Code != http.StatusOK || !strings.Contains(logsBody, "***5678") ||
		!strings.Contains(logsBody, "[REDACTED]") || strings.Contains(logsBody, "admin-page-secret") {
		t.Fatalf("user-bot logs page failed privacy/filter checks: status=%d body=%s", logsResponse.Code, logsBody)
	}
	if logsResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("logs page cache control = %q, want no-store", logsResponse.Header().Get("Cache-Control"))
	}
}
