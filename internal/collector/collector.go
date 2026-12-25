package collector

import (
	"context"
	"crypto/sha1"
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
	"github.com/hatinati2/IranStock-Watcher-go/internal/apiproviders"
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
	codal  *marketdata.CodalClient
	brsapi *marketdata.BrsAPIClient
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
		codal:  marketdata.NewCodalClient(nil, ""),
		brsapi: marketdata.NewBrsAPIClient(nil, ""),
		alerts: managementalerts.New(store, nil, logger),
		logger: logger, now: time.Now,
	}
}

// SetCodalClient shares Codal's process-wide request spacing and cooldown gate
// with the HTTP panel, matching the Python application's shared lock.
func (c *Collector) SetCodalClient(client *marketdata.CodalClient) {
	if client != nil {
		c.codal = client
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

func (c *Collector) collectCodal(
	ctx context.Context,
	settings map[string]string,
	allowDelivery, allowBackfill bool,
) (fetched, inserted int, err error) {
	providerSettings, err := apiproviders.FromValues(settings)
	if err != nil {
		return 0, 0, err
	}
	items, err := c.store.Watchlist(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("read watchlist for Codal: %w", err)
	}
	if len(items) == 0 {
		return 0, 0, nil
	}

	type attempt struct {
		Provider string
		Result   string
	}
	attempts := make([]attempt, 0, len(providerSettings.Enabled))
	var providerErrors []error
	for _, providerID := range providerSettings.OrderedEnabled() {
		var got, saved int
		var providerErr error
		switch providerID {
		case apiproviders.BrsAPICodal:
			got, saved, providerErr = c.collectBrsAPICodal(
				ctx, settings, providerSettings, items, allowDelivery, allowBackfill,
			)
		case apiproviders.CodalSearch:
			got, saved, providerErr = c.collectCodalSearch(
				ctx, settings, items, allowDelivery, allowBackfill,
			)
		case apiproviders.TSETMCPreparedSymbol:
			got, saved, providerErr = c.collectCodalPreparedSymbol(
				ctx, settings, items, allowDelivery, allowBackfill,
			)
		case apiproviders.TSETMCPreparedGlobal:
			got, saved, providerErr = c.collectCodalPreparedGlobal(
				ctx, settings, items, allowDelivery, allowBackfill,
			)
		default:
			providerErr = fmt.Errorf("unknown Codal provider %q", providerID)
		}

		if providerErr == nil {
			attempts = append(attempts, attempt{Provider: providerID, Result: "ok"})
			if err := c.store.SetState(ctx, "collector.codal.last_provider", providerID); err != nil {
				return got, saved, fmt.Errorf("persist selected Codal provider: %w", err)
			}
			if err := c.store.SetState(ctx, "collector.codal.provider_attempts", attempts); err != nil {
				return got, saved, fmt.Errorf("persist Codal provider attempts: %w", err)
			}
			return got, saved, nil
		}

		attempts = append(attempts, attempt{Provider: providerID, Result: "error"})
		providerErrors = append(providerErrors, fmt.Errorf("%s: %w", providerID, providerErr))
		if err := c.store.SetState(ctx, "collector.codal.provider_attempts", attempts); err != nil {
			providerErrors = append(providerErrors, fmt.Errorf("persist Codal provider attempts: %w", err))
		}
		if ctx.Err() != nil {
			break
		}
	}
	return 0, 0, fmt.Errorf("تمام منابع دریافت اطلاعیه‌های کدال ناموفق بودند: %w", errors.Join(providerErrors...))
}

func (c *Collector) collectCodalPreparedSymbol(
	ctx context.Context,
	settings map[string]string,
	items []storage.WatchItem,
	allowDelivery, allowBackfill bool,
) (fetched, inserted int, err error) {
	startDate, err := c.configuredStartDate(settings)
	if err != nil {
		return 0, 0, err
	}
	destinations := codalDestinations(settings, allowDelivery)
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
			message, ok := preparedCodalMessage(filing, watchItem, startDate)
			if !ok {
				continue
			}
			wasInserted, enqueueErr := c.saveMessage(
				ctx, message, destinations, allowDelivery, allowBackfill,
			)
			if enqueueErr != nil {
				cycleErrors = append(cycleErrors, fmt.Errorf(
					"persist Codal filing %s: %w", message.ExternalID, enqueueErr,
				))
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

func (c *Collector) collectCodalPreparedGlobal(
	ctx context.Context,
	settings map[string]string,
	items []storage.WatchItem,
	allowDelivery, allowBackfill bool,
) (fetched, inserted int, err error) {
	startDate, err := c.configuredStartDate(settings)
	if err != nil {
		return 0, 0, err
	}
	filings, err := c.tsetmc.CodalPreparedGlobal(ctx, 100)
	if err != nil {
		return 0, 0, err
	}
	fetched = len(filings)
	symbols := make(map[string]storage.WatchItem, len(items))
	for _, item := range items {
		symbols[marketdata.NormalizePersian(item.Symbol)] = item
	}
	destinations := codalDestinations(settings, allowDelivery)
	for _, filing := range filings {
		instrument, exists := symbols[marketdata.NormalizePersian(filing.Symbol)]
		if !exists {
			continue
		}
		message, ok := preparedCodalMessage(filing, instrument, startDate)
		if !ok {
			continue
		}
		wasInserted, enqueueErr := c.saveMessage(
			ctx, message, destinations, allowDelivery, allowBackfill,
		)
		if enqueueErr != nil {
			return fetched, inserted, fmt.Errorf("persist global Codal filing %s: %w", message.ExternalID, enqueueErr)
		}
		if wasInserted {
			inserted++
		}
	}
	return fetched, inserted, nil
}

type codalSearchState struct {
	SeenIDs          []string `json:"seen_ids"`
	BackfillPage     int      `json:"backfill_page"`
	BaselineBackfill bool     `json:"baseline_backfill"`
}

type codalSearchCandidate struct {
	ExternalID string
	Letter     marketdata.CodalLetter
}

func (c *Collector) collectCodalSearch(
	ctx context.Context,
	settings map[string]string,
	items []storage.WatchItem,
	allowDelivery, allowBackfill bool,
) (fetched, inserted int, err error) {
	startDate, err := c.configuredStartDate(settings)
	if err != nil {
		return 0, 0, err
	}
	fromDate := jalali.FromGregorian(startDate).ASCII()
	toDate := jalali.FromGregorian(c.now()).ASCII()
	destinations := codalDestinations(settings, allowDelivery)

	type backfillJob struct {
		item                     storage.WatchItem
		stateKey                 string
		state                    codalSearchState
		seen                     map[string]struct{}
		scanned                  []string
		backfillPage             int
		totalPages               int
		suppressBackfillDelivery bool
	}
	jobs := make([]backfillJob, 0, len(items))

	// Match Python: check the latest page for every watchlist symbol first.
	// Older pages are processed only after every symbol's latest page is read.
	for _, watchItem := range items {
		if err := ctx.Err(); err != nil {
			return fetched, inserted, err
		}
		stateKey := "collector.codal.search." + watchItem.InstrumentCode
		var state codalSearchState
		foundState, stateErr := c.store.GetState(ctx, stateKey, &state)
		if stateErr != nil {
			return fetched, inserted, fmt.Errorf("read Codal search cursor for %s: %w", watchItem.Symbol, stateErr)
		}
		baseline := !foundState
		seen := make(map[string]struct{}, len(state.SeenIDs)+marketdata.CodalPageSize)
		for _, id := range state.SeenIDs {
			if id = strings.TrimSpace(id); id != "" {
				seen[id] = struct{}{}
			}
		}

		first, fetchErr := c.codal.SearchFilingsRange(ctx, watchItem.Symbol, 1, fromDate, toDate)
		if fetchErr != nil {
			return fetched, inserted, fmt.Errorf("%s page 1: %w", watchItem.Symbol, fetchErr)
		}
		fetched += len(first.Letters)
		totalPages := 1
		if first.Total > 0 {
			totalPages = (first.Total + marketdata.CodalPageSize - 1) / marketdata.CodalPageSize
			if totalPages > 10000 {
				totalPages = 10000
			}
		}

		job := backfillJob{
			item: watchItem, stateKey: stateKey, state: state, seen: seen,
			totalPages:               totalPages,
			backfillPage:             state.BackfillPage,
			suppressBackfillDelivery: state.BaselineBackfill,
		}
		if !foundState {
			job.backfillPage = 2
		} else if job.backfillPage == 0 {
			// A zero cursor is the completed marker written by earlier Go builds.
			job.backfillPage = totalPages + 1
		}
		if job.backfillPage < 2 {
			job.backfillPage = 2
		}
		if job.backfillPage > totalPages {
			job.suppressBackfillDelivery = false
		}
		if baseline && job.backfillPage > 0 && job.backfillPage <= totalPages {
			job.suppressBackfillDelivery = true
		}

		candidates := codalSearchCandidates(first.Letters, watchItem, job.seen, &job.scanned)
		added, saveErr := c.saveDirectCodalCandidates(
			ctx, candidates, watchItem, startDate, destinations, allowDelivery, allowBackfill,
		)
		if saveErr != nil {
			return fetched, inserted, saveErr
		}
		inserted += added

		if job.backfillPage > totalPages {
			job.suppressBackfillDelivery = false
		} else if baseline || state.BaselineBackfill {
			job.suppressBackfillDelivery = true
		}
		if persistErr := c.persistCodalSearchState(ctx, job.stateKey, job.state, job.seen, job.scanned, job.backfillPage, job.suppressBackfillDelivery); persistErr != nil {
			return fetched, inserted, persistErr
		}
		jobs = append(jobs, job)
	}

	// Python applies a single budget of eight historical pages to the whole
	// watchlist, in watchlist order, after all page-one requests have completed.
	budget := marketdata.CodalBackfillPageBudget
	for _, job := range jobs {
		page := job.backfillPage
		if page == 0 || budget == 0 {
			continue
		}
		backfillDelivery := allowDelivery && (!job.suppressBackfillDelivery || allowBackfill)
		for page <= job.totalPages && budget > 0 {
			if err := ctx.Err(); err != nil {
				return fetched, inserted, err
			}
			result, fetchErr := c.codal.SearchFilingsRange(ctx, job.item.Symbol, page, fromDate, toDate)
			if fetchErr != nil {
				return fetched, inserted, fmt.Errorf("%s backfill page %d: %w", job.item.Symbol, page, fetchErr)
			}
			fetched += len(result.Letters)
			candidates := codalSearchCandidates(result.Letters, job.item, job.seen, &job.scanned)
			added, saveErr := c.saveDirectCodalCandidates(
				ctx, candidates, job.item, startDate, destinations, backfillDelivery, allowBackfill,
			)
			if saveErr != nil {
				return fetched, inserted, saveErr
			}
			inserted += added
			budget--

			// The Python collector stops paging once a page contains any report
			// older than the configured inclusive start date.
			oldest, hasDate := oldestCodalReportDate(result.Letters)
			page++
			if hasDate && oldest.Before(startDate) {
				page = job.totalPages + 1
			}
			if persistErr := c.persistCodalSearchState(ctx, job.stateKey, job.state, job.seen, job.scanned, page, job.suppressBackfillDelivery && page <= job.totalPages); persistErr != nil {
				return fetched, inserted, persistErr
			}
		}
		job.backfillPage = page
		if budget == 0 {
			break
		}
	}
	return fetched, inserted, nil
}

func codalSearchCandidates(
	letters []marketdata.CodalLetter,
	watchItem storage.WatchItem,
	seen map[string]struct{},
	scanned *[]string,
) []codalSearchCandidate {
	candidates := make([]codalSearchCandidate, 0, len(letters))
	pageSeen := make(map[string]struct{}, len(letters))
	for _, letter := range letters {
		reportSymbol := strings.TrimSpace(letter.Symbol)
		if reportSymbol == "" || marketdata.NormalizePersian(reportSymbol) != marketdata.NormalizePersian(watchItem.Symbol) {
			continue
		}
		externalID := directCodalExternalID(letter, watchItem)
		if _, duplicate := pageSeen[externalID]; duplicate {
			continue
		}
		pageSeen[externalID] = struct{}{}
		if _, exists := seen[externalID]; exists {
			continue
		}
		seen[externalID] = struct{}{}
		*scanned = append(*scanned, externalID)
		candidates = append(candidates, codalSearchCandidate{ExternalID: externalID, Letter: letter})
	}
	return candidates
}

func (c *Collector) saveDirectCodalCandidates(
	ctx context.Context,
	candidates []codalSearchCandidate,
	watchItem storage.WatchItem,
	startDate time.Time,
	destinations []string,
	deliver, allowBackfill bool,
) (int, error) {
	inserted := 0
	for _, candidate := range candidates {
		filing := candidate.Letter
		title := firstNonEmpty(strings.TrimSpace(filing.Title), "اطلاعیه جدید کدال")
		publishedAt := codalLetterPublishedAt(filing)
		published, validDate := jalali.ParsePublishedDate(publishedAt)
		if !validDate || published.Before(startDate) {
			continue
		}
		symbol := strings.TrimSpace(filing.Symbol)
		body := strings.TrimSpace(filing.CompanyName)
		link := normalizedCodalURL(filing.URL)
		wasInserted, enqueueErr := c.saveMessage(ctx, storage.Message{
			Source: "codal", ExternalID: candidate.ExternalID, Symbol: symbol,
			Title: title, Body: body, PublishedAt: jalali.FormatCodalDateTime(publishedAt), URL: link,
		}, destinations, deliver, allowBackfill)
		if enqueueErr != nil {
			return inserted, fmt.Errorf("persist Codal search result %s: %w", candidate.ExternalID, enqueueErr)
		}
		if wasInserted {
			inserted++
		}
	}
	return inserted, nil
}

func codalLetterPublishedAt(letter marketdata.CodalLetter) string {
	return firstNonEmpty(
		strings.TrimSpace(letter.PublishDate),
		strings.TrimSpace(letter.SentDate),
		strings.TrimSpace(string(letter.PublishDateTimeGregorian)),
		strings.TrimSpace(string(letter.SentDateTimeGregorian)),
		strings.TrimSpace(string(letter.Published)),
		strings.TrimSpace(string(letter.Sent)),
	)
}

func oldestCodalReportDate(letters []marketdata.CodalLetter) (time.Time, bool) {
	var oldest time.Time
	for _, letter := range letters {
		published, ok := jalali.ParsePublishedDate(codalLetterPublishedAt(letter))
		if !ok {
			continue
		}
		if oldest.IsZero() || published.Before(oldest) {
			oldest = published
		}
	}
	return oldest, !oldest.IsZero()
}

func (c *Collector) persistCodalSearchState(
	ctx context.Context,
	stateKey string,
	previous codalSearchState,
	seen map[string]struct{},
	scanned []string,
	backfillPage int,
	baselineBackfill bool,
) error {
	updatedIDs := make([]string, 0, len(scanned)+len(previous.SeenIDs))
	updatedSet := make(map[string]struct{}, len(scanned)+len(previous.SeenIDs))
	for _, id := range scanned {
		if _, exists := updatedSet[id]; !exists {
			updatedSet[id] = struct{}{}
			updatedIDs = append(updatedIDs, id)
		}
	}
	for _, id := range previous.SeenIDs {
		if _, exists := updatedSet[id]; !exists {
			updatedSet[id] = struct{}{}
			updatedIDs = append(updatedIDs, id)
		}
	}
	for id := range seen {
		if _, exists := updatedSet[id]; !exists {
			updatedSet[id] = struct{}{}
			updatedIDs = append(updatedIDs, id)
		}
	}
	if len(updatedIDs) > 5000 {
		updatedIDs = updatedIDs[:5000]
	}
	if err := c.store.SetState(ctx, stateKey, codalSearchState{
		SeenIDs: updatedIDs, BackfillPage: backfillPage, BaselineBackfill: baselineBackfill,
	}); err != nil {
		return fmt.Errorf("persist Codal search cursor: %w", err)
	}
	return nil
}
func directCodalExternalID(filing marketdata.CodalLetter, watchItem storage.WatchItem) string {
	tracingNo := strings.TrimSpace(string(filing.TracingNo))
	if tracingNo != "" && tracingNo != "0" {
		return tracingNo
	}
	publishedAt := firstNonEmpty(strings.TrimSpace(filing.PublishDate), strings.TrimSpace(filing.SentDate))
	material := strings.Join([]string{
		strings.TrimSpace(filing.Symbol), strings.TrimSpace(filing.Title),
		publishedAt, strings.TrimSpace(filing.URL),
	}, "|")
	digest := sha1.Sum([]byte(material))
	return hex.EncodeToString(digest[:])
}

func (c *Collector) collectBrsAPICodal(
	ctx context.Context,
	settings map[string]string,
	providerSettings apiproviders.Settings,
	items []storage.WatchItem,
	allowDelivery, allowBackfill bool,
) (fetched, inserted int, err error) {
	if providerSettings.BrsAPIKey == "" {
		return 0, 0, errors.New("کلید BrsApi در تنظیمات مدیریت APIها ثبت نشده است.")
	}
	startDate, err := c.configuredStartDate(settings)
	if err != nil {
		return 0, 0, err
	}
	watchSymbols := make(map[string]storage.WatchItem, len(items))
	for _, item := range items {
		watchSymbols[marketdata.NormalizePersian(item.Symbol)] = item
	}
	jalaliStart := jalali.FromGregorian(startDate).ASCII()
	jalaliEnd := jalali.FromGregorian(c.now()).ASCII()
	dateStart := strings.ReplaceAll(jalaliStart, "/", "-")
	dateEnd := strings.ReplaceAll(jalaliEnd, "/", "-")
	first, err := c.brsapi.FetchCodalPage(ctx, providerSettings.BrsAPIKey, 1, dateStart, dateEnd)
	if err != nil {
		return 0, 0, err
	}
	destinations := codalDestinations(settings, allowDelivery)
	process := func(page marketdata.BrsAPIPage) error {
		fetched += len(page.Data)
		for _, report := range page.Data {
			if strings.TrimSpace(string(report.TracingNo)) == "" {
				continue
			}
			instrument, ok := watchSymbols[marketdata.NormalizePersian(report.Symbol)]
			if !ok {
				continue
			}
			publishedAt := strings.TrimSpace(report.PublishDate)
			if report.PublishTime != "" {
				publishedAt += " " + strings.TrimSpace(report.PublishTime)
			}
			published, validDate := jalali.ParsePublishedDate(publishedAt)
			if !validDate || published.Before(startDate) {
				continue
			}
			externalID := strings.TrimSpace(string(report.TracingNo))
			title := firstNonEmpty(strings.TrimSpace(report.Title), "اطلاعیه جدید کدال")
			message := storage.Message{
				Source: "codal", ExternalID: externalID, Symbol: instrument.Symbol,
				Title: title, Body: strings.TrimSpace(report.CompanyName),
				PublishedAt: jalali.FormatCodalDateTime(publishedAt), URL: normalizedCodalURL(report.URL),
			}
			wasInserted, enqueueErr := c.saveMessage(
				ctx, message, destinations, allowDelivery, allowBackfill,
			)
			if enqueueErr != nil {
				return fmt.Errorf("persist BrsApi Codal filing %s: %w", externalID, enqueueErr)
			}
			if wasInserted {
				inserted++
			}
		}
		return nil
	}
	if err := process(first); err != nil {
		return fetched, inserted, err
	}
	totalPages := first.CountPages
	if totalPages < 1 {
		totalPages = 1
	}
	budget := providerSettings.PagesPerCycle
	if budget < 2 {
		budget = 2
	}
	if budget > 100 {
		budget = 100
	}
	nextPage, err := c.nextBrsAPIBackfillPage(ctx)
	if err != nil {
		return fetched, inserted, err
	}
	page := nextPage
	for requests := 1; requests < budget && page <= totalPages; requests++ {
		if ctx.Err() != nil {
			return fetched, inserted, ctx.Err()
		}
		payload, fetchErr := c.brsapi.FetchCodalPage(ctx, providerSettings.BrsAPIKey, page, dateStart, dateEnd)
		if fetchErr != nil {
			return fetched, inserted, fetchErr
		}
		if err := process(payload); err != nil {
			return fetched, inserted, err
		}
		if len(payload.Data) < 20 {
			page = totalPages + 1
			break
		}
		page++
	}
	if page > totalPages {
		page = 2
	}
	if page < 2 {
		page = 2
	}
	if err := c.store.SetState(ctx, "collector.codal.brsapi.next_page", page); err != nil {
		return fetched, inserted, fmt.Errorf("persist BrsApi pagination cursor: %w", err)
	}
	return fetched, inserted, nil
}

func (c *Collector) nextBrsAPIBackfillPage(ctx context.Context) (int, error) {
	var next int
	found, err := c.store.GetState(ctx, "collector.codal.brsapi.next_page", &next)
	if err != nil {
		return 0, err
	}
	if !found || next < 2 {
		return 2, nil
	}
	return next, nil
}

func preparedCodalMessage(
	filing marketdata.CodalPreparedItem,
	watchItem storage.WatchItem,
	startDate time.Time,
) (storage.Message, bool) {
	symbol := strings.TrimSpace(filing.Symbol)
	if symbol == "" || marketdata.NormalizePersian(symbol) != marketdata.NormalizePersian(watchItem.Symbol) {
		return storage.Message{}, false
	}
	title := firstNonEmpty(strings.TrimSpace(filing.Title), "اطلاعیه جدید کدال")
	publishedAt := preparedCodalPublishedAt(filing)
	published, validDate := jalali.ParsePublishedDate(publishedAt)
	if !validDate || published.Before(startDate) {
		return storage.Message{}, false
	}
	return storage.Message{
		Source: "codal", ExternalID: codalExternalID(filing),
		Symbol: symbol, Title: title, Body: codalBody(filing),
		PublishedAt: jalali.FormatCodalDateTime(publishedAt), URL: normalizedCodalURL(filing.URL),
	}, true
}

func codalDestinations(settings map[string]string, allowDelivery bool) []string {
	if !allowDelivery {
		return nil
	}
	return telegramDestinations(settings, "codal")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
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

func preparedCodalPublishedAt(filing marketdata.CodalPreparedItem) string {
	return firstNonEmpty(
		filing.PublishDate,
		filing.SentDate,
		filing.PublishDateTimeGregorian,
		filing.SentDateTimeGregorian,
		string(filing.Published),
		string(filing.Sent),
	)
}

// Codal's Python store_codal uses only TracingNo/tracing_no. Its fallback
// SHA-1 is Symbol|Title|PublishDateTime/SentDateTime|Url, with no InsCode prefix.
func codalExternalID(filing marketdata.CodalPreparedItem) string {
	tracing := firstNonEmpty(string(filing.TracingNo), string(filing.TracingNoSnake))
	if tracing != "" {
		return tracing
	}
	material := strings.Join([]string{
		strings.TrimSpace(filing.Symbol),
		filing.Title,
		firstNonEmpty(filing.PublishDate, filing.SentDate),
		filing.URL,
	}, "|")
	digest := sha1.Sum([]byte(material))
	return hex.EncodeToString(digest[:])
}

func codalBody(filing marketdata.CodalPreparedItem) string {
	return strings.TrimSpace(firstNonEmpty(
		filing.CompanyName, filing.Company, filing.Name, filing.L30,
	))
}

func normalizedCodalURL(value string) string {
	link := strings.TrimSpace(value)
	if link != "" && !strings.HasPrefix(link, "http") {
		link = "https://www.codal.ir/" + strings.TrimLeft(link, "/")
	}
	if link == "" {
		return "https://www.codal.ir/"
	}
	return link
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
