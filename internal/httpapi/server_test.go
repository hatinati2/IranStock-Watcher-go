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
