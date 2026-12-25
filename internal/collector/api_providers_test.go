package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

const brsAPITestKey = "local-brsapi-test-key-123"

func TestCodalProviderFallsBackFromPerSymbolToGlobalPreparedFeed(t *testing.T) {
	var perSymbolCalls, globalCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Msg/GetMsgByFlow/0/200":
			_, _ = io.WriteString(w, `{"msg":[]}`)
		case "/api/Codal/GetPreparedDataByInsCode/10/12345678901234567":
			perSymbolCalls++
			http.Error(w, "source unavailable", http.StatusServiceUnavailable)
		case "/api/Codal/GetPreparedData/100":
			globalCalls++
			_, _ = io.WriteString(w, `{"preparedData":[{
				"id":901,"symbol":"فولاد","name":"فولاد مبارکه",
				"title":"گزارش آمادهٔ عمومی","publishDateTime_Gregorian":"2026-12-25T09:30:00",
				"publishDateTime_DEven":20261225,"tracingNo":"90001"
			}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "codal-provider-fallback.db"))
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
		"send_history":           "1",
		"codal_provider_order":   "tsetmc_prepared_symbol,codal_search,tsetmc_prepared_global,brsapi_codal",
		"codal_provider_enabled": "tsetmc_prepared_symbol,tsetmc_prepared_global",
	}); err != nil {
		t.Fatal(err)
	}

	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	result, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.CodalFetched != 1 || result.CodalInserted != 1 {
		t.Fatalf("fallback collection result = %#v", result)
	}
	if perSymbolCalls != 1 || globalCalls != 1 {
		t.Fatalf("unexpected provider calls: per-symbol=%d global=%d", perSymbolCalls, globalCalls)
	}
	var selected string
	found, err := store.GetState(ctx, "collector.codal.last_provider", &selected)
	if err != nil || !found || selected != "tsetmc_prepared_global" {
		t.Fatalf("selected fallback provider = %q, found=%v err=%v", selected, found, err)
	}
	messages, err := store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].ExternalID != "12345678901234567:90001" ||
		messages[0].Title != "گزارش آمادهٔ عمومی" {
		t.Fatalf("unexpected messages after provider fallback: %#v", messages)
	}
}

func TestBrsAPICodalProviderImportsWatchlistReportsAndStoresNoSecretInState(t *testing.T) {
	var apiCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Msg/GetMsgByFlow/0/200":
			_, _ = io.WriteString(w, `{"msg":[]}`)
		case "/Codal/v2/Announcement.php":
			apiCalls++
			if r.URL.Query().Get("key") != brsAPITestKey ||
				r.URL.Query().Get("date_field") != "date_publish" ||
				r.URL.Query().Get("page") != "1" {
				t.Fatalf("unexpected BrsApi request query: %v", r.URL.Query())
			}
			_, _ = io.WriteString(w, `{
				"successful":true,"status":"success","count_announcement":1,"count_page":1,
				"data":[{
					"tracing_no":"77001","l18":"فولاد","l30":"شرکت آزمایشی",
					"title":"اطلاعیه از BrsApi","date_publish":"1405-09-25",
					"time_publish":"12:30:00","link":"https://www.codal.ir/report"
				}]
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "brsapi-collector.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.AddWatchItem(ctx, storage.WatchItem{
		InstrumentCode: "12345678901234567", Symbol: "فولاد",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSettings(ctx, map[string]string{
		"start_date":             "1405/09/01",
		"send_history":           "1",
		"codal_provider_order":   "brsapi_codal,codal_search,tsetmc_prepared_symbol,tsetmc_prepared_global",
		"codal_provider_enabled": "brsapi_codal",
		"brsapi_api_key":         brsAPITestKey,
		"brsapi_pages_per_cycle": "2",
	}); err != nil {
		t.Fatal(err)
	}

	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	worker.brsapi = marketdata.NewBrsAPIClient(upstream.Client(), upstream.URL+"/Codal/v2/Announcement.php")
	result, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.CodalFetched != 1 || result.CodalInserted != 1 || apiCalls != 1 {
		t.Fatalf("BrsApi collector result=%#v, calls=%d", result, apiCalls)
	}
	var selected string
	found, err := store.GetState(ctx, "collector.codal.last_provider", &selected)
	if err != nil || !found || selected != "brsapi_codal" {
		t.Fatalf("selected BrsApi provider = %q, found=%v err=%v", selected, found, err)
	}
	messages, err := store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].Title != "اطلاعیه از BrsApi" ||
		messages[0].ExternalID != "12345678901234567:77001" {
		t.Fatalf("unexpected BrsApi market messages: %#v", messages)
	}
	var attempts []map[string]string
	if _, err := store.GetState(ctx, "collector.codal.provider_attempts", &attempts); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprint(attempts), brsAPITestKey) {
		t.Fatal("BrsApi API key leaked into collector state")
	}
}

func TestCodalSearchProviderPaginatesAndResumesAcrossCycles(t *testing.T) {
	const (
		instrumentCode = "12345678901234567"
		totalPages     = 13
		pageSize       = 20
	)
	requestedPages := make([]int, 0, totalPages+4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Msg/GetMsgByFlow/0/200":
			_, _ = io.WriteString(w, `{"msg":[]}`)
		case "/search":
			page, parseErr := strconv.Atoi(r.URL.Query().Get("PageNumber"))
			if parseErr != nil || page < 1 || page > totalPages {
				http.Error(w, "invalid page", http.StatusBadRequest)
				return
			}
			requestedPages = append(requestedPages, page)
			letters := make([]map[string]any, 0, pageSize)
			for index := 0; index < pageSize; index++ {
				id := (page-1)*pageSize + index + 1
				letters = append(letters, map[string]any{
					"TracingNo":       strconv.Itoa(70000 + id),
					"Symbol":          "فولاد",
					"Title":           fmt.Sprintf("گزارش صفحه %d ردیف %d", page, index+1),
					"CompanyName":     "شرکت آزمایشی",
					"PublishDateTime": "2026-12-25T10:00:00",
					"Url":             "https://www.codal.ir/report",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Total":   strconv.Itoa(totalPages * pageSize),
				"Page":    page,
				"Letters": letters,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "codal-search-pagination.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.AddWatchItem(ctx, storage.WatchItem{
		InstrumentCode: instrumentCode, Symbol: "فولاد", Name: "فولاد مبارکه",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSettings(ctx, map[string]string{
		"start_date":             "1405/09/01",
		"send_history":           "1",
		"codal_provider_order":   "codal_search,brsapi_codal,tsetmc_prepared_symbol,tsetmc_prepared_global",
		"codal_provider_enabled": "codal_search",
	}); err != nil {
		t.Fatal(err)
	}

	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	worker.codal = marketdata.NewCodalClient(upstream.Client(), upstream.URL+"/search")
	worker.codal.SetMinRequestGap(0)

	first, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.CodalFetched != 10*pageSize || first.CodalInserted != 10*pageSize {
		t.Fatalf("first bounded pagination cycle = %#v", first)
	}
	var cursor codalSearchState
	found, err := store.GetState(ctx, "collector.codal.search."+instrumentCode, &cursor)
	if err != nil || !found || cursor.BackfillPage != 11 || !cursor.BaselineBackfill {
		t.Fatalf("backfill cursor after first cycle = %#v found=%v err=%v", cursor, found, err)
	}
	if len(requestedPages) != 10 {
		t.Fatalf("first cycle made %d Codal requests, want 10: %v", len(requestedPages), requestedPages)
	}
	for i, page := range requestedPages {
		if page != i+1 {
			t.Fatalf("first cycle page sequence = %v", requestedPages)
		}
	}

	requestedPages = requestedPages[:0]
	second, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.CodalFetched != 4*pageSize || second.CodalInserted != 3*pageSize {
		t.Fatalf("second pagination cycle = %#v", second)
	}
	wantPages := []int{1, 11, 12, 13}
	if fmt.Sprint(requestedPages) != fmt.Sprint(wantPages) {
		t.Fatalf("second cycle page sequence = %v, want %v", requestedPages, wantPages)
	}
	found, err = store.GetState(ctx, "collector.codal.search."+instrumentCode, &cursor)
	if err != nil || !found {
		t.Fatalf("read completed Codal pagination state: found=%v err=%v", found, err)
	}
	if cursor.BackfillPage != 0 || cursor.BaselineBackfill {
		t.Fatalf("completed backfill cursor was not cleared: %#v", cursor)
	}
	messages, err := store.Messages(ctx, totalPages*pageSize+1)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != totalPages*pageSize {
		t.Fatalf("stored %d Codal messages, want %d", len(messages), totalPages*pageSize)
	}
}
