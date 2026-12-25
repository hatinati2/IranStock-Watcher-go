package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTSETMCSearchDecodesAndPrioritizesExactSymbol(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/Instrument/GetInstrumentSearch/فولاد") {
			t.Fatalf("unexpected search path: %s", r.URL.EscapedPath())
		}
		if r.Header.Get("User-Agent") == "" || !strings.Contains(r.Header.Get("Accept-Language"), "fa") {
			t.Fatalf("expected browser and Persian request headers: %#v", r.Header)
		}
		_, _ = fmt.Fprint(w, `{"instrumentSearch":[
			{"insCode":"20000000000000002","lVal18AFC":"فولاد2","lVal30":"نماد مشابه","flow":2,"flowTitle":"فرابورس"},
			{"insCode":20000000000000001,"lVal18AFC":"فولاد","lVal30":"فولاد مبارکه","flow":1,"flowTitle":"بازار بورس"},
			{"insCode":"20000000000000001","lVal18AFC":"فولاد","lVal30":"نسخه تکراری"},
			{"insCode":null,"lVal18AFC":"نامعتبر"}
		]}`)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL)
	items, err := client.SearchInstruments(context.Background(), "فولاد")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d instruments, want 2: %#v", len(items), items)
	}
	if items[0].Symbol != "فولاد" || string(items[0].InsCode) != "20000000000000001" {
		t.Fatalf("exact symbol should be first: %#v", items[0])
	}
	if items[1].FlowTitle != "فرابورس" {
		t.Fatalf("flow title was not decoded: %#v", items[1])
	}
}

func TestCodalSearchUsesSymbolAndPageNumber(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("Symbol") != "وبملت" || r.URL.Query().Get("PageNumber") != "2" || r.URL.Query().Get("search") != "true" {
			t.Fatalf("unexpected Codal query: %s", r.URL.RawQuery)
		}
		_, _ = fmt.Fprint(w, `{"Total":21,"Page":2,"Letters":[
			{"TracingNo":1278431,"Symbol":"وبملت","CompanyName":"بانک ملت","Title":"اطلاعات و صورت‌های مالی","LetterCode":"ن-۱۰","PublishDateTime":"۱۴۰۳/۰۹/۱۴ ۲۳:۲۳:۳۵","Url":"/Reports/Decision.aspx?LetterSerial=abc"}
		]}`)
	}))
	defer server.Close()

	client := NewCodalClient(server.Client(), server.URL)
	result, err := client.SearchFilings(context.Background(), "وبملت", 2)
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 21 || result.Page != 2 || len(result.Letters) != 1 {
		t.Fatalf("unexpected result: %#v", result)
	}
	letter := result.Letters[0]
	if letter.Symbol != "وبملت" || letter.CompanyName != "بانک ملت" || string(letter.TracingNo) != "1278431" {
		t.Fatalf("letter fields were not decoded: %#v", letter)
	}
}

func TestUpstreamRateLimitIsDistinguishable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "slow down", http.StatusTooManyRequests)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL)
	_, err := client.SearchInstruments(context.Background(), "فولاد")
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("got %v, want ErrRateLimited", err)
	}
}

func TestSearchValidationAndPersianNormalization(t *testing.T) {
	client := NewTSETMCClient(nil, "")
	if _, err := client.SearchInstruments(context.Background(), "  "); err == nil {
		t.Fatal("empty search query should fail")
	}
	if got, want := NormalizePersian(" كگل ي ۱۲۳ "), "کگل ی 123"; got != want {
		t.Fatalf("NormalizePersian() = %q, want %q", got, want)
	}
	if _, err := NewCodalClient(nil, "").SearchFilings(context.Background(), "وبملت", 0); err == nil {
		t.Fatal("Codal page zero should fail")
	}
}

func TestMessagesByFlowDecodesSupervisorMessages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/Msg/GetMsgByFlow/0/200" {
			t.Fatalf("unexpected TSETMC message path: %s", r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"msg":[
			{"tseMsgIdn":268111,"dEven":20261225,"hEven":172724,"tseTitle":"توقف نماد فولاد","tseDesc":"به اطلاع می‌رساند...","flow":0},
			{"tseMsgIdn":"268112","dEven":"20261225","hEven":"173001","tseTitle":"بازگشایی نماد","tseDesc":"نماد بازگشایی شد","flow":"0"}
		]}`)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL+"/api")
	messages, err := client.MessagesByFlow(context.Background(), "0", 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || string(messages[0].ID) != "268111" || string(messages[1].ID) != "268112" {
		t.Fatalf("unexpected supervisor messages: %#v", messages)
	}
	if messages[0].Title != "توقف نماد فولاد" || messages[0].Body == "" {
		t.Fatalf("message text was not decoded: %#v", messages[0])
	}
}

func TestCodalByInsCodeDecodesPreparedFilings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/Codal/GetPreparedDataByInsCode/10/12345678901234567" {
			t.Fatalf("unexpected Codal filings path: %s", r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"preparedData":[
			{"id":901,"symbol":"فولاد","name":"فولاد مبارکه","title":"گزارش فعالیت ماهانه","sentDateTime_Gregorian":"2026-12-25T10:00:00","publishDateTime_Gregorian":"2026-12-25T09:30:00","publishDateTime_DEven":20261225,"mainTableRowID":778899,"hasHtmlReport":1,"hasPDFReport":1,"tracingNo":"123450"}
		]}`)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL+"/api")
	items, err := client.CodalByInsCode(context.Background(), 10, "12345678901234567")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || string(items[0].TracingNo) != "123450" ||
		string(items[0].MainTableRowID) != "778899" || items[0].Title != "گزارش فعالیت ماهانه" {
		t.Fatalf("unexpected Codal prepared data: %#v", items)
	}
}

func TestCollectionClientInputValidation(t *testing.T) {
	client := NewTSETMCClient(nil, "")
	if _, err := client.MessagesByFlow(context.Background(), "../", 5); err == nil {
		t.Fatal("invalid flow should be rejected")
	}
	if _, err := client.MessagesByFlow(context.Background(), "0", 501); err == nil {
		t.Fatal("oversized message request should be rejected")
	}
	if _, err := client.CodalByInsCode(context.Background(), 10, "1234bad"); err == nil {
		t.Fatal("non-numeric instrument code should be rejected")
	}
	if _, err := client.CodalByInsCode(context.Background(), 101, "123456789"); err == nil {
		t.Fatal("oversized Codal limit should be rejected")
	}
}

func TestCodalSearchIncludesPythonFiltersAndAcceptsStringTotal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("Symbol") != "فولاد" || query.Get("PageNumber") != "3" ||
			query.Get("FromDate") != "1405/09/01" || query.Get("ToDate") != "1405/09/25" ||
			query.Get("search") != "true" || query.Get("Audited") != "true" ||
			query.Get("AuditorRef") != "-1" || query.Get("Category") != "-1" ||
			query.Get("Childs") != "false" || query.Get("CompanyState") != "-1" ||
			query.Get("CompanyType") != "-1" || query.Get("Consolidatable") != "true" ||
			query.Get("IsNotAudited") != "false" || query.Get("Length") != "-1" ||
			query.Get("LetterType") != "-1" || query.Get("Mains") != "true" ||
			query.Get("NotAudited") != "true" || query.Get("NotConsolidatable") != "true" ||
			query.Get("Publisher") != "false" || query.Get("ReportingType") != "-1" ||
			query.Get("TracingNo") != "-1" {
			t.Fatalf("unexpected Codal search query: %v", query)
		}
		if r.Header.Get("Referer") != "https://www.codal.ir/" ||
			r.Header.Get("Origin") != "https://www.codal.ir" ||
			r.Header.Get("User-Agent") != "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/126 Safari/537.36" ||
			r.Header.Get("Accept-Language") != "fa-IR,fa;q=0.9,en;q=0.8" {
			t.Fatalf("Codal origin headers missing: %#v", r.Header)
		}
		_, _ = fmt.Fprint(w, `{"Total":"41","Page":3,"Letters":[{"TracingNo":"9001","Symbol":"فولاد","Title":"گزارش","PublishDateTime":"2026-12-25"}]}`)
	}))
	defer server.Close()

	client := NewCodalClient(server.Client(), server.URL+"/q")
	client.SetMinRequestGap(0)
	result, err := client.SearchFilingsRange(context.Background(), "فولاد", 3, "1405/09/01", "1405/09/25")
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 41 || result.Page != 3 || len(result.Letters) != 1 ||
		string(result.Letters[0].TracingNo) != "9001" {
		t.Fatalf("unexpected Codal search result: %#v", result)
	}
}

func TestCodal429EnforcesPythonCooldownAndDefault(t *testing.T) {
	for _, tc := range []struct {
		name       string
		retryAfter string
		want       string
	}{
		{name: "header", retryAfter: "90", want: "90"},
		{name: "missing header", retryAfter: "", want: "1800"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = fmt.Fprint(w, `{"error":"rate limited"}`)
			}))
			defer server.Close()

			client := NewCodalClient(server.Client(), server.URL+"/q")
			client.SetMinRequestGap(0)
			_, err := client.SearchFilingsRange(context.Background(), "فولاد", 1, "1405/09/01", "1405/09/25")
			var first *HTTPError
			if !errors.As(err, &first) || first.StatusCode != http.StatusTooManyRequests || first.RetryAfter != tc.want {
				t.Fatalf("first 429 error = %#v, want Retry-After %s", err, tc.want)
			}
			_, err = client.SearchFilingsRange(context.Background(), "فولاد", 2, "1405/09/01", "1405/09/25")
			var cooldown *HTTPError
			if !errors.As(err, &cooldown) || cooldown.StatusCode != http.StatusTooManyRequests {
				t.Fatalf("active cooldown error = %#v, want HTTP 429", err)
			}
			if calls != 1 {
				t.Fatalf("cooldown issued %d HTTP requests, want 1", calls)
			}
		})
	}
}

func TestUserBotSearchFiltersDeletedListingsAndLimitsResults(t *testing.T) {
	var seenPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		_, _ = fmt.Fprint(w, `{"instrumentSearch":[
			{"insCode":"10","lVal18AFC":"حذف‌شده","lVal30":"نماد قدیمی","lastDate":0},
			{"insCode":"11","lVal18AFC":"فولاد","lVal30":"فولاد مبارکه","lastDate":20261225,"flow":1,"flowTitle":"بورس"},
			{"insCode":"12","lVal18AFC":"فولاد2","lVal30":"فولاد فرابورس","lastDate":"20261224"},
			{"insCode":"13","lVal18AFC":"حذف‌شده۲","lVal30":"نماد قدیمی","lastDate":""}
		]}`)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL)
	items, err := client.SearchUserBotInstruments(context.Background(), "فولاد")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(seenPath, "/Instrument/GetInstrumentSearch/فولاد") {
		t.Fatalf("unexpected URL path: %q", seenPath)
	}
	if len(items) != 2 || string(items[0].InsCode) != "11" || string(items[1].InsCode) != "12" {
		t.Fatalf("deleted listings were not filtered: %#v", items)
	}
	for _, query := range []string{"", "ا", strings.Repeat("x", 41)} {
		if _, err := client.SearchUserBotInstruments(context.Background(), query); err == nil {
			t.Fatalf("invalid query %q was accepted", query)
		}
	}
}

func TestUserBotSearchCachesDefaultClientButNotInjectedClients(t *testing.T) {
	t.Run("default client caches for repeated query", func(t *testing.T) {
		var calls int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Header.Get("Referer") != "https://tsetmc.ir/" ||
				r.Header.Get("Origin") != "https://tsetmc.ir" ||
				r.Header.Get("Accept") != "application/json,text/plain,*/*" {
				t.Fatalf("Python-compatible search headers missing: %#v", r.Header)
			}
			_, _ = fmt.Fprint(w, `{"instrumentSearch":[{"insCode":"11","lVal18AFC":"فولاد","lVal30":"فولاد مبارکه","lastDate":20261225}]}`)
		}))
		defer server.Close()

		client := NewTSETMCClient(nil, server.URL)
		for range 2 {
			items, err := client.SearchUserBotInstruments(context.Background(), "فولاد")
			if err != nil || len(items) != 1 || string(items[0].InsCode) != "11" {
				t.Fatalf("search result = %#v, err=%v", items, err)
			}
		}
		if calls != 1 {
			t.Fatalf("default client made %d requests, want one cached request", calls)
		}
	})

	t.Run("injected client bypasses cache", func(t *testing.T) {
		var calls int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			_, _ = fmt.Fprint(w, `{"instrumentSearch":[{"insCode":"11","lVal18AFC":"فولاد","lastDate":20261225}]}`)
		}))
		defer server.Close()

		client := NewTSETMCClient(server.Client(), server.URL)
		for range 2 {
			if _, err := client.SearchUserBotInstruments(context.Background(), "فولاد"); err != nil {
				t.Fatal(err)
			}
		}
		if calls != 2 {
			t.Fatalf("injected client made %d requests, want two uncached requests", calls)
		}
	})
}

func TestUserBotMessagesByInsCodeDecodesAliasesAndSourceIDs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/Msg/GetMsgByInsCode/123456789" {
			t.Fatalf("unexpected TSETMC path: %s", r.URL.Path)
		}
		if r.Header.Get("Referer") != "https://tsetmc.ir/" ||
			r.Header.Get("Origin") != "https://tsetmc.ir" ||
			r.Header.Get("Accept") != "application/json,text/plain,*/*" {
			t.Fatalf("Python-compatible TSETMC headers missing: %#v", r.Header)
		}
		_, _ = fmt.Fprint(w, `{"msg":[
			{"tseMsgIdn":268111,"dEven":20261225,"hEven":172724,"tseTitle":"توقف نماد فولاد","tseDesc":"به اطلاع می‌رساند..."},
			{"msgId":"268112","date":"20261225","time":"173001","title":"بازگشایی نماد","content":"نماد بازگشایی شد"},
			{"id":"268113","dEven":"20261225","hEven":"173100","title":"عنوان"}
		]}`)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL+"/api")
	messages, err := client.MessagesByInsCode(context.Background(), "123456789")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 3 {
		t.Fatalf("got %d messages, want 3", len(messages))
	}
	if messages[0].ExternalID() != "268111" || messages[0].Title != "توقف نماد فولاد" ||
		messages[0].Body != "به اطلاع می‌رساند..." {
		t.Fatalf("unexpected first message: %#v", messages[0])
	}
	if messages[1].ExternalID() != "268112" || messages[1].Body != "نماد بازگشایی شد" {
		t.Fatalf("alternate Python field names were not decoded: %#v", messages[1])
	}
	if messages[2].ExternalID() != "268113" {
		t.Fatalf("legacy id field was not used: %#v", messages[2])
	}
}

func TestUserBotMessageFallbackIDIsStable(t *testing.T) {
	const payload = `{"tseTitle":"عنوان","tseDesc":"متن","dEven":20261225,"hEven":172724}`
	var first, second UserBotMarketMessage
	if err := json.Unmarshal([]byte(payload), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(payload), &second); err != nil {
		t.Fatal(err)
	}
	if first.ExternalID() == "" || first.ExternalID() != second.ExternalID() {
		t.Fatalf("fallback IDs are not stable: %q and %q", first.ExternalID(), second.ExternalID())
	}
}

func TestUserBotMessagesByInsCodeRejectsInvalidCodeAndNullList(t *testing.T) {
	client := NewTSETMCClient(nil, "")
	for _, code := range []string{"", "../", "123x", strings.Repeat("1", 65)} {
		if _, err := client.MessagesByInsCode(context.Background(), code); err == nil {
			t.Fatalf("invalid instrument code %q was accepted", code)
		}
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"msg":null}`)
	}))
	defer server.Close()
	client = NewTSETMCClient(server.Client(), server.URL)
	if _, err := client.MessagesByInsCode(context.Background(), "123"); err == nil {
		t.Fatal("null TSETMC message list should be rejected")
	}
}

func TestUserBotMessageFallbackIDNormalizesParsedJSONLikePython(t *testing.T) {
	payloads := []string{
		`{"tseTitle":"فولاد","tseDesc":"توقف نماد","dEven":20261225,"hEven":172724}`,
		`{ "hEven" : 172724, "tseDesc" : "\u062a\u0648\u0642\u0641 \u0646\u0645\u0627\u062f", "dEven":20261225, "tseTitle":"\u0641\u0648\u0644\u0627\u062f" }`,
	}
	ids := make([]string, 0, len(payloads))
	for _, payload := range payloads {
		var message UserBotMarketMessage
		if err := json.Unmarshal([]byte(payload), &message); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, message.ExternalID())
	}
	if ids[0] != ids[1] {
		t.Fatalf("equivalent decoded JSON produced different fallback IDs: %q and %q", ids[0], ids[1])
	}
}

func TestInstrumentStateTopDecodesPythonStateFeedAndCountsSkippedRows(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/MarketData/GetInstrumentStateTop/500" {
			t.Fatalf("unexpected TSETMC state path: %s", r.URL.Path)
		}
		if r.Header.Get("Referer") != "https://tsetmc.ir/" ||
			r.Header.Get("Origin") != "https://tsetmc.ir" ||
			r.Header.Get("Accept") != "application/json,text/plain,*/*" ||
			r.Header.Get("User-Agent") == "" {
			t.Fatalf("Python-compatible state headers missing: %#v", r.Header)
		}
		_, _ = fmt.Fprint(w, `{"instrumentState":[
			{"idn":268111,"insCode":123456789,"dEven":20261225,"hEven":172724,"lVal18AFC":"فولاد","cEtavalTitle":"ممنوع-متوقف","cEtaval":"ممنوع-متوقف","underSupervision":1},
			null,
			"bad-row",
			{"idn":"000268112","insCode":"9988","dEven":"20261225","hEven":"173001","cEtaval":"مجاز"}
		]}`)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL+"/api")
	rows, rawCount, err := client.InstrumentStateTop(context.Background(), 500)
	if err != nil {
		t.Fatal(err)
	}
	if rawCount != 4 || len(rows) != 2 {
		t.Fatalf("raw count=%d decoded rows=%d, want 4 and 2", rawCount, len(rows))
	}
	if string(rows[0].ID) != "268111" || string(rows[0].InsCode) != "123456789" ||
		string(rows[0].Date) != "20261225" || string(rows[0].Time) != "172724" ||
		string(rows[0].StateTitle) != "ممنوع-متوقف" || string(rows[0].UnderSupervision) != "1" {
		t.Fatalf("state row was not decoded: %#v", rows[0])
	}
	if string(rows[1].ID) != "000268112" {
		t.Fatalf("string state ID was not preserved: %#v", rows[1])
	}
}

func TestInstrumentStateTopRejectsInvalidLimitsAndNonArray(t *testing.T) {
	client := NewTSETMCClient(nil, "")
	for _, top := range []int{0, 501, -1} {
		if _, _, err := client.InstrumentStateTop(context.Background(), top); err == nil {
			t.Fatalf("invalid top limit %d was accepted", top)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"instrumentState":null}`)
	}))
	defer server.Close()
	client = NewTSETMCClient(server.Client(), server.URL)
	if _, _, err := client.InstrumentStateTop(context.Background(), 500); err == nil {
		t.Fatal("null state feed should be rejected")
	}
}


func TestTSETMCCodalPreparedFeedsUseSharedUserBotGateAndHeaders(t *testing.T) {
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Referer") != "https://tsetmc.ir/" || r.Header.Get("Origin") != "https://tsetmc.ir" {
			t.Fatalf("TSETMC Codal headers missing: referer=%q origin=%q", r.Header.Get("Referer"), r.Header.Get("Origin"))
		}
		_, _ = fmt.Fprint(w, `{"preparedData":[{"id":"100","symbol":"فولاد","name":"شرکت آزمایشی","title":"گزارش"}]}`)
	}))
	defer upstream.Close()

	client := NewTSETMCClient(upstream.Client(), upstream.URL)
	bySymbol, err := client.CodalByInsCode(context.Background(), 20, "123456789")
	if err != nil {
		t.Fatal(err)
	}
	global, err := client.CodalPreparedGlobal(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(bySymbol) != 1 || len(global) != 1 || len(paths) != 2 {
		t.Fatalf("unexpected prepared feed results: bySymbol=%d global=%d paths=%v", len(bySymbol), len(global), paths)
	}
	if paths[0] != "/Codal/GetPreparedDataByInsCode/20/123456789" || paths[1] != "/Codal/GetPreparedData/100" {
		t.Fatalf("unexpected prepared endpoints: %v", paths)
	}
}


func TestCodalClientFallsBackToXMLSearchResponse(t *testing.T) {
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Query().Get("Symbol") != "فولاد" || r.URL.Query().Get("PageNumber") != "2" {
			t.Fatalf("unexpected Codal query: %v", r.URL.Query())
		}
		if r.Header.Get("Origin") != "https://www.codal.ir" {
			t.Fatalf("missing Codal Origin header: %q", r.Header.Get("Origin"))
		}
		_, _ = fmt.Fprint(w, `<CodalSearchResult><Total>21</Total><CodalLetters><CodalLetterHeaderDto><TracingNo>99001</TracingNo><Symbol>فولاد</Symbol><CompanyName>شرکت آزمایشی</CompanyName><Title>گزارش XML</Title><PublishDateTime>2026/12/25 10:11:12</PublishDateTime><SentDateTime>2026/12/25 10:11:13</SentDateTime><Url>https://www.codal.ir/report/99001</Url></CodalLetterHeaderDto></CodalLetters></CodalSearchResult>`)
	}))
	defer upstream.Close()

	client := NewCodalClient(upstream.Client(), upstream.URL)
	client.SetMinRequestGap(0)
	result, err := client.SearchFilingsRange(context.Background(), "فولاد", 2, "1300/01/01", "1405/10/04")
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || result.Total != 21 || result.Page != 2 || len(result.Letters) != 1 {
		t.Fatalf("unexpected XML fallback result: requests=%d result=%#v", requests, result)
	}
	letter := result.Letters[0]
	if letter.TracingNo != "99001" || letter.Symbol != "فولاد" || letter.Title != "گزارش XML" ||
		letter.PublishDate != "2026/12/25 10:11:12" || letter.URL != "https://www.codal.ir/report/99001" {
		t.Fatalf("XML letter decode mismatch: %#v", letter)
	}
}
