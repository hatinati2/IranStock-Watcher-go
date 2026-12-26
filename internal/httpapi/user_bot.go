package httpapi

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/userbot"
)

type userBotPageData struct {
	BasePath         string
	CSRFToken        string
	Status           userbot.Status
	Statistics       userbot.DeliveryStatistics
	ManualBroadcast  userbot.ManualBroadcastOverview
	CodalStats       userbot.DeliveryCounts
	TSETMCStats      userbot.DeliveryCounts
	TSETMCStateStats userbot.DeliveryCounts
	BotStats         userbot.DeliveryCounts
	Error            string
	Notice           string
}

var userBotPage = template.Must(template.New("user-bot-settings").Parse(`<!doctype html>
<html lang="fa" dir="rtl">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow"><title>ربات مستقل کاربران</title>
<style>
body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0;line-height:1.9}
header,main{max-width:1080px;margin:auto;padding:20px}header{display:flex;justify-content:space-between;align-items:center;gap:14px;flex-wrap:wrap;background:#fff}
nav{display:flex;gap:14px;flex-wrap:wrap}a{color:#1f4d86}.card{background:#fff;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin:14px 0}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(170px,1fr));gap:12px}.stat{background:#f7f9fc;padding:14px;border-radius:9px}
.stat strong{display:block;font-size:19px;margin-top:5px}.ok{color:#17663a}.muted{color:#77869a;font-size:12px}
label{display:block;margin:10px 0 5px;font-weight:bold;font-size:13px}
input,textarea{width:100%;box-sizing:border-box;padding:10px;border:1px solid #cbd4e1;border-radius:8px;font:inherit}
textarea{resize:vertical;min-height:120px}
button{padding:9px 16px;border:1px solid #cbd4e1;border-radius:8px;background:#fff;font:inherit;cursor:pointer}
.primary{background:#1f4d86;color:#fff;border-color:#1f4d86}.danger{color:#9e2525}
.actions{display:flex;gap:8px;flex-wrap:wrap;margin-top:14px}.msg{padding:10px 12px;border-radius:8px;margin:12px 0}
.err{background:#fff0f0;color:#9e2525}.notice{background:#e8f7ee;color:#17663a}
.check{display:flex;gap:8px;align-items:center;margin-top:10px}.check input{width:auto}
form{margin:0}.section-note{font-size:12px;color:#77869a;line-height:2}
</style></head>
<body>
<header><strong>ربات مستقل کاربران تلگرام</strong><nav>
<a href="{{.BasePath}}/">داشبورد</a><a href="{{.BasePath}}/settings">تنظیمات پایش</a>
<a href="{{.BasePath}}/watchlist">واچ‌لیست مدیر</a><a href="{{.BasePath}}/user-bot/users">کاربران ربات</a><a href="{{.BasePath}}/user-bot/logs">لاگ‌های ربات</a><a href="{{.BasePath}}/backup">بک‌آپ</a>
</nav><form method="post" action="{{.BasePath}}/logout"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>خروج</button></form></header>
<main>
{{if .Error}}<div class="msg err">{{.Error}}</div>{{end}}{{if .Notice}}<div class="msg notice">{{.Notice}}</div>{{end}}
<section class="card"><h2>وضعیت سرویس</h2><div class="grid">
<div class="stat">وضعیت اجرا<strong class="{{if .Status.Active}}ok{{else}}muted{{end}}">{{if .Status.Active}}در حال اجرا{{else}}متوقف{{end}}</strong></div>
<div class="stat">شروع خودکار<strong>{{if .Status.Enabled}}فعال{{else}}غیرفعال{{end}}</strong></div>
<div class="stat">تنظیمات<strong>{{if .Status.Ready}}کامل{{else}}نیازمند تنظیم{{end}}</strong></div>
<div class="stat">توکن<strong>{{if .Status.Config.TokenConfigured}}ثبت شده{{else}}ثبت نشده{{end}}</strong></div>
</div>
{{if .Status.LastError}}<p class="msg err">{{.Status.LastError}}</p>{{end}}
<div class="actions">
<form method="post" action="{{.BasePath}}/user-bot/service/start"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button class="primary">شروع</button></form>
<form method="post" action="{{.BasePath}}/user-bot/service/stop"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>توقف</button></form>
<form method="post" action="{{.BasePath}}/user-bot/service/restart"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>راه‌اندازی مجدد</button></form>
<form method="post" action="{{.BasePath}}/user-bot/service/enable"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>فعال‌سازی شروع خودکار</button></form>
<form method="post" action="{{.BasePath}}/user-bot/service/disable"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>غیرفعال‌سازی شروع خودکار</button></form>
</div>
<p class="section-note">فعال یا غیرفعال کردن شروع خودکار، وضعیت فعلی سرویس را تغییر نمی‌دهد. «شروع» و «توقف» فقط پردازش ربات را کنترل می‌کنند.</p></section>

<section class="card"><h2>تنظیمات ربات و کانال عضویت اجباری</h2>
<form method="post" action="{{.BasePath}}/user-bot/settings">
<input type="hidden" name="csrf" value="{{.CSRFToken}}">
<label>توکن ربات مستقل</label>
<input type="password" name="token" autocomplete="new-password" placeholder="{{if .Status.Config.TokenConfigured}}ذخیره شده ({{.Status.Config.TokenMasked}})؛ برای حفظ مقدار خالی بگذارید{{else}}توکن ربات کاربران{{end}}">
<div class="check"><input type="checkbox" name="clear_token" value="1">پاک کردن توکن ذخیره‌شده</div>
<label>شناسه کانال اجباری</label><input name="required_channel" required maxlength="64" value="{{.Status.Config.RequiredChannel}}" placeholder="@channel یا -100...">
<label>لینک عضویت</label><input name="join_url" required maxlength="256" value="{{.Status.Config.JoinURL}}" placeholder="https://t.me/channel">
<div class="grid">
<div><label>فاصله بررسی پیام‌های TSETMC (ثانیه)</label><input type="number" name="tsetmc_interval" min="20" max="600" value="{{.Status.Config.TSETMCInterval}}" required></div>
<div><label>فاصله بررسی تغییر وضعیت نماد (ثانیه)</label><input type="number" name="tsetmc_state_interval" min="20" max="600" value="{{.Status.Config.TSETMCStateInterval}}" required></div>
<div><label>فاصله بررسی کدال (ثانیه)</label><input type="number" name="codal_interval" min="120" max="3600" value="{{.Status.Config.CodalInterval}}" required></div>
</div>
<p class="section-note">توکن ربات کاربران باید با توکن ربات مدیر متفاوت باشد. خالی گذاشتن فیلد توکن، مقدار قبلی را حفظ می‌کند. فایل تنظیمات مستقل با مجوز محدود ذخیره می‌شود.</p>
<button class="primary" type="submit">ذخیره تنظیمات</button>
</form>
</section>
<section class="card"><h2>آزمایش اتصال و مجوز کانال</h2>
<p class="section-note">این آزمون متدهای getMe و getChatMember را اجرا می‌کند و بررسی می‌کند ربات در کانال اجباری مدیر یا سازنده باشد؛ پیام آزمایشی ارسال نمی‌شود.</p>
<form method="post" action="{{.BasePath}}/user-bot/test"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>آزمایش اتصال و دسترسی مدیر کانال</button></form>
</section>
<section class="card">
<h2>آمار ارسال پیام‌های ربات مستقل</h2>
<div class="grid">
<div class="stat">ارسال موفق<strong>{{.Statistics.Total.Sent}}</strong></div>
<div class="stat">ناموفق نهایی<strong>{{.Statistics.Total.Failed}}</strong></div>
<div class="stat">موفق امروز<strong>{{.Statistics.Total.TodaySent}}</strong></div>
<div class="stat">ناموفق امروز<strong>{{.Statistics.Total.TodayFailed}}</strong></div>
</div>
<table style="width:100%;border-collapse:collapse;margin-top:12px">
<thead><tr><th>نوع پیام</th><th>موفق</th><th>ناموفق</th><th>امروز</th><th>در انتظار</th></tr></thead>
<tbody>
<tr><td>اطلاعیه‌های کدال</td><td>{{.CodalStats.Sent}}</td><td>{{.CodalStats.Failed}}</td><td>{{.CodalStats.TodaySent}}</td><td>{{.CodalStats.Pending}}</td></tr>
<tr><td>پیام‌های ناظر TSETMC</td><td>{{.TSETMCStats.Sent}}</td><td>{{.TSETMCStats.Failed}}</td><td>{{.TSETMCStats.TodaySent}}</td><td>{{.TSETMCStats.Pending}}</td></tr>
<tr><td>تغییر وضعیت نمادها</td><td>{{.TSETMCStateStats.Sent}}</td><td>{{.TSETMCStateStats.Failed}}</td><td>{{.TSETMCStateStats.TodaySent}}</td><td>{{.TSETMCStateStats.Pending}}</td></tr>
<tr><td>پاسخ‌های عادی ربات</td><td>{{.BotStats.Sent}}</td><td>{{.BotStats.Failed}}</td><td>{{.BotStats.TodaySent}}</td><td>{{.BotStats.Pending}}</td></tr>
</tbody></table>
<p class="section-note">آمار روزانه بر اساس زمان تهران محاسبه می‌شود. خطاهای موقت که دوباره تلاش می‌شوند هنوز ناموفق نهایی نیستند.</p>
</section>

<section class="card">
<h2>ارسال پیام دستی به کاربران با عضویت تأییدنشده</h2>
<p>این پیام متنی فقط برای کاربرانی فرستاده می‌شود که ربات را Start کرده‌اند اما عضویت کانال آن‌ها تأیید نشده است. کاربران تأییدشده و حساب‌های مسدودشده گیرنده نیستند؛ این قابلیت عضویت یا واچ‌لیست کسی را تغییر نمی‌دهد.</p>
<div class="grid">
<div class="stat">تعداد گیرندگان فعلی<strong>{{.ManualBroadcast.UnverifiedCount}}</strong></div>
<div class="stat">وضعیت ارسال قبلی<strong>{{if .ManualBroadcast.Active}}در صف یا در حال ارسال{{else}}بدون ارسال فعال{{end}}</strong></div>
</div>
{{if not .ManualBroadcast.Available}}
<p class="section-note">دیتابیس مستقل ربات هنوز در دسترس نیست؛ پس از راه‌اندازی ربات این بخش فعال می‌شود.</p>
{{else}}
<form method="post" action="{{.BasePath}}/user-bot/manual-broadcast" onsubmit="return confirm('این پیام برای {{.ManualBroadcast.UnverifiedCount}} کاربر در صف قرار می‌گیرد. ادامه می‌دهی؟')">
<input type="hidden" name="csrf" value="{{.CSRFToken}}">
<label for="manual-message">متن پیام</label>
<textarea id="manual-message" name="manual_message" rows="5" maxlength="4096" required placeholder="متن یادآوری یا راهنمای موردنظر را بنویس..."></textarea>
<p class="section-note">حداکثر ۴۰۹۶ نویسه؛ ارسال‌ها از صف پایدار و با فاصلهٔ امن انجام می‌شوند. با بستن صفحه یا راه‌اندازی مجدد سرویس، صف حذف نمی‌شود.</p>
<button class="primary" type="submit" {{if or (not .Status.Ready) (not .Status.Active) .ManualBroadcast.Active (eq .ManualBroadcast.UnverifiedCount 0)}}disabled{{end}}>ثبت پیام در صف ارسال</button>
</form>
{{if not .Status.Active}}<p class="section-note">برای ثبت ارسال دستی، ابتدا سرویس ربات کاربران را روشن کن.</p>{{else if .ManualBroadcast.Active}}<p class="section-note">تا پایان ارسال قبلی، کمپین جدید ثبت نمی‌شود.</p>{{end}}
{{if .ManualBroadcast.Broadcasts}}
<h3>وضعیت ارسال‌های دستی اخیر</h3>
<table style="width:100%;border-collapse:collapse">
<thead><tr><th>شناسه</th><th>زمان ثبت</th><th>گیرندگان</th><th>موفق</th><th>ناموفق</th><th>در صف</th><th>وضعیت</th></tr></thead>
<tbody>
{{range .ManualBroadcast.Broadcasts}}
<tr><td>{{.ID}}</td><td>{{.CreatedAt}}</td><td>{{.TargetCount}}</td><td>{{.SentCount}}</td><td>{{.FailedCount}}</td><td>{{.PendingCount}}</td>
<td>{{if eq .Status "queued"}}در صف{{else if eq .Status "sending"}}در حال ارسال{{else if eq .Status "completed"}}تکمیل‌شده{{else}}تکمیل با خطا{{end}}</td></tr>
{{end}}
</tbody></table>
{{end}}
{{end}}
</section>

<section class="card"><h2>پشتیبان کاربران و واچ‌لیست شخصی</h2>
<p class="section-note">فایل JSON فقط شناسه و مشخصات کاربران و نمادهای انتخابی آن‌ها را نگه می‌دارد. توکن، تنظیمات ربات، عضویت ذخیره‌شده، وضعیت مکالمه، تاریخچه پیام‌ها و صف ارسال وارد فایل نمی‌شوند.</p>
<div class="actions"><a href="{{.BasePath}}/user-bot/backup">دریافت پشتیبان کاربران (JSON)</a></div>
<form method="post" action="{{.BasePath}}/user-bot/restore" enctype="multipart/form-data">
<input type="hidden" name="csrf" value="{{.CSRFToken}}">
<label for="user-bot-backup-file">بازیابی فایل پشتیبان JSON</label>
<input id="user-bot-backup-file" type="file" name="backup_file" accept=".json,application/json" required>
<p class="section-note">برای جلوگیری از تداخل با صف‌ها، پیش از بازیابی ربات کاربران را متوقف کن. بازیابی فقط وقتی پردازش ربات متوقف باشد انجام می‌شود؛ کاربران و واچ‌لیست‌های موجود در فایل ادغام می‌شوند، کاربران دیگر مقصد حفظ می‌شوند و عضویت کاربران واردشده باید دوباره بررسی شود. حداکثر اندازه فایل ۱۰ مگابایت است.</p>
<button class="primary" type="submit" {{if .Status.Active}}disabled{{end}}>اعتبارسنجی و بازیابی کاربران</button>
</form>
</section>

<section class="card"><h3>رفتار ربات</h3>
<p>ربات مستقل از واچ‌لیست مدیر فعالیت می‌کند. کاربر در گفت‌وگوی خصوصی با /start وارد می‌شود؛ عضویت کانال بررسی می‌شود؛ سپس می‌تواند نمادهای شخصی را با جست‌وجوی TSETMC اضافه یا حذف کند.</p>
<p class="section-note">اعلان‌های بازار و پیام‌های دستی مدیریتی در دیتابیس مستقل صف می‌شوند؛ ارسال دستی فقط برای کاربران با عضویت تأییدنشده است. پراکسی تونلی در این نسخه فعال نمی‌شود.</p>
</section>
</main></body></html>`))

func (s *Server) userBotSettingsGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.userBot == nil {
		http.Error(w, "مدیریت ربات کاربران پیکربندی نشده است.", http.StatusServiceUnavailable)
		return
	}
	status := s.userBot.Status(r.Context())
	overview, overviewErr := s.userBot.AdminOverview(r.Context())
	data := userBotPageData{
		BasePath: s.basePath, CSRFToken: current.CSRFToken, Status: status,
		Statistics: overview.Statistics, ManualBroadcast: overview.ManualBroadcast,
	}
	applyUserBotAdminOverview(&data, overview)
	if overviewErr != nil {
		data.Error = "خواندن آمار یا وضعیت ارسال‌های دستی ربات ناموفق بود."
	}
	switch r.URL.Query().Get("result") {
	case "saved":
		data.Notice = "تنظیمات ربات مستقل ذخیره شد؛ برای اعمال تغییرات در پردازش فعال، سرویس را راه‌اندازی مجدد کن."
	case "started":
		data.Notice = "درخواست شروع ربات کاربران ثبت شد."
	case "stopped":
		data.Notice = "ربات کاربران متوقف شد."
	case "restarted":
		data.Notice = "ربات کاربران راه‌اندازی مجدد شد."
	case "enabled":
		data.Notice = "شروع خودکار ربات فعال شد."
	case "disabled":
		data.Notice = "شروع خودکار ربات غیرفعال شد."
	case "tested":
		data.Notice = "توکن معتبر است و دسترسی Administrator کانال تأیید شد."
	case "broadcast_queued":
		data.Notice = "پیام دستی برای کاربران تأییدنشده در صف قرار گرفت؛ نتیجه را در همین صفحه پیگیری کن."
	case "broadcast_empty":
		data.Error = "در حال حاضر کاربری با عضویت تأییدنشده برای ارسال وجود ندارد."
	case "restored":
		users, _ := strconv.Atoi(r.URL.Query().Get("users"))
		symbols, _ := strconv.Atoi(r.URL.Query().Get("symbols"))
		data.Notice = fmt.Sprintf("بازیابی انجام شد: %d کاربر و %d انتخاب نماد. کاربران برای بررسی دوباره عضویت کانال باید /start را در ربات بفرستند؛ نمادهای انتخابی آن‌ها حفظ شده‌اند.", users, symbols)
	}
	renderUserBotPage(w, data, http.StatusOK)
}

func (s *Server) userBotSettingsPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.userBot == nil {
		http.Error(w, "مدیریت ربات کاربران پیکربندی نشده است.", http.StatusServiceUnavailable)
		return
	}
	_, err := s.userBot.SaveConfig(userbot.ConfigInput{
		Token: r.FormValue("token"), RequiredChannel: r.FormValue("required_channel"),
		JoinURL: r.FormValue("join_url"), TSETMCInterval: r.FormValue("tsetmc_interval"),
		TSETMCStateInterval: r.FormValue("tsetmc_state_interval"),
		CodalInterval:       r.FormValue("codal_interval"), ClearToken: r.FormValue("clear_token") == "1",
	})
	if err != nil {
		status := s.userBot.Status(r.Context())
		renderUserBotPage(w, userBotPageData{
			BasePath: s.basePath, CSRFToken: current.CSRFToken, Status: status, Error: err.Error(),
		}, http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, s.basePath+"/user-bot/settings?result=saved", http.StatusSeeOther)
}

func (s *Server) userBotTestPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.userBot == nil {
		http.Error(w, "مدیریت ربات کاربران پیکربندی نشده است.", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	info, err := s.userBot.Test(ctx)
	if err != nil {
		renderUserBotPage(w, userBotPageData{
			BasePath: s.basePath, CSRFToken: current.CSRFToken,
			Status: s.userBot.Status(r.Context()), Error: err.Error(),
		}, http.StatusBadGateway)
		return
	}
	notice := "اتصال برقرار است."
	if strings.TrimSpace(info.Username) != "" {
		notice += " ربات: @" + info.Username
	}
	renderUserBotPage(w, userBotPageData{
		BasePath: s.basePath, CSRFToken: current.CSRFToken,
		Status: s.userBot.Status(r.Context()), Notice: notice,
	}, http.StatusOK)
}

func (s *Server) userBotServicePOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.userBot == nil {
		http.Error(w, "مدیریت ربات کاربران پیکربندی نشده است.", http.StatusServiceUnavailable)
		return
	}
	action := r.PathValue("action")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.userBot.ServiceAction(ctx, action); err != nil {
		renderUserBotPage(w, userBotPageData{
			BasePath: s.basePath, CSRFToken: current.CSRFToken,
			Status: s.userBot.Status(r.Context()), Error: err.Error(),
		}, http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, s.basePath+"/user-bot/settings?result="+actionResult(action), http.StatusSeeOther)
}

func actionResult(action string) string {
	switch action {
	case "start", "stop", "restart", "enable", "disable":
		return map[string]string{
			"start": "started", "stop": "stopped", "restart": "restarted",
			"enable": "enabled", "disable": "disabled",
		}[action]
	default:
		return ""
	}
}

func renderUserBotPage(w http.ResponseWriter, data userBotPageData, status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = userBotPage.Execute(w, data)
}

func (s *Server) userBotManualBroadcastPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.userBot == nil {
		http.Error(w, "مدیریت ربات کاربران پیکربندی نشده است.", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "فرم ارسال دستی نامعتبر یا بیش از حد بزرگ است.", http.StatusBadRequest)
		return
	}
	_, count, err := s.userBot.CreateManualUnverifiedBroadcast(r.Context(), r.FormValue("manual_message"))
	if err != nil {
		overview, _ := s.userBot.AdminOverview(r.Context())
		data := userBotPageData{
			BasePath: s.basePath, CSRFToken: current.CSRFToken,
			Status: s.userBot.Status(r.Context()), Error: err.Error(),
		}
		applyUserBotAdminOverview(&data, overview)
		renderUserBotPage(w, data, http.StatusBadRequest)
		return
	}
	result := "broadcast_queued"
	if count <= 0 {
		result = "broadcast_empty"
	}
	http.Redirect(w, r, s.basePath+"/user-bot/settings?result="+result, http.StatusSeeOther)
}

func applyUserBotAdminOverview(data *userBotPageData, overview userbot.UserBotAdminOverview) {
	data.Statistics = overview.Statistics
	data.ManualBroadcast = overview.ManualBroadcast
	data.CodalStats = overview.Statistics.Categories["codal"]
	data.TSETMCStats = overview.Statistics.Categories["tsetmc"]
	data.TSETMCStateStats = overview.Statistics.Categories["tsetmc_state"]
	data.BotStats = overview.Statistics.Categories["bot"]
}
