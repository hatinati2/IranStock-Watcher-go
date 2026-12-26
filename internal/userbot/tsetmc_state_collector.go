package userbot

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

const (
	tsetmcStateTopLimit  = 500
	tsetmcStateCursorKey = "tsetmc_state_seen_ids"
)

type TSETMCStateSource interface {
	InstrumentStateTop(context.Context, int) ([]marketdata.TSETMCInstrumentState, int, error)
}

type TSETMCStateCollectionSummary struct {
	RowsSeen                int
	RowsNew                 int
	MessagesNew             int
	DeliveriesQueued        int
	MessagesSkippedExisting int
	Baseline                bool
	Errors                  int
	Duration                time.Duration
}

type tsetmcStatePending struct {
	externalID     string
	numericID      string
	insCode        string
	symbol         string
	title          string
	body           string
	publishedAt    string
	publishedEpoch float64
}

type TSETMCStateCollector struct {
	store  *Store
	source TSETMCStateSource
	logger *slog.Logger
}

func NewTSETMCStateCollector(store *Store, source TSETMCStateSource, logger *slog.Logger) *TSETMCStateCollector {
	if logger == nil {
		logger = slog.Default()
	}
	return &TSETMCStateCollector{store: store, source: source, logger: logger}
}

// Poll mirrors poll_tsetmc_state_changes in the Python user-bot. The feed is a
// rolling top-N list, so an empty/invalid response never replaces the cursor.
func (c *TSETMCStateCollector) Poll(ctx context.Context) TSETMCStateCollectionSummary {
	started := time.Now()
	summary := TSETMCStateCollectionSummary{}
	if ctx.Err() != nil {
		summary.Duration = time.Since(started)
		return summary
	}
	if c.store == nil || c.source == nil {
		summary.Errors = 1
		return summary
	}

	instruments, err := c.store.SubscribedSymbols(ctx)
	if err != nil {
		if ctx.Err() != nil {
			summary.Duration = time.Since(started)
			return summary
		}
		summary.Errors = 1
		summary.Duration = time.Since(started)
		c.logger.Error("user-bot TSETMC state subscriptions could not be loaded", "error", err)
		return summary
	}
	if len(instruments) == 0 {
		summary.Duration = time.Since(started)
		return summary
	}

	subscribed := make(map[string]Symbol, len(instruments))
	for _, instrument := range instruments {
		insCode := strings.TrimSpace(instrument.InsCode)
		if insCode == "" {
			continue
		}
		subscribed[insCode] = instrument
	}
	if len(subscribed) == 0 {
		summary.Duration = time.Since(started)
		return summary
	}

	rows, rawRowsSeen, err := c.source.InstrumentStateTop(ctx, tsetmcStateTopLimit)
	if err != nil {
		if ctx.Err() != nil {
			summary.Duration = time.Since(started)
			return summary
		}
		summary.Errors = 1
		summary.Duration = time.Since(started)
		c.logger.Warn("user-bot TSETMC state feed poll failed",
			"error_type", fmt.Sprintf("%T", err))
		return summary
	}
	summary.RowsSeen = rawRowsSeen

	currentIDs := make([]string, 0, len(rows))
	currentIDSet := make(map[string]struct{}, len(rows))
	validRows := make([]stateRowWithID, 0, len(rows))
	for _, row := range rows {
		externalID, ok := normalizePositiveDecimalID(string(row.ID))
		if !ok {
			continue
		}
		if _, exists := currentIDSet[externalID]; exists {
			continue
		}
		currentIDSet[externalID] = struct{}{}
		currentIDs = append(currentIDs, externalID)
		validRows = append(validRows, stateRowWithID{id: externalID, row: row})
	}

	// Do not treat an empty response as a successful baseline: it could be a
	// transient upstream/schema failure and would otherwise reset the cursor.
	if len(validRows) == 0 {
		summary.Duration = time.Since(started)
		return summary
	}

	var previous []string
	hasPrevious, stateErr := c.store.GetGlobalState(ctx, tsetmcStateCursorKey, &previous)
	validPrevious := hasPrevious && len(previous) > 0 && previous != nil
	previousIDs := make(map[string]struct{}, len(previous))
	if validPrevious {
		for _, rawID := range previous {
			id, ok := normalizePositiveDecimalID(rawID)
			if !ok {
				validPrevious = false
				break
			}
			previousIDs[id] = struct{}{}
		}
	}
	if stateErr != nil && ctx.Err() != nil {
		summary.Duration = time.Since(started)
		return summary
	}
	if stateErr != nil {
		c.logger.Warn("user-bot TSETMC state cursor could not be read; establishing baseline",
			"error_type", fmt.Sprintf("%T", stateErr))
		validPrevious = false
	}
	if !validPrevious {
		if err := c.store.SetGlobalState(ctx, tsetmcStateCursorKey, currentIDs); err != nil {
			if ctx.Err() != nil {
				summary.Duration = time.Since(started)
				return summary
			}
			summary.Errors = 1
			summary.Duration = time.Since(started)
			c.logger.Error("user-bot TSETMC state baseline could not be saved", "error", err)
			return summary
		}
		summary.Baseline = true
		summary.Duration = time.Since(started)
		c.logger.Info("user-bot TSETMC state baseline established",
			"rows_seen", summary.RowsSeen, "cursor_size", len(currentIDs))
		return summary
	}

	newRows := make([]stateRowWithID, 0, len(validRows))
	for _, item := range validRows {
		if _, exists := previousIDs[item.id]; !exists {
			newRows = append(newRows, item)
		}
	}
	summary.RowsNew = len(newRows)

	pending := make([]tsetmcStatePending, 0, len(newRows))
	for _, item := range newRows {
		insCode := strings.TrimSpace(string(item.row.InsCode))
		instrument, ok := subscribed[insCode]
		if !ok {
			continue
		}
		publication := parseTSETMCMessagePublication(marketdata.UserBotMarketMessage{
			Date: item.row.Date, Time: item.row.Time,
		})
		if publication.epoch == nil {
			continue
		}
		symbol := strings.TrimSpace(instrument.Symbol)
		if symbol == "" {
			symbol = strings.TrimSpace(string(item.row.Symbol))
		}
		if symbol == "" {
			continue
		}
		statusRaw := string(item.row.StateTitle)
		if statusRaw == "" {
			statusRaw = string(item.row.StateValue)
		}
		if statusRaw == "" {
			statusRaw = "نامشخص"
		}
		statusTitle := strings.TrimSpace(statusRaw)
		body := fmt.Sprintf("وضعیت نماد به «%s» تغییر کرد.", statusTitle)
		underSupervision := strings.ToLower(strings.TrimSpace(asciiDigits(string(item.row.UnderSupervision))))
		if underSupervision != "" && underSupervision != "0" &&
			underSupervision != "false" && underSupervision != "no" {
			body += "\nاین نماد تحت نظارت است."
		}
		pending = append(pending, tsetmcStatePending{
			externalID:     "state-change:" + item.id,
			numericID:      item.id,
			insCode:        insCode,
			symbol:         symbol,
			title:          "تغییر وضعیت نماد " + symbol,
			body:           body,
			publishedAt:    publication.display,
			publishedEpoch: *publication.epoch,
		})
	}

	sort.SliceStable(pending, func(i, j int) bool {
		if pending[i].publishedEpoch != pending[j].publishedEpoch {
			return pending[i].publishedEpoch < pending[j].publishedEpoch
		}
		return comparePositiveDecimalIDs(pending[i].numericID, pending[j].numericID) < 0
	})

	externalIDs := make([]string, 0, len(pending))
	for _, item := range pending {
		externalIDs = append(externalIDs, item.externalID)
	}
	existing, err := c.store.ExistingMarketMessageIDs(ctx, "tsetmc", externalIDs)
	if err != nil {
		if ctx.Err() != nil {
			summary.Duration = time.Since(started)
			return summary
		}
		summary.Errors = 1
		summary.Duration = time.Since(started)
		c.logger.Error("user-bot TSETMC state deduplication failed", "error", err)
		return summary
	}
	summary.MessagesSkippedExisting = len(existing)

	for _, item := range pending {
		if _, exists := existing[item.externalID]; exists {
			continue
		}
		epoch := item.publishedEpoch
		inserted, queued, err := c.store.EnqueueMarketMessage(ctx, MarketMessage{
			Source:         "tsetmc",
			ExternalID:     item.externalID,
			InsCode:        item.insCode,
			Symbol:         item.symbol,
			Title:          item.title,
			Body:           item.body,
			PublishedAt:    item.publishedAt,
			PublishedEpoch: &epoch,
		})
		if err != nil {
			if ctx.Err() != nil {
				summary.Duration = time.Since(started)
				return summary
			}
			summary.Errors = 1
			summary.Duration = time.Since(started)
			c.logger.Error("user-bot TSETMC state message enqueue failed",
				"external_id", item.externalID, "error", err)
			return summary
		}
		if inserted {
			summary.MessagesNew++
			summary.DeliveriesQueued += queued
		}
	}

	// This is a rolling top-500 endpoint, not a paginated history. Save only
	// the IDs present now; the durable unique message key protects old rows
	// that may later reappear in the upstream top-N window.
	if err := c.store.SetGlobalState(ctx, tsetmcStateCursorKey, currentIDs); err != nil {
		if ctx.Err() != nil {
			summary.Duration = time.Since(started)
			return summary
		}
		summary.Errors = 1
		summary.Duration = time.Since(started)
		c.logger.Error("user-bot TSETMC state cursor could not be saved", "error", err)
		return summary
	}
	summary.Duration = time.Since(started)
	level := slog.LevelInfo
	if summary.Errors > 0 {
		level = slog.LevelWarn
	}
	c.logger.Log(ctx, level, "user-bot TSETMC state collection cycle completed",
		"state_rows_seen", summary.RowsSeen,
		"state_rows_new", summary.RowsNew,
		"state_messages_new", summary.MessagesNew,
		"state_deliveries_queued", summary.DeliveriesQueued,
		"state_messages_skipped_existing", summary.MessagesSkippedExisting,
		"state_baseline", summary.Baseline,
		"errors", summary.Errors,
		"duration_ms", summary.Duration.Milliseconds())
	return summary
}

type stateRowWithID struct {
	id  string
	row marketdata.TSETMCInstrumentState
}

func normalizePositiveDecimalID(raw string) (string, bool) {
	raw = asciiDigits(strings.TrimSpace(raw))
	if raw == "" {
		return "", false
	}
	for _, digit := range raw {
		if digit < '0' || digit > '9' {
			return "", false
		}
	}
	canonical := strings.TrimLeft(raw, "0")
	if canonical == "" {
		return "", false
	}
	return canonical, true
}

func comparePositiveDecimalIDs(left, right string) int {
	left, _ = normalizePositiveDecimalID(left)
	right, _ = normalizePositiveDecimalID(right)
	if len(left) < len(right) {
		return -1
	}
	if len(left) > len(right) {
		return 1
	}
	return strings.Compare(left, right)
}

func (b *Bot) runTSETMCStateCollector(ctx context.Context) {
	b.logger.Info("independent user-bot TSETMC state collector started")
	defer b.logger.Info("independent user-bot TSETMC state collector stopped")
	collector := NewTSETMCStateCollector(b.store, b.stateChanges, b.logger)
	interval := b.config.TSETMCStateInterval
	if interval < 1 {
		interval = 60
	}
	for ctx.Err() == nil {
		collector.Poll(ctx)
		if !waitContext(ctx, time.Duration(interval)*time.Second) {
			return
		}
	}
}
