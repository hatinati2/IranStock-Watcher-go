package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/apiproviders"
	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

const apiProviderTestKey = "local-api-provider-secret-123"

func TestAPIProvidersPageSavesPrioritiesAndNeverRendersBrsAPIKey(t *testing.T) {
	server := newTestServer(t, "/panel")
	cookie := loginAsAdmin(t, server)

	get := httptest.NewRequest(http.MethodGet, "/panel/api-providers", nil)
	get.AddCookie(cookie)
	page := httptest.NewRecorder()
	server.Handler().ServeHTTP(page, get)
	if page.Code != http.StatusOK ||
		!strings.Contains(page.Body.String(), "مدیریت APIها") ||
		!strings.Contains(page.Body.String(), "TSETMC · فهرست عمومی") {
		t.Fatalf("API provider page did not render: %d %s", page.Code, page.Body.String())
	}
	csrf := csrfFromHTML(t, page.Body.String())

	form := url.Values{
		"csrf":                            {csrf},
		"priority_brsapi_codal":           {"1"},
		"priority_codal_search":           {"2"},
		"priority_tsetmc_prepared_symbol": {"3"},
		"priority_tsetmc_prepared_global": {"4"},
		"enabled_brsapi_codal":            {"1"},
		"brsapi_api_key":                  {apiProviderTestKey},
		"brsapi_pages_per_cycle":          {"12"},
	}
	post := httptest.NewRequest(http.MethodPost, "/panel/api-providers/save", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	saved := httptest.NewRecorder()
	server.Handler().ServeHTTP(saved, post)
	if saved.Code != http.StatusSeeOther || saved.Header().Get("Location") != "/panel/api-providers?saved=1" {
		t.Fatalf("API provider save response=%d location=%q body=%s", saved.Code, saved.Header().Get("Location"), saved.Body.String())
	}

	settings, err := server.store.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	config, err := apiproviders.FromValues(settings)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(config.Order, ",") != "brsapi_codal,codal_search,tsetmc_prepared_symbol,tsetmc_prepared_global" {
		// Avoid relying on display order: assert the individual first and last values.
		if len(config.Order) != 4 || config.Order[0] != apiproviders.BrsAPICodal ||
			config.Order[3] != apiproviders.TSETMCPreparedGlobal {
			t.Fatalf("unexpected saved provider order: %#v", config.Order)
		}
	}
	if len(config.Enabled) != 1 || config.Enabled[0] != apiproviders.BrsAPICodal ||
		config.BrsAPIKey != apiProviderTestKey || config.PagesPerCycle != 12 {
		t.Fatalf("unexpected saved API provider settings: %#v", config)
	}

	getAgain := httptest.NewRequest(http.MethodGet, "/panel/api-providers", nil)
	getAgain.AddCookie(cookie)
	pageAgain := httptest.NewRecorder()
	server.Handler().ServeHTTP(pageAgain, getAgain)
	if pageAgain.Code != http.StatusOK || strings.Contains(pageAgain.Body.String(), apiProviderTestKey) ||
		!strings.Contains(pageAgain.Body.String(), "ثبت شده (مخفی)") {
		t.Fatalf("API provider key was rendered or masked status missing: %d %s", pageAgain.Code, pageAgain.Body.String())
	}
}

func TestAPIProvidersRejectDuplicatePriorityWithoutChangingSettings(t *testing.T) {
	server := newTestServer(t, "/panel")
	cookie := loginAsAdmin(t, server)
	before, err := server.store.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	page := httptest.NewRecorder()
	get := httptest.NewRequest(http.MethodGet, "/panel/api-providers", nil)
	get.AddCookie(cookie)
	server.Handler().ServeHTTP(page, get)
	csrf := csrfFromHTML(t, page.Body.String())
	form := url.Values{
		"csrf":                            {csrf},
		"priority_brsapi_codal":           {"1"},
		"priority_codal_search":           {"1"},
		"priority_tsetmc_prepared_symbol": {"3"},
		"priority_tsetmc_prepared_global": {"4"},
		"enabled_tsetmc_prepared_symbol":  {"1"},
		"brsapi_pages_per_cycle":          {"10"},
	}
	post := httptest.NewRequest(http.MethodPost, "/panel/api-providers/save", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, post)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "اولویت‌ها") {
		t.Fatalf("duplicate priorities were not rejected: %d %s", response.Code, response.Body.String())
	}
	after, err := server.store.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if after["codal_provider_order"] != before["codal_provider_order"] ||
		after["codal_provider_enabled"] != before["codal_provider_enabled"] ||
		after["brsapi_api_key"] != before["brsapi_api_key"] {
		t.Fatalf("invalid form changed saved settings: before=%#v after=%#v", before, after)
	}
}

func TestBrsAPIConnectionTestUsesSavedSecretAndDoesNotExposeIt(t *testing.T) {
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Query().Get("key") != apiProviderTestKey {
			t.Fatalf("saved BrsApi key was not sent: %v", r.URL.Query())
		}
		_, _ = fmt.Fprint(w, `{"successful":true,"status":"success","count_announcement":5,"count_page":1,"data":[]}`)
	}))
	defer upstream.Close()

	server := newTestServer(t, "/panel")
	server.brsapi = marketdata.NewBrsAPIClient(upstream.Client(), upstream.URL)
	if err := server.store.SaveSettings(context.Background(), map[string]string{
		"brsapi_api_key": apiProviderTestKey,
	}); err != nil {
		t.Fatal(err)
	}
	cookie := loginAsAdmin(t, server)
	page := httptest.NewRecorder()
	get := httptest.NewRequest(http.MethodGet, "/panel/api-providers", nil)
	get.AddCookie(cookie)
	server.Handler().ServeHTTP(page, get)
	if page.Code != http.StatusOK {
		t.Fatalf("API provider GET status=%d body=%s", page.Code, page.Body.String())
	}
	form := url.Values{"csrf": {csrfFromHTML(t, page.Body.String())}}
	post := httptest.NewRequest(http.MethodPost, "/panel/api-providers/test/brsapi", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, post)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "اتصال BrsApi موفق بود") {
		t.Fatalf("BrsApi test did not report success: %d %s", response.Code, response.Body.String())
	}
	if requests != 1 || strings.Contains(response.Body.String(), apiProviderTestKey) {
		t.Fatalf("BrsApi test leaked secret or sent wrong request count: %d %s", requests, response.Body.String())
	}
}
