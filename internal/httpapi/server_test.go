package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

func newTestServer(t *testing.T, path string) *Server {
	t.Helper()
	store, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "iranstock.db"))
	if err != nil {
		t.Fatalf("open test storage: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close test storage: %v", err)
		}
	})
	server, err := New(path, store, testAuthConfig())
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}
	return server
}

func testAuthConfig() AuthConfig {
	return AuthConfig{
		AdminUser:         "admin",
		AdminPasswordHash: "pbkdf2:sha256:1000$c2FsdC1mb3ItdGVzdA$ea2a46a40bae1934b62177e39d7ed83612f46b20d01b0e4c4552fc0fee95455e",
		SessionSecret:     "0123456789abcdef0123456789abcdef",
	}
}

func csrfFromHTML(t *testing.T, body string) string {
	t.Helper()
	match := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatalf("CSRF token not found in HTML: %s", body)
	}
	return match[1]
}

func loginTestAdmin(t *testing.T, server *Server) (*http.Cookie, string) {
	t.Helper()
	loginGet := httptest.NewRequest(http.MethodGet, "/panel/login", nil)
	loginGetResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(loginGetResponse, loginGet)
	if loginGetResponse.Code != http.StatusOK {
		t.Fatalf("login GET status = %d, want 200", loginGetResponse.Code)
	}
	anonymousCookie := loginGetResponse.Result().Cookies()[0]
	csrf := csrfFromHTML(t, loginGetResponse.Body.String())
	form := url.Values{"csrf": {csrf}, "username": {"admin"}, "password": {"correct password"}}
	loginPost := httptest.NewRequest(http.MethodPost, "/panel/login", strings.NewReader(form.Encode()))
	loginPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginPost.AddCookie(anonymousCookie)
	loginPostResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(loginPostResponse, loginPost)
	if loginPostResponse.Code != http.StatusSeeOther {
		t.Fatalf("login POST status = %d, want 303; body=%s", loginPostResponse.Code, loginPostResponse.Body.String())
	}
	authCookie := loginPostResponse.Result().Cookies()[0]
	dashboardRequest := httptest.NewRequest(http.MethodGet, "/panel/", nil)
	dashboardRequest.AddCookie(authCookie)
	dashboardResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(dashboardResponse, dashboardRequest)
	if dashboardResponse.Code != http.StatusOK {
		t.Fatalf("authenticated dashboard status = %d, want 200", dashboardResponse.Code)
	}
	csrf = csrfFromHTML(t, dashboardResponse.Body.String())
	return authCookie, csrf
}

type testMonitorControl struct {
	running bool
	starts  int
	stops   int
}

func (m *testMonitorControl) Start() bool {
	if m.running {
		return false
	}
	m.running = true
	m.starts++
	return true
}

func (m *testMonitorControl) Stop() {
	if m.running {
		m.running = false
		m.stops++
	}
}

func (m *testMonitorControl) Running() bool {
	return m.running
}

func TestHTTPRoutesUnderConfiguredBasePath(t *testing.T) {
	server := newTestServer(t, "my-private-path/")

	tests := []struct {
		name       string
		path       string
		wantStatus int
		wantBody   string
	}{
		{name: "panel root redirects to login", path: "/my-private-path/", wantStatus: http.StatusSeeOther, wantBody: ""},
		{name: "health", path: "/my-private-path/healthz", wantStatus: http.StatusOK, wantBody: `"status":"ok"`},
		{name: "ready", path: "/my-private-path/readyz", wantStatus: http.StatusOK, wantBody: `"status":"ready"`},
		{name: "info", path: "/my-private-path/api/v1/info", wantStatus: http.StatusOK, wantBody: `"transport":"HTTP"`},
		{name: "info transport scope", path: "/my-private-path/api/v1/info", wantStatus: http.StatusOK, wantBody: "This Go panel application does not expose WebSocket or proxy/tunnel transports."},
		{name: "outside base path", path: "/healthz", wantStatus: http.StatusNotFound, wantBody: ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, test.path, nil)
			rec := httptest.NewRecorder()
			server.Handler().ServeHTTP(rec, req)

			if rec.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, test.wantStatus)
			}
			if test.wantBody != "" && !strings.Contains(rec.Body.String(), test.wantBody) {
				t.Fatalf("body %q does not contain %q", rec.Body.String(), test.wantBody)
			}
			if test.path == "/my-private-path/" && rec.Header().Get("Location") != "/my-private-path/login" {
				t.Fatalf("root redirect Location = %q, want /my-private-path/login", rec.Header().Get("Location"))
			}
			if test.wantStatus == http.StatusOK && strings.HasPrefix(test.path, "/my-private-path/") && test.path != "/my-private-path/" {
				var payload map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
					t.Fatalf("response is not valid JSON: %v", err)
				}
			}
		})
	}
}

func TestReadyEndpointReportsSQLiteStorage(t *testing.T) {
	server := newTestServer(t, "/panel")
	req := httptest.NewRequest(http.MethodGet, "/panel/readyz", nil)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"storage":"sqlite"`) {
		t.Fatalf("ready response does not report SQLite storage: %s", rec.Body.String())
	}
}

func TestBasePathWithoutTrailingSlashRedirects(t *testing.T) {
	server := newTestServer(t, "/panel")
	req := httptest.NewRequest(http.MethodGet, "/panel", nil)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusPermanentRedirect)
	}
	if got := rec.Header().Get("Location"); got != "/panel/" {
		t.Fatalf("Location = %q, want /panel/", got)
	}
}

func TestInvalidBasePathsAreRejected(t *testing.T) {
	for _, path := range []string{"/", "/foo//bar", "/foo/../bar", "/foo?x=1", "/foo bar", "//foo"} {
		t.Run(path, func(t *testing.T) {
			if _, err := New(path, nil, testAuthConfig()); err == nil {
				t.Fatalf("New(%q) expected an error", path)
			}
		})
	}
}

func TestWebSocketUpgradeIsRejected(t *testing.T) {
	server := newTestServer(t, "/panel")
	req := httptest.NewRequest(http.MethodGet, "/panel/healthz", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")

	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUpgradeRequired)
	}
}

func TestUnsupportedMethod(t *testing.T) {
	server := newTestServer(t, "/panel")
	req := httptest.NewRequest(http.MethodPut, "/panel/healthz", nil)
	rec := httptest.NewRecorder()

	server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
}

func TestLoginDashboardAndLogout(t *testing.T) {
	server := newTestServer(t, "/panel")

	loginRequest := httptest.NewRequest(http.MethodGet, "/panel/login", nil)
	loginResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(loginResponse, loginRequest)
	if loginResponse.Code != http.StatusOK {
		t.Fatalf("login GET status = %d, want 200", loginResponse.Code)
	}
	initialCookie := loginResponse.Result().Cookies()[0]
	if !initialCookie.HttpOnly || initialCookie.Secure || initialCookie.SameSite != http.SameSiteStrictMode || initialCookie.Path != "/panel" {
		t.Fatalf("login cookie security attributes are incorrect: %#v", initialCookie)
	}
	csrf := csrfFromHTML(t, loginResponse.Body.String())

	form := url.Values{
		"csrf":     {csrf},
		"username": {"admin"},
		"password": {"correct password"},
	}
	post := httptest.NewRequest(http.MethodPost, "/panel/login", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(initialCookie)
	postResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(postResponse, post)
	if postResponse.Code != http.StatusSeeOther {
		t.Fatalf("login POST status = %d, want 303; body=%s", postResponse.Code, postResponse.Body.String())
	}
	if postResponse.Header().Get("Location") != "/panel/" {
		t.Fatalf("login redirect = %q, want /panel/", postResponse.Header().Get("Location"))
	}
	authCookie := postResponse.Result().Cookies()[0]
	if authCookie.Value == initialCookie.Value {
		t.Fatal("session ID was not rotated after login")
	}

	dashboardRequest := httptest.NewRequest(http.MethodGet, "/panel/", nil)
	dashboardRequest.AddCookie(authCookie)
	dashboardResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(dashboardResponse, dashboardRequest)
	if dashboardResponse.Code != http.StatusOK {
		t.Fatalf("dashboard status = %d, want 200; body=%s", dashboardResponse.Code, dashboardResponse.Body.String())
	}
	if !strings.Contains(dashboardResponse.Body.String(), "خوش آمدید، admin") {
		t.Fatalf("dashboard did not render authenticated user: %s", dashboardResponse.Body.String())
	}
	logoutCSRF := csrfFromHTML(t, dashboardResponse.Body.String())

	logoutForm := url.Values{"csrf": {logoutCSRF}}
	logoutRequest := httptest.NewRequest(http.MethodPost, "/panel/logout", strings.NewReader(logoutForm.Encode()))
	logoutRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	logoutRequest.AddCookie(authCookie)
	logoutResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(logoutResponse, logoutRequest)
	if logoutResponse.Code != http.StatusSeeOther || logoutResponse.Header().Get("Location") != "/panel/login" {
		t.Fatalf("logout response = %d %q, want redirect to login", logoutResponse.Code, logoutResponse.Header().Get("Location"))
	}
	cleared := logoutResponse.Result().Cookies()[0]
	if cleared.MaxAge != -1 {
		t.Fatalf("logout did not expire session cookie: %#v", cleared)
	}

	afterLogout := httptest.NewRequest(http.MethodGet, "/panel/", nil)
	afterLogout.AddCookie(authCookie)
	afterLogoutResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(afterLogoutResponse, afterLogout)
	if afterLogoutResponse.Code != http.StatusSeeOther || afterLogoutResponse.Header().Get("Location") != "/panel/login" {
		t.Fatalf("authenticated cookie remained valid after logout: %d %q", afterLogoutResponse.Code, afterLogoutResponse.Header().Get("Location"))
	}
}

func TestLoginRejectsMissingCSRFTokens(t *testing.T) {
	server := newTestServer(t, "/panel")
	loginRequest := httptest.NewRequest(http.MethodGet, "/panel/login", nil)
	loginResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(loginResponse, loginRequest)
	cookie := loginResponse.Result().Cookies()[0]

	post := httptest.NewRequest(http.MethodPost, "/panel/login", strings.NewReader("username=admin&password=correct+password"))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, post)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("POST without CSRF status = %d, want 400", response.Code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	server := newTestServer(t, "/panel")
	loginRequest := httptest.NewRequest(http.MethodGet, "/panel/login", nil)
	loginResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(loginResponse, loginRequest)
	cookie := loginResponse.Result().Cookies()[0]
	csrf := csrfFromHTML(t, loginResponse.Body.String())

	for i := 0; i < 5; i++ {
		form := url.Values{"csrf": {csrf}, "username": {"admin"}, "password": {"wrong password"}}
		post := httptest.NewRequest(http.MethodPost, "/panel/login", strings.NewReader(form.Encode()))
		post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		post.AddCookie(cookie)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, post)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("failed login %d status = %d, want 401", i+1, response.Code)
		}
	}
	form := url.Values{"csrf": {csrf}, "username": {"admin"}, "password": {"wrong password"}}
	post := httptest.NewRequest(http.MethodPost, "/panel/login", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, post)
	if response.Code != http.StatusTooManyRequests {
		t.Fatalf("sixth login attempt status = %d, want 429", response.Code)
	}
}

func loginAsAdmin(t *testing.T, server *Server) *http.Cookie {
	t.Helper()

	loginURL := server.basePath + "/login"
	get := httptest.NewRequest(http.MethodGet, loginURL, nil)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, get)

	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("no anonymous session cookie")
	}
	cookie := cookies[0]
	token := csrfFromHTML(t, rec.Body.String())
	form := url.Values{"csrf": {token}, "username": {"admin"}, "password": {"correct password"}}

	post := httptest.NewRequest(http.MethodPost, loginURL, strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	postRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(postRec, post)
	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("login status %d: %s", postRec.Code, postRec.Body.String())
	}
	issued := postRec.Result().Cookies()
	if len(issued) == 0 {
		t.Fatal("no authenticated cookie")
	}
	return issued[0]
}

func TestAdminSettingsSaveAndSecretPreservation(t *testing.T) {
	server := newTestServer(t, "/panel")
	ctx := context.Background()
	secrets := map[string]string{
		"telegram_token":      "123456:secret-token",
		"telegram_api_hash":   "secret-api-hash",
		"telegram_proxy":      "socks5://user:pass@example.invalid:1080",
		"telegram_proxy_pool": "proxy-one-secret",
	}
	if err := server.store.SaveSettings(ctx, secrets); err != nil {
		t.Fatal(err)
	}

	cookie := loginAsAdmin(t, server)
	get := httptest.NewRequest(http.MethodGet, "/panel/settings", nil)
	get.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, get)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings GET %d", rec.Code)
	}
	for _, secret := range []string{
		"123456:secret-token",
		"secret-api-hash",
		"user:pass@example.invalid",
		"proxy-one-secret",
	} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("secret leaked: %s", secret)
		}
	}
	csrf := csrfFromHTML(t, rec.Body.String())
	form := url.Values{
		"csrf":                       {csrf},
		"start_date":                 {"1405/09/20"},
		"poll_interval":              {"90"},
		"codal_interval":             {"300"},
		"codal_enabled":              {"1"},
		"send_history":               {"1"},
		"include_keywords":           {"افزایش سرمایه\nمجمع"},
		"exclude_keywords":           {"لغو"},
		"telegram_chat_id":           {"12345"},
		"telegram_channel_id":        {"@main"},
		"telegram_tsetmc_channel_id": {"@market"},
		"telegram_codal_channel_id":  {"@codal"},
		"telegram_api_id":            {"123456"},
	}

	post := httptest.NewRequest(http.MethodPost, "/panel/settings", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	postRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(postRec, post)
	if postRec.Code != http.StatusSeeOther || postRec.Header().Get("Location") != "/panel/settings?saved=1" {
		t.Fatalf("settings post=%d %s %s", postRec.Code, postRec.Header().Get("Location"), postRec.Body.String())
	}

	got, err := server.store.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got["poll_interval"] != "90" || got["codal_interval"] != "300" ||
		got["codal_enabled"] != "1" || got["send_history"] != "1" {
		t.Fatalf("settings not saved: %#v", got)
	}
	for key, expected := range secrets {
		if got[key] != expected {
			t.Fatalf("blank secret inputs did not preserve %s", key)
		}
	}
}

func TestAdminSettingsCanClearSecretsAndRejectInvalidIntervals(t *testing.T) {
	server := newTestServer(t, "/panel")
	if err := server.store.SaveSettings(context.Background(), map[string]string{
		"telegram_token": "saved-token",
	}); err != nil {
		t.Fatal(err)
	}

	cookie := loginAsAdmin(t, server)
	get := httptest.NewRequest(http.MethodGet, "/panel/settings", nil)
	get.AddCookie(cookie)
	gr := httptest.NewRecorder()
	server.Handler().ServeHTTP(gr, get)
	csrf := csrfFromHTML(t, gr.Body.String())

	invalid := url.Values{
		"csrf":           {csrf},
		"poll_interval":  {"1"},
		"codal_interval": {"120"},
	}
	bad := httptest.NewRequest(http.MethodPost, "/panel/settings", strings.NewReader(invalid.Encode()))
	bad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	bad.AddCookie(cookie)
	badRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(badRec, bad)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("bad interval status %d", badRec.Code)
	}

	clear := url.Values{
		"csrf":                 {csrf},
		"poll_interval":        {"45"},
		"codal_interval":       {"120"},
		"clear_telegram_token": {"1"},
	}
	req := httptest.NewRequest(http.MethodPost, "/panel/settings", strings.NewReader(clear.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	clearRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(clearRec, req)
	if clearRec.Code != http.StatusSeeOther {
		t.Fatalf("clear settings status %d body %s", clearRec.Code, clearRec.Body.String())
	}

	values, err := server.store.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if values["telegram_token"] != "" {
		t.Fatalf("token not cleared: %q", values["telegram_token"])
	}
}

func TestAdminWatchlistAddListAndDelete(t *testing.T) {
	server := newTestServer(t, "/panel")
	cookie := loginAsAdmin(t, server)

	get := httptest.NewRequest(http.MethodGet, "/panel/watchlist", nil)
	get.AddCookie(cookie)
	gr := httptest.NewRecorder()
	server.Handler().ServeHTTP(gr, get)
	csrf := csrfFromHTML(t, gr.Body.String())

	form := url.Values{
		"csrf":     {csrf},
		"ins_code": {"123456789012"},
		"symbol":   {"فولاد"},
		"name":     {"فولاد مبارکه"},
		"flow":     {"بورس"},
	}
	post := httptest.NewRequest(http.MethodPost, "/panel/watchlist/add", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	pr := httptest.NewRecorder()
	server.Handler().ServeHTTP(pr, post)
	if pr.Code != http.StatusSeeOther || pr.Header().Get("Location") != "/panel/watchlist?result=added" {
		t.Fatalf("add result %d %q %s", pr.Code, pr.Header().Get("Location"), pr.Body.String())
	}

	list := httptest.NewRequest(http.MethodGet, "/panel/watchlist", nil)
	list.AddCookie(cookie)
	lr := httptest.NewRecorder()
	server.Handler().ServeHTTP(lr, list)
	if !strings.Contains(lr.Body.String(), "فولاد مبارکه") {
		t.Fatalf("watchlist item missing: %s", lr.Body.String())
	}
	deleteCSRF := csrfFromHTML(t, lr.Body.String())
	deleteForm := url.Values{
		"csrf":     {deleteCSRF},
		"ins_code": {"123456789012"},
	}
	del := httptest.NewRequest(http.MethodPost, "/panel/watchlist/delete", strings.NewReader(deleteForm.Encode()))
	del.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	del.AddCookie(cookie)
	dr := httptest.NewRecorder()
	server.Handler().ServeHTTP(dr, del)
	if dr.Code != http.StatusSeeOther {
		t.Fatalf("delete status %d %s", dr.Code, dr.Body.String())
	}

	items, err := server.store.Watchlist(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("watchlist still has %d items", len(items))
	}
}

func TestMessagesPageRequiresAuthentication(t *testing.T) {
	server := newTestServer(t, "/panel")
	anonymous := httptest.NewRecorder()
	server.Handler().ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/panel/messages", nil))
	if anonymous.Code != http.StatusSeeOther || anonymous.Header().Get("Location") != "/panel/login" {
		t.Fatalf("anonymous messages route %d %q", anonymous.Code, anonymous.Header().Get("Location"))
	}

	cookie := loginAsAdmin(t, server)
	req := httptest.NewRequest(http.MethodGet, "/panel/messages", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "تاریخچه پیام‌ها") {
		t.Fatalf("messages page status %d", rec.Code)
	}
}

func TestTSETMCSymbolSearchAndAddToWatchlist(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/Instrument/GetInstrumentSearch/فولاد") {
			t.Fatalf("unexpected TSETMC request path: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"instrumentSearch":[
			{"insCode":"12345678901234567","lVal18AFC":"فولاد","lVal30":"فولاد مبارکه اصفهان","flowTitle":"بازار بورس"}
		]}`))
	}))
	defer upstream.Close()

	server := newTestServer(t, "/panel")
	server.tsetmc = marketdata.NewTSETMCClient(upstream.Client(), upstream.URL)
	cookie := loginAsAdmin(t, server)

	search := httptest.NewRequest(http.MethodGet, "/panel/symbols?q="+url.QueryEscape("فولاد"), nil)
	search.AddCookie(cookie)
	searchRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(searchRec, search)
	if searchRec.Code != http.StatusOK || !strings.Contains(searchRec.Body.String(), "فولاد مبارکه اصفهان") {
		t.Fatalf("symbol search page failed: status=%d body=%s", searchRec.Code, searchRec.Body.String())
	}

	csrf := csrfFromHTML(t, searchRec.Body.String())
	form := url.Values{
		"csrf":     {csrf},
		"ins_code": {"12345678901234567"},
		"symbol":   {"فولاد"},
		"name":     {"فولاد مبارکه اصفهان"},
		"flow":     {"بازار بورس"},
	}
	add := httptest.NewRequest(http.MethodPost, "/panel/watchlist/add", strings.NewReader(form.Encode()))
	add.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	add.AddCookie(cookie)
	addRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(addRec, add)
	if addRec.Code != http.StatusSeeOther {
		t.Fatalf("add from search result failed: status=%d body=%s", addRec.Code, addRec.Body.String())
	}
	items, err := server.store.Watchlist(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Symbol != "فولاد" || items[0].InstrumentCode != "12345678901234567" {
		t.Fatalf("unexpected watchlist after adding search result: %#v", items)
	}
}

func TestCodalPageSearchesAndRestrictsExternalLinks(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/search/v2/q" || r.URL.Query().Get("Symbol") != "وبملت" ||
			r.URL.Query().Get("PageNumber") != "1" || r.URL.Query().Get("search") != "true" {
			t.Fatalf("unexpected Codal endpoint/query: %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"Total":21,"Page":1,"Letters":[
			{"TracingNo":1278431,"Symbol":"وبملت","CompanyName":"بانک ملت","Title":"گزارش فعالیت ماهانه","LetterCode":"ن-۱۰","PublishDateTime":"۱۴۰۳/۰۹/۱۴","SentDateTime":"۱۴۰۳/۰۹/۱۳","Url":"/Reports/Decision.aspx?LetterSerial=abc","PdfUrl":"DownloadFile.aspx?hs=abc","ExcelUrl":"HTTPS://WWW.CODAL.IR/DownloadFile.aspx?type=xls","AttachmentUrl":"Attachments/monthly.xlsx"},
			{"TracingNo":1278432,"Symbol":"وبملت","CompanyName":"بانک ملت","Title":"لینک نامعتبر","LetterCode":"ن-۱۱","PublishDateTime":"۱۴۰۳/۰۹/۱۵","Url":"https://evil.example/attack","AttachmentUrl":"https://www.codal.ir@evil.example/attack"}
		]}`))
	}))
	defer upstream.Close()

	server := newTestServer(t, "/panel")
	server.codal = marketdata.NewCodalClient(upstream.Client(), upstream.URL+"/api/search/v2/q")
	cookie := loginAsAdmin(t, server)
	req := httptest.NewRequest(http.MethodGet, "/panel/codal?symbol="+url.QueryEscape("وبملت"), nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "گزارش فعالیت ماهانه") {
		t.Fatalf("Codal page failed: status=%d body=%s", rec.Code, body)
	}
	for _, expected := range []string{
		"https://www.codal.ir/Reports/Decision.aspx?LetterSerial=abc",
		"https://www.codal.ir/",
		"تاریخ ارسال: ۱۴۰۳/۰۹/۱۳",
		"شناسه پیگیری:",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("expected Codal field/link %q was not rendered: %s", expected, body)
		}
	}
	for _, hidden := range []string{
		"evil.example",
		"codal.ir@",
		"DownloadFile.aspx",
		"Attachments/monthly.xlsx",
		"دریافت PDF",
		"دریافت Excel",
		"دریافت فایل پیوست",
	} {
		if strings.Contains(body, hidden) {
			t.Fatalf("unexpected external/attachment content %q was rendered: %s", hidden, body)
		}
	}
	if !strings.Contains(body, "صفحه بعد") {
		t.Fatalf("pagination link was not rendered: %s", body)
	}
}

func TestMarketDataPagesRequireAuthentication(t *testing.T) {
	server := newTestServer(t, "/panel")
	for _, path := range []string{"/panel/symbols", "/panel/codal"} {
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/panel/login" {
			t.Fatalf("anonymous %s request = %d %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestDashboardMonitorStartStopPersistsState(t *testing.T) {
	server := newTestServer(t, "/panel")
	monitor := &testMonitorControl{}
	server.SetMonitorControl(monitor)
	if _, err := server.store.AddWatchItem(context.Background(), storage.WatchItem{
		InstrumentCode: "12345", Symbol: "فولاد",
	}); err != nil {
		t.Fatalf("add watch item: %v", err)
	}
	cookie, csrf := loginTestAdmin(t, server)

	startForm := url.Values{"csrf": {csrf}}
	startRequest := httptest.NewRequest(http.MethodPost, "/panel/start", strings.NewReader(startForm.Encode()))
	startRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	startRequest.AddCookie(cookie)
	startResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(startResponse, startRequest)
	if startResponse.Code != http.StatusSeeOther || startResponse.Header().Get("Location") != "/panel/?monitor=started" {
		t.Fatalf("start response = %d %q, want redirect after start", startResponse.Code, startResponse.Header().Get("Location"))
	}
	var enabled bool
	found, err := server.store.GetState(context.Background(), "monitor_enabled", &enabled)
	if err != nil || !found || !enabled || !monitor.Running() || monitor.starts != 1 {
		t.Fatalf("monitor start state found=%v enabled=%v running=%v starts=%d err=%v", found, enabled, monitor.Running(), monitor.starts, err)
	}

	stopForm := url.Values{"csrf": {csrf}}
	stopRequest := httptest.NewRequest(http.MethodPost, "/panel/stop", strings.NewReader(stopForm.Encode()))
	stopRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	stopRequest.AddCookie(cookie)
	stopResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(stopResponse, stopRequest)
	if stopResponse.Code != http.StatusSeeOther || stopResponse.Header().Get("Location") != "/panel/?monitor=stopped" {
		t.Fatalf("stop response = %d %q, want redirect after stop", stopResponse.Code, stopResponse.Header().Get("Location"))
	}
	found, err = server.store.GetState(context.Background(), "monitor_enabled", &enabled)
	if err != nil || !found || enabled || monitor.Running() || monitor.stops != 1 {
		t.Fatalf("monitor stop state found=%v enabled=%v running=%v stops=%d err=%v", found, enabled, monitor.Running(), monitor.stops, err)
	}
}

func TestDashboardMonitorStartRequiresWatchlist(t *testing.T) {
	server := newTestServer(t, "/panel")
	monitor := &testMonitorControl{}
	server.SetMonitorControl(monitor)
	cookie, csrf := loginTestAdmin(t, server)
	form := url.Values{"csrf": {csrf}}
	request := httptest.NewRequest(http.MethodPost, "/panel/start", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/panel/?monitor=empty" {
		t.Fatalf("start without watchlist = %d %q", response.Code, response.Header().Get("Location"))
	}
	var enabled bool
	if found, err := server.store.GetState(context.Background(), "monitor_enabled", &enabled); err != nil || found && enabled {
		t.Fatalf("monitor must remain disabled without watchlist: found=%v enabled=%v err=%v", found, enabled, err)
	}
	if monitor.starts != 0 || monitor.Running() {
		t.Fatalf("monitor unexpectedly started: %#v", monitor)
	}
}

func TestDashboardStatusAndMessagesAPIsMatchPythonKeys(t *testing.T) {
	server := newTestServer(t, "/panel")
	monitor := &testMonitorControl{running: true}
	server.SetMonitorControl(monitor)
	_, inserted, err := server.store.EnqueueMessage(context.Background(), storage.Message{
		Source: "codal", ExternalID: "external-1", Symbol: "فولاد",
		Title: "عنوان گزارش", PublishedAt: "1405/09/04 10:11:12",
		URL: "https://www.codal.ir/Report/1",
	}, []string{"-100123"})
	if err != nil || !inserted {
		t.Fatalf("enqueue dashboard message: inserted=%v err=%v", inserted, err)
	}
	if err := server.store.SetState(context.Background(), "telegram_last_error", "Telegram gateway unavailable"); err != nil {
		t.Fatalf("save Telegram last error: %v", err)
	}
	cookie, _ := loginTestAdmin(t, server)

	statusRequest := httptest.NewRequest(http.MethodGet, "/panel/api/status", nil)
	statusRequest.AddCookie(cookie)
	statusResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK {
		t.Fatalf("status API = %d; body=%s", statusResponse.Code, statusResponse.Body.String())
	}
	var status map[string]any
	if err := json.Unmarshal(statusResponse.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status API: %v", err)
	}
	for _, key := range []string{"running", "pending", "messages", "tsetmc_last_ok", "codal_last_ok", "tsetmc_error", "codal_error", "telegram_error"} {
		if _, ok := status[key]; !ok {
			t.Errorf("status API is missing Python-compatible key %q: %#v", key, status)
		}
	}
	if status["running"] != true || status["pending"] != float64(1) || status["messages"] != float64(1) {
		t.Fatalf("unexpected status values: %#v", status)
	}
	if status["telegram_error"] != "Telegram gateway unavailable" {
		t.Fatalf("telegram_error = %#v, want persisted worker error", status["telegram_error"])
	}

	messagesRequest := httptest.NewRequest(http.MethodGet, "/panel/api/messages", nil)
	messagesRequest.AddCookie(cookie)
	messagesResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(messagesResponse, messagesRequest)
	if messagesResponse.Code != http.StatusOK {
		t.Fatalf("messages API = %d; body=%s", messagesResponse.Code, messagesResponse.Body.String())
	}
	var messages []storage.Message
	if err := json.Unmarshal(messagesResponse.Body.Bytes(), &messages); err != nil {
		t.Fatalf("decode messages API: %v", err)
	}
	if len(messages) != 1 || messages[0].Source != "codal" || messages[0].URL != "https://www.codal.ir/Report/1" || messages[0].DeliveryStatus != "در صف ارسال" {
		t.Fatalf("unexpected messages API payload: %#v", messages)
	}
}

func TestDashboardServesSameOriginStatusScript(t *testing.T) {
	server := newTestServer(t, "/panel")
	request := httptest.NewRequest(http.MethodGet, "/panel/assets/dashboard.js", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("dashboard script response = %d %q", response.Code, response.Header().Get("Content-Type"))
	}
	if !strings.Contains(response.Body.String(), "/api/status") || !strings.Contains(response.Body.String(), "/api/messages") {
		t.Fatalf("dashboard script does not refresh status and messages: %s", response.Body.String())
	}
}
