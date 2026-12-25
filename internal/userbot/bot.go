package userbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

const (
	membershipCacheDuration = 5 * time.Minute
	candidateCacheDuration  = 30 * time.Minute
	maxUserSymbols          = 30
	maxSearchResults        = 10
)

type SymbolSearcher interface {
	SearchUserBotInstruments(context.Context, string) ([]marketdata.Instrument, error)
}

type Bot struct {
	config         Config
	store          *Store
	api            *API
	search         SymbolSearcher
	messages       TSETMCMessageSource
	stateChanges   TSETMCStateSource
	codalCollector *CodalCollector
	logger         *slog.Logger
}

func NewBot(config Config, store *Store, api *API, search SymbolSearcher, logger *slog.Logger) *Bot {
	if logger == nil {
		logger = slog.Default()
	}
	messageSource, _ := search.(TSETMCMessageSource)
	stateSource, _ := search.(TSETMCStateSource)
	return &Bot{
		config: config, store: store, api: api, search: search,
		messages: messageSource, stateChanges: stateSource, logger: logger,
	}
}

func (b *Bot) SetCodalCollector(collector *CodalCollector) {
	b.codalCollector = collector
}

func (b *Bot) Prepare(ctx context.Context) (BotInfo, error) {
	info, err := b.api.GetMe(ctx)
	if err != nil {
		return BotInfo{}, err
	}
	if err := b.api.SetCommands(ctx); err != nil {
		b.logger.Warn("could not register user-bot Telegram commands", "error", err)
	}
	if err := b.api.SetMenuButton(ctx); err != nil {
		b.logger.Warn("could not configure user-bot chat menu", "error", err)
	}
	return info, nil
}

func (b *Bot) Run(ctx context.Context) {
	b.logger.Info("independent Telegram user bot started")
	defer b.logger.Info("independent Telegram user bot stopped")

	var collectorWorkers sync.WaitGroup
	if b.messages != nil {
		collectorWorkers.Add(1)
		go func() {
			defer collectorWorkers.Done()
			b.runTSETMCCollector(ctx)
		}()
	}
	if b.stateChanges != nil {
		collectorWorkers.Add(1)
		go func() {
			defer collectorWorkers.Done()
			b.runTSETMCStateCollector(ctx)
		}()
	}
	if b.codalCollector != nil {
		collectorWorkers.Add(1)
		go func() {
			defer collectorWorkers.Done()
			b.runCodalCollector(ctx)
		}()
	}
	defer collectorWorkers.Wait()

	offset := int64(0)
	lastUpdateReceived := time.Now()
	for ctx.Err() == nil {
		if time.Since(lastUpdateReceived) >= 7*24*time.Hour {
			offset = 0
			lastUpdateReceived = time.Now()
		}
		updates, err := b.api.GetUpdates(ctx, offset)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			b.logger.Warn("user-bot long polling failed", "error_type", fmt.Sprintf("%T", err))
			if !waitContext(ctx, 3*time.Second) {
				return
			}
			continue
		}
		for _, update := range updates {
			if ctx.Err() != nil {
				return
			}
			if err := b.ProcessUpdate(ctx, update); err != nil {
				var apiErr *APIError
				if errors.As(err, &apiErr) && (apiErr.Code == 400 || apiErr.Code == 403) {
					if recordErr := b.store.RecordUpdate(ctx, update.ID); recordErr != nil {
						b.logger.Error("could not acknowledge permanent user-bot update failure", "error", recordErr)
					}
				} else {
					b.logger.Warn("user-bot update processing failed; update will be retried",
						"update_id", update.ID, "error_type", fmt.Sprintf("%T", err))
					if !waitContext(ctx, 3*time.Second) {
						return
					}
					break
				}
			} else if err := b.store.RecordUpdate(ctx, update.ID); err != nil {
				b.logger.Error("could not persist processed user-bot update", "update_id", update.ID, "error", err)
				if !waitContext(ctx, 3*time.Second) {
					return
				}
				break
			}
			if update.ID >= offset {
				offset = update.ID + 1
			}
			lastUpdateReceived = time.Now()
		}
	}
}

func (b *Bot) ProcessUpdate(ctx context.Context, update Update) error {
	if update.ID < 0 {
		return nil
	}
	processed, err := b.store.IsUpdateProcessed(ctx, update.ID)
	if err != nil {
		return err
	}
	if processed {
		return nil
	}
	if update.Message != nil {
		return b.handleMessage(ctx, *update.Message)
	}
	if update.CallbackQuery != nil {
		return b.handleCallback(ctx, *update.CallbackQuery)
	}
	return nil
}

func (b *Bot) handleMessage(ctx context.Context, message MessageUpdate) error {
	if message.Chat.Type != "private" || message.From.ID <= 0 || message.Chat.ID != message.From.ID {
		return nil
	}
	userID, chatID := message.From.ID, message.Chat.ID
	if err := b.store.UpsertUser(ctx, User{
		TelegramUserID: userID, ChatID: chatID,
		Username: message.From.Username, FirstName: message.From.FirstName,
	}); err != nil {
		return err
	}
	text := strings.TrimSpace(message.Text)
	if strings.HasPrefix(text, "/start") {
		if err := b.clearSymbolFlow(ctx, userID); err != nil {
			return err
		}
		if b.hasAccess(ctx, userID) {
			return b.sendMainMenu(ctx, chatID, 0)
		}
		return b.sendMembershipPrompt(ctx, chatID)
	}
	if !b.hasAccess(ctx, userID) {
		return b.sendMembershipPrompt(ctx, chatID)
	}

	switch text {
	case "/menu":
		messageID := b.symbolFlowMessageID(ctx, userID)
		if err := b.clearSymbolFlow(ctx, userID); err != nil {
			return err
		}
		return b.sendMainMenu(ctx, chatID, messageID)
	case "/symbols":
		messageID := b.symbolFlowMessageID(ctx, userID)
		if err := b.clearSymbolFlow(ctx, userID); err != nil {
			return err
		}
		return b.sendSymbolList(ctx, userID, chatID, messageID)
	case "/search":
		return b.beginSymbolSearch(ctx, userID, chatID, b.symbolFlowMessageID(ctx, userID))
	}
	pending, _, err := b.store.UserState(ctx, userID, "pending_action")
	if err != nil {
		return err
	}
	if pending == "search_symbol" && text != "" {
		return b.searchAndSendResults(ctx, userID, chatID, text)
	}
	_, err = b.api.SendMessage(ctx, chatID, "از منوی ربات استفاده کن یا دستور /menu را بفرست.", nil)
	return err
}

func (b *Bot) handleCallback(ctx context.Context, callback CallbackQuery) error {
	if callback.ID != "" {
		hint := "در حال پردازش..."
		if callback.Data == "membership:check" {
			hint = "در حال بررسی عضویت..."
		}
		if err := b.api.AnswerCallback(ctx, callback.ID, hint); err != nil {
			b.logger.Warn("could not answer user-bot callback", "error_type", fmt.Sprintf("%T", err))
		}
	}
	if callback.From.ID <= 0 || callback.Message.Chat.Type != "private" ||
		callback.Message.Chat.ID != callback.From.ID {
		return nil
	}
	userID, chatID := callback.From.ID, callback.Message.Chat.ID
	if err := b.store.UpsertUser(ctx, User{
		TelegramUserID: userID, ChatID: chatID,
		Username: callback.From.Username, FirstName: callback.From.FirstName,
	}); err != nil {
		return err
	}
	messageID := callback.Message.ID

	if callback.Data == "membership:check" {
		if b.hasAccess(ctx, userID) || b.refreshMembership(ctx, userID) {
			return b.sendMainMenu(ctx, chatID, 0)
		}
		return b.sendMembershipPrompt(ctx, chatID)
	}
	if !b.hasAccess(ctx, userID) {
		return b.sendMembershipPrompt(ctx, chatID)
	}

	switch callback.Data {
	case "menu:main":
		if err := b.clearSymbolFlow(ctx, userID); err != nil {
			return err
		}
		return b.sendMainMenu(ctx, chatID, messageID)
	case "symbols:search", "symbol:next":
		return b.beginSymbolSearch(ctx, userID, chatID, messageID)
	case "symbols:list":
		if err := b.clearSymbolFlow(ctx, userID); err != nil {
			return err
		}
		return b.sendSymbolList(ctx, userID, chatID, messageID)
	case "symbol:finish":
		flowMessageID := messageID
		if flowMessageID == 0 {
			flowMessageID = b.symbolFlowMessageID(ctx, userID)
		}
		if err := b.clearSymbolFlow(ctx, userID); err != nil {
			return err
		}
		if flowMessageID > 0 {
			if err := b.sendOrEditMessage(ctx, chatID, flowMessageID,
				"✅ فرایند افزودن نمادها پایان یافت.", &ReplyMarkup{InlineKeyboard: [][]InlineButton{}}); err != nil {
				return err
			}
		}
		return b.sendSymbolList(ctx, userID, chatID, 0)
	}
	if strings.HasPrefix(callback.Data, "symbol:add:") {
		insCode := strings.TrimPrefix(callback.Data, "symbol:add:")
		candidate, found, err := b.store.SymbolCandidate(ctx, userID, insCode, float64(time.Now().Unix()))
		if err != nil {
			return err
		}
		if !found {
			if err := b.store.SetUserState(ctx, userID, "pending_action", "search_symbol"); err != nil {
				return err
			}
			return b.showSymbolFlow(ctx, userID, chatID,
				"نتیجه جست‌وجو منقضی شده است. نام نماد را دوباره بفرست.",
				symbolFlowKeyboard(), messageID)
		}
		added, err := b.store.AddSymbol(ctx, userID, Symbol{
			InsCode: candidate.InsCode, Symbol: candidate.Symbol, Name: candidate.Name, Flow: candidate.Flow,
		})
		if err != nil {
			return err
		}
		if err := b.store.SetUserState(ctx, userID, "pending_action", "search_symbol"); err != nil {
			return err
		}
		message := "✅ نماد " + candidate.Symbol + " " +
			map[bool]string{true: "به فهرست شخصی تو اضافه شد.", false: "از قبل در فهرست تو وجود دارد."}[added] +
			"\n\nبرای افزودن نماد بعدی، نام یا نماد آن را همین‌جا بفرست."
		return b.showSymbolFlow(ctx, userID, chatID, message, symbolFlowKeyboard(), messageID)
	}
	if strings.HasPrefix(callback.Data, "symbol:remove:") {
		insCode := strings.TrimPrefix(callback.Data, "symbol:remove:")
		if _, err := b.store.RemoveSymbol(ctx, userID, insCode); err != nil {
			return err
		}
		if err := b.clearSymbolFlow(ctx, userID); err != nil {
			return err
		}
		return b.sendSymbolList(ctx, userID, chatID, messageID)
	}
	return nil
}

func (b *Bot) hasAccess(ctx context.Context, userID int64) bool {
	ok, err := b.store.HasValidMembership(ctx, userID, b.config.RequiredChannel, float64(time.Now().Unix()))
	if err != nil || !ok {
		return false
	}
	return true
}

func (b *Bot) refreshMembership(ctx context.Context, userID int64) bool {
	member, err := b.api.GetChatMember(ctx, b.config.RequiredChannel, userID)
	if err != nil {
		code := 0
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			code = apiErr.Code
		}
		_ = b.store.RecordMembership(ctx, userID, b.config.RequiredChannel, "error", false, 0, code)
		return false
	}
	status := strings.ToLower(strings.TrimSpace(member.Status))
	isMember := status == "creator" || status == "administrator" || status == "member" ||
		(status == "restricted" && member.IsMember)
	validUntil := float64(0)
	if isMember {
		validUntil = float64(time.Now().Add(membershipCacheDuration).Unix())
	}
	_ = b.store.RecordMembership(ctx, userID, b.config.RequiredChannel, status, isMember, validUntil, 0)
	return isMember
}

func (b *Bot) sendMembershipPrompt(ctx context.Context, chatID int64) error {
	markup := &ReplyMarkup{InlineKeyboard: [][]InlineButton{
		{{Text: "عضویت در کانال", URL: b.config.JoinURL}},
		{{Text: "بررسی عضویت", CallbackData: "membership:check"}},
	}}
	_, err := b.api.SendMessage(ctx, chatID,
		"برای استفاده از ربات، ابتدا در کانال اطلاع‌رسانی عضو شو و سپس دکمه «بررسی عضویت» را بزن.", markup)
	return err
}

func (b *Bot) sendMainMenu(ctx context.Context, chatID, messageID int64) error {
	markup := &ReplyMarkup{InlineKeyboard: [][]InlineButton{
		{{Text: "🔎 جست‌وجو و افزودن نماد", CallbackData: "symbols:search"}},
		{{Text: "📋 نمادهای من", CallbackData: "symbols:list"}},
	}}
	return b.sendOrEditMessage(ctx, chatID, messageID,
		"عضویت شما تأیید شده است. از منوی زیر نمادهای موردعلاقه‌ات را مدیریت کن.", markup)
}

func (b *Bot) sendSymbolList(ctx context.Context, userID, chatID, messageID int64) error {
	symbols, err := b.store.UserSymbols(ctx, userID)
	if err != nil {
		return err
	}
	if len(symbols) == 0 {
		markup := &ReplyMarkup{InlineKeyboard: [][]InlineButton{
			{{Text: "🔎 جست‌وجو و افزودن نماد", CallbackData: "symbols:search"}},
			{{Text: "بازگشت به منو", CallbackData: "menu:main"}},
		}}
		return b.sendOrEditMessage(ctx, chatID, messageID, "هنوز نمادی انتخاب نکرده‌ای.", markup)
	}
	lines := make([]string, 0, minInt(len(symbols), maxUserSymbols))
	rows := make([][]InlineButton, 0, maxUserSymbols+2)
	for _, item := range symbols[:minInt(len(symbols), maxUserSymbols)] {
		lines = append(lines, "• "+item.Symbol+" — "+item.Name)
		if len(item.InsCode) <= 48 {
			rows = append(rows, []InlineButton{{Text: truncateRunes("حذف "+item.Symbol, 60), CallbackData: "symbol:remove:" + item.InsCode}})
		}
	}
	text := "نمادهای انتخابی شما:\n" + strings.Join(lines, "\n")
	if len(symbols) > maxUserSymbols {
		text += fmt.Sprintf("\nو %d نماد دیگر.", len(symbols)-maxUserSymbols)
	}
	rows = append(rows,
		[]InlineButton{{Text: "➕ افزودن نماد", CallbackData: "symbols:search"}},
		[]InlineButton{{Text: "بازگشت به منو", CallbackData: "menu:main"}},
	)
	return b.sendOrEditMessage(ctx, chatID, messageID, truncateRunes(text, 3900), &ReplyMarkup{InlineKeyboard: rows})
}

func (b *Bot) beginSymbolSearch(ctx context.Context, userID, chatID, messageID int64) error {
	if err := b.store.SetUserState(ctx, userID, "pending_action", "search_symbol"); err != nil {
		return err
	}
	text := "نام یا نماد شرکت را برای جست‌وجو بفرست. " +
		"بعد از هر انتخاب می‌توانی نماد بعدی را هم همین‌جا جست‌وجو کنی. " +
		"برای پایان، «اتمام و مشاهده فهرست» را بزن. " +
		"(حداقل ۲ و حداکثر ۴۰ نویسه)"
	return b.showSymbolFlow(ctx, userID, chatID, text, symbolFlowKeyboard(), messageID)
}

func (b *Bot) searchAndSendResults(ctx context.Context, userID, chatID int64, query string) error {
	query = strings.Join(strings.Fields(strings.TrimSpace(query)), " ")
	length := len([]rune(query))
	if length < 2 || length > 40 {
		return b.sendNewSymbolFlow(ctx, userID, chatID,
			"عبارت جست‌وجو باید بین ۲ تا ۴۰ نویسه باشد. لطفاً نام نماد را دوباره بفرست یا فرایند را تمام کن.",
			symbolFlowKeyboard())
	}
	if b.search == nil {
		return errors.New("جست‌وجوی نماد TSETMC پیکربندی نشده است")
	}
	results, err := b.search.SearchUserBotInstruments(ctx, query)
	if err != nil {
		return b.sendNewSymbolFlow(ctx, userID, chatID,
			"جست‌وجوی نماد فعلاً با خطا روبه‌رو شد. کمی بعد نام نماد را دوباره بفرست یا فرایند را تمام کن.",
			symbolFlowKeyboard())
	}
	if len(results) > maxSearchResults {
		results = results[:maxSearchResults]
	}
	if len(results) == 0 {
		return b.sendNewSymbolFlow(ctx, userID, chatID,
			"نمادی مطابق جست‌وجو پیدا نشد. نام نماد دیگری را بفرست.",
			symbolFlowKeyboard())
	}
	candidates := make([]SymbolCandidate, 0, len(results))
	keyboard := make([][]InlineButton, 0, len(results)+2)
	for _, item := range results {
		code := strings.TrimSpace(string(item.InsCode))
		symbol := strings.TrimSpace(item.Symbol)
		if code == "" || symbol == "" {
			continue
		}
		candidates = append(candidates, SymbolCandidate{
			InsCode: code, Symbol: symbol, Name: strings.TrimSpace(item.Name),
			Flow:      strings.TrimSpace(item.FlowTitle),
			ExpiresAt: float64(time.Now().Add(candidateCacheDuration).Unix()),
		})
		label := truncateRunes(strings.TrimSpace(symbol+" — "+item.Name), 60)
		keyboard = append(keyboard, []InlineButton{{Text: label, CallbackData: "symbol:add:" + code}})
	}
	if len(candidates) == 0 {
		return b.sendNewSymbolFlow(ctx, userID, chatID,
			"نمادی مطابق جست‌وجو پیدا نشد. نام نماد دیگری را بفرست.",
			symbolFlowKeyboard())
	}
	if err := b.store.CacheSymbolCandidates(ctx, userID, candidates); err != nil {
		return err
	}
	keyboard = append(keyboard,
		[]InlineButton{{Text: "✅ اتمام و مشاهده فهرست", CallbackData: "symbol:finish"}},
		[]InlineButton{{Text: "📋 فهرست نمادهای من", CallbackData: "symbols:list"}},
	)
	return b.sendNewSymbolFlow(ctx, userID, chatID,
		"نتیجه جست‌وجو را انتخاب کن. بعد از انتخاب، می‌توانی نماد بعدی را بدون شروع دوباره جست‌وجو اضافه کنی:",
		&ReplyMarkup{InlineKeyboard: keyboard})
}

func (b *Bot) sendNewSymbolFlow(ctx context.Context, userID, chatID int64, text string, markup *ReplyMarkup) error {
	previousID := b.symbolFlowMessageID(ctx, userID)
	if previousID > 0 {
		if err := b.api.EditMessageReplyMarkup(ctx, chatID, previousID, &ReplyMarkup{InlineKeyboard: [][]InlineButton{}}); err != nil && !recoverableEditError(err) {
			return err
		}
	}
	messageID, err := b.api.SendMessage(ctx, chatID, text, markup)
	if err != nil {
		return err
	}
	if messageID > 0 {
		return b.store.SetUserState(ctx, userID, "symbol_flow_message_id", strconv.FormatInt(messageID, 10))
	}
	return b.store.ClearUserState(ctx, userID, "symbol_flow_message_id")
}

func (b *Bot) showSymbolFlow(ctx context.Context, userID, chatID int64, text string, markup *ReplyMarkup, messageID int64) error {
	targetID := messageID
	if targetID == 0 {
		targetID = b.symbolFlowMessageID(ctx, userID)
	}
	if targetID > 0 {
		err := b.api.EditMessageText(ctx, chatID, targetID, text, markup)
		if err == nil {
			return b.store.SetUserState(ctx, userID, "symbol_flow_message_id", strconv.FormatInt(targetID, 10))
		}
		if isMessageNotModifiedError(err) {
			return b.store.SetUserState(ctx, userID, "symbol_flow_message_id", strconv.FormatInt(targetID, 10))
		}
		if !recoverableEditError(err) {
			return err
		}
	}
	newID, err := b.api.SendMessage(ctx, chatID, text, markup)
	if err != nil {
		return err
	}
	if newID > 0 {
		return b.store.SetUserState(ctx, userID, "symbol_flow_message_id", strconv.FormatInt(newID, 10))
	}
	return b.store.ClearUserState(ctx, userID, "symbol_flow_message_id")
}

func (b *Bot) sendOrEditMessage(ctx context.Context, chatID, messageID int64, text string, markup *ReplyMarkup) error {
	if messageID > 0 {
		err := b.api.EditMessageText(ctx, chatID, messageID, text, markup)
		if err == nil {
			return nil
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Code == 400 &&
			(strings.Contains(strings.ToLower(apiErr.Description), "message is not modified") ||
				strings.Contains(strings.ToLower(apiErr.Description), "message to edit not found") ||
				strings.Contains(strings.ToLower(apiErr.Description), "message can't be edited") ||
				strings.Contains(strings.ToLower(apiErr.Description), "message can not be edited") ||
				strings.Contains(strings.ToLower(apiErr.Description), "message_id_invalid")) {
			if strings.Contains(strings.ToLower(apiErr.Description), "message is not modified") {
				return nil
			}
		} else {
			return err
		}
	}
	_, err := b.api.SendMessage(ctx, chatID, text, markup)
	return err
}

func (b *Bot) symbolFlowMessageID(ctx context.Context, userID int64) int64 {
	raw, found, err := b.store.UserState(ctx, userID, "symbol_flow_message_id")
	if err != nil || !found {
		return 0
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func (b *Bot) clearSymbolFlow(ctx context.Context, userID int64) error {
	if err := b.store.ClearUserState(ctx, userID, "pending_action"); err != nil {
		return err
	}
	return b.store.ClearUserState(ctx, userID, "symbol_flow_message_id")
}

func symbolFlowKeyboard() *ReplyMarkup {
	return &ReplyMarkup{InlineKeyboard: [][]InlineButton{
		{{Text: "➕ جست‌وجوی نماد بعدی", CallbackData: "symbol:next"}},
		{{Text: "✅ اتمام و مشاهده فهرست", CallbackData: "symbol:finish"}},
	}}
}

func isMessageNotModifiedError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == 400 &&
		strings.Contains(strings.ToLower(apiErr.Description), "message is not modified")
}

func recoverableEditError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 400 {
		return false
	}
	description := strings.ToLower(apiErr.Description)
	return strings.Contains(description, "message is not modified") ||
		strings.Contains(description, "message to edit not found") ||
		strings.Contains(description, "message can't be edited") ||
		strings.Contains(description, "message can not be edited") ||
		strings.Contains(description, "message_id_invalid")
}

func waitContext(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
