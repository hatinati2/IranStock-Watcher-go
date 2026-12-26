package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

func TestSymbolSearchAPIRequiresAuthentication(t *testing.T) {
	server := newTestServer(t, "/panel")
	request := httptest.NewRequest(http.MethodGet, "/panel/api/symbol-search?q=فولاد", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/panel/login" {
		t.Fatalf("anonymous symbol search = %d %q; want redirect to login", response.Code, response.Header().Get("Location"))
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("anonymous symbol search cache policy = %q", response.Header().Get("Cache-Control"))
	}
}

func TestSymbolSearchAPIUsesPythonJSONShapeAndShortQueryFastPath(t *testing.T) {
	server := newTestServer(t, "/panel")
	var upstreamCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		if r.URL.Path != "/Instrument/GetInstrumentSearch/فولاد" {
			t.Errorf("unexpected TSETMC path: %q", r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"instrumentSearch":[
			{"insCode":123,"lVal18AFC":"فولاد","lVal30":"شرکت فولاد","flowTitle":"بورس"},
			{"insCode":"456","lVal18AFC":"وبملت","lVal30":"بانک ملت","flowTitle":"بورس"}
		]}`)
	}))
	defer upstream.Close()
	server.tsetmc = marketdata.NewTSETMCClient(upstream.Client(), upstream.URL)

	cookie, _ := loginTestAdmin(t, server)
	shortRequest := httptest.NewRequest(http.MethodGet, "/panel/api/symbol-search?q="+url.QueryEscape("ف"), nil)
	shortRequest.AddCookie(cookie)
	shortResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(shortResponse, shortRequest)
	if shortResponse.Code != http.StatusOK || strings.TrimSpace(shortResponse.Body.String()) != "[]" {
		t.Fatalf("short search response = %d %q; want 200 []", shortResponse.Code, shortResponse.Body.String())
	}
	if upstreamCalls != 0 {
		t.Fatalf("short search made %d upstream calls; want none", upstreamCalls)
	}

	request := httptest.NewRequest(http.MethodGet, "/panel/api/symbol-search?q="+url.QueryEscape("فولاد"), nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("symbol search status = %d body=%s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("symbol search cache policy = %q; want no-store", response.Header().Get("Cache-Control"))
	}
	if got := response.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("symbol search content type = %q", got)
	}
	var got []marketdata.PanelSymbol
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []marketdata.PanelSymbol{
		{InsCode: "123", Symbol: "فولاد", Name: "شرکت فولاد", Flow: "بورس"},
		{InsCode: "456", Symbol: "وبملت", Name: "بانک ملت", Flow: "بورس"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %#v; want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("result[%d] = %#v; want %#v", i, got[i], want[i])
		}
	}
	if upstreamCalls != 1 {
		t.Fatalf("upstream call count = %d; want 1", upstreamCalls)
	}
}

func TestSymbolSearchAPIReturns502OnUpstreamFailure(t *testing.T) {
	server := newTestServer(t, "/panel")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream unavailable", http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	server.tsetmc = marketdata.NewTSETMCClient(upstream.Client(), upstream.URL)
	cookie, _ := loginTestAdmin(t, server)

	request := httptest.NewRequest(http.MethodGet, "/panel/api/symbol-search?q="+url.QueryEscape("فولاد"), nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadGateway {
		t.Fatalf("upstream failure status = %d body=%s; want 502", response.Code, response.Body.String())
	}
	var payload map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload["error"], "HTTP 503") {
		t.Fatalf("upstream failure payload = %#v", payload)
	}
}
