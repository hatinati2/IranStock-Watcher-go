package marketdata

import (
	"context"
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
