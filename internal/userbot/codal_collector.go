package userbot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/apiproviders"
	"github.com/hatinati2/IranStock-Watcher-go/internal/jalali"
	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

const (
	userBotCodalPageSize       = 20
	userBotCodalMaxPages       = 10
	userBotCodalMaxSeen        = 5000
	userBotCodalRateLimitState = "codal_rate_limit_state"
	userBotCodalSeenPrefix     = "codal_seen_"
	userBotCodalBackfillPrefix = "codal_backfill_page_"
	userBotCodalBaselinePrefix = "codal_baseline_backfill_"
	userBotCodalPartialPrefix  = "codal_partial_baseline_since_"
	userBotBrsSeenState        = "brsapi_codal_seen_ids"
	userBotBrsBackfillState    = "brsapi_codal_backfill_page"
	userBotBrsBaselineState    = "brsapi_codal_baseline_epoch"
)

type CodalSearchSource interface {
	SearchFilingsRange(context.Context, string, int, string, string) (marketdata.CodalSearchResult, error)
}

type CodalPreparedSource interface {
	CodalByInsCode(context.Context, int, string) ([]marketdata.CodalPreparedItem, error)
	CodalPreparedGlobal(context.Context, int) ([]marketdata.CodalPreparedItem, error)
}

type BrsAPISource interface {
	FetchCodalPage(context.Context, string, int, string, string) (marketdata.BrsAPIPage, error)
}

type CodalSettingsLoader func(context.Context) (apiproviders.Settings, error)

type CodalCollectionSummary struct {
	Symbols                 int
	ReportsSeen             int
	NewReports              int
	DeliveriesQueued        int
	PagesRead               int
	Errors                  int
	PaginationTruncated     int
	RateLimited             bool
	CooldownSeconds         int
	SymbolsSkippedRateLimit int
	FallbackUsed            bool
	FallbackSource          string
	UnresolvedSymbols       int
	ProviderOrder           []string
	Duration                time.Duration
}

type CodalCollector struct {
	store    *Store
	search   CodalSearchSource
	prepared CodalPreparedSource
	brsapi   BrsAPISource
	settings CodalSettingsLoader
	logger   *slog.Logger
	now      func() time.Time
}

func NewCodalCollector(
	store *Store,
	search CodalSearchSource,
	prepared CodalPreparedSource,
	brsapi BrsAPISource,
	settings CodalSettingsLoader,
	logger *slog.Logger,
) *CodalCollector {
	if logger == nil {
		logger = slog.Default()
	}
	return &CodalCollector{
		store: store, search: search, prepared: prepared, brsapi: brsapi,
		settings: settings, logger: logger, now: time.Now,
	}
}

type codalInstrument struct {
	InsCode string
	Symbol  string
	Name    string
}

type codalReport struct {
	TracingNo            string
	SourceTracingNo      string
	Symbol               string
	Title                string
	Company              string
	PublishDate          string
	SentDate             string
	PublishDateGregorian string
	SentDateGregorian    string
	Published            string
	Sent                 string
	URL                  string
	ID                   string
}

type codalCandidate struct {
	externalID string
	report     codalReport
	epoch      *float64
}

type codalSymbolResult struct {
	reportsSeen         int
	newReports          int
	deliveriesQueued    int
	pagesRead           int
	paginationTruncated bool
}

type codalCooldownState struct {
	CooldownUntilEpoch float64 `json:"cooldown_until_epoch"`
	RetryAfterHeader   string  `json:"retry_after_header"`
	RetryAfterSeconds  int     `json:"retry_after_seconds"`
	CooldownSeconds    int     `json:"cooldown_seconds"`
}

type codalRateLimitError struct {
	cooldownSeconds int
	alreadyActive   bool
	retryAfter      string
}

func (e *codalRateLimitError) Error() string {
	return "Codal rate-limit cooldown is active"
}

func (c *CodalCollector) Poll(ctx context.Context) CodalCollectionSummary {
	started := c.now()
	summary := CodalCollectionSummary{}
	if ctx.Err() != nil {
		return summary
	}
	if c.store == nil || c.settings == nil {
		summary.Errors = 1
		return summary
	}

	providerSettings, err := c.settings(ctx)
	if err != nil {
		summary.Errors = 1
		summary.Duration = c.now().Sub(started)
		c.logger.Error("user-bot Codal provider settings could not be loaded", "error", err)
		return summary
	}
	subscribed, err := c.store.SubscribedSymbols(ctx)
	if err != nil {
		summary.Errors = 1
		summary.Duration = c.now().Sub(started)
		c.logger.Error("user-bot Codal subscriptions could not be loaded", "error", err)
		return summary
	}

	instruments := make(map[string]codalInstrument, len(subscribed))
	order := make([]string, 0, len(subscribed))
	for _, item := range subscribed {
		key := normalizeCodalSymbol(item.Symbol)
		if key == "" {
			continue
		}
		if _, exists := instruments[key]; exists {
			continue
		}
		instruments[key] = codalInstrument{
			InsCode: strings.TrimSpace(item.InsCode),
			Symbol:  strings.TrimSpace(item.Symbol),
			Name:    strings.TrimSpace(item.Name),
		}
		order = append(order, key)
	}
	summary.Symbols = len(instruments)
	summary.ProviderOrder = providerSettings.OrderedEnabled()
	if len(instruments) == 0 {
		summary.Duration = c.now().Sub(started)
		return summary
	}

	pending := make(map[string]struct{}, len(instruments))
	for _, key := range order {
		pending[key] = struct{}{}
	}
	attemptedFallback := false
	for providerIndex, provider := range summary.ProviderOrder {
		if ctx.Err() != nil || len(pending) == 0 {
			break
		}
		if providerIndex > 0 {
			attemptedFallback = true
		}
		switch provider {
		case apiproviders.BrsAPICodal:
			// BrsApi is global: always scan all personal subscriptions, not only
			// the remaining fallback subset, so its global cursor cannot hide
			// reports from symbols that become fallback candidates later.
			result, providerErr := c.pollBrsAPI(ctx, providerSettings, instruments, order)
			summary.add(result)
			if providerErr == nil {
				clear(pending)
				summary.FallbackSource = provider
			} else {
				summary.Errors++
				var rateLimit *marketdata.HTTPError
				if errors.As(providerErr, &rateLimit) && rateLimit.StatusCode == http.StatusTooManyRequests {
					summary.RateLimited = true
					summary.CooldownSeconds = codalRetryAfter(rateLimit.RetryAfter)
				}
				c.logger.Warn("user-bot BrsApi Codal provider failed",
					"error_type", fmt.Sprintf("%T", providerErr))
			}
		case apiproviders.CodalSearch:
			failed, result, providerErr := c.pollDirectCodal(ctx, instruments, order, pending)
			summary.add(result)
			for key := range pending {
				if _, remains := failed[key]; !remains {
					delete(pending, key)
				}
			}
			if len(failed) == 0 && providerErr == nil {
				summary.FallbackSource = provider
			}
			if providerErr != nil {
				summary.Errors++
				var rateLimit *codalRateLimitError
				if errors.As(providerErr, &rateLimit) {
					summary.RateLimited = true
					summary.CooldownSeconds = rateLimit.cooldownSeconds
					summary.SymbolsSkippedRateLimit = len(failed)
				}
				c.logger.Warn("user-bot direct Codal provider had failures",
					"error_type", fmt.Sprintf("%T", providerErr))
			}
		case apiproviders.TSETMCPreparedSymbol:
			result, failed := c.pollPreparedBySymbol(ctx, instruments, order, pending)
			summary.add(result)
			for key := range pending {
				if _, remains := failed[key]; !remains {
					delete(pending, key)
				}
			}
			if len(failed) == 0 {
				summary.FallbackSource = provider
			}
			if len(failed) > 0 {
				summary.Errors++
			}
		case apiproviders.TSETMCPreparedGlobal:
			result, providerErr := c.pollPreparedGlobal(ctx, instruments, order, pending)
			summary.add(result)
			if providerErr == nil {
				clear(pending)
				summary.FallbackSource = provider
			} else {
				summary.Errors++
				c.logger.Warn("user-bot global prepared Codal provider failed",
					"error_type", fmt.Sprintf("%T", providerErr))
			}
		}
	}
	summary.FallbackUsed = attemptedFallback && summary.FallbackSource != ""
	summary.UnresolvedSymbols = len(pending)
	summary.Duration = c.now().Sub(started)
	level := slog.LevelInfo
	if summary.Errors > 0 || summary.UnresolvedSymbols > 0 || summary.PaginationTruncated > 0 || summary.RateLimited {
		level = slog.LevelWarn
	}
	c.logger.Log(ctx, level, "user-bot Codal collection cycle completed",
		"symbols", summary.Symbols,
		"reports_seen", summary.ReportsSeen,
		"new_reports", summary.NewReports,
		"deliveries_queued", summary.DeliveriesQueued,
		"pages_read", summary.PagesRead,
		"pagination_truncated_symbols", summary.PaginationTruncated,
		"rate_limited", summary.RateLimited,
		"cooldown_seconds", summary.CooldownSeconds,
		"symbols_skipped_rate_limit", summary.SymbolsSkippedRateLimit,
		"fallback_used", summary.FallbackUsed,
		"fallback_source", summary.FallbackSource,
		"unresolved_symbols", summary.UnresolvedSymbols,
		"errors", summary.Errors,
		"duration_ms", summary.Duration.Milliseconds())
	return summary
}

func (s *CodalCollectionSummary) add(result codalSymbolResult) {
	s.ReportsSeen += result.reportsSeen
	s.NewReports += result.newReports
	s.DeliveriesQueued += result.deliveriesQueued
	s.PagesRead += result.pagesRead
	if result.paginationTruncated {
		s.PaginationTruncated++
	}
}

func (c *CodalCollector) pollDirectCodal(
	ctx context.Context,
	instruments map[string]codalInstrument,
	order []string,
	pending map[string]struct{},
) (map[string]struct{}, codalSymbolResult, error) {
	failed := make(map[string]struct{})
	result := codalSymbolResult{}
	if c.search == nil {
		for key := range pending {
			failed[key] = struct{}{}
		}
		return failed, result, errors.New("direct Codal search source is unavailable")
	}
	cooldown, active, err := c.readCodalCooldown(ctx)
	if err != nil {
		for key := range pending {
			failed[key] = struct{}{}
		}
		return failed, result, err
	}
	if active {
		for _, key := range order {
			if _, ok := pending[key]; ok {
				failed[key] = struct{}{}
			}
		}
		rateLimit := &codalRateLimitError{
			cooldownSeconds: cooldown.CooldownSeconds,
			alreadyActive:   cooldown.CooldownUntilEpoch > 0,
			retryAfter:      cooldown.RetryAfterHeader,
		}
		c.noteRateLimit(rateLimit, len(failed))
		return failed, result, rateLimit
	}

	for index, key := range order {
		if _, eligible := pending[key]; !eligible {
			continue
		}
		if ctx.Err() != nil {
			failed[key] = struct{}{}
			continue
		}
		symbolResult, pollErr := c.pollDirectSymbol(ctx, instruments[key])
		result.reportsSeen += symbolResult.reportsSeen
		result.newReports += symbolResult.newReports
		result.deliveriesQueued += symbolResult.deliveriesQueued
		result.pagesRead += symbolResult.pagesRead
		if symbolResult.paginationTruncated {
			result.paginationTruncated = true
		}
		if pollErr == nil {
			continue
		}
		var rateLimit *codalRateLimitError
		var upstream *marketdata.HTTPError
		if errors.As(pollErr, &rateLimit) || (errors.As(pollErr, &upstream) && upstream.StatusCode == http.StatusTooManyRequests) || errors.Is(pollErr, marketdata.ErrRateLimited) {
			if rateLimit == nil {
				rateLimit = c.persistRateLimit(ctx, upstream)
			}
			for _, remainingKey := range order[index:] {
				if _, eligible := pending[remainingKey]; eligible {
					failed[remainingKey] = struct{}{}
				}
			}
			c.noteRateLimit(rateLimit, len(failed))
			return failed, result, pollErr
		}
		failed[key] = struct{}{}
		c.logger.Warn("user-bot Codal symbol poll failed",
			"symbol", instruments[key].Symbol,
			"error_type", fmt.Sprintf("%T", pollErr))
	}
	if len(failed) > 0 {
		return failed, result, fmt.Errorf("direct Codal search failed for %d subscribed symbol(s)", len(failed))
	}
	return failed, result, nil
}

func (c *CodalCollector) pollDirectSymbol(ctx context.Context, instrument codalInstrument) (codalSymbolResult, error) {
	result := codalSymbolResult{}
	insCode := instrument.InsCode
	if insCode == "" {
		return result, errors.New("Codal subscription instrument code is missing")
	}
	stateKey := userBotCodalSeenPrefix + insCode
	backfillKey := userBotCodalBackfillPrefix + insCode
	baselineBackfillKey := userBotCodalBaselinePrefix + insCode
	partialBaselineKey := userBotCodalPartialPrefix + insCode

	var previous []string
	foundPrevious, stateErr := c.store.GetGlobalState(ctx, stateKey, &previous)
	baseline := !foundPrevious || previous == nil || stateErr != nil
	seen := make(map[string]struct{}, len(previous)+userBotCodalPageSize*userBotCodalMaxPages)
	for _, id := range previous {
		if id = strings.TrimSpace(id); id != "" {
			seen[id] = struct{}{}
		}
	}
	var pendingPage *int
	if _, err := c.store.GetGlobalState(ctx, backfillKey, &pendingPage); err != nil {
		pendingPage = nil
	}
	var baselineBackfill bool
	if _, err := c.store.GetGlobalState(ctx, baselineBackfillKey, &baselineBackfill); err != nil {
		baselineBackfill = false
	}
	var partialBaselineSince *float64
	if found, err := c.store.GetGlobalState(ctx, partialBaselineKey, &partialBaselineSince); err != nil || !found {
		partialBaselineSince = nil
	}

	cutoffEpoch := float64(c.now().Add(-maxUserBotNotificationAge).UnixNano()) / float64(time.Second)
	fromDate := "1300/01/01"
	toDate := jalali.FromGregorian(c.now()).ASCII()
	totalPages := 0
	pagesRead := 0
	scannedIDs := make([]string, 0, userBotCodalPageSize*userBotCodalMaxPages)
	scannedSet := make(map[string]struct{}, userBotCodalPageSize*userBotCodalMaxPages)
	latestCandidates := make([]codalCandidate, 0)
	latestCandidateIDs := make(map[string]struct{})
	backfillCandidates := make([]codalCandidate, 0)
	backfillCandidateIDs := make(map[string]struct{})
	headTruncated := false
	backfillTruncated := false
	headNextPage := 1

	fetchPage := func(page int) ([]marketdata.CodalLetter, error) {
		response, err := c.search.SearchFilingsRange(ctx, instrument.Symbol, page, fromDate, toDate)
		if err != nil {
			return nil, err
		}
		if page == 1 && response.Total >= 0 {
			totalPages = (response.Total + userBotCodalPageSize - 1) / userBotCodalPageSize
		}
		pagesRead++
		result.pagesRead++
		return response.Letters, nil
	}

	inspectPage := func(reports []marketdata.CodalLetter, target *[]codalCandidate, targetIDs map[string]struct{}) (pageIDs []string, hasKnown, allKnown, allOld bool) {
		idsBeforePage := make(map[string]struct{}, len(seen)+len(scannedSet))
		for id := range seen {
			idsBeforePage[id] = struct{}{}
		}
		for id := range scannedSet {
			idsBeforePage[id] = struct{}{}
		}
		pageEpochs := make([]*float64, 0, len(reports))
		allKnown = true
		for _, item := range reports {
			report := reportFromCodalLetter(item)
			if normalizeCodalSymbol(report.Symbol) != normalizeCodalSymbol(instrument.Symbol) {
				continue
			}
			externalID := codalExternalID(report)
			pageIDs = append(pageIDs, externalID)
			epoch, _ := codalPublishedEpoch(report)
			pageEpochs = append(pageEpochs, epoch)
			if _, exists := idsBeforePage[externalID]; exists {
				hasKnown = true
			} else {
				allKnown = false
				if _, exists := targetIDs[externalID]; !exists {
					targetIDs[externalID] = struct{}{}
					*target = append(*target, codalCandidate{externalID: externalID, report: report, epoch: epoch})
				}
			}
			if _, exists := scannedSet[externalID]; !exists {
				scannedSet[externalID] = struct{}{}
				scannedIDs = append(scannedIDs, externalID)
			}
		}
		if len(pageIDs) == 0 {
			allKnown = false
			allOld = false
		} else {
			allOld = true
			for _, epoch := range pageEpochs {
				if epoch == nil || *epoch >= cutoffEpoch {
					allOld = false
					break
				}
			}
		}
		return pageIDs, hasKnown, allKnown, allOld
	}

	for page := 1; page <= userBotCodalMaxPages; page++ {
		if totalPages > 0 && page > totalPages {
			break
		}
		reports, err := fetchPage(page)
		if err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			var upstream *marketdata.HTTPError
			if errors.As(err, &upstream) && upstream.StatusCode == http.StatusTooManyRequests {
				return result, c.persistRateLimit(ctx, upstream)
			}
			if errors.Is(err, marketdata.ErrRateLimited) {
				return result, c.persistRateLimit(ctx, nil)
			}
			return result, err
		}
		result.reportsSeen += len(reports)
		pageIDs, hasKnown, _, allOld := inspectPage(reports, &latestCandidates, latestCandidateIDs)
		headNextPage = page + 1
		if len(reports) == 0 || len(pageIDs) == 0 || hasKnown || allOld {
			break
		}
		if totalPages > 0 && page >= totalPages {
			break
		}
		if len(reports) < userBotCodalPageSize {
			break
		}
		if page == userBotCodalMaxPages {
			headTruncated = true
		}
	}

	shiftedPending := 0
	if pendingPage != nil && *pendingPage > 0 {
		offset := (*pendingPage-1)*userBotCodalPageSize + len(latestCandidateIDs)
		shiftedPending = offset/userBotCodalPageSize + 1
	}
	if headTruncated {
		nextPage := headNextPage
		if shiftedPending > 0 && shiftedPending < nextPage {
			pendingPage = intPointer(shiftedPending)
		} else {
			pendingPage = intPointer(nextPage)
		}
	} else if shiftedPending > 0 {
		pendingPage = intPointer(shiftedPending)
	} else {
		pendingPage = nil
	}

	suppressBackfillDelivery := baselineBackfill
	if pendingPage != nil && pagesRead < userBotCodalMaxPages {
		page := *pendingPage
		for pagesRead < userBotCodalMaxPages {
			if totalPages > 0 && page > totalPages {
				pendingPage = nil
				break
			}
			reports, err := fetchPage(page)
			if err != nil {
				if ctx.Err() != nil {
					return result, ctx.Err()
				}
				var upstream *marketdata.HTTPError
				if errors.As(err, &upstream) && upstream.StatusCode == http.StatusTooManyRequests {
					return result, c.persistRateLimit(ctx, upstream)
				}
				if errors.Is(err, marketdata.ErrRateLimited) {
					return result, c.persistRateLimit(ctx, nil)
				}
				return result, err
			}
			result.reportsSeen += len(reports)
			pageIDs, _, allKnown, allOld := inspectPage(reports, &backfillCandidates, backfillCandidateIDs)
			if len(reports) == 0 || len(pageIDs) == 0 || allKnown || allOld {
				pendingPage = nil
				break
			}
			if totalPages > 0 && page >= totalPages {
				pendingPage = nil
				break
			}
			if len(reports) < userBotCodalPageSize {
				pendingPage = nil
				break
			}
			page++
			pendingPage = intPointer(page)
		}
		if pendingPage != nil && pagesRead >= userBotCodalMaxPages {
			backfillTruncated = true
		}
	}
	paginationTruncated := headTruncated || backfillTruncated
	if headTruncated && pendingPage == nil {
		pendingPage = intPointer(headNextPage)
	}
	if baseline && pendingPage != nil {
		baselineBackfill = true
	} else if baseline && pendingPage == nil {
		baselineBackfill = false
	} else if baselineBackfill && pendingPage == nil {
		baselineBackfill = false
	}

	candidates := make([]codalCandidate, 0, len(latestCandidates)+len(backfillCandidates))
	if !baseline {
		candidates = append(candidates, latestCandidates...)
		if !suppressBackfillDelivery {
			candidates = append(candidates, backfillCandidates...)
		}
	}
	candidates = filterCodalPartialBaseline(candidates, partialBaselineSince)
	candidates = uniqueCodalCandidates(candidates)
	sort.SliceStable(candidates, func(i, j int) bool {
		return epochOrZero(candidates[i].epoch) < epochOrZero(candidates[j].epoch)
	})
	for _, candidate := range candidates {
		inserted, queued, err := c.enqueueCodalCandidate(ctx, instrument, candidate, false)
		if err != nil {
			return result, err
		}
		if inserted {
			result.newReports++
			result.deliveriesQueued += queued
		}
	}

	nextSeen := make([]string, 0, len(scannedIDs)+len(seen))
	seenNext := make(map[string]struct{}, len(scannedIDs)+len(seen))
	for _, id := range scannedIDs {
		if _, exists := seenNext[id]; !exists {
			seenNext[id] = struct{}{}
			nextSeen = append(nextSeen, id)
		}
	}
	for id := range seen {
		if _, exists := seenNext[id]; !exists {
			seenNext[id] = struct{}{}
			nextSeen = append(nextSeen, id)
		}
	}
	if len(nextSeen) > userBotCodalMaxSeen {
		nextSeen = nextSeen[:userBotCodalMaxSeen]
	}
	if err := c.store.SetGlobalState(ctx, stateKey, nextSeen); err != nil {
		return result, fmt.Errorf("save Codal cursor for %s: %w", instrument.Symbol, err)
	}
	if err := c.store.SetGlobalState(ctx, backfillKey, pendingPage); err != nil {
		return result, fmt.Errorf("save Codal backfill cursor for %s: %w", instrument.Symbol, err)
	}
	if err := c.store.SetGlobalState(ctx, baselineBackfillKey, baselineBackfill); err != nil {
		return result, fmt.Errorf("save Codal baseline state for %s: %w", instrument.Symbol, err)
	}
	if partialBaselineSince != nil && pendingPage == nil && !paginationTruncated {
		if err := c.store.SetGlobalState(ctx, partialBaselineKey, nil); err != nil {
			return result, fmt.Errorf("clear Codal partial baseline for %s: %w", instrument.Symbol, err)
		}
	}
	result.paginationTruncated = paginationTruncated
	return result, nil
}

func (c *CodalCollector) pollPreparedBySymbol(
	ctx context.Context,
	instruments map[string]codalInstrument,
	order []string,
	pending map[string]struct{},
) (codalSymbolResult, map[string]struct{}) {
	result := codalSymbolResult{}
	failed := make(map[string]struct{})
	if c.prepared == nil {
		for key := range pending {
			failed[key] = struct{}{}
		}
		return result, failed
	}
	for _, key := range order {
		if _, ok := pending[key]; !ok {
			continue
		}
		if ctx.Err() != nil {
			failed[key] = struct{}{}
			continue
		}
		instrument := instruments[key]
		reports, err := c.prepared.CodalByInsCode(ctx, userBotCodalPageSize, instrument.InsCode)
		if err != nil {
			failed[key] = struct{}{}
			c.logger.Warn("user-bot TSETMC prepared Codal symbol fallback failed",
				"symbol", instrument.Symbol, "error_type", fmt.Sprintf("%T", err))
			continue
		}
		result.reportsSeen += len(reports)
		prepared := make([]codalReport, 0, len(reports))
		for _, item := range reports {
			prepared = append(prepared, reportFromPrepared(item))
		}
		saved, queued, err := c.consumePreparedCodalReports(ctx, instrument, prepared)
		if err != nil {
			failed[key] = struct{}{}
			c.logger.Warn("user-bot prepared Codal symbol rows could not be stored",
				"symbol", instrument.Symbol, "error_type", fmt.Sprintf("%T", err))
			continue
		}
		result.newReports += saved
		result.deliveriesQueued += queued
		partialKey := userBotCodalPartialPrefix + instrument.InsCode
		var partial *float64
		if found, err := c.store.GetGlobalState(ctx, partialKey, &partial); err == nil && found && partial != nil && len(reports) < userBotCodalPageSize {
			if err := c.store.SetGlobalState(ctx, partialKey, nil); err != nil {
				failed[key] = struct{}{}
				continue
			}
		}
	}
	return result, failed
}

func (c *CodalCollector) pollPreparedGlobal(
	ctx context.Context,
	instruments map[string]codalInstrument,
	order []string,
	pending map[string]struct{},
) (codalSymbolResult, error) {
	result := codalSymbolResult{}
	if c.prepared == nil {
		return result, errors.New("TSETMC global prepared Codal source is unavailable")
	}
	bySymbol := make(map[string]codalInstrument, len(pending))
	for _, key := range order {
		if _, ok := pending[key]; ok {
			bySymbol[key] = instruments[key]
		}
	}
	if len(bySymbol) == 0 {
		return result, nil
	}
	snapshotStarted := float64(c.now().UnixNano()) / float64(time.Second)
	reports, err := c.prepared.CodalPreparedGlobal(ctx, 100)
	if err != nil {
		return result, err
	}
	result.reportsSeen = len(reports)
	grouped := make(map[string][]codalReport, len(bySymbol))
	for _, item := range reports {
		report := reportFromPrepared(item)
		key := normalizeCodalSymbol(report.Symbol)
		if _, exists := bySymbol[key]; exists {
			grouped[key] = append(grouped[key], report)
		}
	}
	for _, key := range order {
		instrument, ok := bySymbol[key]
		if !ok {
			continue
		}
		var previous []string
		foundPrevious, cursorErr := c.store.GetGlobalState(ctx, userBotCodalSeenPrefix+instrument.InsCode, &previous)
		baseline := !foundPrevious || previous == nil || cursorErr != nil
		saved, queued, err := c.consumePreparedCodalReports(ctx, instrument, grouped[key])
		if err != nil {
			return result, err
		}
		result.newReports += saved
		result.deliveriesQueued += queued
		partialKey := userBotCodalPartialPrefix + instrument.InsCode
		var existingPartial *float64
		foundPartial, stateErr := c.store.GetGlobalState(ctx, partialKey, &existingPartial)
		if baseline && (stateErr != nil || !foundPartial || existingPartial == nil) {
			if err := c.store.SetGlobalState(ctx, partialKey, snapshotStarted); err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

func (c *CodalCollector) consumePreparedCodalReports(
	ctx context.Context,
	instrument codalInstrument,
	reports []codalReport,
) (int, int, error) {
	stateKey := userBotCodalSeenPrefix + instrument.InsCode
	var previous []string
	foundPrevious, stateErr := c.store.GetGlobalState(ctx, stateKey, &previous)
	baseline := !foundPrevious || previous == nil || stateErr != nil
	seen := make(map[string]struct{}, len(previous))
	for _, id := range previous {
		if strings.TrimSpace(id) != "" {
			seen[strings.TrimSpace(id)] = struct{}{}
		}
	}
	partialKey := userBotCodalPartialPrefix + instrument.InsCode
	var partialBaseline *float64
	if found, err := c.store.GetGlobalState(ctx, partialKey, &partialBaseline); err != nil || !found {
		partialBaseline = nil
	}
	unique := make(map[string]codalReport, len(reports))
	for _, report := range reports {
		if normalizeCodalSymbol(report.Symbol) != normalizeCodalSymbol(instrument.Symbol) {
			continue
		}
		id := codalExternalID(report)
		if _, exists := unique[id]; !exists {
			unique[id] = report
		}
	}
	currentIDs := make([]string, 0, len(unique))
	candidates := make([]codalCandidate, 0, len(unique))
	for id, report := range unique {
		currentIDs = append(currentIDs, id)
		if baseline {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		epoch, _ := codalPublishedEpoch(report)
		if partialBaseline != nil && (epoch == nil || *epoch < *partialBaseline) {
			continue
		}
		candidates = append(candidates, codalCandidate{externalID: id, report: report, epoch: epoch})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return epochOrZero(candidates[i].epoch) < epochOrZero(candidates[j].epoch)
	})
	saved, queued := 0, 0
	for _, candidate := range candidates {
		inserted, deliveries, err := c.enqueueCodalCandidate(ctx, instrument, candidate, true)
		if err != nil {
			return saved, queued, err
		}
		if inserted {
			saved++
			queued += deliveries
		}
	}
	nextSeen := make([]string, 0, len(currentIDs)+len(seen))
	added := make(map[string]struct{}, len(currentIDs)+len(seen))
	for _, id := range currentIDs {
		if _, exists := added[id]; !exists {
			added[id] = struct{}{}
			nextSeen = append(nextSeen, id)
		}
	}
	for id := range seen {
		if _, exists := added[id]; !exists {
			added[id] = struct{}{}
			nextSeen = append(nextSeen, id)
		}
	}
	if len(nextSeen) > userBotCodalMaxSeen {
		nextSeen = nextSeen[:userBotCodalMaxSeen]
	}
	if err := c.store.SetGlobalState(ctx, stateKey, nextSeen); err != nil {
		return saved, queued, fmt.Errorf("save prepared Codal cursor: %w", err)
	}
	return saved, queued, nil
}

func (c *CodalCollector) enqueueCodalCandidate(
	ctx context.Context,
	instrument codalInstrument,
	candidate codalCandidate,
	prepared bool,
) (bool, int, error) {
	title := strings.TrimSpace(candidate.report.Title)
	if title == "" {
		title = "اطلاعیه جدید کدال"
	}
	company := strings.TrimSpace(candidate.report.Company)
	if len([]rune(company)) > 500 {
		company = string([]rune(company)[:500])
	}
	message := MarketMessage{
		Source:         "codal",
		ExternalID:     candidate.externalID,
		InsCode:        instrument.InsCode,
		Symbol:         instrument.Symbol,
		Title:          title,
		Body:           company,
		PublishedAt:    codalDateTimeText(candidate.report),
		URL:            codalReportURL(candidate.report, prepared),
		PublishedEpoch: candidate.epoch,
	}
	return c.store.EnqueueMarketMessage(ctx, message)
}

func (c *CodalCollector) pollBrsAPI(
	ctx context.Context,
	settings apiproviders.Settings,
	instruments map[string]codalInstrument,
	order []string,
) (codalSymbolResult, error) {
	result := codalSymbolResult{}
	if c.brsapi == nil {
		return result, errors.New("BrsApi Codal source is unavailable")
	}
	if strings.TrimSpace(settings.BrsAPIKey) == "" {
		return result, errors.New("BrsApi API key is not configured")
	}
	if len(instruments) == 0 {
		return result, nil
	}
	pageBudget := settings.PagesPerCycle
	if pageBudget < 2 {
		pageBudget = 10
	}
	if pageBudget > 100 {
		pageBudget = 100
	}
	headBudget := (pageBudget + 1) / 2
	backfillBudget := pageBudget - headBudget
	nowTehran := c.now().In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	dateStart := jalali.FromGregorian(nowTehran.AddDate(0, 0, -3)).ASCII()
	dateEnd := jalali.FromGregorian(nowTehran).ASCII()
	dateStart = strings.ReplaceAll(dateStart, "/", "-")
	dateEnd = strings.ReplaceAll(dateEnd, "/", "-")

	var baselineEpoch float64
	foundBaseline, err := c.store.GetGlobalState(ctx, userBotBrsBaselineState, &baselineEpoch)
	if err != nil || !foundBaseline || baselineEpoch <= 0 {
		baselineEpoch = float64(c.now().UnixNano()) / float64(time.Second)
		if err := c.store.SetGlobalState(ctx, userBotBrsBaselineState, baselineEpoch); err != nil {
			return result, fmt.Errorf("save BrsApi Codal baseline: %w", err)
		}
	}
	var previous []string
	if _, err := c.store.GetGlobalState(ctx, userBotBrsSeenState, &previous); err != nil {
		previous = nil
	}
	seen := make(map[string]struct{}, len(previous)+pageBudget*userBotCodalPageSize)
	for _, id := range previous {
		if strings.TrimSpace(id) != "" {
			seen[strings.TrimSpace(id)] = struct{}{}
		}
	}
	var pendingPage *int
	if _, err := c.store.GetGlobalState(ctx, userBotBrsBackfillState, &pendingPage); err != nil {
		pendingPage = nil
	}

	pagesRead := 0
	headNewIDs := 0
	var latestPage marketdata.BrsAPIPage
	truncated := false
	cutoff := float64(c.now().Add(-maxUserBotNotificationAge).UnixNano()) / float64(time.Second)
	processPage := func(page marketdata.BrsAPIPage) (allKnown, hasKnown bool, newIDs, pageLength int, processErr error) {
		latestPage = page
		pageLength = len(page.Data)
		result.reportsSeen += pageLength
		pageIDs := make([]string, 0, pageLength)
		for _, item := range page.Data {
			if id := strings.TrimSpace(string(item.TracingNo)); id != "" {
				pageIDs = append(pageIDs, id)
			}
		}
		existing, err := c.store.ExistingMarketMessageIDs(ctx, "codal", pageIDs)
		if err != nil {
			return false, false, 0, pageLength, err
		}
		knownFlags := make([]bool, 0, pageLength)
		for _, item := range page.Data {
			id := strings.TrimSpace(string(item.TracingNo))
			if id == "" {
				continue
			}
			_, knownByCursor := seen[id]
			_, knownByDB := existing[id]
			known := knownByCursor || knownByDB
			knownFlags = append(knownFlags, known)
			if known {
				continue
			}
			seen[id] = struct{}{}
			newIDs++
			report := reportFromBrsAPI(item)
			instrument, subscribed := instruments[normalizeCodalSymbol(report.Symbol)]
			if !subscribed {
				continue
			}
			epoch, _ := codalPublishedEpoch(report)
			if epoch == nil || *epoch < cutoff || *epoch <= baselineEpoch {
				continue
			}
			candidate := codalCandidate{externalID: id, report: report, epoch: epoch}
			inserted, queued, enqueueErr := c.enqueueCodalCandidate(ctx, instrument, candidate, false)
			if enqueueErr != nil {
				return false, false, newIDs, pageLength, enqueueErr
			}
			if inserted {
				result.newReports++
				result.deliveriesQueued += queued
			}
		}
		allKnown = len(knownFlags) > 0
		for _, known := range knownFlags {
			if !known {
				allKnown = false
				break
			}
			hasKnown = true
		}
		nextSeen := make([]string, 0, len(pageIDs)+len(seen))
		added := make(map[string]struct{}, len(pageIDs)+len(seen))
		for _, id := range pageIDs {
			if _, exists := added[id]; !exists {
				added[id] = struct{}{}
				nextSeen = append(nextSeen, id)
			}
		}
		for id := range seen {
			if _, exists := added[id]; !exists {
				added[id] = struct{}{}
				nextSeen = append(nextSeen, id)
			}
		}
		if len(nextSeen) > 10000 {
			nextSeen = nextSeen[:10000]
		}
		if err := c.store.SetGlobalState(ctx, userBotBrsSeenState, nextSeen); err != nil {
			return false, false, newIDs, pageLength, err
		}
		return allKnown, hasKnown, newIDs, pageLength, nil
	}

	first, err := c.brsapi.FetchCodalPage(ctx, settings.BrsAPIKey, 1, dateStart, dateEnd)
	if err != nil {
		return result, err
	}
	pagesRead++
	totalPages := first.CountPages
	_, _, newIDs, pageLength, err := processPage(first)
	if err != nil {
		return result, err
	}
	headNewIDs += newIDs
	headNextPage := 0
	if first.Status != "no_data" && pageLength == userBotCodalPageSize && totalPages > 1 {
		headNextPage = 2
		lastHead := totalPages
		if lastHead > headBudget {
			lastHead = headBudget
		}
		for pageNo := 2; pageNo <= lastHead; pageNo++ {
			if !brsAPIQuotaAllows(latestPage.Account, 10) {
				headNextPage = pageNo
				truncated = true
				break
			}
			page, fetchErr := c.brsapi.FetchCodalPage(ctx, settings.BrsAPIKey, pageNo, dateStart, dateEnd)
			if fetchErr != nil {
				return result, fetchErr
			}
			pagesRead++
			_, pageHasKnown, pageNewIDs, pageLength, processErr := processPage(page)
			if processErr != nil {
				return result, processErr
			}
			headNewIDs += pageNewIDs
			if pageLength < userBotCodalPageSize {
				headNextPage = 0
				break
			}
			headNextPage = pageNo + 1
			if pageNo == lastHead && pageHasKnown {
				headNextPage = 0
				break
			}
		}
		if headNextPage > totalPages {
			headNextPage = 0
		}
	}

	var shiftedPending *int
	if pendingPage != nil && *pendingPage > 0 {
		offset := (*pendingPage-1)*userBotCodalPageSize + headNewIDs
		shiftedPending = intPointer(offset/userBotCodalPageSize + 1)
	}
	if headNextPage > 0 && (shiftedPending == nil || *shiftedPending > headNextPage) {
		shiftedPending = intPointer(headNextPage)
	}
	nextPending := shiftedPending
	if nextPending != nil && *nextPending <= totalPages && pagesRead < pageBudget && backfillBudget > 0 {
		pageNo := *nextPending
		backfillPages := 0
		for pageNo <= totalPages && backfillPages < backfillBudget && pagesRead < pageBudget {
			if !brsAPIQuotaAllows(latestPage.Account, 50) {
				truncated = true
				break
			}
			page, fetchErr := c.brsapi.FetchCodalPage(ctx, settings.BrsAPIKey, pageNo, dateStart, dateEnd)
			if fetchErr != nil {
				return result, fetchErr
			}
			pagesRead++
			backfillPages++
			pageAllKnown, _, _, pageLength, processErr := processPage(page)
			if processErr != nil {
				return result, processErr
			}
			if pageAllKnown || pageLength < userBotCodalPageSize {
				nextPending = nil
				break
			}
			pageNo++
			nextPending = intPointer(pageNo)
		}
		if nextPending != nil && *nextPending > totalPages {
			nextPending = nil
		}
		if nextPending != nil {
			truncated = true
		}
	}
	if err := c.store.SetGlobalState(ctx, userBotBrsBackfillState, nextPending); err != nil {
		return result, fmt.Errorf("save BrsApi Codal backfill cursor: %w", err)
	}
	result.pagesRead = pagesRead
	result.paginationTruncated = truncated || (nextPending != nil && *nextPending <= totalPages)
	return result, nil
}

func brsAPIQuotaAllows(account marketdata.BrsAPIAccount, reserve int) bool {
	if account.UsageTodayLimit > 0 && account.UsageToday >= account.UsageTodayLimit-reserve {
		return false
	}
	if account.UsageFiveLimit > 0 && account.UsageFiveMin >= account.UsageFiveLimit-10 {
		return false
	}
	return true
}

func (c *CodalCollector) readCodalCooldown(ctx context.Context) (codalCooldownState, bool, error) {
	var state codalCooldownState
	found, err := c.store.GetGlobalState(ctx, userBotCodalRateLimitState, &state)
	if err != nil {
		return state, false, err
	}
	if !found || state.CooldownUntilEpoch <= 0 {
		return state, false, nil
	}
	remainingFloat := state.CooldownUntilEpoch - float64(c.now().UnixNano())/float64(time.Second)
	remaining := int(remainingFloat)
	if float64(remaining) < remainingFloat {
		remaining++
	}
	if remaining <= 0 {
		return state, false, nil
	}
	state.CooldownSeconds = remaining
	return state, true, nil
}

func (c *CodalCollector) persistRateLimit(ctx context.Context, upstream *marketdata.HTTPError) *codalRateLimitError {
	header := ""
	if upstream != nil {
		header = strings.TrimSpace(upstream.RetryAfter)
		if upstream.RetryAfterHeaderSet {
			header = strings.TrimSpace(upstream.RetryAfterHeader)
		}
	}
	retryAfter := codalRetryAfter(header)
	state := codalCooldownState{
		CooldownUntilEpoch: float64(c.now().Add(time.Duration(retryAfter)*time.Second).UnixNano()) / float64(time.Second),
		RetryAfterHeader:   header,
		RetryAfterSeconds:  retryAfter,
		CooldownSeconds:    retryAfter,
	}
	_ = c.store.SetGlobalState(ctx, userBotCodalRateLimitState, state)
	return &codalRateLimitError{cooldownSeconds: retryAfter, retryAfter: header}
}

func (c *CodalCollector) noteRateLimit(err *codalRateLimitError, skipped int) {
	c.logger.Warn("user-bot Codal rate-limit cooldown",
		"cooldown_seconds", err.cooldownSeconds,
		"retry_after_header", err.retryAfter,
		"cooldown_already_active", err.alreadyActive,
		"symbols_skipped", skipped)
}

func codalRetryAfter(raw string) int {
	seconds := 3600
	if value, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
		seconds = value
	}
	if seconds < 60 {
		seconds = 60
	}
	return seconds
}

func normalizeCodalSymbol(value string) string {
	value = marketdata.NormalizePersian(value)
	value = strings.NewReplacer("‍", "", "‌", "", "‏", "", "‎", "").Replace(value)
	return strings.Join(strings.Fields(value), "")
}

func reportFromCodalLetter(item marketdata.CodalLetter) codalReport {
	return codalReport{
		TracingNo:            string(item.TracingNo),
		Symbol:               item.Symbol,
		Title:                item.Title,
		Company:              item.CompanyName,
		PublishDate:          item.PublishDate,
		SentDate:             item.SentDate,
		PublishDateGregorian: string(item.PublishDateTimeGregorian),
		SentDateGregorian:    string(item.SentDateTimeGregorian),
		Published:            string(item.Published),
		Sent:                 string(item.Sent),
		URL:                  item.URL,
	}
}

func reportFromPrepared(item marketdata.CodalPreparedItem) codalReport {
	company := item.Name
	if company == "" {
		company = item.CompanyName
	}
	if company == "" {
		company = item.Company
	}
	if company == "" {
		company = item.L30
	}
	return codalReport{
		TracingNo:            string(item.TracingNo),
		SourceTracingNo:      string(item.TracingNoSnake),
		Symbol:               item.Symbol,
		Title:                item.Title,
		Company:              company,
		PublishDate:          item.PublishDate,
		SentDate:             item.SentDate,
		PublishDateGregorian: item.PublishDateTimeGregorian,
		SentDateGregorian:    item.SentDateTimeGregorian,
		Published:            string(item.Published),
		Sent:                 string(item.Sent),
		URL:                  item.URL,
		ID:                   string(item.ID),
	}
}

func reportFromBrsAPI(item marketdata.BrsAPIAnnouncement) codalReport {
	published := strings.TrimSpace(item.PublishDate)
	if item.PublishTime != "" {
		published += " " + strings.TrimSpace(item.PublishTime)
	}
	return codalReport{
		TracingNo:   string(item.TracingNo),
		Symbol:      item.Symbol,
		Title:       item.Title,
		Company:     item.CompanyName,
		PublishDate: published,
		URL:         item.URL,
	}
}

func codalExternalID(report codalReport) string {
	for _, value := range []string{report.TracingNo, report.SourceTracingNo} {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	parts := []string{
		report.Symbol, report.Symbol, report.Title, report.Title,
		report.PublishDate, report.SentDate, report.PublishDateGregorian,
		report.URL, report.ID,
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:])
}

var codalDateTimePatternUserBot = regexp.MustCompile(`(\d{4})[/.-](\d{1,2})[/.-](\d{1,2})(?:[ T]+(\d{1,2}):(\d{1,2})(?::(\d{1,2}))?)?`)

func codalRawDate(report codalReport) string {
	for _, value := range []string{
		report.PublishDate, report.SentDate, report.PublishDateGregorian,
		report.SentDateGregorian, report.Published, report.Sent,
	} {
		if strings.TrimSpace(value) != "" {
			return jalali.ASCIIDigits(strings.TrimSpace(value))
		}
	}
	return ""
}

func codalPublishedEpoch(report codalReport) (*float64, bool) {
	raw := codalRawDate(report)
	published, valid := jalali.ParsePublishedDate(raw)
	if !valid {
		return nil, false
	}
	hour, minute, second := 0, 0, 0
	match := codalDateTimePatternUserBot.FindStringSubmatch(raw)
	if len(match) > 0 && match[4] != "" {
		var err error
		hour, err = strconv.Atoi(match[4])
		if err != nil {
			return nil, false
		}
		minute, err = strconv.Atoi(match[5])
		if err != nil {
			return nil, false
		}
		if match[6] != "" {
			second, err = strconv.Atoi(match[6])
			if err != nil {
				return nil, false
			}
		}
	}
	if hour > 23 || minute > 59 || second > 59 {
		return nil, false
	}
	year, month, day := published.UTC().Date()
	tehran := time.FixedZone("Asia/Tehran", 3*3600+30*60)
	value := time.Date(year, month, day, hour, minute, second, 0, tehran)
	epoch := float64(value.UnixNano()) / float64(time.Second)
	return &epoch, true
}

func codalDateTimeText(report codalReport) string {
	raw := codalRawDate(report)
	if raw == "" {
		return "نامشخص"
	}
	match := codalDateTimePatternUserBot.FindStringSubmatch(raw)
	if len(match) == 0 {
		published, ok := jalali.ParsePublishedDate(raw)
		if !ok {
			return "نامشخص"
		}
		return jalali.PersianDigits(jalali.FromGregorian(published).ASCII())
	}
	year, err1 := strconv.Atoi(match[1])
	month, err2 := strconv.Atoi(match[2])
	day, err3 := strconv.Atoi(match[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return "نامشخص"
	}
	var dateText string
	if year >= jalali.MinYear && year <= jalali.MaxYear {
		dateText = fmt.Sprintf("%04d/%02d/%02d", year, month, day)
		if _, err := jalali.Parse(dateText); err != nil {
			return "نامشخص"
		}
	} else {
		published, ok := jalali.ParsePublishedDate(raw)
		if !ok {
			return "نامشخص"
		}
		dateText = jalali.FromGregorian(published).ASCII()
	}
	if match[4] != "" && match[5] != "" {
		hour, errH := strconv.Atoi(match[4])
		minute, errM := strconv.Atoi(match[5])
		second := 0
		var errS error
		if match[6] != "" {
			second, errS = strconv.Atoi(match[6])
		}
		if errH == nil && errM == nil && errS == nil {
			dateText += fmt.Sprintf(" %02d:%02d:%02d", hour, minute, second)
		}
	}
	return jalali.PersianDigits(dateText)
}

func codalReportURL(report codalReport, prepared bool) string {
	if prepared {
		tracing := strings.TrimSpace(report.TracingNo)
		if tracing == "" {
			tracing = strings.TrimSpace(report.SourceTracingNo)
		}
		if tracing == "" {
			return "https://www.codal.ir/"
		}
		return "https://www.codal.ir/ReportList.aspx?search&TracingNo=" + url.QueryEscape(tracing)
	}
	link := strings.TrimSpace(report.URL)
	if link == "" {
		return "https://www.codal.ir/"
	}
	if !strings.HasPrefix(link, "http") {
		return "https://www.codal.ir/" + strings.TrimLeft(link, "/")
	}
	return link
}

func filterCodalPartialBaseline(candidates []codalCandidate, partial *float64) []codalCandidate {
	if partial == nil {
		return candidates
	}
	filtered := make([]codalCandidate, 0, len(candidates))
	for _, item := range candidates {
		if item.epoch != nil && *item.epoch >= *partial {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func uniqueCodalCandidates(candidates []codalCandidate) []codalCandidate {
	seen := make(map[string]struct{}, len(candidates))
	result := make([]codalCandidate, 0, len(candidates))
	for _, item := range candidates {
		if _, exists := seen[item.externalID]; exists {
			continue
		}
		seen[item.externalID] = struct{}{}
		result = append(result, item)
	}
	return result
}

func epochOrZero(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func intPointer(value int) *int {
	return &value
}

func (b *Bot) runCodalCollector(ctx context.Context) {
	b.logger.Info("independent user-bot Codal collector started")
	defer b.logger.Info("independent user-bot Codal collector stopped")
	interval := b.config.CodalInterval
	if interval < 1 {
		interval = 180
	}
	for ctx.Err() == nil {
		b.codalCollector.Poll(ctx)
		if !waitContext(ctx, time.Duration(interval)*time.Second) {
			return
		}
	}
}
