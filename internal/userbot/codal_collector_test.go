package userbot

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/apiproviders"
	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

type fakeUserBotCodalSearch struct {
	pages  map[int]marketdata.CodalSearchResult
	errors map[int]error
	calls  []int
}

func (f *fakeUserBotCodalSearch) SearchFilingsRange(_ context.Context, _ string, page int, _, _ string) (marketdata.CodalSearchResult, error) {
	f.calls = append(f.calls, page)
	if err := f.errors[page]; err != nil {
		return marketdata.CodalSearchResult{}, err
	}
	result, ok := f.pages[page]
	if !ok {
		return marketdata.CodalSearchResult{Page: page}, nil
	}
	return result, nil
}

type fakeUserBotCodalPrepared struct {
	byCodeCalls int
	globalCalls int
	byCode      []marketdata.CodalPreparedItem
	global      []marketdata.CodalPreparedItem
	errByCode   error
	errGlobal   error
}

func (f *fakeUserBotCodalPrepared) CodalByInsCode(_ context.Context, _ int, _ string) ([]marketdata.CodalPreparedItem, error) {
	f.byCodeCalls++
	return append([]marketdata.CodalPreparedItem(nil), f.byCode...), f.errByCode
}

func (f *fakeUserBotCodalPrepared) CodalPreparedGlobal(_ context.Context, _ int) ([]marketdata.CodalPreparedItem, error) {
	f.globalCalls++
	return append([]marketdata.CodalPreparedItem(nil), f.global...), f.errGlobal
}

type fakeUserBotBrsAPI struct {
	pages map[int]marketdata.BrsAPIPage
	calls []int
	err   error
}

func (f *fakeUserBotBrsAPI) FetchCodalPage(_ context.Context, _ string, page int, _, _ string) (marketdata.BrsAPIPage, error) {
	f.calls = append(f.calls, page)
	if f.err != nil {
		return marketdata.BrsAPIPage{}, f.err
	}
	return f.pages[page], nil
}

func openCodalTestStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.UpsertUser(ctx, User{TelegramUserID: 901, ChatID: 901}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, 901, Symbol{InsCode: "123456789", Symbol: "فولاد"}); err != nil {
		t.Fatal(err)
	}
	return store, ctx
}

func onlyCodalProvider(provider string) apiproviders.Settings {
	return apiproviders.Settings{
		Order: []string{
			apiproviders.BrsAPICodal,
			apiproviders.CodalSearch,
			apiproviders.TSETMCPreparedSymbol,
			apiproviders.TSETMCPreparedGlobal,
		},
		Enabled:       []string{provider},
		BrsAPIKey:     "test-key-123456",
		PagesPerCycle: 10,
	}
}

func codalTestLetter(id, symbol, title string, published time.Time) marketdata.CodalLetter {
	return marketdata.CodalLetter{
		TracingNo:   marketdata.StringValue(id),
		Symbol:      symbol,
		Title:       title,
		CompanyName: "شرکت آزمایشی",
		PublishDate: published.Format("2006/01/02 15:04:05"),
		URL:         "https://www.codal.ir/report/" + id,
	}
}

func TestCodalCollectorDirectBaselineThenQueuesFreshReport(t *testing.T) {
	store, ctx := openCodalTestStore(t)
	now := time.Now().In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	old := now.Add(-time.Minute)
	fresh := now.Add(30 * time.Second)
	source := &fakeUserBotCodalSearch{pages: map[int]marketdata.CodalSearchResult{
		1: {Total: 20, Page: 1, Letters: []marketdata.CodalLetter{
			codalTestLetter("101", "فولاد", "گزارش مبنا", old),
		}},
	}}
	settings := onlyCodalProvider(apiproviders.CodalSearch)
	collector := NewCodalCollector(
		store, source, nil, nil,
		func(context.Context) (apiproviders.Settings, error) { return settings, nil },
		nil,
	)

	first := collector.Poll(ctx)
	if first.Errors != 0 || first.NewReports != 0 || first.DeliveriesQueued != 0 {
		t.Fatalf("first read must establish baseline only: %#v", first)
	}
	source.pages[1] = marketdata.CodalSearchResult{
		Total: 40, Page: 1, Letters: []marketdata.CodalLetter{
			codalTestLetter("101", "فولاد", "گزارش مبنا", old),
			codalTestLetter("102", "فولاد", "گزارش تازه", fresh),
		},
	}
	second := collector.Poll(ctx)
	if second.Errors != 0 || second.NewReports != 1 || second.DeliveriesQueued != 1 {
		t.Fatalf("fresh Codal notice should be queued once: %#v", second)
	}
	var messages, deliveries int
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_messages WHERE source='codal' AND external_id='102'").Scan(&messages); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_deliveries d JOIN user_bot_messages m ON m.id=d.message_id WHERE m.source='codal' AND m.external_id='102'").Scan(&deliveries); err != nil {
		t.Fatal(err)
	}
	if messages != 1 || deliveries != 1 {
		t.Fatalf("message rows=%d, delivery rows=%d; want one each", messages, deliveries)
	}
}

func TestCodalCollectorPreservesMultiCycleInitialBackfillWithoutHistoricalDelivery(t *testing.T) {
	store, ctx := openCodalTestStore(t)
	now := time.Now().In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	source := &fakeUserBotCodalSearch{pages: make(map[int]marketdata.CodalSearchResult)}
	for page := 1; page <= 50; page++ {
		rows := make([]marketdata.CodalLetter, 0, userBotCodalPageSize)
		for index := 0; index < userBotCodalPageSize; index++ {
			id := fmt.Sprintf("%d", page*100+index)
			rows = append(rows, codalTestLetter(id, "فولاد", "اطلاعیه تاریخی", now.Add(-time.Hour)))
		}
		source.pages[page] = marketdata.CodalSearchResult{
			Total: 1000, Page: page, Letters: rows,
		}
	}
	settings := onlyCodalProvider(apiproviders.CodalSearch)
	collector := NewCodalCollector(
		store, source, nil, nil,
		func(context.Context) (apiproviders.Settings, error) { return settings, nil },
		nil,
	)
	first := collector.Poll(ctx)
	if first.PagesRead != userBotCodalMaxPages || first.PaginationTruncated != 1 || first.NewReports != 0 {
		t.Fatalf("initial bounded baseline is incorrect: %#v", first)
	}
	var pending int
	var baselineBackfill bool
	if found, err := store.GetGlobalState(ctx, userBotCodalBackfillPrefix+"123456789", &pending); err != nil || !found || pending != 11 {
		t.Fatalf("backfill cursor=%d found=%v err=%v; want page 11", pending, found, err)
	}
	if found, err := store.GetGlobalState(ctx, userBotCodalBaselinePrefix+"123456789", &baselineBackfill); err != nil || !found || !baselineBackfill {
		t.Fatalf("baseline backfill flag=%v found=%v err=%v", baselineBackfill, found, err)
	}

	second := collector.Poll(ctx)
	if second.NewReports != 0 || second.DeliveriesQueued != 0 {
		t.Fatalf("historical continuation must not generate notifications: %#v", second)
	}
	if second.PagesRead > userBotCodalMaxPages {
		t.Fatalf("page budget exceeded: %d", second.PagesRead)
	}
	if found, err := store.GetGlobalState(ctx, userBotCodalBackfillPrefix+"123456789", &pending); err != nil || !found || pending <= 11 {
		t.Fatalf("backfill cursor did not continue: page=%d found=%v err=%v", pending, found, err)
	}
}

func TestCodalCollectorPersists429CooldownAndUsesPreparedFallback(t *testing.T) {
	store, ctx := openCodalTestStore(t)
	now := time.Now().In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	direct := &fakeUserBotCodalSearch{errors: map[int]error{
		1: &marketdata.HTTPError{StatusCode: 429, RetryAfter: "120"},
	}}
	prepared := &fakeUserBotCodalPrepared{}
	settings := apiproviders.Settings{
		Order: []string{
			apiproviders.BrsAPICodal,
			apiproviders.CodalSearch,
			apiproviders.TSETMCPreparedSymbol,
			apiproviders.TSETMCPreparedGlobal,
		},
		Enabled:       []string{apiproviders.CodalSearch, apiproviders.TSETMCPreparedSymbol},
		PagesPerCycle: 10,
	}
	collector := NewCodalCollector(
		store, direct, prepared, nil,
		func(context.Context) (apiproviders.Settings, error) { return settings, nil },
		nil,
	)
	first := collector.Poll(ctx)
	if !first.RateLimited || first.CooldownSeconds != 120 || !first.FallbackUsed || prepared.byCodeCalls != 1 {
		t.Fatalf("429 should persist cooldown then use prepared fallback: summary=%#v prepared=%d", first, prepared.byCodeCalls)
	}
	second := collector.Poll(ctx)
	if !second.RateLimited || prepared.byCodeCalls != 2 || len(direct.calls) != 1 {
		t.Fatalf("active cooldown should skip direct calls but keep fallback: summary=%#v prepared=%d direct=%v", second, prepared.byCodeCalls, direct.calls)
	}
	var cooldown codalCooldownState
	found, err := store.GetGlobalState(ctx, userBotCodalRateLimitState, &cooldown)
	if err != nil || !found || cooldown.CooldownSeconds != 120 || cooldown.RetryAfterHeader != "120" {
		t.Fatalf("persistent cooldown state=%#v found=%v err=%v", cooldown, found, err)
	}
}

func TestCodalCollectorBrsAPIUsesGlobalCursorAndBaselineEpoch(t *testing.T) {
	store, ctx := openCodalTestStore(t)
	now := time.Now().In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	source := &fakeUserBotBrsAPI{pages: map[int]marketdata.BrsAPIPage{
		1: {
			Status: "success", CountPages: 1, Page: 1,
			Data: []marketdata.BrsAPIAnnouncement{{
				TracingNo: "500", Symbol: "فولاد", Title: "قبل از baseline",
				CompanyName: "شرکت آزمایشی",
				PublishDate: now.Add(-time.Minute).Format("2006-01-02"),
				PublishTime: now.Add(-time.Minute).Format("15:04:05"),
				URL:         "https://www.codal.ir/report/500",
			}},
		},
	}}
	settings := onlyCodalProvider(apiproviders.BrsAPICodal)
	collector := NewCodalCollector(
		store, nil, nil, source,
		func(context.Context) (apiproviders.Settings, error) { return settings, nil },
		nil,
	)
	first := collector.Poll(ctx)
	if first.NewReports != 0 || first.DeliveriesQueued != 0 || len(source.calls) != 1 {
		t.Fatalf("first BrsApi cycle should baseline without historical notices: %#v", first)
	}
	source.pages[1] = marketdata.BrsAPIPage{
		Status: "success", CountPages: 1, Page: 1,
		Data: []marketdata.BrsAPIAnnouncement{
			source.pages[1].Data[0],
			{
				TracingNo: "501", Symbol: "فولاد", Title: "اطلاعیه تازه",
				CompanyName: "شرکت آزمایشی",
				PublishDate: now.Add(time.Minute).Format("2006-01-02"),
				PublishTime: now.Add(time.Minute).Format("15:04:05"),
				URL:         "https://www.codal.ir/report/501",
			},
		},
	}
	second := collector.Poll(ctx)
	if second.NewReports != 1 || second.DeliveriesQueued != 1 {
		t.Fatalf("new BrsApi item should be queued after global baseline: %#v", second)
	}
	if _, err := store.ExistingMarketMessageIDs(ctx, "codal", []string{"500", "501"}); err != nil {
		t.Fatal(err)
	}
}

func TestCodalExternalIDAndDateTextMatchPythonFallbacks(t *testing.T) {
	report := codalReport{
		Symbol: "فولاد", Title: "عنوان",
		PublishDate: "2026-12-25 09:08:07",
		URL:         "https://www.codal.ir/",
	}
	first := codalExternalID(report)
	if len(first) != 64 || first != codalExternalID(report) {
		t.Fatalf("fallback external ID is not a stable SHA-256: %q", first)
	}
	text := codalDateTimeText(report)
	if text == "نامشخص" || !strings.Contains(text, "۰۹:۰۸:۰۷") {
		t.Fatalf("Codal Jalali date/time text did not preserve the publication clock: %q", text)
	}
}
