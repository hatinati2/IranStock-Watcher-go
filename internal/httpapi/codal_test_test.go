package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

func TestCodalTestChecksUniqueSymbolsAndDoesNotPersistReports(t *testing.T) {
	server := newTestServer(t, "/panel")
	ctx := context.Background()
	if err := server.store.SaveSettings(ctx, map[string]string{
		"start_date": "1405/10/04",
	}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []storage.WatchItem{
		{InstrumentCode: "12345678901234567", Symbol: "فولاد", Name: "فولاد مبارکه"},
		{InstrumentCode: "12345678901234568", Symbol: "فولاد", Name: "فولاد مبارکه"},
		{InstrumentCode: "12345678901234569", Symbol: "وبملت", Name: "بانک ملت"},
	} {
		if _, err := server.store.AddWatchItem(ctx, item); err != nil {
			t.Fatal(err)
		}
	}

	calls := make(map[string]int)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		symbol := r.URL.Query().Get("Symbol")
		if r.URL.Query().Get("PageNumber") != "1" ||
			r.URL.Query().Get("FromDate") != "1405/10/04" ||
			r.URL.Query().Get("ToDate") == "" {
			http.Error(w, "unexpected Codal query", http.StatusBadRequest)
			return
		}
		calls[symbol]++
		var letters []map[string]any
		switch symbol {
		case "فولاد":
			letters = []map[string]any{
				{"TracingNo": "F-1", "Symbol": "فولاد", "Title": "گزارش جدید", "PublishDateTime": "2026-12-25T09:00:00"},
				{"TracingNo": "F-2", "Symbol": "فولاد", "Title": "گزارش قدیمی", "PublishDateTime": "2026-12-24T09:00:00"},
				{"TracingNo": "F-3", "Symbol": "وبملت", "Title": "نماد دیگر", "PublishDateTime": "2026-12-25T09:00:00"},
			}
		case "وبملت":
			letters = []map[string]any{
				{"TracingNo": "W-1", "Symbol": "وبملت", "Title": "گزارش بانک", "PublishDateTime": "2026-12-25T10:00:00"},
			}
		default:
			http.Error(w, "unexpected symbol", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Total": len(letters), "Page": 1, "Letters": letters})
	}))
	defer upstream.Close()
	server.SetCodalClient(marketdata.NewCodalClient(upstream.Client(), upstream.URL+"/search"))

	loginGet := httptest.NewRequest(http.MethodGet, "/panel/login", nil)
	loginGetResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(loginGetResponse, loginGet)
	if loginGetResponse.Code != http.StatusOK {
		t.Fatalf("login GET status = %d", loginGetResponse.Code)
	}
	anonymousCookie := loginGetResponse.Result().Cookies()[0]
	loginForm := url.Values{
		"csrf":     {csrfFromHTML(t, loginGetResponse.Body.String())},
		"username": {"admin"},
		"password": {"correct password"},
	}
	loginPost := httptest.NewRequest(http.MethodPost, "/panel/login", strings.NewReader(loginForm.Encode()))
	loginPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginPost.AddCookie(anonymousCookie)
	loginPostResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(loginPostResponse, loginPost)
	if loginPostResponse.Code != http.StatusSeeOther {
		t.Fatalf("login POST status = %d, body=%s", loginPostResponse.Code, loginPostResponse.Body.String())
	}
	authCookie := loginPostResponse.Result().Cookies()[0]

	settingsGet := httptest.NewRequest(http.MethodGet, "/panel/settings", nil)
	settingsGet.AddCookie(authCookie)
	settingsGetResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(settingsGetResponse, settingsGet)
	if settingsGetResponse.Code != http.StatusOK {
		t.Fatalf("settings GET status = %d, body=%s", settingsGetResponse.Code, settingsGetResponse.Body.String())
	}
	csrf := csrfFromHTML(t, settingsGetResponse.Body.String())
	postForm := url.Values{"csrf": {csrf}}
	testPost := httptest.NewRequest(http.MethodPost, "/panel/test/codal", strings.NewReader(postForm.Encode()))
	testPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	testPost.AddCookie(authCookie)
	testPostResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(testPostResponse, testPost)
	if testPostResponse.Code != http.StatusSeeOther {
		t.Fatalf("Codal test POST status = %d, body=%s", testPostResponse.Code, testPostResponse.Body.String())
	}
	location, err := url.Parse(testPostResponse.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if location.Path != "/panel/settings" || location.Query().Get("codal_test_success") == "" {
		t.Fatalf("Codal test redirect = %q", testPostResponse.Header().Get("Location"))
	}

	settingsAfter := httptest.NewRequest(http.MethodGet, location.RequestURI(), nil)
	settingsAfter.AddCookie(authCookie)
	settingsAfterResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(settingsAfterResponse, settingsAfter)
	if settingsAfterResponse.Code != http.StatusOK {
		t.Fatalf("settings after Codal test status = %d", settingsAfterResponse.Code)
	}
	body := settingsAfterResponse.Body.String()
	if !strings.Contains(body, "آزمایش کدال انجام شد") ||
		!strings.Contains(body, "فولاد: 1 گزارش واجد تاریخ") ||
		!strings.Contains(body, "وبملت: 1 گزارش واجد تاریخ") {
		t.Fatalf("Codal test summary was not rendered: %s", body)
	}
	if calls["فولاد"] != 1 || calls["وبملت"] != 1 || len(calls) != 2 {
		t.Fatalf("Codal test requests = %#v; want one request per unique symbol", calls)
	}
	messages, err := server.store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 0 {
		t.Fatalf("Codal test persisted %d reports, want none", len(messages))
	}
}
