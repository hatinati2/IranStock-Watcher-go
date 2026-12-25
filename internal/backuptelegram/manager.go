package backuptelegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/compatbackup"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	"github.com/hatinati2/IranStock-Watcher-go/internal/telegram"
)

const (
	configFilename          = "full-backup-telegram.json"
	configMaxBytes          = 16 << 10
	minIntervalMinutes      = 15
	maxIntervalMinutes      = 10080
	maxUploadBytes          = 50 << 20
	manualRequestedStateKey = "full_backup_manual_requested"
	nextRunStateKey         = "full_backup_next_run_epoch"
	lastSentStateKey        = "full_backup_last_sent_at"
	lastErrorStateKey       = "full_backup_last_error"
	lastSizeStateKey        = "full_backup_last_size_bytes"
	schedulerPollInterval   = 5 * time.Second
)

var (
	botTokenPattern  = regexp.MustCompile(`^[0-9]{6,}:[A-Za-z0-9_-]{20,}$`)
	channelIDPattern = regexp.MustCompile(`^(?:-100[0-9]{5,}|@[A-Za-z0-9_]{5,32})$`)
	channelPostPath  = regexp.MustCompile(`^/c/([0-9]{5,})/[0-9]+/*$`)
)

type Config struct {
	BotToken        string `json:"bot_token"`
	ChannelID       string `json:"channel_id"`
	IntervalMinutes int    `json:"interval_minutes"`
	Enabled         bool   `json:"enabled"`
}

type Summary struct {
	TokenSaved      bool
	ChannelID       string
	IntervalMinutes int
	Enabled         bool
	LastSentAt      string
	LastError       string
	NextRun         string
	Queued          bool
}

type AlertReporter interface {
	Report(context.Context, string, string, string, string) error
	Resolve(context.Context, string, string) error
}

type Manager struct {
	store        *storage.Store
	backupConfig compatbackup.Config
	client       *telegram.Client
	logger       *slog.Logger
	alerts       AlertReporter
	deliveryMu   sync.Mutex
}

func NewManager(store *storage.Store, backupConfig compatbackup.Config, client *telegram.Client, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	if client == nil {
		client = telegram.NewClientWithTimeout(nil, "", 5*time.Minute)
	}
	return &Manager{store: store, backupConfig: backupConfig, client: client, logger: logger}
}

func (m *Manager) SetClient(client *telegram.Client) {
	if client != nil {
		m.client = client
	}
}

func (m *Manager) SetAlertReporter(reporter AlertReporter) {
	m.alerts = reporter
}

func (m *Manager) configPath() string {
	dataDir := strings.TrimSpace(m.backupConfig.DataDir)
	if dataDir == "" {
		dataDir = filepath.Dir(m.backupConfig.ManagerDBPath)
	}
	return filepath.Join(dataDir, configFilename)
}

func defaultConfig() Config {
	return Config{IntervalMinutes: 60}
}

func (m *Manager) readConfig() (Config, error) {
	config := defaultConfig()
	path := m.configPath()
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return Config{}, errors.New("خواندن وضعیت فایل تنظیمات ربات بک‌آپ ناموفق بود.")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > configMaxBytes {
		return Config{}, errors.New("فایل تنظیمات ربات بک‌آپ معتبر نیست.")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, errors.New("خواندن تنظیمات ربات بک‌آپ ناموفق بود.")
	}
	var stored map[string]json.RawMessage
	if err := json.Unmarshal(raw, &stored); err != nil || stored == nil {
		return Config{}, errors.New("ساختار تنظیمات ربات بک‌آپ معتبر نیست.")
	}
	for key := range stored {
		switch key {
		case "bot_token", "channel_id", "interval_minutes", "enabled":
		default:
			return Config{}, errors.New("ساختار تنظیمات ربات بک‌آپ معتبر نیست.")
		}
	}
	for key, target := range map[string]any{
		"bot_token": &config.BotToken, "channel_id": &config.ChannelID,
		"interval_minutes": &config.IntervalMinutes, "enabled": &config.Enabled,
	} {
		if value, ok := stored[key]; ok {
			if err := json.Unmarshal(value, target); err != nil {
				return Config{}, errors.New("نوع یکی از فیلدهای تنظیمات ربات بک‌آپ معتبر نیست.")
			}
		}
	}
	config.BotToken = strings.TrimSpace(config.BotToken)
	config.ChannelID = strings.TrimSpace(config.ChannelID)
	if config.IntervalMinutes < minIntervalMinutes || config.IntervalMinutes > maxIntervalMinutes {
		return Config{}, errors.New("فاصلهٔ زمانی بک‌آپ باید بین ۱۵ دقیقه تا ۷ روز باشد.")
	}
	if config.BotToken != "" && !botTokenPattern.MatchString(config.BotToken) {
		return Config{}, errors.New("توکن ربات بک‌آپ معتبر نیست.")
	}
	if config.ChannelID != "" && !channelIDPattern.MatchString(config.ChannelID) {
		return Config{}, errors.New("مقصد کانال بک‌آپ معتبر نیست.")
	}
	return config, nil
}

func normalizeChannelID(value string) (string, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return "", nil
	}
	candidate := raw
	if !regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`).MatchString(candidate) {
		candidate = "https://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err == nil && parsed.Hostname() != "" {
		host := strings.ToLower(parsed.Hostname())
		switch host {
		case "t.me", "www.t.me", "telegram.me", "www.telegram.me":
			if regexp.MustCompile(`^/\+[A-Za-z0-9_-]+/*$`).MatchString(parsed.Path) {
				return "", errors.New("لینک دعوت خصوصی شناسهٔ کانال را ندارد؛ لینک یکی از پست‌های کانال با قالب https://t.me/c/1234567890/8080 را وارد کنید.")
			}
			if match := channelPostPath.FindStringSubmatch(parsed.Path); len(match) == 2 {
				return "-100" + match[1], nil
			}
		}
	}
	return raw, nil
}

func (m *Manager) Save(values url.Values) error {
	current, err := m.readConfig()
	if err != nil {
		return err
	}
	token := strings.TrimSpace(values.Get("bot_token"))
	if values.Get("clear_token") == "on" || values.Get("clear_token") == "1" {
		token = ""
	} else if token == "" {
		token = current.BotToken
	}
	channelID, err := normalizeChannelID(values.Get("channel_id"))
	if err != nil {
		return err
	}
	intervalValue := strings.TrimSpace(values.Get("interval_minutes"))
	if intervalValue == "" {
		intervalValue = "60"
	}
	var interval int
	if _, err := fmt.Sscanf(intervalValue, "%d", &interval); err != nil || fmt.Sprint(interval) != intervalValue {
		return errors.New("فاصلهٔ زمانی بک‌آپ باید عدد صحیح باشد.")
	}
	if interval < minIntervalMinutes || interval > maxIntervalMinutes {
		return errors.New("فاصلهٔ زمانی بک‌آپ باید بین ۱۵ دقیقه تا ۷ روز باشد.")
	}
	if token != "" && !botTokenPattern.MatchString(token) {
		return errors.New("توکن ربات بک‌آپ معتبر نیست.")
	}
	if channelID != "" && !channelIDPattern.MatchString(channelID) {
		return errors.New("مقصد باید @Channel، شناسهٔ عددی -100... یا لینک یک پست خصوصی t.me/c/.../... باشد؛ لینک دعوت t.me/+ کافی نیست.")
	}
	enabled := values.Get("enabled") == "on" || values.Get("enabled") == "1"
	if enabled && (token == "" || channelID == "") {
		return errors.New("برای فعال‌کردن زمان‌بندی، توکن ربات و شناسهٔ کانال را وارد کنید.")
	}
	config := Config{BotToken: token, ChannelID: channelID, IntervalMinutes: interval, Enabled: enabled}
	if err := m.writeConfig(config); err != nil {
		return err
	}
	if m.store != nil {
		ctx := context.Background()
		if err := m.store.SetState(ctx, manualRequestedStateKey, false); err != nil {
			return err
		}
		var next any
		if enabled {
			next = float64(time.Now().Add(time.Duration(interval)*time.Minute).UnixNano()) / float64(time.Second)
		}
		if err := m.store.SetState(ctx, nextRunStateKey, next); err != nil {
			return err
		}
		if err := m.store.SetState(ctx, lastErrorStateKey, ""); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) writeConfig(config Config) error {
	path := m.configPath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return errors.New("ساخت پوشهٔ تنظیمات ربات بک‌آپ ناموفق بود.")
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("فایل تنظیمات ربات بک‌آپ نباید پیوند نمادین باشد.")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("بررسی فایل تنظیمات ربات بک‌آپ ناموفق بود.")
	}
	tmp, err := os.CreateTemp(dir, ".full-backup-telegram-*")
	if err != nil {
		return errors.New("ساخت فایل موقت تنظیمات ربات بک‌آپ ناموفق بود.")
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return errors.New("تنظیم مجوز امن فایل ربات بک‌آپ ناموفق بود.")
	}
	encoder := json.NewEncoder(tmp)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(config); err != nil {
		_ = tmp.Close()
		return errors.New("نوشتن تنظیمات ربات بک‌آپ ناموفق بود.")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return errors.New("ثبت پایدار تنظیمات ربات بک‌آپ ناموفق بود.")
	}
	if err := tmp.Close(); err != nil {
		return errors.New("بستن فایل تنظیمات ربات بک‌آپ ناموفق بود.")
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return errors.New("ذخیرهٔ اتمی تنظیمات ربات بک‌آپ ناموفق بود.")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return errors.New("تنظیم مجوز فایل ربات بک‌آپ ناموفق بود.")
	}
	return nil
}

func (m *Manager) Summary(ctx context.Context) (Summary, error) {
	config, err := m.readConfig()
	if err != nil {
		return Summary{}, err
	}
	result := Summary{
		TokenSaved: config.BotToken != "", ChannelID: config.ChannelID,
		IntervalMinutes: config.IntervalMinutes, Enabled: config.Enabled,
	}
	if m.store == nil {
		return result, nil
	}
	var lastSent, lastError string
	var queued bool
	if _, err := m.store.GetState(ctx, lastSentStateKey, &lastSent); err != nil {
		return Summary{}, err
	}
	if _, err := m.store.GetState(ctx, lastErrorStateKey, &lastError); err != nil {
		return Summary{}, err
	}
	if _, err := m.store.GetState(ctx, manualRequestedStateKey, &queued); err != nil {
		return Summary{}, err
	}
	result.LastSentAt, result.LastError, result.Queued = lastSent, lastError, queued
	var next any
	found, err := m.store.GetState(ctx, nextRunStateKey, &next)
	if err != nil {
		return Summary{}, err
	}
	if found {
		if epoch, ok := stateEpoch(next); ok && epoch > 0 {
			result.NextRun = time.Unix(0, int64(epoch*float64(time.Second))).Local().Format("2006-01-02 15:04:05")
		}
	}
	return result, nil
}

func stateEpoch(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int64:
		return float64(typed), true
	case string:
		var epoch float64
		if _, err := fmt.Sscan(typed, &epoch); err == nil {
			return epoch, true
		}
	}
	return 0, false
}

func (m *Manager) Verify(ctx context.Context) error {
	config, err := m.readConfig()
	if err != nil {
		return err
	}
	if config.BotToken == "" || config.ChannelID == "" {
		return errors.New("ابتدا توکن ربات بک‌آپ و شناسهٔ کانال را ذخیره کنید.")
	}
	identity, err := m.client.GetMe(ctx, config.BotToken)
	if err != nil {
		return err
	}
	member, err := m.client.GetChatMember(ctx, config.BotToken, config.ChannelID, identity.ID)
	if err != nil {
		return err
	}
	status := strings.ToLower(strings.TrimSpace(member.Status))
	if status != "creator" && status != "administrator" {
		return errors.New("ربات در کانال مقصد مدیر نیست؛ دسترسی Administrator بدهید.")
	}
	if status == "administrator" && member.CanPostMessages != nil && !*member.CanPostMessages {
		return errors.New("ربات مدیر است اما اجازهٔ انتشار پیام در کانال را ندارد.")
	}
	if err := m.client.SendTextMessage(ctx, config.BotToken, "telegram:"+config.ChannelID, "✅ اتصال ربات اختصاصی بک‌آپ به کانال مقصد تأیید شد."); err != nil {
		return err
	}
	return nil
}

func (m *Manager) Queue(ctx context.Context) error {
	config, err := m.readConfig()
	if err != nil {
		return err
	}
	if config.BotToken == "" || config.ChannelID == "" {
		return errors.New("ابتدا توکن ربات اختصاصی بک‌آپ و شناسهٔ کانال را ذخیره کنید.")
	}
	if m.store == nil {
		return errors.New("پایگاه دادهٔ پنل برای ثبت درخواست بک‌آپ آماده نیست.")
	}
	return m.store.SetState(ctx, manualRequestedStateKey, true)
}

func (m *Manager) Run(ctx context.Context) {
	ticker := time.NewTicker(schedulerPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			m.runCycle(ctx, now)
		}
	}
}

func (m *Manager) runCycle(ctx context.Context, now time.Time) {
	if m.store == nil {
		return
	}
	config, err := m.readConfig()
	if err != nil {
		m.logger.Warn("full backup Telegram configuration is invalid", "error_type", fmt.Sprintf("%T", err))
		return
	}
	var manual bool
	if _, err := m.store.GetState(ctx, manualRequestedStateKey, &manual); err != nil {
		m.logger.Warn("could not read full backup manual request", "error_type", fmt.Sprintf("%T", err))
		return
	}
	if !manual && !config.Enabled {
		return
	}
	if !manual {
		var next any
		found, err := m.store.GetState(ctx, nextRunStateKey, &next)
		if err != nil {
			m.logger.Warn("could not read full backup schedule", "error_type", fmt.Sprintf("%T", err))
			return
		}
		epoch, valid := stateEpoch(next)
		if !found || !valid || epoch == 0 {
			nextEpoch := float64(now.Add(time.Duration(config.IntervalMinutes)*time.Minute).UnixNano()) / float64(time.Second)
			if err := m.store.SetState(ctx, nextRunStateKey, nextEpoch); err != nil {
				m.logger.Warn("could not initialize full backup schedule", "error_type", fmt.Sprintf("%T", err))
			}
			return
		}
		if now.Before(time.Unix(0, int64(epoch*float64(time.Second)))) {
			return
		}
	}
	if !m.deliveryMu.TryLock() {
		return
	}
	defer m.deliveryMu.Unlock()
	if manual {
		if err := m.store.SetState(ctx, manualRequestedStateKey, false); err != nil {
			m.logger.Warn("could not consume full backup manual request", "error_type", fmt.Sprintf("%T", err))
			return
		}
	}
	size, err := m.sendBackup(ctx, config)
	completedAt := time.Now()
	if err != nil {
		errorText := err.Error()
		var apiError *telegram.APIError
		if errors.As(err, &apiError) {
			errorText = apiError.Description
		}
		safeError := strings.ReplaceAll(errorText, config.BotToken, "[redacted]")
		safeError = truncateRunes(safeError, 500)
		_ = m.store.SetState(ctx, lastErrorStateKey, safeError)
		m.reportFailure(ctx, err, safeError)
		m.logger.Warn("scheduled full backup Telegram upload failed", "error_type", fmt.Sprintf("%T", err))
	} else {
		_ = m.store.SetState(ctx, lastSentStateKey, completedAt.Local().Format("2006-01-02T15:04:05"))
		_ = m.store.SetState(ctx, lastErrorStateKey, "")
		_ = m.store.SetState(ctx, lastSizeStateKey, size)
		m.resolveFailure(ctx)
	}
	if config.Enabled {
		nextEpoch := float64(completedAt.Add(time.Duration(config.IntervalMinutes)*time.Minute).UnixNano()) / float64(time.Second)
		_ = m.store.SetState(ctx, nextRunStateKey, nextEpoch)
	} else {
		_ = m.store.SetState(ctx, nextRunStateKey, nil)
	}
}


func (m *Manager) reportFailure(ctx context.Context, cause error, safeError string) {
	if m.alerts == nil {
		return
	}
	alertCtx, cancel := alertContext(ctx)
	defer cancel()
	detail := fmt.Sprintf("نوع خطا: %s\nجزئیات: %s", backupErrorType(cause), safeError)
	if err := m.alerts.Report(
		alertCtx,
		"panel.full_backup.telegram",
		"ارسال زمان‌بندی‌شده بک‌آپ کامل ناموفق است.",
		detail,
		"ERROR",
	); err != nil {
		m.logger.Warn("could not queue full backup failure alert", "error_type", fmt.Sprintf("%T", err))
	}
}

func (m *Manager) resolveFailure(ctx context.Context) {
	if m.alerts == nil {
		return
	}
	alertCtx, cancel := alertContext(ctx)
	defer cancel()
	if err := m.alerts.Resolve(alertCtx, "panel.full_backup.telegram", "ارسال بک‌آپ کامل دوباره موفق شد."); err != nil {
		m.logger.Warn("could not queue full backup recovery alert", "error_type", fmt.Sprintf("%T", err))
	}
}

func backupErrorType(cause error) string {
	var apiError *telegram.APIError
	if errors.As(cause, &apiError) {
		return "TelegramAPIError"
	}
	var backupError *compatbackup.Error
	if errors.As(cause, &backupError) {
		return "FullBackupError"
	}
	return fmt.Sprintf("%T", cause)
}

func alertContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx.Err() == nil {
		return ctx, func() {}
	}
	return context.WithTimeout(context.Background(), 3*time.Second)
}

func (m *Manager) sendBackup(ctx context.Context, config Config) (int64, error) {
	if config.BotToken == "" || config.ChannelID == "" {
		return 0, errors.New("ابتدا توکن ربات اختصاصی بک‌آپ و شناسهٔ کانال را ذخیره کنید.")
	}
	payload, err := compatbackup.CreatePythonCompatibleBackup(ctx, m.store, m.backupConfig)
	if err != nil {
		return 0, err
	}
	if len(payload) > maxUploadBytes {
		return int64(len(payload)), errors.New("حجم ZIP از سقف ۵۰ مگابایت ارسال فایل با Bot API تلگرام بیشتر است؛ بک‌آپ ساخته شد اما ارسال نشد.")
	}
	createdAt := time.Now()
	filename := "iranstock-full-backup-" + createdAt.Local().Format("20060102-150405") + ".zip"
	caption := fmt.Sprintf(
		"🛡 بک‌آپ کامل پنل دیده‌بان بورس ایران\nزمان ساخت: %s\nحجم فایل: %.2f MB",
		createdAt.Local().Format("2006-01-02 15:04:05"),
		float64(len(payload))/(1024*1024),
	)
	if _, err := m.client.SendDocument(ctx, config.BotToken, config.ChannelID, filename, payload, caption); err != nil {
		return int64(len(payload)), err
	}
	return int64(len(payload)), nil
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
