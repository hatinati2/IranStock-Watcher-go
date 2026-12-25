package collector

import (
	"context"
	"crypto/sha1"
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
	if len(messages) != 1 || messages[0].ExternalID != "90001" ||
		messages[0].Title != "گزارش آمادهٔ عمومی" ||
		messages[0].Body != "فولاد مبارکه" ||
		messages[0].URL != "https://www.codal.ir/" ||
		messages[0].PublishedAt != "۱۴۰۵/۱۰/۰۴ ۰۹:۳۰:۰۰" {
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
		messages[0].ExternalID != "77001" ||
		messages[0].PublishedAt != "۱۴۰۵/۰۹/۲۵ ۱۲:۳۰:۰۰" {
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

func TestCodalSearchProviderUsesPythonGlobalBackfillBudget(t *testing.T) {
	const (
		totalPages = 13
		pageSize   = 20
		firstCode  = "12345678901234567"
		secondCode = "12345678901234568"
	)
	requestedPages := make([]string, 0, 20)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Msg/GetMsgByFlow/0/200":
			_, _ = io.WriteString(w, `{"msg":[]}`)
		case "/search":
			query := r.URL.Query()
			symbol := query.Get("Symbol")
			if query.Get("FromDate") != "1405/09/01" || query.Get("ToDate") == "" {
				t.Fatalf("Codal date range differs from Python: %v", query)
			}
			page, parseErr := strconv.Atoi(query.Get("PageNumber"))
			if parseErr != nil || page < 1 || page > totalPages ||
				(symbol != "فولاد" && symbol != "وبملت") {
				http.Error(w, "invalid Codal query", http.StatusBadRequest)
				return
			}
			requestedPages = append(requestedPages, symbol+":"+strconv.Itoa(page))
			letters := make([]map[string]any, 0, pageSize)
			for index := 0; index < pageSize; index++ {
				id := (page-1)*pageSize + index + 1
				letters = append(letters, map[string]any{
					"TracingNo":       fmt.Sprintf("%s-%d", symbol, 70000+id),
					"Symbol":          symbol,
					"Title":           fmt.Sprintf("گزارش %s صفحه %d ردیف %d", symbol, page, index+1),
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
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "codal-search-global-budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, item := range []storage.WatchItem{
		{InstrumentCode: firstCode, Symbol: "فولاد", Name: "فولاد مبارکه"},
		{InstrumentCode: secondCode, Symbol: "وبملت", Name: "بانک ملت"},
	} {
		if _, err := store.AddWatchItem(ctx, item); err != nil {
			t.Fatal(err)
		}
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
		t.Fatalf("first global-budget cycle = %#v", first)
	}
	wantFirst := []string{"فولاد:1", "وبملت:1"}
	for page := 2; page <= 9; page++ {
		wantFirst = append(wantFirst, "فولاد:"+strconv.Itoa(page))
	}
	if fmt.Sprint(requestedPages) != fmt.Sprint(wantFirst) {
		t.Fatalf("first cycle page order = %v, want %v", requestedPages, wantFirst)
	}
	var firstState, secondState codalSearchState
	found, err := store.GetState(ctx, "collector.codal.search."+firstCode, &firstState)
	if err != nil || !found || firstState.BackfillPage != 10 || !firstState.BaselineBackfill {
		t.Fatalf("first symbol cursor = %#v found=%v err=%v", firstState, found, err)
	}
	found, err = store.GetState(ctx, "collector.codal.search."+secondCode, &secondState)
	if err != nil || !found || secondState.BackfillPage != 2 || !secondState.BaselineBackfill {
		t.Fatalf("second symbol cursor = %#v found=%v err=%v", secondState, found, err)
	}

	requestedPages = requestedPages[:0]
	second, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.CodalFetched != 10*pageSize || second.CodalInserted != 8*pageSize {
		t.Fatalf("second global-budget cycle = %#v", second)
	}
	wantSecond := []string{"فولاد:1", "وبملت:1", "فولاد:10", "فولاد:11", "فولاد:12", "فولاد:13",
		"وبملت:2", "وبملت:3", "وبملت:4", "وبملت:5"}
	if fmt.Sprint(requestedPages) != fmt.Sprint(wantSecond) {
		t.Fatalf("second cycle page order = %v, want %v", requestedPages, wantSecond)
	}
	found, err = store.GetState(ctx, "collector.codal.search."+firstCode, &firstState)
	if err != nil || !found || firstState.BackfillPage != totalPages+1 || firstState.BaselineBackfill {
		t.Fatalf("completed first symbol cursor = %#v found=%v err=%v", firstState, found, err)
	}
	found, err = store.GetState(ctx, "collector.codal.search."+secondCode, &secondState)
	if err != nil || !found || secondState.BackfillPage != 6 || !secondState.BaselineBackfill {
		t.Fatalf("resumed second symbol cursor = %#v found=%v err=%v", secondState, found, err)
	}
	messages, err := store.Messages(ctx, 600)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 18*pageSize {
		t.Fatalf("stored %d Codal messages, want %d", len(messages), 18*pageSize)
	}
	if messages[0].PublishedAt != "۱۴۰۵/۱۰/۰۴ ۱۰:۰۰:۰۰" {
		t.Fatalf("Codal published_at = %q, want Python-compatible Jalali date/time", messages[0].PublishedAt)
	}
}

func TestCodalLetterPublishedAtUsesPythonFieldFallbackOrder(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "primary publish date takes precedence",
			payload: `{"PublishDateTime":"2026-12-25","SentDateTime":"2026-12-24","publishDateTime_Gregorian":"2026-12-23"}`,
			want:    "2026-12-25",
		},
		{
			name:    "sent date is used when publish date is empty",
			payload: `{"PublishDateTime":"","SentDateTime":"1405/09/04"}`,
			want:    "1405/09/04",
		},
		{
			name:    "Gregorian alias is used when primary fields are absent",
			payload: `{"publishDateTime_Gregorian":"2026-12-25T09:30:00","sentDateTime_Gregorian":"2026-12-24"}`,
			want:    "2026-12-25T09:30:00",
		},
		{
			name:    "numeric legacy published field is decoded",
			payload: `{"published":20261225}`,
			want:    "20261225",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var letter marketdata.CodalLetter
			if err := json.Unmarshal([]byte(test.payload), &letter); err != nil {
				t.Fatal(err)
			}
			if got := codalLetterPublishedAt(letter); got != test.want {
				t.Fatalf("codalLetterPublishedAt() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestPreparedCodalExternalIDMatchesPythonStoreCodal(t *testing.T) {
	withTracing := marketdata.CodalPreparedItem{
		TracingNo:      marketdata.StringValue("90001"),
		ID:             marketdata.StringValue("901"),
		MainTableRowID: marketdata.StringValue("778899"),
		Symbol:         "فولاد",
	}
	if got := codalExternalID(withTracing); got != "90001" {
		t.Fatalf("prepared Codal external ID = %q, want raw tracing number", got)
	}

	withoutTracing := marketdata.CodalPreparedItem{
		ID:                       marketdata.StringValue("901"),
		MainTableRowID:           marketdata.StringValue("778899"),
		Symbol:                   "فولاد",
		Title:                    "عنوان گزارش",
		PublishDateTimeGregorian: "2026-12-25T09:30:00",
		PublishDate:              "",
		URL:                      "/report",
	}
	want := fmt.Sprintf("%x", sha1.Sum([]byte("فولاد|عنوان گزارش||/report")))
	if got := codalExternalID(withoutTracing); got != want {
		t.Fatalf("prepared fallback ID = %q, want Python SHA-1 %q", got, want)
	}
	if got := codalBody(marketdata.CodalPreparedItem{
		Name: "شرکت نمونه", TracingNo: "90001",
		MainTableRowID: "778899", HasPDFReport: "1",
	}); got != "شرکت نمونه" {
		t.Fatalf("prepared Codal body = %q, want company name only", got)
	}
}

func TestPreparedCodalPublishedAtUsesPythonFieldFallbackOrder(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "primary publish date takes precedence",
			payload: `{"PublishDateTime":"2026-12-25","SentDateTime":"2026-12-24","publishDateTime_Gregorian":"2026-12-23"}`,
			want:    "2026-12-25",
		},
		{
			name:    "sent date is used when publish date is empty",
			payload: `{"PublishDateTime":"","SentDateTime":"1405/09/04"}`,
			want:    "1405/09/04",
		},
		{
			name:    "Gregorian alias is used when primary fields are absent",
			payload: `{"publishDateTime_Gregorian":"2026-12-25T09:30:00","sentDateTime_Gregorian":"2026-12-24"}`,
			want:    "2026-12-25T09:30:00",
		},
		{
			name:    "numeric published field is decoded",
			payload: `{"published":20261225}`,
			want:    "20261225",
		},
		{
			name:    "sent alias is decoded",
			payload: `{"sent":"2026-12-25"}`,
			want:    "2026-12-25",
		},
		{
			name:    "TSETMC DEven is not a Python codal_date fallback",
			payload: `{"publishDateTime_DEven":20261225}`,
			want:    "",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var filing marketdata.CodalPreparedItem
			if err := json.Unmarshal([]byte(test.payload), &filing); err != nil {
				t.Fatal(err)
			}
			if got := preparedCodalPublishedAt(filing); got != test.want {
				t.Fatalf("preparedCodalPublishedAt() = %q, want %q", got, test.want)
			}
		})
	}
}
