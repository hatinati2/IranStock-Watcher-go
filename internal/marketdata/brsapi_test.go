package marketdata

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrsAPIClientUsesHTTPSStyleQueryContractAndDecodesPage(t *testing.T) {
	var seenKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/Codal/v2/Announcement.php" {
			t.Fatalf("unexpected BrsApi path: %s", r.URL.Path)
		}
		seenKey = r.URL.Query().Get("key")
		if r.URL.Query().Get("date_field") != "date_publish" ||
			r.URL.Query().Get("date_start") != "1405-09-01" ||
			r.URL.Query().Get("date_end") != "1405-09-25" ||
			r.URL.Query().Get("page") != "2" {
			t.Fatalf("unexpected BrsApi query: %v", r.URL.Query())
		}
		_, _ = fmt.Fprint(w, `{
			"successful": true, "status": "success",
			"count_announcement": 1, "count_page": 2, "page": 2,
			"data": [{
				"tracing_no": 12345, "l18": "فولاد",
				"l30": "شرکت آزمایشی", "title": "اطلاعیه جدید",
				"date_publish": "1405-09-25", "time_publish": "12:30:00",
				"link": "https://www.codal.ir/report"
			}],
			"account": {"usage_today": 8, "usage_today_limit": 1000}
		}`)
	}))
	defer upstream.Close()

	client := NewBrsAPIClient(upstream.Client(), upstream.URL+"/Codal/v2/Announcement.php")
	page, err := client.FetchCodalPage(context.Background(), "secret-test-key-123", 2, "1405-09-01", "1405-09-25")
	if err != nil {
		t.Fatal(err)
	}
	if seenKey != "secret-test-key-123" {
		t.Fatalf("BrsApi key was not sent as a query parameter: %q", seenKey)
	}
	if page.Status != "success" || page.CountPages != 2 || page.CountAnnouncement != 1 ||
		len(page.Data) != 1 || string(page.Data[0].TracingNo) != "12345" ||
		page.Data[0].Title != "اطلاعیه جدید" || page.Data[0].Symbol != "فولاد" {
		t.Fatalf("unexpected decoded BrsApi page: %#v", page)
	}
}

func TestBrsAPIClientDoesNotEchoSecretOnHTTPFailure(t *testing.T) {
	secret := "local-secret-key-123"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, "request denied for key %s", secret)
	}))
	defer upstream.Close()

	client := NewBrsAPIClient(upstream.Client(), upstream.URL)
	_, err := client.FetchCodalPage(context.Background(), secret, 1, "", "")
	if err == nil {
		t.Fatal("expected BrsApi HTTP error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("BrsApi error leaked the API key: %v", err)
	}
}

func TestBrsAPIClientRejectsBadKeyAndInvalidPageBeforeNetwork(t *testing.T) {
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		_, _ = fmt.Fprint(w, `{"successful":true,"status":"no_data","data":[]}`)
	}))
	defer upstream.Close()
	client := NewBrsAPIClient(upstream.Client(), upstream.URL)

	for _, test := range []struct {
		key  string
		page int
	}{
		{key: "bad key", page: 1},
		{key: "key", page: 0},
		{key: "key", page: 10001},
	} {
		if _, err := client.FetchCodalPage(context.Background(), test.key, test.page, "", ""); err == nil {
			t.Fatalf("invalid key/page accepted: %#v", test)
		}
	}
	if requests != 0 {
		t.Fatalf("invalid requests reached upstream %d times", requests)
	}
}

func TestBrsAPIClientAcceptsNoDataStatus(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"successful":true,"status":"no_data","count_page":0,"data":[]}`)
	}))
	defer upstream.Close()
	client := NewBrsAPIClient(upstream.Client(), upstream.URL)
	page, err := client.FetchCodalPage(context.Background(), "local-key-123", 1, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Status != "no_data" || len(page.Data) != 0 {
		t.Fatalf("unexpected no_data result: %#v", page)
	}
}
