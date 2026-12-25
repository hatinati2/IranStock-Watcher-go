package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/jalali"
)

func TestSettingsPageRendersServerSideJalaliCalendarAndDateSelection(t *testing.T) {
	server := newTestServer(t, "/panel")
	if err := server.store.SaveSettings(context.Background(), map[string]string{
		"start_date": "1405/09/25",
	}); err != nil {
		t.Fatal(err)
	}
	cookie := loginAsAdmin(t, server)

	req := httptest.NewRequest(http.MethodGet, "/panel/settings", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	body := rec.Body.String()
	for _, expected := range []string{
		"تاریخ شروع پایش (شمسی)",
		"آذر ۱۴۰۵",
		"شنبه",
		"جمعه",
		"value=\\\"1405/09/25\\\"",
		"date=1405%2F09%2F25",
		"تقویم کاملاً شمسی است",
	} {
		if rec.Code != http.StatusOK || !strings.Contains(body, expected) {
			t.Fatalf("settings calendar missing %q: status=%d body=%s", expected, rec.Code, body)
		}
	}
	if strings.Contains(body, `type="date"`) {
		t.Fatal("Jalali picker must not fall back to Gregorian HTML date input")
	}

	selected := httptest.NewRequest(http.MethodGet,
		"/panel/settings?date=1405%2F10%2F01&year=1405&month=9", nil)
	selected.AddCookie(cookie)
	selectedRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(selectedRec, selected)
	if selectedRec.Code != http.StatusOK ||
		!strings.Contains(selectedRec.Body.String(), "value=\\\"1405/10/01\\\"") ||
		!strings.Contains(selectedRec.Body.String(), "آذر ۱۴۰۵") {
		t.Fatalf("selected day/month navigation failed: status=%d body=%s",
			selectedRec.Code, selectedRec.Body.String())
	}
}

func TestJalaliCalendarAPIRequiresAuthenticationAndReturnsSaturdayFirstGrid(t *testing.T) {
	server := newTestServer(t, "/panel")
	anonymous := httptest.NewRecorder()
	server.Handler().ServeHTTP(anonymous,
		httptest.NewRequest(http.MethodGet, "/panel/api/jalali-calendar?year=1405&month=9", nil))
	if anonymous.Code != http.StatusSeeOther || anonymous.Header().Get("Location") != "/panel/login" {
		t.Fatalf("anonymous calendar API = %d %q", anonymous.Code, anonymous.Header().Get("Location"))
	}

	cookie := loginAsAdmin(t, server)
	req := httptest.NewRequest(http.MethodGet, "/panel/api/jalali-calendar?year=1405&month=9", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("calendar API status=%d body=%s", rec.Code, rec.Body.String())
	}
	var month jalali.Month
	if err := json.Unmarshal(rec.Body.Bytes(), &month); err != nil {
		t.Fatal(err)
	}
	if month.Year != 1405 || month.Month != 9 || month.MonthName != "آذر" ||
		month.MonthTitle != "آذر ۱۴۰۵" || month.DaysInMonth != 30 ||
		len(month.Cells) == 0 || month.Cells[0] != nil || month.Cells[1] == nil || *month.Cells[1] != 1 {
		t.Fatalf("unexpected API calendar payload: %#v", month)
	}

	invalid := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodGet, "/panel/api/jalali-calendar?year=1405&month=13", nil)
	badReq.AddCookie(cookie)
	server.Handler().ServeHTTP(invalid, badReq)
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), "نامعتبر") {
		t.Fatalf("invalid month response=%d body=%s", invalid.Code, invalid.Body.String())
	}
}

func TestSettingsSaveNormalizesPersianDateAndRejectsInvalidJalaliDate(t *testing.T) {
	server := newTestServer(t, "/panel")
	cookie := loginAsAdmin(t, server)
	get := httptest.NewRequest(http.MethodGet, "/panel/settings", nil)
	get.AddCookie(cookie)
	gr := httptest.NewRecorder()
	server.Handler().ServeHTTP(gr, get)
	csrf := csrfFromHTML(t, gr.Body.String())

	form := url.Values{
		"csrf":           {csrf},
		"start_date":     {"۱۴۰۵/۰۹/۲۵"},
		"poll_interval":  {"45"},
		"codal_interval": {"120"},
	}
	post := httptest.NewRequest(http.MethodPost, "/panel/settings", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(cookie)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, post)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/panel/settings?saved=1" {
		t.Fatalf("Persian date save status=%d location=%q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	values, err := server.store.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if values["start_date"] != "1405/09/25" {
		t.Fatalf("stored start_date=%q, want normalized ASCII Jalali date", values["start_date"])
	}

	badForm := url.Values{
		"csrf":           {csrf},
		"start_date":     {"۱۴۰۵/۰۹/۳۱"},
		"poll_interval":  {"45"},
		"codal_interval": {"120"},
	}
	bad := httptest.NewRequest(http.MethodPost, "/panel/settings", strings.NewReader(badForm.Encode()))
	bad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	bad.AddCookie(cookie)
	badRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(badRec, bad)
	if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), "تاریخ شروع شمسی معتبر نیست") {
		t.Fatalf("invalid Jalali date response=%d body=%s", badRec.Code, badRec.Body.String())
	}
	values, err = server.store.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if values["start_date"] != "1405/09/25" {
		t.Fatalf("invalid date changed persisted start_date: %q", values["start_date"])
	}
}
