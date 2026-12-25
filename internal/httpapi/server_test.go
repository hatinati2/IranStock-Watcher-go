package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPRoutesUnderConfiguredBasePath(t *testing.T) {
	server, err := New("my-private-path/")
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}

	tests := []struct {
		name       string
		path       string
		wantStatus int
		wantBody   string
	}{
		{name: "panel root", path: "/my-private-path/", wantStatus: http.StatusOK, wantBody: "دیده‌بان بورس ایران"},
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
			if test.wantStatus == http.StatusOK && strings.HasPrefix(test.path, "/my-private-path/") {
				if test.path == "/my-private-path/" {
					if !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
						t.Fatalf("root content type = %q, want HTML", rec.Header().Get("Content-Type"))
					}
				} else {
					var payload map[string]any
					if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
						t.Fatalf("response is not valid JSON: %v", err)
					}
				}
			}
		})
	}
}

func TestBasePathWithoutTrailingSlashRedirects(t *testing.T) {
	server, err := New("/panel")
	if err != nil {
		t.Fatal(err)
	}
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
			if _, err := New(path); err == nil {
				t.Fatalf("New(%q) expected an error", path)
			}
		})
	}
}

func TestWebSocketUpgradeIsRejected(t *testing.T) {
	server, err := New("/panel")
	if err != nil {
		t.Fatal(err)
	}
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
	server, err := New("/panel")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/panel/healthz", nil)
	rec := httptest.NewRecorder()

	server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
}
