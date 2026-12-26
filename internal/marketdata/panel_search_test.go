package marketdata

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchPanelSymbolsMatchesPythonPanelContract(t *testing.T) {
	var requestCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		if r.URL.EscapedPath() != "/api/Instrument/GetInstrumentSearch/%D9%81%D9%88%D9%84%D8%A7%D8%AF%20%D9%85%D8%A8%D8%A7%D8%B1%DA%A9%D9%87" {
			t.Errorf("unexpected escaped path: %q", r.URL.EscapedPath())
		}
		for name, want := range map[string]string{
			"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/126 Safari/537.36",
			"Accept":     "application/json,text/plain,*/*",
			"Referer":    "https://tsetmc.ir/",
			"Origin":     "https://tsetmc.ir",
		} {
			if got := r.Header.Get(name); got != want {
				t.Errorf("%s = %q; want %q", name, got, want)
			}
		}
		_, _ = fmt.Fprint(w, `{"instrumentSearch":[
			{"insCode":123,"lVal18AFC":"فولاد","lVal30":" شرکت فولاد ","flowTitle":" بورس "},
			{"insCode":"","lVal18AFC":"بدون شناسه","lVal30":"رد","flowTitle":"بورس"},
			{"insCode":"456","lVal18AFC":"وبملت","lVal30":"بانک ملت","flowTitle":"بورس"},
			{"insCode":"123","lVal18AFC":"فولاد","lVal30":"نسخه تکراری","flowTitle":"بورس"},
			{"insCode":"789","lVal18AFC":"","lVal30":"بدون نماد","flowTitle":"بورس"}
		]}`)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL+"/api")
	got, err := client.SearchPanelSymbols(context.Background(), "  فولاد مبارکه  ")
	if err != nil {
		t.Fatal(err)
	}
	want := []PanelSymbol{
		{InsCode: "123", Symbol: "فولاد", Name: "شرکت فولاد", Flow: "بورس"},
		{InsCode: "456", Symbol: "وبملت", Name: "بانک ملت", Flow: "بورس"},
		{InsCode: "123", Symbol: "فولاد", Name: "نسخه تکراری", Flow: "بورس"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %#v; want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("result[%d] = %#v; want %#v", i, got[i], want[i])
		}
	}
	if requestCount != 1 {
		t.Fatalf("upstream request count = %d; want 1", requestCount)
	}
}

func TestSearchPanelSymbolsReturnsAtMostThirtyValidRows(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"instrumentSearch":[{"insCode":"","lVal18AFC":"skip"},`)
		for i := 1; i <= 35; i++ {
			if i > 1 {
				_, _ = fmt.Fprint(w, ",")
			}
			_, _ = fmt.Fprintf(w, `{"insCode":"%d","lVal18AFC":"نماد%d","lVal30":"شرکت%d","flowTitle":"بورس"}`, i, i, i)
		}
		_, _ = fmt.Fprint(w, `]}`)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL)
	got, err := client.SearchPanelSymbols(context.Background(), "فولاد")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 30 {
		t.Fatalf("got %d rows; want exactly 30", len(got))
	}
	if got[0].InsCode != "1" || got[29].InsCode != "30" {
		t.Fatalf("first=%#v last=%#v; want first 30 valid upstream rows", got[0], got[29])
	}
}

func TestSearchPanelSymbolsShortQueryDoesNotCallUpstream(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = fmt.Fprint(w, `{"instrumentSearch":[]}`)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL)
	got, err := client.SearchPanelSymbols(context.Background(), "ف")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 || calls != 0 {
		t.Fatalf("results=%#v calls=%d; want non-nil empty results and no request", got, calls)
	}
}

func TestSearchPanelSymbolsPropagatesUpstreamFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	client := NewTSETMCClient(server.Client(), server.URL)
	_, err := client.SearchPanelSymbols(context.Background(), "فولاد")
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("expected upstream HTTP 503 error, got %v", err)
	}
}
