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
	"time"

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
		case "/api/Codal/GetPreparedDataByInsCode/20/12345678901234567":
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
	if err := store.SetState(ctx, codalProviderBaselineStateKey, float64(1)); err != nil {
		t.Fatal(err)
	}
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
	if err := store.SetState(ctx, codalProviderBaselineStateKey, float64(1)); err != nil {
		t.Fatal(err)
	}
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

func TestCodalProviderBaselineSeedsOnceFromLastSuccessOrCurrentTime(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "codal-baseline.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	fixedNow := time.Date(2026, 12, 25, 16, 0, 0, 0, time.UTC)
	worker := New(store, nil, nil)
	worker.now = func() time.Time { return fixedNow }
	baseline, err := worker.codalProviderBaseline(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if baseline != float64(fixedNow.Unix()) {
		t.Fatalf("first Codal baseline = %v, want now %v", baseline, fixedNow.Unix())
	}

	worker.now = func() time.Time { return fixedNow.Add(24 * time.Hour) }
	again, err := worker.codalProviderBaseline(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again != baseline {
		t.Fatalf("Codal baseline changed from %v to %v", baseline, again)
	}

	if err := store.SetState(ctx, codalProviderBaselineStateKey, float64(0)); err != nil {
		t.Fatal(err)
	}
	previousSuccess := fixedNow.Add(-2 * time.Hour)
	if err := store.SetState(ctx, StatusStateKey, Status{Codal: ProviderStatus{LastSuccessAt: previousSuccess}}); err != nil {
		t.Fatal(err)
	}
	baseline, err = worker.codalProviderBaseline(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if baseline != float64(previousSuccess.Unix()) {
		t.Fatalf("legacy Codal last-success baseline = %v, want %v", baseline, previousSuccess.Unix())
	}
}

func TestCodalPublishedEpochUsesTehranClockAndJalaliDate(t *testing.T) {
	location, err := time.LoadLocation("Asia/Tehran")
	if err != nil {
		t.Skipf("Asia/Tehran timezone data unavailable: %v", err)
	}
	want := time.Date(2026, 12, 25, 9, 30, 45, 0, location).Unix()
	for _, input := range []string{
		"2026-12-25T09:30:45",
		"۱۴۰۵/۱۰/۰۴ ۰۹:۳۰:۴۵",
	} {
		got, ok := codalPublishedEpoch(input)
		if !ok || got != float64(want) {
			t.Errorf("codalPublishedEpoch(%q) = %v, %v; want %v", input, got, ok, want)
		}
	}
	for _, invalid := range []string{"2026-12-25 25:00:00", "2026-12-25 09:61:00", "not-a-date"} {
		if _, ok := codalPublishedEpoch(invalid); ok {
			t.Errorf("codalPublishedEpoch(%q) unexpectedly succeeded", invalid)
		}
	}
}

func TestBrsAPICodalUsesPythonSplitPageBudgetAndPersistentSeenCursor(t *testing.T) {
	var requested []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/Msg/GetMsgByFlow/0/200" {
			_, _ = io.WriteString(w, `{"msg":[]}`)
			return
		}
		if r.URL.Path != "/Codal/v2/Announcement.php" {
			http.NotFound(w, r)
			return
		}
		page, parseErr := strconv.Atoi(r.URL.Query().Get("page"))
		if parseErr != nil || page < 1 || page > 10 {
			http.Error(w, "bad page", http.StatusBadRequest)
			return
		}
		requested = append(requested, strconv.Itoa(page))
		data := make([]map[string]any, 0, marketdata.CodalPageSize)
		for i := 0; i < marketdata.CodalPageSize; i++ {
			id := (page-1)*marketdata.CodalPageSize + i + 1
			data = append(data, map[string]any{
				"tracing_no": id, "l18": "فولاد", "l30": "شرکت آزمایشی",
				"title": "اطلاعیه " + strconv.Itoa(id), "date_publish": "1405-09-25",
				"time_publish": "12:30:00", "link": "/report",
			})
		}
		payload := map[string]any{
			"successful": true, "status": "success", "count_page": 10, "page": page, "data": data,
		}
		if err := json.NewEncoder(w).Encode(payload); err != nil {
			t.Errorf("encode BrsApi fixture page: %v", err)
		}
	}))
	defer upstream.Close()

	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "brsapi-cursor.db"))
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
		"start_date": "1405/09/01", "send_history": "1",
		"codal_provider_enabled": "brsapi_codal",
		"brsapi_api_key":         brsAPITestKey, "brsapi_pages_per_cycle": "4",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetState(ctx, codalProviderBaselineStateKey, float64(1)); err != nil {
		t.Fatal(err)
	}

	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	worker.brsapi = marketdata.NewBrsAPIClient(upstream.Client(), upstream.URL+"/Codal/v2/Announcement.php")
	first, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.CodalFetched != 80 || first.CodalInserted != 80 {
		t.Fatalf("first BrsApi cycle = %#v, want 80 reports from pages 1-4", first)
	}
	if got := strings.Join(requested, ","); got != "1,2,3,4" {
		t.Fatalf("first BrsApi page order = %s, want 1,2,3,4", got)
	}
	var state brsAPICodalState
	found, err := store.GetState(ctx, "collector.codal.brsapi.state", &state)
	if err != nil || !found || state.BackfillPage != 5 || state.BackfillDone || len(state.SeenIDs) != 80 {
		t.Fatalf("first BrsApi cursor state = %#v found=%v err=%v", state, found, err)
	}

	requested = nil
	second, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(requested, ","); got != "1,2,5,6" {
		t.Fatalf("second BrsApi page order = %s, want head pages 1,2 then backfill pages 5,6", got)
	}
	if second.CodalInserted != 40 {
		t.Fatalf("second BrsApi inserted %d reports, want 40", second.CodalInserted)
	}
	found, err = store.GetState(ctx, "collector.codal.brsapi.state", &state)
	if err != nil || !found || state.BackfillPage != 7 || state.BackfillDone || len(state.SeenIDs) != 120 {
		t.Fatalf("second BrsApi cursor state = %#v found=%v err=%v", state, found, err)
	}
	messages, err := store.Messages(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 120 {
		t.Fatalf("stored %d BrsApi messages, want 120", len(messages))
	}
}

func TestCodalSearchPersistsSuccessfulArchivePageAndResumesFailedPage(t *testing.T) {
	requestedPages := make([]int, 0, 10)
	failPageThree := true
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Msg/GetMsgByFlow/0/200":
			_, _ = io.WriteString(w, "{\"msg\":[]}")
		case "/search":
			page, err := strconv.Atoi(r.URL.Query().Get("PageNumber"))
			if err != nil {
				http.Error(w, "invalid page", http.StatusBadRequest)
				return
			}
			requestedPages = append(requestedPages, page)
			if page == 3 && failPageThree {
				failPageThree = false
				http.Error(w, "temporary Codal failure", http.StatusServiceUnavailable)
				return
			}
			letters := make([]map[string]any, 0, 20)
			for index := 0; index < 20; index++ {
				id := (page-1)*20 + index + 1
				letters = append(letters, map[string]any{
					"TracingNo":       fmt.Sprintf("F-%03d", id),
					"Symbol":          "فولاد",
					"Title":           fmt.Sprintf("گزارش فولاد %d", id),
					"CompanyName":     "شرکت آزمایشی",
					"PublishDateTime": "2026-12-25T10:00:00",
					"Url":             "https://www.codal.ir/report",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Total": 60, "Page": page, "Letters": letters,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "codal-search-resume.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const instrumentCode = "12345678901234567"
	if _, err := store.AddWatchItem(ctx, storage.WatchItem{
		InstrumentCode: instrumentCode, Symbol: "فولاد", Name: "فولاد مبارکه",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSettings(ctx, map[string]string{
		"start_date":             "1405/09/01",
		"send_history":           "1",
		"codal_provider_order":   "brsapi_codal,codal_search,tsetmc_prepared_symbol,tsetmc_prepared_global",
		"codal_provider_enabled": "codal_search",
	}); err != nil {
		t.Fatal(err)
	}

	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	worker.codal = marketdata.NewCodalClient(upstream.Client(), upstream.URL+"/search")
	worker.codal.SetMinRequestGap(0)

	_, firstErr := worker.RunOnce(ctx)
	if firstErr == nil {
		t.Fatal("first cycle should report the simulated archive-page failure")
	}
	if fmt.Sprint(requestedPages) != "[1 2 3]" {
		t.Fatalf("first cycle page order = %v, want [1 2 3]", requestedPages)
	}

	var cursor codalSearchState
	found, err := store.GetState(ctx, "collector.codal.search."+instrumentCode, &cursor)
	if err != nil || !found {
		t.Fatalf("Codal cursor missing after partial cycle: found=%v err=%v", found, err)
	}
	if cursor.BackfillPage != 3 || len(cursor.SeenIDs) != 40 {
		t.Fatalf("cursor after page 3 failure = %#v, want page 3 with 40 seen IDs", cursor)
	}
	firstMessages, err := store.Messages(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(firstMessages) != 40 {
		t.Fatalf("stored %d messages before failure, want 40", len(firstMessages))
	}

	requestedPages = requestedPages[:0]
	second, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.CodalFetched != 40 || second.CodalInserted != 20 {
		t.Fatalf("recovery cycle result = %#v, want 40 fetched and 20 inserted", second)
	}
	if fmt.Sprint(requestedPages) != "[1 3]" {
		t.Fatalf("recovery page order = %v, want [1 3] (page 2 must not be repeated)", requestedPages)
	}

	requestedPages = requestedPages[:0]
	third, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if third.CodalFetched != 20 || third.CodalInserted != 0 {
		t.Fatalf("steady-state cycle result = %#v, want page 1 only and no duplicate inserts", third)
	}
	if fmt.Sprint(requestedPages) != "[1]" {
		t.Fatalf("steady-state page order = %v, want [1]", requestedPages)
	}

	allMessages, err := store.Messages(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(allMessages) != 60 {
		t.Fatalf("stored %d messages after recovery, want 60", len(allMessages))
	}
	externalIDs := make(map[string]struct{}, len(allMessages))
	for _, message := range allMessages {
		externalIDs[message.ExternalID] = struct{}{}
	}
	if len(externalIDs) != 60 {
		t.Fatalf("found %d unique external IDs in %d messages", len(externalIDs), len(allMessages))
	}
}

func TestCodalSearchPageOneFailureKeepsEarlierSymbolState(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "codal-search-page-one-failure.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	items := []storage.WatchItem{
		{InstrumentCode: "12345678901234567", Symbol: "فولاد", Name: "فولاد مبارکه"},
		{InstrumentCode: "12345678901234568", Symbol: "وبملت", Name: "بانک ملت"},
	}
	for _, item := range items {
		if _, err := store.AddWatchItem(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	watchlist, err := store.Watchlist(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(watchlist) != 2 {
		t.Fatalf("watchlist contains %d items, want 2", len(watchlist))
	}
	failedSymbol := watchlist[1].Symbol
	requestedPages := make([]string, 0, 8)
	failPageOne := true
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Msg/GetMsgByFlow/0/200":
			_, _ = io.WriteString(w, "{\"msg\":[]}")
		case "/search":
			symbol := r.URL.Query().Get("Symbol")
			page := r.URL.Query().Get("PageNumber")
			requestedPages = append(requestedPages, symbol+":"+page)
			if symbol == failedSymbol && page == "1" && failPageOne {
				failPageOne = false
				http.Error(w, "temporary page-one failure", http.StatusServiceUnavailable)
				return
			}
			letter := map[string]any{
				"TracingNo":       symbol + "-001",
				"Symbol":          symbol,
				"Title":           "گزارش آزمایشی " + symbol,
				"CompanyName":     "شرکت آزمایشی",
				"PublishDateTime": "2026-12-25T10:00:00",
				"Url":             "https://www.codal.ir/report",
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Total": 20, "Page": 1, "Letters": []map[string]any{letter},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	if err := store.SaveSettings(ctx, map[string]string{
		"start_date":             "1405/09/01",
		"send_history":           "1",
		"codal_provider_order":   "brsapi_codal,codal_search,tsetmc_prepared_symbol,tsetmc_prepared_global",
		"codal_provider_enabled": "codal_search",
	}); err != nil {
		t.Fatal(err)
	}
	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	worker.codal = marketdata.NewCodalClient(upstream.Client(), upstream.URL+"/search")
	worker.codal.SetMinRequestGap(0)

	_, firstErr := worker.RunOnce(ctx)
	if firstErr == nil {
		t.Fatal("first cycle should report the simulated page-one failure")
	}
	firstKey := "collector.codal.search." + watchlist[0].InstrumentCode
	secondKey := "collector.codal.search." + watchlist[1].InstrumentCode
	var firstState codalSearchState
	found, err := store.GetState(ctx, firstKey, &firstState)
	if err != nil || !found || firstState.BackfillPage != 2 {
		t.Fatalf("successful first symbol state = %#v found=%v err=%v", firstState, found, err)
	}
	var secondState codalSearchState
	found, err = store.GetState(ctx, secondKey, &secondState)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatalf("failed page-one symbol should not have a persisted cursor: %#v", secondState)
	}

	requestedPages = requestedPages[:0]
	second, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.CodalInserted != 1 {
		t.Fatalf("recovery inserted %d reports, want only the previously missing symbol", second.CodalInserted)
	}
	want := []string{watchlist[0].Symbol + ":1", watchlist[1].Symbol + ":1"}
	if fmt.Sprint(requestedPages) != fmt.Sprint(want) {
		t.Fatalf("recovery page-one order = %v, want %v", requestedPages, want)
	}
	messages, err := store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("stored %d messages after page-one recovery, want 2", len(messages))
	}
}

func TestCodalSearchDeduplicatesRepeatedWatchlistSymbols(t *testing.T) {
	var searchCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/Msg/GetMsgByFlow/0/200":
			_, _ = io.WriteString(w, "{\"msg\":[]}")
		case "/search":
			searchCalls++
			symbol := r.URL.Query().Get("Symbol")
			if symbol != "فولاد" || r.URL.Query().Get("PageNumber") != "1" {
				http.Error(w, "unexpected Codal query", http.StatusBadRequest)
				return
			}
			letter := map[string]any{
				"TracingNo":       "F-001",
				"Symbol":          symbol,
				"Title":           "گزارش فولاد",
				"CompanyName":     "فولاد مبارکه",
				"PublishDateTime": "2026-12-25T10:00:00",
				"Url":             "https://www.codal.ir/report",
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Total": 20, "Page": 1, "Letters": []map[string]any{letter},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "codal-search-duplicate-symbol.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, item := range []storage.WatchItem{
		{InstrumentCode: "12345678901234567", Symbol: "فولاد", Name: "فولاد مبارکه"},
		{InstrumentCode: "12345678901234568", Symbol: "فولاد", Name: "فولاد مبارکه"},
	} {
		if _, err := store.AddWatchItem(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveSettings(ctx, map[string]string{
		"start_date":             "1405/09/01",
		"send_history":           "1",
		"codal_provider_order":   "brsapi_codal,codal_search,tsetmc_prepared_symbol,tsetmc_prepared_global",
		"codal_provider_enabled": "codal_search",
	}); err != nil {
		t.Fatal(err)
	}
	worker := New(store, marketdata.NewTSETMCClient(upstream.Client(), upstream.URL+"/api"),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	worker.codal = marketdata.NewCodalClient(upstream.Client(), upstream.URL+"/search")
	worker.codal.SetMinRequestGap(0)

	result, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.CodalFetched != 1 || result.CodalInserted != 1 || searchCalls != 1 {
		t.Fatalf("duplicate-symbol collection = %#v, Codal search calls=%d; want one request and one insert", result, searchCalls)
	}
}
