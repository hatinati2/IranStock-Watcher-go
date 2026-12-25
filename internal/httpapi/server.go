package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

const serviceName = "iranstock-watcher-go"

type Server struct {
	mux      *http.ServeMux
	basePath string
	store    *storage.Store
}

type response struct {
	Service   string `json:"service"`
	Status    string `json:"status"`
	Transport string `json:"transport,omitempty"`
	Storage   string `json:"storage,omitempty"`
	Message   string `json:"message,omitempty"`
}

func New(configuredPath string, store *storage.Store) (*Server, error) {
	basePath, err := normalizeBasePath(configuredPath)
	if err != nil {
		return nil, err
	}

	s := &Server{
		mux:      http.NewServeMux(),
		basePath: basePath,
		store:    store,
	}

	s.mux.HandleFunc("GET "+basePath+"/{$}", s.root)
	s.mux.HandleFunc("GET "+basePath+"/healthz", s.health)
	s.mux.HandleFunc("GET "+basePath+"/readyz", s.ready)
	s.mux.HandleFunc("GET "+basePath+"/api/v1/info", s.info)

	return s, nil
}

func normalizeBasePath(value string) (string, error) {
	path := strings.TrimSpace(value)
	if path == "" {
		path = "/iranstock"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	path = strings.TrimRight(path, "/")
	if path == "" || path == "/" {
		return "", errors.New("PANEL_PATH must be a non-root URL path, for example /iranstock")
	}

	for _, segment := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", errors.New("PANEL_PATH contains an invalid path segment")
		}
		for _, r := range segment {
			valid := (r >= 'a' && r <= 'z') ||
				(r >= 'A' && r <= 'Z') ||
				(r >= '0' && r <= '9') ||
				r == '-' || r == '_' || r == '.' || r == '~'
			if !valid {
				return "", errors.New("PANEL_PATH may contain only ASCII letters, numbers, dot, dash, underscore and tilde")
			}
		}
	}

	return path, nil
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// WebSocket is an HTTP Upgrade mechanism, but it is explicitly outside
		// this project's transport policy.
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
			writeJSON(w, http.StatusUpgradeRequired, response{
				Service: serviceName,
				Status:  "rejected",
				Message: "WebSocket is not supported; use HTTP.",
			})
			return
		}

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")

		if r.URL.Path == s.basePath {
			http.Redirect(w, r, s.basePath+"/", http.StatusPermanentRedirect)
			return
		}

		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) root(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`<!doctype html>
<html lang="fa" dir="rtl">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>دیده‌بان بورس ایران</title>
<style>
:root{color-scheme:light}body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f3f5f8;color:#182230;font-family:Tahoma,Arial,sans-serif}
main{width:min(560px,calc(100% - 40px));box-sizing:border-box;padding:32px;border:1px solid #e1e6ed;border-radius:16px;background:white;box-shadow:0 12px 36px #172b4d12}
h1{font-size:24px;margin:0 0 14px}p{line-height:2;color:#566273}.status{display:inline-block;padding:6px 12px;border-radius:999px;background:#e8f7ee;color:#17663a;font-size:13px}
small{color:#7a8492}
</style>
</head>
<body>
<main>
<span class="status">سرویس HTTP فعال است</span>
<h1>دیده‌بان بورس ایران</h1>
<p>زیرساخت نسخه Go و پایگاه داده محلی با موفقیت راه‌اندازی شده‌اند. رابط کامل پنل مدیریتی و قابلیت‌های پایش بازار هنوز در دست توسعه هستند.</p>
<small>ارتباط این سرویس فقط از طریق HTTP انجام می‌شود.</small>
</main>
</body>
</html>`))
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, response{
		Service: serviceName,
		Status:  "ok",
	})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, response{
			Service: serviceName,
			Status:  "not_ready",
			Message: "SQLite storage is not configured.",
		})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, response{
			Service: serviceName,
			Status:  "not_ready",
			Message: "SQLite storage is unavailable.",
		})
		return
	}
	writeJSON(w, http.StatusOK, response{
		Service: serviceName,
		Status:  "ready",
		Storage: "sqlite",
	})
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, response{
		Service:   serviceName,
		Status:    "ok",
		Transport: "HTTP",
		Storage:   "sqlite",
		Message:   "WebSocket and non-HTTP transports are disabled.",
	})
}

func writeJSON(w http.ResponseWriter, status int, value response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
