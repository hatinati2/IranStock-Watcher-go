package userbot

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/jalali"
	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

const tsetmcSeenStatePrefix = "tsetmc_seen_"

type TSETMCMessageSource interface {
	MessagesByInsCode(context.Context, string) ([]marketdata.UserBotMarketMessage, error)
}

type TSETMCCollectionSummary struct {
	Symbols              int
	MessagesSeen         int
	NewMessages          int
	DeliveriesQueued     int
	AlreadyStoredSkipped int
	Errors               int
	Duration             time.Duration
}

type tsetmcPendingMessage struct {
	externalID string
	message    marketdata.UserBotMarketMessage
	dateKey    string
	rawClock   string
	index      int
}

type tsetmcPublication struct {
	display string
	epoch   *float64
	dateKey string
	clock   string
}

type TSETMCCollector struct {
	store  *Store
	source TSETMCMessageSource
	logger *slog.Logger
}

func NewTSETMCCollector(store *Store, source TSETMCMessageSource, logger *slog.Logger) *TSETMCCollector {
	if logger == nil {
		logger = slog.Default()
	}
	return &TSETMCCollector{store: store, source: source, logger: logger}
}

// Poll mirrors user_bot.market_data.UserMarketCollector.poll_tsetmc:
// cursors suppress old history, while recent notices remain eligible on the
// initial scan and are reconsidered during recovery until durably stored.
func (c *TSETMCCollector) Poll(ctx context.Context) TSETMCCollectionSummary {
	started := time.Now()
	summary := TSETMCCollectionSummary{}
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
		summary.Errors = 1
		c.logger.Error("user-bot TSETMC subscriptions could not be loaded", "error", err)
		summary.Duration = time.Since(started)
		return summary
	}
	summary.Symbols = len(instruments)
	for _, instrument := range instruments {
		if ctx.Err() != nil {
			break
		}
		symbolStarted := time.Now()
		messages, err := c.source.MessagesByInsCode(ctx, instrument.InsCode)
		if err != nil {
			summary.Errors++
			c.logger.Warn("user-bot TSETMC symbol poll failed",
				"symbol", instrument.Symbol, "error_type", fmt.Sprintf("%T", err),
				"duration_ms", time.Since(symbolStarted).Milliseconds())
			continue
		}
		result, err := c.processInstrumentMessages(ctx, instrument, messages)
		if err != nil {
			summary.Errors++
			c.logger.Error("user-bot TSETMC symbol processing failed",
				"symbol", instrument.Symbol, "error", err)
			continue
		}
		summary.MessagesSeen += result.messagesSeen
		summary.NewMessages += result.newMessages
		summary.DeliveriesQueued += result.deliveriesQueued
		summary.AlreadyStoredSkipped += result.alreadyStoredSkipped
	}
	summary.Duration = time.Since(started)
	level := slog.LevelInfo
	if summary.Errors > 0 {
		level = slog.LevelWarn
	}
	c.logger.Log(ctx, level, "user-bot TSETMC collection cycle completed",
		"symbols", summary.Symbols,
		"messages_seen", summary.MessagesSeen,
		"new_messages", summary.NewMessages,
		"deliveries_queued", summary.DeliveriesQueued,
		"already_stored_skipped", summary.AlreadyStoredSkipped,
		"errors", summary.Errors,
		"duration_ms", summary.Duration.Milliseconds())
	return summary
}

type tsetmcSymbolPollResult struct {
	messagesSeen         int
	newMessages          int
	deliveriesQueued     int
	alreadyStoredSkipped int
}

func (c *TSETMCCollector) processInstrumentMessages(
	ctx context.Context,
	instrument Symbol,
	messages []marketdata.UserBotMarketMessage,
) (tsetmcSymbolPollResult, error) {
	result := tsetmcSymbolPollResult{}
	stateKey := tsetmcSeenStatePrefix + instrument.InsCode
	var previous []string
	hasPrevious, stateErr := c.store.GetGlobalState(ctx, stateKey, &previous)
	// Python treats a persisted JSON null as a missing cursor; an empty array
	// is different and means the baseline was established with no source rows.
	hasPrevious = hasPrevious && previous != nil
	if stateErr != nil {
		// A malformed or unreadable cursor must seed a fresh baseline rather
		// than replay the source's entire historical message list.
		c.logger.Warn("user-bot TSETMC cursor was unreadable; establishing baseline",
			"symbol", instrument.Symbol, "error_type", fmt.Sprintf("%T", stateErr))
		hasPrevious = false
	}

	seen := make(map[string]struct{}, len(previous)+len(messages))
	for _, externalID := range previous {
		seen[externalID] = struct{}{}
	}
	currentIDs := make([]string, 0, len(messages))
	currentIDSet := make(map[string]struct{}, len(messages))
	pending := make([]tsetmcPendingMessage, 0)
	nowEpoch := float64(time.Now().UnixNano()) / float64(time.Second)
	recentCutoffEpoch := nowEpoch - maxUserBotNotificationAge.Seconds()
	for index, item := range messages {
		externalID := item.ExternalID()
		if externalID == "" {
			continue
		}
		result.messagesSeen++
		if _, exists := currentIDSet[externalID]; !exists {
			currentIDSet[externalID] = struct{}{}
			currentIDs = append(currentIDs, externalID)
		}
		publication := parseTSETMCMessagePublication(item)
		isRecentNotice := publication.epoch != nil &&
			*publication.epoch >= recentCutoffEpoch && *publication.epoch <= nowEpoch+300
		_, previouslySeen := seen[externalID]
		if previouslySeen && !isRecentNotice {
			continue
		}
		if !hasPrevious && !isRecentNotice {
			// Establish the history baseline without delivering old or undated
			// rows, but do not discard notices still inside the normal age window.
			seen[externalID] = struct{}{}
			continue
		}
		// The cursor is not a delivery ledger: a previous scan may have marked
		// a recent ID seen before its message row was safely persisted.
		seen[externalID] = struct{}{}
		pending = append(pending, tsetmcPendingMessage{
			externalID: externalID,
			message:    item,
			dateKey:    publication.dateKey,
			rawClock:   publication.clock,
			index:      index,
		})
	}

	externalIDs := make([]string, 0, len(pending))
	for _, item := range pending {
		externalIDs = append(externalIDs, item.externalID)
	}
	existing, err := c.store.ExistingMarketMessageIDs(ctx, "tsetmc", externalIDs)
	if err != nil {
		return result, err
	}
	result.alreadyStoredSkipped = len(existing)

	sort.SliceStable(pending, func(i, j int) bool {
		if pending[i].dateKey != pending[j].dateKey {
			return pending[i].dateKey < pending[j].dateKey
		}
		if pending[i].rawClock != pending[j].rawClock {
			return pending[i].rawClock < pending[j].rawClock
		}
		return pending[i].index < pending[j].index
	})

	for _, item := range pending {
		if _, exists := existing[item.externalID]; exists {
			continue
		}
		publication := parseTSETMCMessagePublication(item.message)
		title := strings.TrimSpace(string(item.message.Title))
		if title == "" {
			title = "پیام جدید ناظر"
		}
		body := strings.TrimSpace(string(item.message.Body))
		inserted, queued, err := c.store.EnqueueMarketMessage(ctx, MarketMessage{
			Source: "tsetmc", ExternalID: item.externalID, InsCode: instrument.InsCode,
			Symbol: instrument.Symbol, Title: title, Body: body,
			PublishedAt: publication.display, PublishedEpoch: publication.epoch,
		})
		if err != nil {
			return result, err
		}
		if inserted {
			result.newMessages++
			result.deliveriesQueued += queued
		}
	}
	if err := c.store.SetGlobalState(ctx, stateKey, currentIDs); err != nil {
		return result, err
	}
	return result, nil
}

func parseTSETMCMessagePublication(message marketdata.UserBotMarketMessage) tsetmcPublication {
	dateDigits := asciiDigits(string(message.Date))
	dateDigits = digitsOnly(dateDigits)
	publicationDate, ok := jalali.ParsePublishedDate(dateDigits)
	if !ok {
		rawClock := digitsOnly(asciiDigits(string(message.Time)))
		if len(rawClock) > 6 {
			rawClock = rawClock[len(rawClock)-6:]
		}
		return tsetmcPublication{dateKey: "99999999", clock: rawClock}
	}
	jalaliDate := jalali.FromGregorian(publicationDate)
	display := jalaliDate.Persian()
	result := tsetmcPublication{display: display, dateKey: publicationDate.Format("20060102")}

	rawClock := digitsOnly(asciiDigits(string(message.Time)))
	sortClock := rawClock
	if len(rawClock) > 6 {
		rawClock = rawClock[len(rawClock)-6:]
		sortClock = rawClock
	}
	if len(rawClock) > 0 && strings.Trim(rawClock, "0") != "" {
		formattedClock := strings.Repeat("0", maxInt(0, 6-len(rawClock))) + rawClock
		hour, _ := strconv.Atoi(formattedClock[:2])
		minute, _ := strconv.Atoi(formattedClock[2:4])
		second, _ := strconv.Atoi(formattedClock[4:6])
		if hour < 24 && minute < 60 && second < 60 {
			clock := fmt.Sprintf("%02d:%02d:%02d", hour, minute, second)
			result.display += " " + jalali.PersianDigits(clock)
			if len(sortClock) >= 5 && len(rawClock) > 0 {
				tehran := time.FixedZone("Asia/Tehran", 3*60*60+30*60)
				published := time.Date(publicationDate.Year(), publicationDate.Month(), publicationDate.Day(),
					hour, minute, second, 0, tehran)
				epoch := float64(published.UnixNano()) / float64(time.Second)
				result.epoch = &epoch
			}
		}
	}
	if len(sortClock) > 6 {
		sortClock = sortClock[len(sortClock)-6:]
	}
	result.clock = sortClock
	return result
}

func asciiDigits(value string) string {
	return strings.NewReplacer(
		"۰", "0", "۱", "1", "۲", "2", "۳", "3", "۴", "4",
		"۵", "5", "۶", "6", "۷", "7", "۸", "8", "۹", "9",
		"٠", "0", "١", "1", "٢", "2", "٣", "3", "٤", "4",
		"٥", "5", "٦", "6", "٧", "7", "٨", "8", "٩", "9",
	).Replace(value)
}

func digitsOnly(value string) string {
	var result strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			result.WriteRune(r)
		}
	}
	return result.String()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (b *Bot) runTSETMCCollector(ctx context.Context) {
	b.logger.Info("independent user-bot TSETMC collector started")
	defer b.logger.Info("independent user-bot TSETMC collector stopped")
	collector := NewTSETMCCollector(b.store, b.messages, b.logger)
	interval := b.config.TSETMCInterval
	if interval < 1 {
		interval = 45
	}
	for ctx.Err() == nil {
		collector.Poll(ctx)
		if !waitContext(ctx, time.Duration(interval)*time.Second) {
			return
		}
	}
}
