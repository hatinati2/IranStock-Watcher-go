package httpapi

import (
	"context"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"time"

	managementalerts "github.com/hatinati2/IranStock-Watcher-go/internal/alerts"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

var (
	alertBotTokenPattern = regexp.MustCompile(`^[0-9]{5,15}:[A-Za-z0-9_-]{20,}$`)
	alertChatIDPattern   = regexp.MustCompile(`^(?:-?[0-9]{5,}|@[A-Za-z0-9_]{5,32})$`)
)

type alertsPageData struct {
	BasePath        string
	CSRFToken       string
	Enabled         bool
	TokenConfigured bool
	ChatID          string
	Pending         int
	Sending         int
	Failed          int
	Sent            int
	Latest          *storage.Alert
	Items           []storage.Alert
	LastSentAt      string
	Error           string
	Notice          string
}

var alertsPage = template.Must(template.New("alerts").Parse(`<!doctype html>
<html lang="fa" dir="rtl"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex,nofollow"><title>هشدارهای مدیریتی</title>
<style>body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0}header,main{max-width:1080px;margin:auto;padding:20px}header{display:flex;justify-content:space-between;gap:14px;flex-wrap:wrap;background:white}nav{display:flex;gap:12px;flex-wrap:wrap}a{color:#1f4d86}.card{background:white;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin-top:14px}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px}.stat{background:#f7f9fc;padding:14px;border-radius:9px}.stat strong{display:block;font-size:23px;margin-top:6px}label{display:block;margin:10px 0 6px;font-size:13px;font-weight:bold}input{width:100%;padding:10px;box-sizing:border-box;border:1px solid #cbd4e1;border-radius:8px;font:inherit}.check{display:flex;gap:8px;align-items:center}.check input{width:auto}.msg{padding:10px;margin:10px 0;border-radius:8px}.ok{background:#e8f7ee;color:#17663a}.err{background:#fff0f0;color:#9e2525}button{padding:10px 18px;border:0;border-radius:8px;background:#1f4d86;color:#fff;font:inherit;cursor:pointer}.muted{color:#77869a;font-size:12px;line-height:1.8}.event{border-bottom:1px solid #e8edf3;padding:12px 0}.event:last-child{border:0}.detail{white-space:pre-wrap;overflow-wrap:anywhere;font-size:13px}code{direction:ltr;unicode-bidi:embed}</style>
<header><strong>هشدارهای مدیریتی</strong><nav><a href="{{.BasePath}}/">داشبورد</a><a href="{{.BasePath}}/settings">تنظیمات پایش</a><a href="{{.BasePath}}/messages">پیام‌ها</a><a href="{{.BasePath}}/backup">بک‌آپ</a><a href="{{.BasePath}}/watchlist">واچ‌لیست</a></nav><form method="post" action="{{.BasePath}}/logout"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>خروج</button></form></header>
<main>
{{if .Error}}<div class="msg err">{{.Error}}</div>{{end}}{{if .Notice}}<div class="msg ok">{{.Notice}}</div>{{end}}
<section class="card"><h3>وضعیت صف هشدار</h3><div class="grid">
<div class="stat">در انتظار ارسال<strong>{{.Pending}}</strong></div><div class="stat">در حال ارسال<strong>{{.Sending}}</strong></div><div class="stat">ناموفق<strong>{{.Failed}}</strong></div><div class="stat">ارسال‌شده<strong>{{.Sent}}</strong></div>
</div>{{if .LastSentAt}}<p class="muted">آخرین ارسال موفق: {{.LastSentAt}}</p>{{end}}
{{if .Latest}}<p><b>آخرین رویداد:</b> {{.Latest.Title}} | {{.Latest.Severity}} | {{.Latest.Status}}</p>{{if .Latest.LastError}}<p class="detail">آخرین خطا: {{.Latest.LastError}}</p>{{end}}{{end}}</section>
<section class="card"><h3>تنظیم ربات هشدار مستقل</h3>
<form method="post" action="{{.BasePath}}/alerts/save"><input type="hidden" name="csrf" value="{{.CSRFToken}}">
<label>توکن ربات هشدار</label><input type="password" name="alerts_telegram_token" autocomplete="new-password" placeholder="{{if .TokenConfigured}}ذخیره شده؛ برای تغییر مقدار وارد کنید{{else}}توکن ربات هشدار{{end}}"><p class="muted">این ربات جدا از ربات ارسال پیام‌های بازار است؛ مقدار ذخیره‌شده دوباره نمایش داده نمی‌شود.</p>
<div class="check"><input type="checkbox" name="clear_alert_token" value="1">پاک کردن توکن ربات هشدار</div>
<label>شناسه چت یا کانال مقصد</label><input name="alerts_telegram_chat_id" value="{{.ChatID}}" placeholder="-1001234567890 یا @channel">
<div class="check"><input type="checkbox" name="alerts_enabled" value="1" {{if .Enabled}}checked{{end}}>ارسال هشدارهای مدیریتی فعال باشد</div>
<p class="muted">هشدارها در خطای دریافت TSETMC/کدال ثبت می‌شوند؛ برای هر رخداد در شروع و سپس حداکثر هر ۱۵ دقیقه یک هشدار صادر می‌شود. پس از رفع خطا، پیام بازیابی صف می‌شود.</p><button type="submit">ذخیره تنظیمات هشدار</button></form></section>
<section class="card"><h3>آزمون ارسال</h3><p class="muted">با فشردن این دکمه، یک پیام واقعی و کوتاه از ربات هشدار به مقصد ذخیره‌شده ارسال می‌شود.</p><form method="post" action="{{.BasePath}}/alerts/test"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button type="submit">ارسال پیام آزمایشی</button></form></section>
<section class="card"><h3>رویدادهای اخیر</h3>{{if .Items}}{{range .Items}}<div class="event"><b>{{.Title}}</b><div class="muted">{{.CreatedAt}} | سطح: {{.Severity}} | وضعیت: {{.Status}} | تلاش: {{.Attempts}}</div>{{if .Detail}}<div class="detail">{{.Detail}}</div>{{end}}{{if .LastError}}<div class="detail">خطا: {{.LastError}}</div>{{end}}</div>{{end}}{{else}}<p class="muted">هنوز رویدادی ثبت نشده است.</p>{{end}}</section>
</main></html>`))

func (s *Server) alertsGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	data, err := s.alertsPageData(r.Context(), current.CSRFToken)
	if err != nil {
		http.Error(w, "خواندن وضعیت هشدارها ناموفق بود.", http.StatusInternalServerError)
		return
	}
	switch r.URL.Query().Get("result") {
	case "saved":
		data.Notice = "تنظیمات هشدار ذخیره شد."
	case "tested":
		data.Notice = "پیام آزمایشی با موفقیت ارسال شد."
	case "failed":
		data.Error = "ارسال پیام آزمایشی ناموفق بود؛ جزئیات در log سرویس ثبت شده است."
	}
	s.renderAlerts(w, data, http.StatusOK)
}

func (s *Server) alertsSavePOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	currentSettings, err := s.store.Settings(r.Context())
	if err != nil {
		http.Error(w, "خواندن تنظیمات فعلی ناموفق بود.", http.StatusInternalServerError)
		return
	}
	token := strings.TrimSpace(r.FormValue("alerts_telegram_token"))
	if r.FormValue("clear_alert_token") == "1" {
		token = ""
	} else if token == "" {
		token = currentSettings["alerts_telegram_token"]
	}
	chatID := strings.TrimSpace(r.FormValue("alerts_telegram_chat_id"))
	enabled := r.FormValue("alerts_enabled") == "1" || r.FormValue("alerts_enabled") == "on"
	if token != "" && !alertBotTokenPattern.MatchString(token) {
		s.renderAlertsError(w, r, current.CSRFToken, "توکن ربات هشدار معتبر نیست.")
		return
	}
	if chatID != "" && !alertChatIDPattern.MatchString(chatID) {
		s.renderAlertsError(w, r, current.CSRFToken, "شناسه مقصد باید عددی یا به شکل @ChannelUsername باشد.")
		return
	}
	if enabled && (token == "" || chatID == "") {
		s.renderAlertsError(w, r, current.CSRFToken, "برای فعال‌کردن هشدارها، توکن مستقل و شناسه مقصد لازم است.")
		return
	}
	if token != "" && token == strings.TrimSpace(currentSettings["telegram_token"]) {
		s.renderAlertsError(w, r, current.CSRFToken, "ربات هشدار باید توکنی جدا از ربات پیام‌های بازار داشته باشد.")
		return
	}
	enabledValue := "0"
	if enabled {
		enabledValue = "1"
	}
	if err := s.store.SaveSettings(r.Context(), map[string]string{
		"alerts_enabled": enabledValue, "alerts_telegram_token": token,
		"alerts_telegram_chat_id": chatID,
	}); err != nil {
		http.Error(w, "ذخیره تنظیمات هشدار ناموفق بود.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, s.basePath+"/alerts?result=saved", http.StatusSeeOther)
}

func (s *Server) alertsTestPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	settings, err := s.store.Settings(r.Context())
	if err != nil {
		http.Error(w, "خواندن تنظیمات هشدار ناموفق بود.", http.StatusInternalServerError)
		return
	}
	token := strings.TrimSpace(settings["alerts_telegram_token"])
	chatID := strings.TrimSpace(settings["alerts_telegram_chat_id"])
	if token == "" || chatID == "" {
		s.renderAlertsError(w, r, current.CSRFToken, "ابتدا توکن و مقصد ربات هشدار را ذخیره کنید.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	err = s.telegramClient.SendTextMessage(ctx, token, "telegram:"+chatID,
		"✅ اتصال ربات هشدار دیده‌بان بورس ایران برقرار است.")
	if err != nil {
		s.renderAlertsError(w, r, current.CSRFToken, "ارسال آزمایشی ناموفق بود: "+managementalerts.Sanitize(err.Error()))
		return
	}
	http.Redirect(w, r, s.basePath+"/alerts?result=tested", http.StatusSeeOther)
}

func (s *Server) alertsPageData(ctx context.Context, csrf string) (alertsPageData, error) {
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return alertsPageData{}, err
	}
	counts, err := s.store.AlertSummary(ctx)
	if err != nil {
		return alertsPageData{}, err
	}
	items, err := s.store.Alerts(ctx, 10)
	if err != nil {
		return alertsPageData{}, err
	}
	var lastSent string
	found, err := s.store.GetState(ctx, "alerts.last_sent_at", &lastSent)
	if err != nil {
		return alertsPageData{}, err
	}
	if !found {
		lastSent = ""
	}
	return alertsPageData{
		BasePath: s.basePath, CSRFToken: csrf,
		Enabled:         settings["alerts_enabled"] == "1",
		TokenConfigured: strings.TrimSpace(settings["alerts_telegram_token"]) != "",
		ChatID:          settings["alerts_telegram_chat_id"],
		Pending:         counts.Pending, Sending: counts.Sending, Failed: counts.Failed, Sent: counts.Sent,
		Latest: counts.Latest, Items: items, LastSentAt: lastSent,
	}, nil
}

func (s *Server) renderAlertsError(w http.ResponseWriter, r *http.Request, csrf, message string) {
	data, err := s.alertsPageData(r.Context(), csrf)
	if err != nil {
		http.Error(w, "خواندن وضعیت هشدارها ناموفق بود.", http.StatusInternalServerError)
		return
	}
	data.Error = message
	s.renderAlerts(w, data, http.StatusBadRequest)
}

func (s *Server) renderAlerts(w http.ResponseWriter, data alertsPageData, status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = alertsPage.Execute(w, data)
}
