package userbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/apiproviders"
	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

type Status struct {
	Active    bool
	Enabled   bool
	Expected  bool
	Ready     bool
	Config    PublicConfig
	LastError string
}

type Manager struct {
	mu              sync.Mutex
	panelStore      *storage.Store
	configPath      string
	defaultDBPath   string
	managerTokenKey string
	search          SymbolSearcher
	httpClient      *http.Client
	baseURL         string
	cancel          context.CancelFunc
	done            chan struct{}
	active          bool
	expectedRunning bool
	starting        bool
	lastError       string
}

func NewManager(
	panelStore *storage.Store,
	configPath string,
	defaultDBPath string,
	search *marketdata.TSETMCClient,
) *Manager {
	return &Manager{
		panelStore: panelStore, configPath: configPath,
		defaultDBPath: defaultDBPath, managerTokenKey: "telegram_token",
		search: search, httpClient: &http.Client{Timeout: 50 * time.Second},
	}
}

func (m *Manager) SetTelegramAPIForTesting(client *http.Client, baseURL string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if client != nil {
		m.httpClient = client
	}
	m.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
}

func (m *Manager) Config() (Config, error) {
	return ReadConfig(m.configPath)
}

func (m *Manager) PublicConfig() (PublicConfig, error) {
	config, err := m.Config()
	if err != nil {
		return PublicConfig{}, err
	}
	return PublicConfiguration(config), nil
}

func (m *Manager) SaveConfig(input ConfigInput) (PublicConfig, error) {
	previous, err := ReadConfig(m.configPath)
	if err != nil {
		return PublicConfig{}, err
	}
	token := strings.TrimSpace(input.Token)
	if input.ClearToken {
		token = ""
	} else if token == "" {
		token = previous.Token
	}
	if err := m.rejectManagerToken(token); err != nil {
		return PublicConfig{}, err
	}
	config, err := SaveConfig(m.configPath, input)
	if err != nil {
		return PublicConfig{}, err
	}
	return PublicConfiguration(config), nil
}

func (m *Manager) rejectManagerToken(token string) error {
	if strings.TrimSpace(token) == "" || m.panelStore == nil {
		return nil
	}
	settings, err := m.panelStore.Settings(context.Background())
	if err != nil {
		return fmt.Errorf("read manager Telegram configuration: %w", err)
	}
	if strings.TrimSpace(settings[m.managerTokenKey]) == strings.TrimSpace(token) {
		return errors.New("توکن ربات کاربران باید با توکن ربات مدیر متفاوت باشد.")
	}
	return nil
}

func userBotLogger(rawLevel string, store *Store) *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToUpper(strings.TrimSpace(rawLevel)) {
	case "DEBUG":
		level = slog.LevelDebug
	case "WARNING":
		level = slog.LevelWarn
	case "ERROR", "CRITICAL":
		level = slog.LevelError
	}
	return slog.New(newPersistentLogHandler(store, slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
}

func (m *Manager) Test(ctx context.Context) (BotInfo, error) {
	config, err := m.Config()
	if err != nil {
		return BotInfo{}, err
	}
	if err := validateConfig(config, true); err != nil {
		return BotInfo{}, err
	}
	if err := m.rejectManagerToken(config.Token); err != nil {
		return BotInfo{}, err
	}
	m.mu.Lock()
	client, baseURL := m.httpClient, m.baseURL
	m.mu.Unlock()
	api := NewAPI(config.Token, client, baseURL)
	info, err := api.GetMe(ctx)
	if err != nil {
		return BotInfo{}, err
	}
	member, err := api.GetChatMember(ctx, config.RequiredChannel, info.ID)
	if err != nil {
		return BotInfo{}, err
	}
	status := strings.ToLower(strings.TrimSpace(member.Status))
	if status != "creator" && status != "administrator" {
		return BotInfo{}, errors.New("توکن معتبر است، اما ربات مدیر کانال اجباری نیست. دسترسی Administrator به ربات بده.")
	}
	return info, nil
}

func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	m.expectedRunning = true
	m.mu.Unlock()

	config, err := m.Config()
	if err != nil {
		return err
	}
	if err := validateConfig(config, true); err != nil {
		return err
	}
	if err := m.rejectManagerToken(config.Token); err != nil {
		return err
	}

	m.mu.Lock()
	if m.active {
		m.expectedRunning = true
		m.mu.Unlock()
		return nil
	}
	if m.starting {
		m.mu.Unlock()
		return errors.New("شروع ربات کاربران از قبل در حال انجام است.")
	}
	m.starting = true
	httpClient, baseURL := m.httpClient, m.baseURL
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.starting = false
		m.mu.Unlock()
	}()

	dbPath := strings.TrimSpace(config.DatabasePath)
	if dbPath == "" {
		dbPath = m.defaultDBPath
	}
	if m.panelStore != nil && m.panelStore.Path() != "" {
		panelPath, pathErr := filepath.Abs(m.panelStore.Path())
		if pathErr != nil {
			return pathErr
		}
		userPath, pathErr := filepath.Abs(dbPath)
		if pathErr != nil {
			return pathErr
		}
		if filepath.Clean(panelPath) == filepath.Clean(userPath) {
			return errors.New("دیتابیس ربات کاربران باید از دیتابیس اصلی پنل جدا باشد.")
		}
		panelInfo, panelStatErr := os.Stat(panelPath)
		if panelStatErr != nil && !errors.Is(panelStatErr, os.ErrNotExist) {
			return fmt.Errorf("inspect manager database before opening user-bot storage: %w", panelStatErr)
		}
		userInfo, userStatErr := os.Stat(userPath)
		if userStatErr == nil && panelStatErr == nil && os.SameFile(panelInfo, userInfo) {
			return errors.New("دیتابیس ربات کاربران نباید hard link یا alias دیتابیس اصلی پنل باشد.")
		}
		if userStatErr != nil && !errors.Is(userStatErr, os.ErrNotExist) {
			return fmt.Errorf("inspect user-bot database before opening it: %w", userStatErr)
		}
	}
	store, err := OpenStore(ctx, dbPath)
	if err != nil {
		return err
	}
	api := NewAPI(config.Token, httpClient, baseURL)
	bot := NewBot(config, store, api, m.search, userBotLogger(config.LogLevel, store))
	// Use a second HTTP client instance for the dispatcher so long polling and
	// Telegram delivery do not share request deadlines or client state.
	deliveryHTTPClient := *httpClient
	bot.SetDeliveryAPI(NewAPI(config.Token, &deliveryHTTPClient, baseURL))
	codalClient := marketdata.NewCodalClient(nil, "")
	codalClient.SetMinRequestGap(4 * time.Second)
	preparedSource, _ := m.search.(CodalPreparedSource)
	brsAPIClient := marketdata.NewBrsAPIClient(nil, "")
	settingsLoader := func(settingsCtx context.Context) (apiproviders.Settings, error) {
		if m.panelStore == nil {
			return apiproviders.FromValues(map[string]string{})
		}
		values, settingsErr := m.panelStore.Settings(settingsCtx)
		if settingsErr != nil {
			return apiproviders.Settings{}, settingsErr
		}
		return apiproviders.FromValues(values)
	}
	bot.SetCodalCollector(NewCodalCollector(
		store,
		codalClient,
		preparedSource,
		brsAPIClient,
		settingsLoader,
		userBotLogger(config.LogLevel, store),
	))
	prepareCtx, cancelPrepare := context.WithTimeout(ctx, 10*time.Second)
	_, err = bot.Prepare(prepareCtx)
	cancelPrepare()
	if err != nil {
		_ = store.Close()
		return fmt.Errorf("آماده‌سازی ربات کاربران ناموفق بود: %w", err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.mu.Lock()
	if m.active {
		m.mu.Unlock()
		cancel()
		_ = store.Close()
		return nil
	}
	m.cancel = cancel
	m.done = done
	m.active = true
	m.expectedRunning = true
	m.lastError = ""
	m.mu.Unlock()

	go func() {
		bot.Run(runCtx)
		closeErr := store.Close()
		m.mu.Lock()
		if m.done == done {
			m.active = false
			m.cancel = nil
			if closeErr != nil {
				m.lastError = "بستن دیتابیس مستقل ربات ناموفق بود."
			}
		}
		m.mu.Unlock()
		close(done)
	}()
	return nil
}

func (m *Manager) Stop() {
	m.mu.Lock()
	m.expectedRunning = false
	cancel := m.cancel
	done := m.done
	m.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	if done != nil {
		<-done
	}
}

func (m *Manager) Restart(ctx context.Context) error {
	config, err := m.Config()
	if err != nil {
		return err
	}
	if err := validateConfig(config, true); err != nil {
		return err
	}
	if err := m.rejectManagerToken(config.Token); err != nil {
		return err
	}
	m.Stop()
	return m.Start(ctx)
}

func (m *Manager) SetEnabled(ctx context.Context, enabled bool) error {
	if m.panelStore == nil {
		return errors.New("manager state storage is not configured")
	}
	return m.panelStore.SetState(ctx, "user_bot_enabled", enabled)
}

func (m *Manager) Enabled(ctx context.Context) (bool, error) {
	if m.panelStore == nil {
		return false, errors.New("manager state storage is not configured")
	}
	var enabled bool
	_, err := m.panelStore.GetState(ctx, "user_bot_enabled", &enabled)
	return enabled, err
}

func (m *Manager) StartIfEnabled(ctx context.Context) error {
	enabled, err := m.Enabled(ctx)
	if err != nil || !enabled {
		return err
	}
	return m.Start(ctx)
}

func (m *Manager) ServiceAction(ctx context.Context, action string) error {
	switch action {
	case "start":
		return m.Start(ctx)
	case "stop":
		m.Stop()
		return nil
	case "restart":
		return m.Restart(ctx)
	case "enable":
		config, err := m.Config()
		if err != nil {
			return err
		}
		if err := validateConfig(config, true); err != nil {
			return err
		}
		if err := m.rejectManagerToken(config.Token); err != nil {
			return err
		}
		return m.SetEnabled(ctx, true)
	case "disable":
		return m.SetEnabled(ctx, false)
	default:
		return errors.New("عملیات سرویس ربات کاربران نامعتبر است.")
	}
}

func (m *Manager) Status(ctx context.Context) Status {
	config, configErr := m.Config()
	public := PublicConfiguration(config)
	enabled, enabledErr := m.Enabled(ctx)
	m.mu.Lock()
	active := m.active
	expected := m.expectedRunning
	lastError := m.lastError
	m.mu.Unlock()
	if configErr != nil {
		lastError = "خواندن فایل تنظیمات ربات ناموفق است."
	}
	if enabledErr != nil && lastError == "" {
		lastError = "خواندن وضعیت شروع خودکار ربات ناموفق است."
	}
	return Status{
		Active: active, Enabled: enabled, Expected: expected, Ready: configErr == nil && public.Ready,
		Config: public, LastError: lastError,
	}
}

func (m *Manager) Close() {
	m.Stop()
}
