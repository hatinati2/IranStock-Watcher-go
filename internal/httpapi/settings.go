package httpapi

import (
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/jalali"
)

type settingsPageData struct {
	Username            string
	BasePath            string
	CSRFToken           string
	Values              map[string]string
	TokenConfigured     bool
	APIHashConfigured   bool
	ProxyConfigured     bool
	ProxyPoolConfigured bool
	Error               string
	Saved               bool
	TelegramTestSuccess string
	TelegramTestError   string
	StartDate           string
	Calendar            settingsCalendarView
}

var settingsPage = template.Must(template.New("settings").Parse(`<!doctype html>
<html lang="fa" dir="rtl"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex,nofollow"><title>تنظیمات</title>
<style>body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0}header,main{max-width:980px;margin:auto;padding:20px}header{display:flex;justify-content:space-between;flex-wrap:wrap;background:white}nav{display:flex;gap:12px}a{color:#1f4d86}.card{background:white;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin:14px 0}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:14px}label{display:block;font-size:13px;font-weight:bold;margin:8px 0}input,textarea{width:100%;padding:10px;box-sizing:border-box;border:1px solid #cbd4e1;border-radius:8px;font:inherit}textarea{min-height:80px}.check{display:flex;align-items:center;gap:8px}.check input{width:auto}.msg{padding:10px;margin:10px 0;border-radius:8px}.ok{background:#e8f7ee;color:#17663a}.err{background:#fff0f0;color:#9e2525}button{padding:10px 18px;border:0;border-radius:8px;background:#1f4d86;color:#fff;font:inherit}small{color:#77869a;line-height:1.8}.jalali-picker{max-width:420px}.jalali-month-head{display:flex;align-items:center;justify-content:space-between;margin:12px 0}.jalali-month-head a{padding:8px 12px;border:1px solid #d5deea;border-radius:8px;text-decoration:none}.jalali-weekdays,.jalali-days{display:grid;grid-template-columns:repeat(7,minmax(0,1fr));gap:5px;text-align:center}.jalali-weekdays span{font-size:11px;color:#77869a;padding:8px 0}.jalali-days a,.jalali-days span{min-height:36px;display:grid;place-items:center;border-radius:8px;text-decoration:none;font-size:13px}.jalali-days a{background:#f4f7fb;color:#1f4d86}.jalali-days a.selected{background:#1f4d86;color:white}.jalali-days a.today{outline:2px solid #d18a2f}.jalali-days a.friday{color:#a34848}.jalali-days a.empty{background:transparent}.date-hint{display:block;margin:8px 0 16px}.date-input{direction:ltr;max-width:220px}</style>
<header><div><h2>تنظیمات پنل</h2><small>مدیر: {{.Username}}</small></div><nav><a href="{{.BasePath}}/">داشبورد</a><a href="{{.BasePath}}/watchlist">واچ‌لیست</a><a href="{{.BasePath}}/symbols">جست‌وجوی نماد</a><a href="{{.BasePath}}/codal">کدال</a><a href="{{.BasePath}}/messages">پیام‌ها</a><a href="{{.BasePath}}/backup">بک‌آپ</a><a href="{{.BasePath}}/alerts">هشدارها</a><a href="{{.BasePath}}/api-providers">مدیریت APIها</a><a href="{{.BasePath}}/user-bot/settings">ربات کاربران</a></nav><form method="post" action="{{.BasePath}}/logout"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>خروج</button></form></header>
<main>{{if .Saved}}<div class="msg ok">تنظیمات ذخیره شد.</div>{{end}}{{if .Error}}<div class="msg err">{{.Error}}</div>{{end}}{{if .TelegramTestSuccess}}<div class="msg ok">{{.TelegramTestSuccess}}</div>{{end}}{{if .TelegramTestError}}<div class="msg err">{{.TelegramTestError}}</div>{{end}}{{if index .Values "codal_test_success"}}<div class="msg ok">{{index .Values "codal_test_success"}}</div>{{end}}{{if index .Values "codal_test_error"}}<div class="msg err">{{index .Values "codal_test_error"}}</div>{{end}}
<form method="post" action="{{.BasePath}}/settings"><input type="hidden" name="csrf" value="{{.CSRFToken}}">
<section class="card"><h3>پایش بازار و کدال</h3><div class="grid">
<div><label for="start_date">تاریخ شروع پایش (شمسی)</label><input class="date-input" id="start_date" name="start_date" maxlength="10" inputmode="numeric" placeholder="۱۴۰۵/۰۹/۲۵" value="{{.StartDate}}" required><div class="jalali-picker card"><div class="jalali-month-head">{{if .Calendar.PrevURL}}<a href="{{.Calendar.PrevURL}}" aria-label="ماه قبل">‹ ماه قبل</a>{{else}}<span></span>{{end}}<strong>{{.Calendar.Title}}</strong>{{if .Calendar.NextURL}}<a href="{{.Calendar.NextURL}}" aria-label="ماه بعد">ماه بعد ›</a>{{else}}<span></span>{{end}}</div><div class="jalali-weekdays">{{range .Calendar.Weekdays}}<span>{{.}}</span>{{end}}</div><div class="jalali-days">{{range .Calendar.Days}}{{if .Empty}}<span class="empty"></span>{{else}}<a href="{{.URL}}" class="{{if .Selected}}selected{{end}} {{if .Today}}today{{end}} {{if .Friday}}friday{{end}}" aria-label="{{.Text}}">{{.Text}}</a>{{end}}{{end}}</div></div><small class="date-hint">تقویم کاملاً شمسی است؛ هفته از شنبه آغاز می‌شود. برای انتخاب تاریخ، روی روز موردنظر کلیک کنید و سپس تنظیمات را ذخیره کنید.</small></div>
<div><label>فاصله بررسی بازار (ثانیه)</label><input type="number" min="15" max="86400" required name="poll_interval" value="{{index .Values "poll_interval"}}"></div>
<div><label>فاصله بررسی کدال (ثانیه)</label><input type="number" min="60" max="86400" required name="codal_interval" value="{{index .Values "codal_interval"}}"></div></div>
<div class="check"><input type="checkbox" name="codal_enabled" value="1" {{if eq (index .Values "codal_enabled") "1"}}checked{{end}}>پایش کدال فعال باشد</div>
<div class="check"><input type="checkbox" name="send_history" value="1" {{if eq (index .Values "send_history") "1"}}checked{{end}}>ارسال سوابق مجاز باشد</div>
<div class="grid"><div><label>کلمات کلیدی مجاز</label><textarea name="include_keywords">{{index .Values "include_keywords"}}</textarea></div><div><label>کلمات کلیدی مستثنا</label><textarea name="exclude_keywords">{{index .Values "exclude_keywords"}}</textarea></div></div></section>
<section class="card"><h3>تنظیمات تلگرام</h3><div class="grid">
<div><label>توکن ربات</label><input type="password" name="telegram_token" autocomplete="new-password" placeholder="{{if .TokenConfigured}}ذخیره شده؛ برای تغییر مقدار وارد کنید{{else}}هنوز تنظیم نشده{{end}}"><small>مقدار قبلی نمایش داده نمی‌شود؛ خالی بگذارید تا حفظ شود.</small><div class="check"><input type="checkbox" name="clear_telegram_token" value="1">پاک کردن توکن</div></div>
<div><label>شناسه چت اصلی</label><input name="telegram_chat_id" value="{{index .Values "telegram_chat_id"}}"></div>
<div><label>شناسه کانال اصلی</label><input name="telegram_channel_id" value="{{index .Values "telegram_channel_id"}}"></div>
<div><label>کانال TSETMC</label><input name="telegram_tsetmc_channel_id" value="{{index .Values "telegram_tsetmc_channel_id"}}"></div>
<div><label>کانال کدال</label><input name="telegram_codal_channel_id" value="{{index .Values "telegram_codal_channel_id"}}"></div>
<div><label>Telegram API ID</label><input name="telegram_api_id" value="{{index .Values "telegram_api_id"}}"></div>
<div><label>Telegram API Hash</label><input type="password" name="telegram_api_hash" autocomplete="new-password" placeholder="{{if .APIHashConfigured}}ذخیره شده؛ برای تغییر مقدار وارد کنید{{else}}اختیاری{{end}}"><div class="check"><input type="checkbox" name="clear_telegram_api_hash" value="1">پاک کردن API Hash</div></div>
<div><label>پراکسی تلگرام</label><input type="password" name="telegram_proxy" autocomplete="new-password" placeholder="{{if .ProxyConfigured}}ذخیره شده؛ برای تغییر مقدار وارد کنید{{else}}اختیاری{{end}}"><div class="check"><input type="checkbox" name="clear_telegram_proxy" value="1">پاک کردن پراکسی</div></div>
<div><label>فهرست پراکسی‌ها</label><textarea name="telegram_proxy_pool" placeholder="{{if .ProxyPoolConfigured}}ذخیره شده؛ برای حفظ آن خالی بگذارید{{else}}اختیاری{{end}}"></textarea><div class="check"><input type="checkbox" name="clear_telegram_proxy_pool" value="1">پاک کردن فهرست پراکسی</div></div>
</div><small>ذخیره پراکسی به‌تنهایی تونل یا سرویس شبکه‌ای ایجاد نمی‌کند.</small></section><button type="submit">ذخیره تنظیمات</button></form>
<form method="post" action="{{.BasePath}}/test/codal" class="card"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><h3>آزمایش دریافت کدال</h3><p><small>صفحهٔ اول هر نماد واچ‌لیست را بررسی می‌کند؛ هیچ گزارشی ذخیره یا به تلگرام ارسال نمی‌شود.</small></p><button type="submit">آزمایش دریافت کدال</button></form>
<form method="post" action="{{.BasePath}}/test/telegram" class="card"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><h3>آزمایش ارسال تلگرام</h3><p><small>یک پیام آزمایشی به همهٔ مقصدهای تنظیم‌شده می‌فرستد؛ مجوز ارسال ربات به هر مقصد نیز عملاً بررسی می‌شود.</small></p><button type="submit">آزمایش ارسال تلگرام</button></form>
<form method="post" action="{{.BasePath}}/settings/telegram/test" class="card"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><h3>بررسی اعتبار توکن</h3><p><small>این بررسی فقط متد getMe را اجرا می‌کند و هیچ پیامی ارسال نمی‌کند.</small></p><button type="submit">بررسی اتصال و اعتبار توکن</button></form></main></html>`))

func (s *Server) settingsGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	values, err := s.store.Settings(r.Context())
	if err != nil {
		http.Error(w, "خواندن تنظیمات ناموفق بود.", http.StatusInternalServerError)
		return
	}
	values["codal_test_success"] = strings.TrimSpace(r.URL.Query().Get("codal_test_success"))
	values["codal_test_error"] = strings.TrimSpace(r.URL.Query().Get("codal_test_error"))
	selected := selectedCalendarDate(values["start_date"], time.Now())
	if rawDate := strings.TrimSpace(r.URL.Query().Get("date")); rawDate != "" {
		parsed, parseErr := jalali.Parse(rawDate)
		if parseErr != nil {
			values["start_date"] = rawDate
			s.renderSettings(w, current.Username, current.CSRFToken, values,
				"تاریخ انتخابی نامعتبر است: "+parseErr.Error(), false, "", "", http.StatusBadRequest)
			return
		}
		selected = parsed
		values["start_date"] = parsed.ASCII()
	}
	year, month := selected.Year, selected.Month
	if requestedYear, yearErr := strconv.Atoi(r.URL.Query().Get("year")); yearErr == nil {
		if requestedMonth, monthErr := strconv.Atoi(r.URL.Query().Get("month")); monthErr == nil {
			if _, calendarErr := jalali.Calendar(requestedYear, requestedMonth, time.Now()); calendarErr == nil {
				year, month = requestedYear, requestedMonth
			}
		}
	}
	s.renderSettingsForMonth(w, current.Username, current.CSRFToken, values, "", r.URL.Query().Get("saved") == "1", "", "", http.StatusOK, year, month)
}

func (s *Server) settingsPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	poll, err := strconv.Atoi(strings.TrimSpace(r.FormValue("poll_interval")))
	if err != nil || poll < 15 || poll > 86400 {
		s.renderSettingsError(w, r, current, "فاصله بررسی بازار باید بین ۱۵ تا ۸۶۴۰۰ ثانیه باشد.")
		return
	}
	codal, err := strconv.Atoi(strings.TrimSpace(r.FormValue("codal_interval")))
	if err != nil || codal < 60 || codal > 86400 {
		s.renderSettingsError(w, r, current, "فاصله بررسی کدال باید بین ۵ تا ۸۶۴۰۰ ثانیه باشد.")
		return
	}
	startDate, dateErr := calendarInputDate(strings.TrimSpace(r.FormValue("start_date")))
	if dateErr != nil {
		s.renderSettingsError(w, r, current, dateErr.Error())
		return
	}
	include, exclude := r.FormValue("include_keywords"), r.FormValue("exclude_keywords")
	if len(startDate) > 40 || len(include) > 10000 || len(exclude) > 10000 {
		s.renderSettingsError(w, r, current, "یکی از مقادیر بیش از حد مجاز طولانی است.")
		return
	}
	values := map[string]string{
		"start_date":                 startDate,
		"poll_interval":              strconv.Itoa(poll),
		"codal_interval":             strconv.Itoa(codal),
		"codal_enabled":              checkboxValue(r, "codal_enabled"),
		"send_history":               checkboxValue(r, "send_history"),
		"include_keywords":           include,
		"exclude_keywords":           exclude,
		"telegram_chat_id":           strings.TrimSpace(r.FormValue("telegram_chat_id")),
		"telegram_channel_id":        strings.TrimSpace(r.FormValue("telegram_channel_id")),
		"telegram_tsetmc_channel_id": strings.TrimSpace(r.FormValue("telegram_tsetmc_channel_id")),
		"telegram_codal_channel_id":  strings.TrimSpace(r.FormValue("telegram_codal_channel_id")),
		"telegram_api_id":            strings.TrimSpace(r.FormValue("telegram_api_id")),
	}
	currentValues, err := s.store.Settings(r.Context())
	if err != nil {
		http.Error(w, "خواندن تنظیمات فعلی ناموفق بود.", http.StatusInternalServerError)
		return
	}
	secrets := []struct{ field, clear string }{
		{"telegram_token", "clear_telegram_token"},
		{"telegram_api_hash", "clear_telegram_api_hash"},
		{"telegram_proxy", "clear_telegram_proxy"},
		{"telegram_proxy_pool", "clear_telegram_proxy_pool"},
	}
	for _, secret := range secrets {
		value := strings.TrimSpace(r.FormValue(secret.field))
		switch {
		case checkboxValue(r, secret.clear) == "1":
			values[secret.field] = ""
		case value != "":
			if len(value) > 12000 {
				s.renderSettingsError(w, r, current, "مقدار محرمانه بیش از حد مجاز طولانی است.")
				return
			}
			values[secret.field] = value
		default:
			values[secret.field] = currentValues[secret.field]
		}
	}
	for key, value := range values {
		if len(value) > 12000 {
			s.renderSettingsError(w, r, current, fmt.Sprintf("مقدار تنظیم %s بیش از حد طولانی است.", key))
			return
		}
	}
	if err := s.store.SaveSettings(r.Context(), values); err != nil {
		http.Error(w, "ذخیره تنظیمات ناموفق بود.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, s.basePath+"/settings?saved=1", http.StatusSeeOther)
}

func checkboxValue(r *http.Request, key string) string {
	if r.FormValue(key) == "1" || strings.EqualFold(r.FormValue(key), "on") {
		return "1"
	}
	return "0"
}

func (s *Server) renderSettingsError(w http.ResponseWriter, r *http.Request, current *webSession, message string) {
	values, err := s.store.Settings(r.Context())
	if err != nil {
		http.Error(w, "خواندن تنظیمات ناموفق بود.", http.StatusInternalServerError)
		return
	}
	formValues := map[string]string{
		"start_date":                 r.FormValue("start_date"),
		"poll_interval":              r.FormValue("poll_interval"),
		"codal_interval":             r.FormValue("codal_interval"),
		"codal_enabled":              checkboxValue(r, "codal_enabled"),
		"send_history":               checkboxValue(r, "send_history"),
		"include_keywords":           r.FormValue("include_keywords"),
		"exclude_keywords":           r.FormValue("exclude_keywords"),
		"telegram_chat_id":           r.FormValue("telegram_chat_id"),
		"telegram_channel_id":        r.FormValue("telegram_channel_id"),
		"telegram_tsetmc_channel_id": r.FormValue("telegram_tsetmc_channel_id"),
		"telegram_codal_channel_id":  r.FormValue("telegram_codal_channel_id"),
		"telegram_api_id":            r.FormValue("telegram_api_id"),
	}
	for key, value := range formValues {
		values[key] = value
	}
	s.renderSettings(w, current.Username, current.CSRFToken, values, message, false, "", "", http.StatusBadRequest)
}

func (s *Server) renderSettings(w http.ResponseWriter, username, csrf string, values map[string]string, message string, saved bool, telegramSuccess, telegramError string, status int) {
	selected := selectedCalendarDate(values["start_date"], time.Now())
	s.renderSettingsForMonth(w, username, csrf, values, message, saved, telegramSuccess, telegramError, status, selected.Year, selected.Month)
}

func (s *Server) renderSettingsForMonth(w http.ResponseWriter, username, csrf string, values map[string]string, message string, saved bool, telegramSuccess, telegramError string, status, calendarYear, calendarMonth int) {
	selected := selectedCalendarDate(values["start_date"], time.Now())
	if calendarYear == 0 || calendarMonth == 0 {
		calendarYear, calendarMonth = selected.Year, selected.Month
	}
	calendar, calendarErr := buildSettingsCalendar(s.basePath, selected, calendarYear, calendarMonth, time.Now())
	if calendarErr != nil {
		calendar, _ = buildSettingsCalendar(s.basePath, selected, selected.Year, selected.Month, time.Now())
	}
	startDate := strings.TrimSpace(values["start_date"])
	if startDate == "" {
		startDate = selected.ASCII()
	}
	data := settingsPageData{
		Username: username, BasePath: s.basePath, CSRFToken: csrf,
		Values: map[string]string{}, Error: message, Saved: saved,
		TelegramTestSuccess: telegramSuccess, TelegramTestError: telegramError,
		StartDate: startDate, Calendar: calendar,
		TokenConfigured:     values["telegram_token"] != "",
		APIHashConfigured:   values["telegram_api_hash"] != "",
		ProxyConfigured:     values["telegram_proxy"] != "",
		ProxyPoolConfigured: values["telegram_proxy_pool"] != "",
	}
	for key, value := range values {
		switch key {
		case "telegram_token", "telegram_api_hash", "telegram_proxy", "telegram_proxy_pool":
			continue
		}
		data.Values[key] = value
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = settingsPage.Execute(w, data)
}
