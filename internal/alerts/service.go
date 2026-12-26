package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	"github.com/hatinati2/IranStock-Watcher-go/internal/telegram"
)

const (
	statePrefix                   = "alert_event_"
	legacyStatePrefix             = "alerts.event."
	cooldown                      = 15 * time.Minute
	workerPeriod                  = 5 * time.Second
	alertLease                    = 60 * time.Second
	maxAttempts                   = 12
	maxRetry                      = 30 * time.Minute
	userBotLogCursorKey           = "alerts_user_bot_log_cursor"
	userBotExpectedRunningKey     = "alerts_user_bot_expected_running"
	userBotExpectedSinceKey       = "alerts_user_bot_expected_since"
	userBotLogCheckInterval       = 15 * time.Second
	userBotServiceCheckInterval   = 30 * time.Second
	userBotStartupGrace           = 120 * time.Second
	userBotLogBatchSize           = 250
)
var (
	botTokenInText = regexp.MustCompile(`(?i)(?:bot)?[0-9]{5,15}:[A-Za-z0-9_-]{20,}`)
	secretInText   = regexp.MustCompile(`(?i)(token|api[_-]?hash|password|secret|authorization)(\s*[=:]\s*)[^\s,;]+`)
	credentialsURL = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s@]+@`)
)

type eventState struct {
	Active            bool      `json:"active"`
	FirstSeenAt       time.Time `json:"first_seen_at"`
	FirstSeenEpoch    float64   `json:"first_seen_epoch"`
	LastSeenAt        time.Time `json:"last_seen_at"`
	LastSeenEpoch     float64   `json:"last_seen_epoch"`
	LastNotifiedAt    time.Time `json:"last_notified_at"`
	LastNotifiedEpoch float64   `json:"last_notified_epoch"`
	ResolvedEpoch     float64   `json:"resolved_epoch,omitempty"`
	Count             int       `json:"count"`
	Title             string    `json:"title"`
	Detail            string    `json:"detail"`
}

type UserBotStatus struct {
	Active    bool
	Enabled   bool
	Expected  bool
	LastError string
}

type UserBotLog struct {
	ID            int64
	Timestamp     string
	Level         string
	Component     string
	Event         string
	Result        string
	UserRefMasked string
	Details       string
}

type UserBotLogBatch struct {
	Available bool
	LatestID  int64
	Logs      []UserBotLog
}

type UserBotMonitor struct {
	Status    func(context.Context) (UserBotStatus, error)
	LogsAfter func(context.Context, int64, int) (UserBotLogBatch, error)
}

type Service struct {
	store                   *storage.Store
	client                  *telegram.Client
	logger                  *slog.Logger
	now                     func() time.Time
	mu                      sync.Mutex
	monitorMu               sync.Mutex
	userBotMonitor          *UserBotMonitor
	lastUserBotLogsCheck    time.Time
	lastUserBotServiceCheck time.Time
}

func New(store *storage.Store, client *telegram.Client, logger *slog.Logger) *Service {
	if client == nil {
		client = telegram.NewClient(nil, "")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{store: store, client: client, logger: logger, now: time.Now}
}


func (s *Service) SetUserBotMonitor(monitor UserBotMonitor) {
	s.monitorMu.Lock()
	defer s.monitorMu.Unlock()
	s.userBotMonitor = &monitor
}

func (s *Service) CheckUserBotHealth(ctx context.Context) error {
	s.monitorMu.Lock()
	defer s.monitorMu.Unlock()
	if s.userBotMonitor == nil {
		return nil
	}
	now := s.now()
	var failures []error
	if s.userBotMonitor.LogsAfter != nil && (s.lastUserBotLogsCheck.IsZero() || now.Sub(s.lastUserBotLogsCheck) >= userBotLogCheckInterval) {
		s.lastUserBotLogsCheck = now
		if err := s.checkUserBotLogs(ctx, *s.userBotMonitor); err != nil {
			failures = append(failures, err)
		}
	}
	if s.userBotMonitor.Status != nil && (s.lastUserBotServiceCheck.IsZero() || now.Sub(s.lastUserBotServiceCheck) >= userBotServiceCheckInterval) {
		s.lastUserBotServiceCheck = now
		if err := s.checkUserBotService(ctx, *s.userBotMonitor); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *Service) checkUserBotLogs(ctx context.Context, monitor UserBotMonitor) error {
	var cursor int64
	found, err := s.store.GetState(ctx, userBotLogCursorKey, &cursor)
	if err != nil {
		return err
	}
	if !found {
		batch, err := monitor.LogsAfter(ctx, 0, 0)
		if err != nil || !batch.Available {
			return err
		}
		return s.store.SetState(ctx, userBotLogCursorKey, batch.LatestID)
	}
	batch, err := monitor.LogsAfter(ctx, cursor, userBotLogBatchSize)
	if err != nil || !batch.Available {
		return err
	}
	nextCursor := cursor
	for _, item := range batch.Logs {
		if item.ID > nextCursor {
			nextCursor = item.ID
		}
		level := strings.ToUpper(strings.TrimSpace(item.Level))
		if level != "ERROR" && level != "CRITICAL" {
			continue
		}
		component := strings.TrimSpace(item.Component)
		if component == "" {
			component = "unknown"
		}
		event := strings.TrimSpace(item.Event)
		if event == "" {
			event = "unknown"
		}
		var details any = map[string]any{}
		if json.Valid([]byte(item.Details)) {
			details = json.RawMessage(item.Details)
		}
		detailJSON, marshalErr := json.Marshal(map[string]any{
			"component": component, "event": event, "result": item.Result,
			"user": item.UserRefMasked, "details": details, "timestamp": item.Timestamp,
		})
		if marshalErr != nil {
			return marshalErr
		}
		if err := s.Report(ctx, "userbot."+component+"."+event,
			"خطای ربات کاربران: "+component+" / "+event, string(detailJSON), level); err != nil {
			return err
		}
	}
	if nextCursor > cursor {
		return s.store.SetState(ctx, userBotLogCursorKey, nextCursor)
	}
	return nil
}

func (s *Service) checkUserBotService(ctx context.Context, monitor UserBotMonitor) error {
	status, err := monitor.Status(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	wanted := status.Active || status.Expected
	var expected bool
	found, err := s.store.GetState(ctx, userBotExpectedRunningKey, &expected)
	if err != nil {
		return err
	}
	if !found {
		expected = wanted
		if err := s.store.SetState(ctx, userBotExpectedRunningKey, expected); err != nil {
			return err
		}
		if expected {
			if err := s.store.SetState(ctx, userBotExpectedSinceKey, float64(now.Unix())); err != nil {
				return err
			}
		}
	}
	if !wanted {
		if expected {
			if err := s.Resolve(ctx, "userbot.service", "سرویس ربات کاربران غیرفعال شد."); err != nil {
				return err
			}
		}
		if err := s.store.SetState(ctx, userBotExpectedRunningKey, false); err != nil {
			return err
		}
		return s.store.SetState(ctx, userBotExpectedSinceKey, float64(0))
	}
	if !expected {
		if err := s.store.SetState(ctx, userBotExpectedRunningKey, true); err != nil {
			return err
		}
		if err := s.store.SetState(ctx, userBotExpectedSinceKey, float64(now.Unix())); err != nil {
			return err
		}
	}
	if status.Active {
		if err := s.Resolve(ctx, "userbot.service", "سرویس ربات کاربران دوباره فعال شد."); err != nil {
			return err
		}
		return s.store.SetState(ctx, userBotExpectedSinceKey, float64(now.Unix()))
	}
	var sinceEpoch float64
	sinceFound, err := s.store.GetState(ctx, userBotExpectedSinceKey, &sinceEpoch)
	if err != nil {
		return err
	}
	if !sinceFound || sinceEpoch <= 0 {
		sinceEpoch = float64(now.Unix())
		if err := s.store.SetState(ctx, userBotExpectedSinceKey, sinceEpoch); err != nil {
			return err
		}
	}
	since := time.Unix(int64(sinceEpoch), 0)
	if now.Sub(since) < userBotStartupGrace {
		return nil
	}
	detail := strings.TrimSpace(status.LastError)
	if detail == "" {
		detail = "وضعیت اجرا غیرفعال است، درحالی‌که اجرای ربات موردانتظار است."
	}
	return s.Report(ctx, "userbot.service", "سرویس ربات کاربران متوقف شده است.", detail, "CRITICAL")
}

func (s *Service) Report(ctx context.Context, eventKey, title, detail, severity string) error {
	eventKey = strings.TrimSpace(eventKey)
	title = Sanitize(title)
	detail = Sanitize(detail)
	if eventKey == "" || title == "" {
		return errors.New("alert event key and title are required")
	}

	settings, err := s.store.Settings(ctx)
	if err != nil {
		return err
	}
	if settings["alerts_enabled"] != "1" {
		return nil
	}
	canNotify := strings.TrimSpace(settings["alerts_telegram_token"]) != "" &&
		strings.TrimSpace(settings["alerts_telegram_chat_id"]) != ""

	s.mu.Lock()
	defer s.mu.Unlock()

	previous, found, err := s.loadEventState(ctx, eventKey)
	if err != nil {
		return err
	}
	now := s.now()
	active := found && previous.Active
	count := 1
	firstSeen := now
	lastNotified := time.Time{}
	if active {
		count = previous.Count + 1
		firstSeen = previous.FirstSeenAt
		lastNotified = previous.LastNotifiedAt
	}

	state := eventState{
		Active: true, FirstSeenAt: firstSeen, LastSeenAt: now,
		LastNotifiedAt: lastNotified, Count: count, Title: title, Detail: detail,
	}
	if canNotify && (!active || lastNotified.IsZero() || now.Sub(lastNotified) >= cooldown) {
		messageDetail := detail
		if count > 1 {
			messageDetail = strings.TrimSpace(messageDetail + "\nتکرار از آخرین هشدار: " + itoa(count) + " بار")
		}
		if _, err := s.store.EnqueueAlert(ctx, storage.Alert{
			EventKey: eventKey, Severity: severity, Title: title, Detail: messageDetail,
		}, now); err != nil {
			return err
		}
		state.LastNotifiedAt = now
	}
	return s.saveEventState(ctx, eventKey, state)
}

func (s *Service) Resolve(ctx context.Context, eventKey, recoveryTitle string) error {
	eventKey = strings.TrimSpace(eventKey)
	if eventKey == "" {
		return errors.New("alert event key is required")
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return err
	}
	if settings["alerts_enabled"] != "1" {
		return nil
	}
	canNotify := strings.TrimSpace(settings["alerts_telegram_token"]) != "" &&
		strings.TrimSpace(settings["alerts_telegram_chat_id"]) != ""

	s.mu.Lock()
	defer s.mu.Unlock()

	previous, found, err := s.loadEventState(ctx, eventKey)
	if err != nil {
		return err
	}
	if !found || !previous.Active {
		return nil
	}
	now := s.now()
	duration := now.Sub(previous.FirstSeenAt)
	if duration < 0 {
		duration = 0
	}
	if strings.TrimSpace(recoveryTitle) == "" {
		recoveryTitle = "رفع مشکل: " + previous.Title
	}
	detail := "رخداد برطرف شد. تعداد دفعات ثبت‌شده: " + itoa(previous.Count) +
		". مدت وضعیت: " + itoa(int(duration.Minutes())) + " دقیقه."
	if canNotify {
		if _, err := s.store.EnqueueAlert(ctx, storage.Alert{
			EventKey: eventKey + ".recovered", Severity: "RECOVERY",
			Title: Sanitize(recoveryTitle), Detail: detail,
		}, now); err != nil {
			return err
		}
	}
	previous.Active = false
	previous.LastSeenAt = now
	previous.ResolvedEpoch = epochSeconds(now)
	return s.saveEventState(ctx, eventKey, previous)
}

func (s *Service) loadEventState(ctx context.Context, eventKey string) (eventState, bool, error) {
	var previous eventState
	found, err := s.store.GetState(ctx, stateKey(eventKey), &previous)
	if err != nil {
		return eventState{}, false, err
	}
	if !found {
		found, err = s.store.GetState(ctx, legacyStateKey(eventKey), &previous)
		if err != nil {
			return eventState{}, false, err
		}
	}
	if found {
		previous.normalizeEpochs()
	}
	return previous, found, nil
}

func (s *Service) saveEventState(ctx context.Context, eventKey string, state eventState) error {
	state.normalizeEpochs()
	return s.store.SetState(ctx, stateKey(eventKey), state)
}

func (state *eventState) normalizeEpochs() {
	if state.FirstSeenAt.IsZero() && state.FirstSeenEpoch > 0 {
		state.FirstSeenAt = time.Unix(0, int64(state.FirstSeenEpoch*float64(time.Second)))
	}
	if state.LastSeenAt.IsZero() && state.LastSeenEpoch > 0 {
		state.LastSeenAt = time.Unix(0, int64(state.LastSeenEpoch*float64(time.Second)))
	}
	if state.LastNotifiedAt.IsZero() && state.LastNotifiedEpoch > 0 {
		state.LastNotifiedAt = time.Unix(0, int64(state.LastNotifiedEpoch*float64(time.Second)))
	}
	if state.FirstSeenEpoch <= 0 && !state.FirstSeenAt.IsZero() {
		state.FirstSeenEpoch = epochSeconds(state.FirstSeenAt)
	}
	if state.LastSeenEpoch <= 0 && !state.LastSeenAt.IsZero() {
		state.LastSeenEpoch = epochSeconds(state.LastSeenAt)
	}
	if state.LastNotifiedEpoch <= 0 && !state.LastNotifiedAt.IsZero() {
		state.LastNotifiedEpoch = epochSeconds(state.LastNotifiedAt)
	}
}

func epochSeconds(value time.Time) float64 {
	if value.IsZero() {
		return 0
	}
	return float64(value.UnixNano()) / float64(time.Second)
}

func stateKey(eventKey string) string {
	sum := sha256.Sum256([]byte(eventKey))
	return statePrefix + hex.EncodeToString(sum[:16])
}

func legacyStateKey(eventKey string) string {
	sum := sha256.Sum256([]byte(eventKey))
	return legacyStatePrefix + hex.EncodeToString(sum[:16])
}

func Sanitize(value string) string {
	value = botTokenInText.ReplaceAllString(value, "[توکن مخفی]")
	value = secretInText.ReplaceAllString(value, "$1$2[مخفی]")
	value = credentialsURL.ReplaceAllString(value, "$1[اطلاعات ورود مخفی]@")
	value = strings.TrimSpace(value)
	if len(value) > 700 {
		value = value[:700]
	}
	return value
}

func (s *Service) Run(ctx context.Context) {
	s.logger.Info("management alert worker started")
	defer s.logger.Info("management alert worker stopped")
	if err := s.CheckUserBotHealth(ctx); err != nil && ctx.Err() == nil {
		s.logger.Warn("user-bot health check failed", "error", err)
	}
	if err := s.RunOnce(ctx); err != nil && ctx.Err() == nil {
		s.logger.Warn("initial alert delivery cycle failed", "error", err)
	}
	ticker := time.NewTicker(workerPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.CheckUserBotHealth(ctx); err != nil && ctx.Err() == nil {
				s.logger.Warn("user-bot health check failed", "error", err)
			}
			if err := s.RunOnce(ctx); err != nil && ctx.Err() == nil {
				s.logger.Warn("alert delivery cycle failed", "error", err)
			}
		}
	}
}

func (s *Service) RunOnce(ctx context.Context) error {
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(settings["alerts_telegram_token"])
	destination := strings.TrimSpace(settings["alerts_telegram_chat_id"])
	if settings["alerts_enabled"] != "1" || token == "" || destination == "" {
		return nil
	}
	alert, err := s.store.ClaimDueAlerts(ctx, s.now(), alertLease)
	if err != nil || alert == nil {
		return err
	}

	text := formatAlert(*alert)
	sendErr := s.client.SendTextMessage(ctx, token, "telegram:"+destination, text)
	now := s.now()
	if sendErr == nil {
		if err := s.store.MarkAlertSent(ctx, alert.ID, now); err != nil {
			return err
		}
		if err := s.store.SetState(ctx, "alerts.last_sent_at", now.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
		s.logger.Info("management alert sent", "alert_id", alert.ID, "event_key", alert.EventKey, "severity", alert.Severity)
		return nil
	}

	apiErr := new(telegram.APIError)
	permanent := !errors.As(sendErr, &apiErr) || !apiErr.Temporary() || alert.Attempts >= maxAttempts
	delay := retryDelay(alert.Attempts)
	if errors.As(sendErr, &apiErr) && apiErr.RetryAfter > delay {
		delay = apiErr.RetryAfter
	}
	updateCtx := ctx
	cancel := func() {}
	if ctx.Err() != nil {
		updateCtx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
		delay = 5 * time.Second
		permanent = false
	}
	defer cancel()
	if err := s.store.ScheduleAlertRetry(updateCtx, alert.ID, now.Add(delay), Sanitize(sendErr.Error()), permanent); err != nil {
		return err
	}
	s.logger.Warn("management alert delivery failed",
		"alert_id", alert.ID, "event_key", alert.EventKey,
		"attempt", alert.Attempts, "permanent", permanent,
		"error", Sanitize(sendErr.Error()))
	return nil
}

func formatAlert(alert storage.Alert) string {
	labels := map[string]string{
		"CRITICAL": "بحرانی", "ERROR": "خطا", "WARNING": "هشدار",
		"RECOVERY": "رفع مشکل", "INFO": "اطلاع‌رسانی",
	}
	severity := strings.ToUpper(alert.Severity)
	if label, ok := labels[severity]; ok {
		severity = label
	}
	message := "🚨 هشدار مدیریتی دیده‌بان بورس ایران\n" +
		"سطح: " + severity + "\n" +
		"رویداد: " + alert.Title + "\n" +
		"زمان: " + alert.CreatedAt
	if detail := strings.TrimSpace(alert.Detail); detail != "" {
		message += "\n\nجزئیات:\n" + detail
	}
	return message
}

func retryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	seconds := math.Pow(2, float64(attempt-1)) * 15
	if seconds > maxRetry.Seconds() {
		seconds = maxRetry.Seconds()
	}
	return time.Duration(seconds) * time.Second
}

func itoa(value int) string {
	return strconv.Itoa(value)
}
