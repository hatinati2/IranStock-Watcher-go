package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/backuptelegram"
	"github.com/hatinati2/IranStock-Watcher-go/internal/compatbackup"
	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	"github.com/hatinati2/IranStock-Watcher-go/internal/telegram"
	"github.com/hatinati2/IranStock-Watcher-go/internal/userbot"
)

const serviceName = "iranstock-watcher-go"

type MonitorControl interface {
	Start() bool
	Stop()
	Running() bool
}

type Server struct {
	mux            *http.ServeMux
	basePath       string
	store          *storage.Store
	authConfig     AuthConfig
	sessions       *sessionStore
	loginLimiter   *loginLimiter
	tsetmc         *marketdata.TSETMCClient
	codal          *marketdata.CodalClient
	brsapi         *marketdata.BrsAPIClient
	telegramClient *telegram.Client
	backupTelegram *backuptelegram.Manager
	backupConfig   compatbackup.Config
	monitor        MonitorControl
	userBot        *userbot.Manager
}

type response struct {
	Service   string `json:"service"`
	Status    string `json:"status"`
	Transport string `json:"transport,omitempty"`
	Storage   string `json:"storage,omitempty"`
	Message   string `json:"message,omitempty"`
}

func New(configuredPath string, store *storage.Store, authConfig AuthConfig) (*Server, error) {
	basePath, err := normalizeBasePath(configuredPath)
	if err != nil {
		return nil, err
	}
	if err := validateAuthConfig(authConfig); err != nil {
		return nil, err
	}

	backupConfig := compatbackup.ConfigFromEnvironment(store.DatabasePath())
	backupConfig.CurrentEnv["PANEL_PATH"] = basePath
	backupConfig.CurrentEnv["ADMIN_USER"] = authConfig.AdminUser
	backupConfig.CurrentEnv["ADMIN_PASSWORD_HASH"] = authConfig.AdminPasswordHash
	backupConfig.CurrentEnv["SESSION_SECRET"] = authConfig.SessionSecret
	s := &Server{
		backupConfig:   backupConfig,
		mux:            http.NewServeMux(),
		basePath:       basePath,
		store:          store,
		authConfig:     authConfig,
		sessions:       newSessionStore([]byte(authConfig.SessionSecret), basePath),
		loginLimiter:   newLoginLimiter(),
		tsetmc:         marketdata.NewTSETMCClient(nil, ""),
		codal:          marketdata.NewCodalClient(nil, ""),
		brsapi:         marketdata.NewBrsAPIClient(nil, ""),
		telegramClient: telegram.NewClient(nil, ""),
		backupTelegram: backuptelegram.NewManager(store, backupConfig, telegram.NewClientWithTimeout(nil, "", 5*time.Minute), nil),
	}

	s.mux.HandleFunc("GET "+basePath+"/{$}", s.root)
	s.mux.HandleFunc("GET "+basePath+"/login", s.loginGET)
	s.mux.HandleFunc("POST "+basePath+"/login", s.loginPOST)
	s.mux.HandleFunc("POST "+basePath+"/logout", s.logoutPOST)
	s.mux.HandleFunc("GET "+basePath+"/settings", s.settingsGET)
	s.mux.HandleFunc("POST "+basePath+"/settings", s.settingsPOST)
	s.mux.HandleFunc("GET "+basePath+"/api-providers", s.apiProvidersGET)
	s.mux.HandleFunc("POST "+basePath+"/api-providers/save", s.apiProvidersSavePOST)
	s.mux.HandleFunc("POST "+basePath+"/api-providers/test/brsapi", s.apiProvidersTestBrsAPIPOST)
	s.mux.HandleFunc("GET "+basePath+"/api/jalali-calendar", s.jalaliCalendarGET)
	s.mux.HandleFunc("GET "+basePath+"/api/symbol-search", s.symbolSearchAPIGet)
	s.mux.HandleFunc("GET "+basePath+"/backup", s.backupGET)
	s.mux.HandleFunc("GET "+basePath+"/full-backup", s.backupGET)
	s.mux.HandleFunc("GET "+basePath+"/full-backup/download", s.backupExportGET)
	s.mux.HandleFunc("POST "+basePath+"/full-backup/restore", s.backupImportPOST)
	s.mux.HandleFunc("POST "+basePath+"/full-backup/telegram/save", s.backupTelegramSavePOST)
	s.mux.HandleFunc("POST "+basePath+"/full-backup/telegram/test", s.backupTelegramTestPOST)
	s.mux.HandleFunc("POST "+basePath+"/full-backup/telegram/send-now", s.backupTelegramSendNowPOST)
	s.mux.HandleFunc("GET "+basePath+"/backup/export", s.backupExportGET)
	s.mux.HandleFunc("POST "+basePath+"/backup/import", s.backupImportPOST)
	s.mux.HandleFunc("GET "+basePath+"/backup/restore-script", s.backupRestoreScriptGET)
	s.mux.HandleFunc("POST "+basePath+"/settings/telegram/test", s.telegramTestPOST)
	s.mux.HandleFunc("POST "+basePath+"/test/telegram", s.telegramSendTestPOST)
	s.mux.HandleFunc("POST "+basePath+"/test/codal", s.codalTestPOST)
	s.mux.HandleFunc("GET "+basePath+"/alerts", s.alertsGET)

	s.mux.HandleFunc("GET "+basePath+"/user-bot/settings", s.userBotSettingsGET)
	s.mux.HandleFunc("GET "+basePath+"/user-bot/backup", s.userBotBackupGET)
	s.mux.HandleFunc("POST "+basePath+"/user-bot/restore", s.userBotRestorePOST)
	s.mux.HandleFunc("GET "+basePath+"/user-bot/users", s.userBotUsersGET)
	s.mux.HandleFunc("GET "+basePath+"/user-bot/logs", s.userBotLogsGET)
	s.mux.HandleFunc("POST "+basePath+"/user-bot/settings", s.userBotSettingsPOST)
	s.mux.HandleFunc("POST "+basePath+"/user-bot/test", s.userBotTestPOST)
	s.mux.HandleFunc("POST "+basePath+"/user-bot/manual-broadcast", s.userBotManualBroadcastPOST)
	s.mux.HandleFunc("POST "+basePath+"/user-bot/service/{action}", s.userBotServicePOST)
	s.mux.HandleFunc("POST "+basePath+"/alerts/save", s.alertsSavePOST)
	s.mux.HandleFunc("POST "+basePath+"/alerts/test", s.alertsTestPOST)
	s.mux.HandleFunc("GET "+basePath+"/watchlist", s.watchlistGET)
	s.mux.HandleFunc("POST "+basePath+"/watchlist/add", s.watchlistAddPOST)
	s.mux.HandleFunc("POST "+basePath+"/watchlist/delete", s.watchlistDeletePOST)
	s.mux.HandleFunc("GET "+basePath+"/messages", s.messagesGET)
	s.mux.HandleFunc("POST "+basePath+"/messages/retry", s.messagesRetryPOST)
	s.mux.HandleFunc("POST "+basePath+"/start", s.monitorStartPOST)
	s.mux.HandleFunc("POST "+basePath+"/stop", s.monitorStopPOST)
	s.mux.HandleFunc("GET "+basePath+"/api/status", s.apiStatusGET)
	s.mux.HandleFunc("GET "+basePath+"/api/messages", s.apiMessagesGET)
	s.mux.HandleFunc("GET "+basePath+"/assets/dashboard.js", s.dashboardScriptGET)
	s.mux.HandleFunc("GET "+basePath+"/symbols", s.symbolsGET)
	s.mux.HandleFunc("GET "+basePath+"/codal", s.codalGET)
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

// SetCodalClient shares the Codal request gate with the background collector.
func (s *Server) SetCodalClient(client *marketdata.CodalClient) {
	if client != nil {
		s.codal = client
	}
}

func (s *Server) SetMonitorControl(monitor MonitorControl) {
	s.monitor = monitor
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
			writeJSON(w, http.StatusUpgradeRequired, response{
				Service: serviceName,
				Status:  "rejected",
				Message: "WebSocket is not supported; use HTTP.",
			})
			return
		}

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'self'; frame-ancestors 'none'")

		if r.URL.Path == s.basePath {
			http.Redirect(w, r, s.basePath+"/", http.StatusPermanentRedirect)
			return
		}

		if r.Method == http.MethodPost {
			maxBody := int64(64 << 10)
			if r.URL.Path == s.basePath+"/backup/import" ||
				r.URL.Path == s.basePath+"/full-backup/restore" {
				maxBody = maxBackupUpload
			}
			if r.URL.Path == s.basePath+"/user-bot/restore" {
				maxBody = userBotBackupUploadLimit
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			var parseErr error
			if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
				parseErr = r.ParseMultipartForm(32 << 20)
			} else {
				parseErr = r.ParseForm()
			}
			if parseErr != nil {
				http.Error(w, "درخواست نامعتبر یا بیش از اندازه بزرگ است.", http.StatusBadRequest)
				return
			}
			current, ok := s.sessions.load(r)
			supplied := r.FormValue("csrf")
			if supplied == "" {
				supplied = r.Header.Get("X-CSRF-Token")
			}
			if !ok || supplied == "" || subtle.ConstantTimeCompare([]byte(supplied), []byte(current.CSRFToken)) != 1 {
				http.Error(w, "درخواست معتبر نیست؛ صفحه را تازه‌سازی کنید.", http.StatusBadRequest)
				return
			}
		}

		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) root(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	s.dashboard(w, r)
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
		Message:   "This Go panel application does not expose WebSocket or proxy/tunnel transports.",
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (s *Server) SetUserBotManager(manager *userbot.Manager) {
	s.userBot = manager
}

func (s *Server) SetBackupTelegramAlertReporter(reporter backuptelegram.AlertReporter) {
	if s.backupTelegram != nil {
		s.backupTelegram.SetAlertReporter(reporter)
	}
}

func (s *Server) RunBackupTelegram(ctx context.Context) {
	if s.backupTelegram != nil {
		s.backupTelegram.Run(ctx)
	}
}
