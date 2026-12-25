package httpapi

import (
	"context"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/userbot"
)

type userBotPageData struct {
	BasePath  string
	CSRFToken string
	Status    userbot.Status
	Error     string
	Notice    string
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
input{width:100%;box-sizing:border-box;padding:10px;border:1px solid #cbd4e1;border-radius:8px;font:inherit}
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
<a href="{{.BasePath}}/watchlist">واچ‌لیست مدیر</a><a href="{{.BasePath}}/backup">بک‌آپ</a>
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
<section class="card"><h3>رفتار ربات</h3>
<p>ربات مستقل از واچ‌لیست مدیر فعالیت می‌کند. کاربر در گفت‌وگوی خصوصی با /start وارد می‌شود؛ عضویت کانال بررسی می‌شود؛ سپس می‌تواند نمادهای شخصی را با جست‌وجوی TSETMC اضافه یا حذف کند.</p>
<p class="section-note">این مرحله هستهٔ گفت‌وگو، بررسی عضویت و مدیریت نمادهای شخصی را پوشش می‌دهد. جمع‌آوری و ارسال اعلان‌های شخصی TSETMC/کدال، گزارش کاربران و لاگ‌ها و ارسال دستی مدیریتی در مراحل بعدی تطبیق همین قابلیت قرار دارند. پراکسی تونلی در این نسخه فعال نمی‌شود.</p>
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
	data := userBotPageData{BasePath: s.basePath, CSRFToken: current.CSRFToken, Status: status}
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
