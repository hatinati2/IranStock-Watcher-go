package collector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	managementalerts "github.com/hatinati2/IranStock-Watcher-go/internal/alerts"
	"github.com/hatinati2/IranStock-Watcher-go/internal/jalali"
	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

const (
	StatusStateKey        = "collector.status"
	supervisorFlow        = "0"
	supervisorMessageTop  = 200
	codalItemsPerSymbol   = 10
	minTSETMCInterval     = 15 * time.Second
	minCodalInterval      = 60 * time.Second
	defaultTSETMCInterval = 45 * time.Second
	defaultCodalInterval  = 120 * time.Second
)

type ProviderStatus struct {
	Enabled       bool      `json:"enabled"`
	LastAttemptAt time.Time `json:"last_attempt_at,omitempty"`
	LastSuccessAt time.Time `json:"last_success_at,omitempty"`
	NextRunAt     time.Time `json:"next_run_at,omitempty"`
	LastInserted  int       `json:"last_inserted"`
	LastError     string    `json:"last_error,omitempty"`
}

type Status struct {
	TSETMC ProviderStatus `json:"tsetmc"`
	Codal  ProviderStatus `json:"codal"`
}

type CycleResult struct {
	TSETMCFetched  int
	TSETMCInserted int
	CodalFetched   int
	CodalInserted  int
}

type Collector struct {
	store  *storage.Store
	tsetmc *marketdata.TSETMCClient
	alerts *managementalerts.Service
	logger *slog.Logger
	now    func() time.Time
}

func New(store *storage.Store, tsetmc *marketdata.TSETMCClient, logger *slog.Logger) *Collector {
	if tsetmc == nil {
		tsetmc = marketdata.NewTSETMCClient(nil, "")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Collector{
		store: store, tsetmc: tsetmc,
		alerts: managementalerts.New(store, nil, logger),
		logger: logger, now: time.Now,
	}
}

func (c *Collector) Run(ctx context.Context) {
	c.logger.Info("market collector started")
	defer c.logger.Info("market collector stopped")

	if err := c.RunDue(ctx); err != nil && ctx.Err() == nil {
		c.logger.Warn("initial collector cycle completed with errors", "error", err)
	}

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.RunDue(ctx); err != nil && ctx.Err() == nil {
				c.logger.Warn("collector cycle completed with errors", "error", err)
			}
		}
	}
}

// RunDue runs providers whose persisted next-run timestamps have elapsed.
func (c *Collector) RunDue(ctx context.Context) error {
	settings, err := c.store.Settings(ctx)
	if err != nil {
		return fmt.Errorf("load collector settings: %w", err)
	}
	status, err := c.loadStatus(ctx)
	if err != nil {
		return err
	}
	now := c.now()
	var cycleErrors []error

	tsetmcInterval := configuredInterval(settings["poll_interval"], defaultTSETMCInterval, minTSETMCInterval)
	if status.TSETMC.NextRunAt.IsZero() || !now.Before(status.TSETMC.NextRunAt) {
		providerCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		allowBackfill := settings["send_history"] == "1"
		allowDelivery := allowBackfill || !status.TSETMC.LastSuccessAt.IsZero()
		fetched, inserted, collectErr := c.collectTSETMC(providerCtx, settings, allowDelivery, allowBackfill)
		cancel()
		status.TSETMC = updatedProviderStatus(status.TSETMC, now, tsetmcInterval, inserted, collectErr)
		if collectErr != nil {
			cycleErrors = append(cycleErrors, fmt.Errorf("TSETMC: %w", collectErr))
		}
		c.recordProviderAlert(ctx, "collector.tsetmc", "خطای دریافت اطلاعات ناظر TSETMC", collectErr)
		if err := c.saveStatus(ctx, status); err != nil {
			cycleErrors = append(cycleErrors, err)
		}
		c.logger.Info("TSETMC collector cycle finished", "fetched", fetched, "inserted", inserted, "error", errorText(collectErr))
	}

	codalEnabled := settings["codal_enabled"] == "1"
	if !codalEnabled {
		shouldSaveDisabledState := status.Codal.Enabled || !status.Codal.NextRunAt.IsZero()
		status.Codal.Enabled = false
		status.Codal.NextRunAt = time.Time{}
		if shouldSaveDisabledState {
			if err := c.saveStatus(ctx, status); err != nil {
				cycleErrors = append(cycleErrors, err)
			}
		}
	} else {
		codalInterval := configuredInterval(settings["codal_interval"], defaultCodalInterval, minCodalInterval)
		if status.Codal.NextRunAt.IsZero() || !now.Before(status.Codal.NextRunAt) {
			providerCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			allowBackfill := settings["send_history"] == "1"
			allowDelivery := allowBackfill || !status.Codal.LastSuccessAt.IsZero()
			fetched, inserted, collectErr := c.collectCodal(providerCtx, settings, allowDelivery, allowBackfill)
			cancel()
			status.Codal = updatedProviderStatus(status.Codal, now, codalInterval, inserted, collectErr)
			status.Codal.Enabled = true
			if collectErr != nil {
				cycleErrors = append(cycleErrors, fmt.Errorf("Codal: %w", collectErr))
			}
			c.recordProviderAlert(ctx, "collector.codal", "خطای دریافت اطلاعیه‌های کدال", collectErr)
			if err := c.saveStatus(ctx, status); err != nil {
				cycleErrors = append(cycleErrors, err)
			}
			c.logger.Info("Codal collector cycle finished", "fetched", fetched, "inserted", inserted, "error", errorText(collectErr))
		}
	}
	return errors.Join(cycleErrors...)
}

// RunOnce forces one collection cycle for both providers. It is mainly used by
// tests and controlled diagnostics; scheduled operation uses RunDue.
func (c *Collector) RunOnce(ctx context.Context) (CycleResult, error) {
	settings, err := c.store.Settings(ctx)
	if err != nil {
		return CycleResult{}, fmt.Errorf("load collector settings: %w", err)
	}
	status, err := c.loadStatus(ctx)
	if err != nil {
		return CycleResult{}, err
	}
	now := c.now()
	result := CycleResult{}

	allowTSETMCBackfill := settings["send_history"] == "1"
	allowTSETMCDelivery := allowTSETMCBackfill || !status.TSETMC.LastSuccessAt.IsZero()
	fetched, inserted, tsetmcErr := c.collectTSETMC(ctx, settings, allowTSETMCDelivery, allowTSETMCBackfill)
	result.TSETMCFetched, result.TSETMCInserted = fetched, inserted
	status.TSETMC = updatedProviderStatus(status.TSETMC, now, configuredInterval(settings["poll_interval"], defaultTSETMCInterval, minTSETMCInterval), inserted, tsetmcErr)
	c.recordProviderAlert(ctx, "collector.tsetmc", "خطای دریافت اطلاعات ناظر TSETMC", tsetmcErr)

	var codalErr error
	if settings["codal_enabled"] == "1" {
		status.Codal.Enabled = true
		allowCodalBackfill := settings["send_history"] == "1"
		allowCodalDelivery := allowCodalBackfill || !status.Codal.LastSuccessAt.IsZero()
		result.CodalFetched, result.CodalInserted, codalErr = c.collectCodal(ctx, settings, allowCodalDelivery, allowCodalBackfill)
		status.Codal = updatedProviderStatus(status.Codal, now, configuredInterval(settings["codal_interval"], defaultCodalInterval, minCodalInterval), result.CodalInserted, codalErr)
		status.Codal.Enabled = true
		c.recordProviderAlert(ctx, "collector.codal", "خطای دریافت اطلاعیه‌های کدال", codalErr)
	} else {
		status.Codal.Enabled = false
		status.Codal.NextRunAt = time.Time{}
	}

	saveErr := c.saveStatus(ctx, status)
	return result, errors.Join(tsetmcErr, codalErr, saveErr)
}

func (c *Collector) Status(ctx context.Context) (Status, error) {
	return c.loadStatus(ctx)
}

func (c *Collector) loadStatus(ctx context.Context) (Status, error) {
	var status Status
	found, err := c.store.GetState(ctx, StatusStateKey, &status)
	if err != nil {
		return Status{}, err
	}
	if !found {
		status.Codal.Enabled = true
	}
	return status, nil
}

func (c *Collector) saveStatus(ctx context.Context, status Status) error {
	if err := c.store.SetState(ctx, StatusStateKey, status); err != nil {
		return fmt.Errorf("persist collector status: %w", err)
	}
	return nil
}

func updatedProviderStatus(previous ProviderStatus, now time.Time, interval time.Duration, inserted int, collectErr error) ProviderStatus {
	previous.Enabled = true
	previous.LastAttemptAt = now
	previous.LastInserted = inserted
	previous.LastError = errorText(collectErr)
	previous.NextRunAt = now.Add(interval)
	if delay := retryAfter(collectErr); delay > interval {
		previous.NextRunAt = now.Add(delay)
	}
	if collectErr == nil {
		previous.LastSuccessAt = now
	}
	return previous
}

func configuredInterval(raw string, fallback, minimum time.Duration) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || seconds < 1 || seconds > 86400 {
		return fallback
	}
	value := time.Duration(seconds) * time.Second
	if value < minimum {
		return minimum
	}
	return value
}

func retryAfter(err error) time.Duration {
	var upstream *marketdata.HTTPError
	if !errors.As(err, &upstream) || upstream.StatusCode != 429 || upstream.RetryAfter == "" {
		return 0
	}
	if seconds, parseErr := strconv.Atoi(strings.TrimSpace(upstream.RetryAfter)); parseErr == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if date, parseErr := http.ParseTime(upstream.RetryAfter); parseErr == nil {
		if delay := time.Until(date); delay > 0 {
			return delay
		}
	}
	return 0
}

func (c *Collector) recordProviderAlert(ctx context.Context, key, title string, collectErr error) {
	if collectErr != nil {
		if err := c.alerts.Report(ctx, key, title, collectErr.Error(), "ERROR"); err != nil {
			c.logger.Warn("could not queue provider management alert", "provider", key, "error", err)
		}
		return
	}
	if err := c.alerts.Resolve(ctx, key, "بازیابی سرویس: "+title); err != nil {
		c.logger.Warn("could not queue provider recovery alert", "provider", key, "error", err)
	}
}


func (c *Collector) configuredStartDate(settings map[string]string) (time.Time, error) {
	raw := strings.TrimSpace(settings["start_date"])
	if raw == "" {
		return jalali.FromGregorian(c.now()).Gregorian(), nil
	}
	value, err := jalali.Parse(raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid Jalali start_date: %w", err)
	}
	return value.Gregorian(), nil
}

func (c *Collector) collectTSETMC(ctx context.Context, settings map[string]string, allowDelivery, allowBackfill bool) (fetched, inserted int, err error) {
	startDate, err := c.configuredStartDate(settings)
	if err != nil {
		return 0, 0, err
	}
	messages, err := c.tsetmc.MessagesByFlow(ctx, supervisorFlow, supervisorMessageTop)
	if err != nil {
		return 0, 0, err
	}
	fetched = len(messages)
	var destinations []string
	if allowDelivery {
		destinations = telegramDestinations(settings, "tsetmc")
	}
	for _, message := range messages {
		title := strings.TrimSpace(message.Title)
		if title == "" {
			continue
		}
		body := strings.TrimSpace(message.Body)
		published, validDate := jalali.ParsePublishedDate(string(message.Date))
		if !validDate || published.Before(startDate) {
			continue
		}
		if !matchesKeywords(title+" "+body, settings["include_keywords"], settings["exclude_keywords"]) {
			continue
		}
		externalID := strings.TrimSpace(string(message.ID))
		if externalID == "" || externalID == "0" {
			externalID = stableID(string(message.Flow), string(message.Date), string(message.Time), title, message.Body)
		}
		symbol := strings.TrimSpace(message.Symbol)
		if symbol == "" {
			symbol = "بازار"
		}
		wasInserted, enqueueErr := c.saveMessage(ctx, storage.Message{
			Source: "tsetmc", ExternalID: externalID, Symbol: symbol, Title: title,
			Body: body, PublishedAt: combineDateTime(string(message.Date), string(message.Time)),
		}, destinations, allowDelivery, allowBackfill)
		if enqueueErr != nil {
			return fetched, inserted, fmt.Errorf("persist TSETMC message %s: %w", externalID, enqueueErr)
		}
		if wasInserted {
			inserted++
		}
	}
	return fetched, inserted, nil
}

func (c *Collector) collectCodal(ctx context.Context, settings map[string]string, allowDelivery, allowBackfill bool) (fetched, inserted int, err error) {
	startDate, err := c.configuredStartDate(settings)
	if err != nil {
		return 0, 0, err
	}
	items, err := c.store.Watchlist(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("read watchlist for Codal: %w", err)
	}
	var destinations []string
	if allowDelivery {
		destinations = telegramDestinations(settings, "codal")
	}
	var cycleErrors []error
	for i, watchItem := range items {
		if ctx.Err() != nil {
			return fetched, inserted, errors.Join(append(cycleErrors, ctx.Err())...)
		}
		filings, fetchErr := c.tsetmc.CodalByInsCode(ctx, codalItemsPerSymbol, watchItem.InstrumentCode)
		if fetchErr != nil {
			cycleErrors = append(cycleErrors, fmt.Errorf("%s: %w", watchItem.Symbol, fetchErr))
			var upstream *marketdata.HTTPError
			if errors.Is(fetchErr, marketdata.ErrRateLimited) ||
				(errors.As(fetchErr, &upstream) && upstream.StatusCode == http.StatusForbidden) {
				break
			}
			continue
		}
		fetched += len(filings)
		for _, filing := range filings {
			title := strings.TrimSpace(filing.Title)
			if title == "" {
				continue
			}
			externalID := codalExternalID(filing, watchItem)
			symbol := strings.TrimSpace(filing.Symbol)
			if symbol == "" {
				symbol = watchItem.Symbol
			}
			body := codalBody(filing)
			publishedAt := strings.TrimSpace(filing.PublishDateTimeGregorian)
			if publishedAt == "" {
				publishedAt = string(filing.PublishDateTimeDEven)
			}
			published, validDate := jalali.ParsePublishedDate(publishedAt)
			if !validDate || published.Before(startDate) {
				continue
			}
			wasInserted, enqueueErr := c.saveMessage(ctx, storage.Message{
				Source: "codal", ExternalID: externalID, Symbol: symbol, Title: title,
				Body: body, PublishedAt: publishedAt,
			}, destinations, allowDelivery, allowBackfill)
			if enqueueErr != nil {
				cycleErrors = append(cycleErrors, fmt.Errorf("persist Codal filing %s: %w", externalID, enqueueErr))
				continue
			}
			if wasInserted {
				inserted++
			}
		}
		if i < len(items)-1 {
			if err := sleepContext(ctx, 150*time.Millisecond); err != nil {
				return fetched, inserted, errors.Join(append(cycleErrors, err)...)
			}
		}
	}
	return fetched, inserted, errors.Join(cycleErrors...)
}

func (c *Collector) saveMessage(
	ctx context.Context,
	message storage.Message,
	destinations []string,
	allowDelivery, allowBackfill bool,
) (bool, error) {
	if !allowDelivery || len(destinations) == 0 {
		_, inserted, err := c.store.EnqueueMessage(ctx, message, nil)
		return inserted, err
	}
	if allowBackfill {
		_, inserted, err := c.store.EnqueueMessage(ctx, message, destinations)
		return inserted, err
	}

	// Without historical delivery, only a message first discovered after the
	// initial baseline gets delivery targets. Existing rows are not backfilled.
	_, inserted, err := c.store.EnqueueMessage(ctx, message, nil)
	if err != nil || !inserted {
		return inserted, err
	}
	_, _, err = c.store.EnqueueMessage(ctx, message, destinations)
	return inserted, err
}

func telegramDestinations(settings map[string]string, source string) []string {
	if strings.TrimSpace(settings["telegram_token"]) == "" {
		return nil
	}
	key := "telegram_" + source + "_channel_id"
	target := strings.TrimSpace(settings[key])
	if target == "" {
		target = strings.TrimSpace(settings["telegram_channel_id"])
	}
	if target == "" {
		target = strings.TrimSpace(settings["telegram_chat_id"])
	}
	if target == "" {
		return nil
	}
	return []string{"telegram:" + target}
}

func codalExternalID(filing marketdata.CodalPreparedItem, watchItem storage.WatchItem) string {
	for _, value := range []string{
		string(filing.TracingNo),
		string(filing.ID),
		string(filing.MainTableRowID),
	} {
		value = strings.TrimSpace(value)
		if value != "" && value != "0" {
			return watchItem.InstrumentCode + ":" + value
		}
	}
	return stableID(watchItem.InstrumentCode, filing.Symbol, filing.Title,
		string(filing.PublishDateTimeDEven), filing.PublishDateTimeGregorian)
}

func codalBody(filing marketdata.CodalPreparedItem) string {
	parts := make([]string, 0, 4)
	if name := strings.TrimSpace(filing.Name); name != "" {
		parts = append(parts, name)
	}
	if tracing := strings.TrimSpace(string(filing.TracingNo)); tracing != "" {
		parts = append(parts, "کد پیگیری: "+tracing)
	}
	if string(filing.MainTableRowID) != "" && string(filing.MainTableRowID) != "0" {
		parts = append(parts, "شناسه گزارش: "+string(filing.MainTableRowID))
	}
	if string(filing.HasPDFReport) == "1" {
		parts = append(parts, "فایل PDF موجود است")
	}
	return strings.Join(parts, " | ")
}

func combineDateTime(dateValue, timeValue string) string {
	dateValue = strings.TrimSpace(dateValue)
	timeValue = strings.TrimSpace(timeValue)
	if dateValue == "" {
		return timeValue
	}
	if timeValue == "" {
		return dateValue
	}
	return dateValue + " " + timeValue
}

func stableID(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(sum[:])
}

func sleepContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
