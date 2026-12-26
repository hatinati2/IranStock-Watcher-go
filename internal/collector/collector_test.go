package collector

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

func TestRunOnceCollectsAndDeduplicatesMarketAndCodalMessages(t *testing.T) {
	var tsetmcCalls, codalCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Msg/GetMsgByFlow/0/200":
			tsetmcCalls.Add(1)
			_, _ = io.WriteString(w, `{"msg":[
				{"tseMsgIdn":268111,"dEven":20261225,"hEven":172724,"tseTitle":"توقف نماد فولاد","tseDesc":"به اطلاع می‌رساند...","flow":0}
			]}`)
		case "/api/Codal/GetPreparedDataByInsCode/20/12345678901234567":
			codalCalls.Add(1)
			_, _ = io.WriteString(w, `{"preparedData":[
				{"id":901,"symbol":"فولاد","name":"فولاد مبارکه","title":"گزارش فعالیت ماهانه","publishDateTime_Gregorian":"2026-12-25T09:30:00","publishDateTime_DEven":20261225,"mainTableRowID":778899,"hasPDFReport":1,"tracingNo":"123450"}
			]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "collector.db")
	store, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddWatchItem(ctx, storage.WatchItem{
		InstrumentCode: "12345678901234567", Symbol: "فولاد", Name: "فولاد مبارکه",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSettings(ctx, map[string]string{
		"start_date":                 "1405/09/01",
		"codal_provider_enabled":     "tsetmc_prepared_symbol",
		"telegram_token":             "configured-token",
		"telegram_tsetmc_channel_id": "@market",
		"telegram_codal_channel_id":  "@codal",
	}); err != nil {
		t.Fatal(err)
	}

	client := marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api")
	worker := New(store, client, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := store.SetState(ctx, codalProviderBaselineStateKey, float64(1)); err != nil {
		t.Fatal(err)
	}

	first, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.TSETMCFetched != 1 || first.TSETMCInserted != 1 || first.CodalFetched != 1 || first.CodalInserted != 1 {
		t.Fatalf("unexpected first cycle: %#v", first)
	}

	messages, err := store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("got %d stored messages, want 2: %#v", len(messages), messages)
	}
	pending, err := store.PendingDeliveryCount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 2 {
		t.Fatalf("got %d pending deliveries, want one per provider route", pending)
	}

	second, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.TSETMCInserted != 0 || second.CodalInserted != 0 {
		t.Fatalf("second cycle inserted duplicate messages: %#v", second)
	}
	messages, err = store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("duplicate collection changed message count: %d", len(messages))
	}
	if tsetmcCalls.Load() != 2 || codalCalls.Load() != 2 {
		t.Fatalf("unexpected upstream call counts: TSETMC=%d Codal=%d", tsetmcCalls.Load(), codalCalls.Load())
	}

	var status Status
	found, err := store.GetState(ctx, StatusStateKey, &status)
	if err != nil || !found {
		t.Fatalf("collector status not persisted: found=%v err=%v", found, err)
	}
	if status.TSETMC.LastSuccessAt.IsZero() || status.Codal.LastSuccessAt.IsZero() ||
		status.TSETMC.LastInserted != 0 || status.Codal.LastInserted != 0 {
		t.Fatalf("unexpected persisted collector status: %#v", status)
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	restarted := New(reopened, client, nil)
	restartedStatus, err := restarted.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if restartedStatus.TSETMC.LastSuccessAt.IsZero() || restartedStatus.Codal.LastSuccessAt.IsZero() {
		t.Fatalf("collector status did not survive database reopen: %#v", restartedStatus)
	}
}

func TestRunDueHonorsPersistedInterval(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/Msg/GetMsgByFlow/0/200" {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		_, _ = fmt.Fprint(w, `{"msg":[{"tseMsgIdn":268999,"dEven":20261225,"hEven":1,"tseTitle":"پیام بازار","tseDesc":"متن","flow":0}]}`)
	}))
	defer upstream.Close()

	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "due.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SaveSettings(ctx, map[string]string{
		"start_date":    "1405/09/01",
		"poll_interval": "15",
		"codal_enabled": "0",
	}); err != nil {
		t.Fatal(err)
	}
	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"), nil)

	if err := worker.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if err := worker.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 {
		t.Fatalf("RunDue fetched %d times before next poll, want 1", requests.Load())
	}
	status, err := worker.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.Codal.Enabled {
		t.Fatal("Codal collector should be disabled by settings")
	}
	if !status.TSETMC.NextRunAt.After(time.Now()) {
		t.Fatalf("TSETMC next-run timestamp was not persisted: %s", status.TSETMC.NextRunAt)
	}
}

func TestSendHistorySuppressesInitialQueueButNotNewMessages(t *testing.T) {
	var cycle atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/Msg/GetMsgByFlow/0/200" {
			http.NotFound(w, r)
			return
		}
		if cycle.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"msg":[{"tseMsgIdn":5001,"dEven":20261225,"hEven":1,"tseTitle":"پیام قبلی","tseDesc":"سوابق","flow":0}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"msg":[
			{"tseMsgIdn":5001,"dEven":20261225,"hEven":1,"tseTitle":"پیام قبلی","tseDesc":"سوابق","flow":0},
			{"tseMsgIdn":5002,"dEven":20261225,"hEven":2,"tseTitle":"پیام جدید","tseDesc":"جدید","flow":0}
		]}`)
	}))
	defer upstream.Close()

	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SaveSettings(ctx, map[string]string{
		"start_date":                 "1405/09/01",
		"send_history":               "0",
		"codal_enabled":              "0",
		"telegram_token":             "configured-token",
		"telegram_tsetmc_channel_id": "@market",
	}); err != nil {
		t.Fatal(err)
	}

	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"), nil)
	if _, err := worker.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	pending, err := store.PendingDeliveryCount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("historical backfill should not queue deliveries when send_history=0; got %d", pending)
	}

	if _, err := worker.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	pending, err = store.PendingDeliveryCount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("new message should be queued after initial baseline; got %d", pending)
	}
	messages, err := store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("expected old and new messages to be persisted, got %d", len(messages))
	}
}

func TestKeywordFiltersApplyToTSETMCMessagesAndNotCodal(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Msg/GetMsgByFlow/0/200":
			_, _ = io.WriteString(w, `{"msg":[
				{"tseMsgIdn":601,"dEven":20261225,"hEven":1,"tseTitle":"افزايش سرمایه فولاد","tseDesc":"گزارش جدید","flow":0},
				{"tseMsgIdn":602,"dEven":20261225,"hEven":2,"tseTitle":"مجمع فوق‌العاده","tseDesc":"خبر لغو شد","flow":0},
				{"tseMsgIdn":603,"dEven":20261225,"hEven":3,"tseTitle":"گزارش فعالیت ماهانه","tseDesc":"عملکرد شرکت","flow":0},
				{"tseMsgIdn":604,"dEven":20261225,"hEven":4,"tseTitle":"توقف نماد فولاد","tseDesc":"توقف","flow":0}
			]}`)
		case "/api/Codal/GetPreparedDataByInsCode/20/12345678901234567":
			_, _ = io.WriteString(w, `{"preparedData":[
				{"id":9901,"symbol":"فولاد","name":"فولاد مبارکه","title":"گزارش فعالیت ماهانه","publishDateTime_Gregorian":"2026-12-25T09:30:00","publishDateTime_DEven":20261225,"tracingNo":"123450"}
			]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "filters.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.AddWatchItem(ctx, storage.WatchItem{
		InstrumentCode: "12345678901234567", Symbol: "فولاد", Name: "فولاد مبارکه",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSettings(ctx, map[string]string{
		"start_date":             "1405/09/01",
		"codal_provider_enabled": "tsetmc_prepared_symbol",
		"include_keywords":       "افزایش سرمایه، مجمع",
		"exclude_keywords":       "لغو, توقف",
	}); err != nil {
		t.Fatal(err)
	}

	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"), nil)
	if err := store.SetState(ctx, codalProviderBaselineStateKey, float64(1)); err != nil {
		t.Fatal(err)
	}
	result, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.TSETMCFetched != 4 || result.TSETMCInserted != 1 {
		t.Fatalf("TSETMC keyword filter counts: %#v", result)
	}
	if result.CodalFetched != 1 || result.CodalInserted != 1 {
		t.Fatalf("Codal should remain independent of manager keyword filters: %#v", result)
	}
	items, err := store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("expected one matching TSETMC and one Codal message, got %#v", items)
	}
	foundTSETMC, foundCodal := false, false
	for _, item := range items {
		switch item.Source {
		case "tsetmc":
			foundTSETMC = item.ExternalID == "601"
		case "codal":
			foundCodal = item.ExternalID != ""
		}
	}
	if !foundTSETMC || !foundCodal {
		t.Fatalf("unexpected filtered messages: %#v", items)
	}
}

func TestCollectorAppliesJalaliStartDateInclusivelyToTSETMCAndCodal(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Msg/GetMsgByFlow/0/200":
			_, _ = io.WriteString(w, `{"msg":[
				{"tseMsgIdn":710,"dEven":20261215,"hEven":93000,"tseTitle":"قبل از تاریخ شروع","tseDesc":"قدیمی","flow":0},
				{"tseMsgIdn":711,"dEven":20261216,"hEven":93000,"tseTitle":"در تاریخ شروع","tseDesc":"مجاز","flow":0},
				{"tseMsgIdn":712,"dEven":20261225,"hEven":93000,"tseTitle":"بعد از تاریخ شروع","tseDesc":"جدید","flow":0}
			]}`)
		case "/api/Codal/GetPreparedDataByInsCode/20/12345678901234567":
			_, _ = io.WriteString(w, `{"preparedData":[
				{"id":971,"symbol":"فولاد","title":"گزارش قبل از تاریخ شروع","publishDateTime_Gregorian":"2026-12-15T10:00:00","publishDateTime_DEven":20261215,"tracingNo":"971"},
				{"id":972,"symbol":"فولاد","title":"گزارش در تاریخ شروع","publishDateTime_Gregorian":"2026-12-16T10:00:00","publishDateTime_DEven":20261216,"tracingNo":"972"},
				{"id":973,"symbol":"فولاد","title":"گزارش بعد از تاریخ شروع","publishDateTime_Gregorian":"2026-12-25T10:00:00","publishDateTime_DEven":20261225,"tracingNo":"973"}
			]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "date-cutoff.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.AddWatchItem(ctx, storage.WatchItem{
		InstrumentCode: "12345678901234567", Symbol: "فولاد", Name: "فولاد مبارکه",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSettings(ctx, map[string]string{
		"start_date":             "۱۴۰۵/۰۹/۲۵",
		"codal_provider_enabled": "tsetmc_prepared_symbol",
	}); err != nil {
		t.Fatal(err)
	}

	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"), nil)
	if err := store.SetState(ctx, codalProviderBaselineStateKey, float64(1)); err != nil {
		t.Fatal(err)
	}
	result, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.TSETMCFetched != 3 || result.TSETMCInserted != 2 {
		t.Fatalf("TSETMC cutoff result = %#v", result)
	}
	if result.CodalFetched != 3 || result.CodalInserted != 2 {
		t.Fatalf("Codal cutoff result = %#v", result)
	}
	items, err := store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("stored %d messages after date cutoff, want 4: %#v", len(items), items)
	}
	for _, item := range items {
		if item.ExternalID == "710" || item.ExternalID == "971" {
			t.Fatalf("message before Jalali start date was stored: %#v", item)
		}
	}
}
