package httpapi

import (
	"html/template"
	"net/http"
	"strings"

	"github.com/hatinati2/IranStock-Watcher-go/internal/userbot"
)

type userBotUsersPageData struct {
	BasePath string
	Query    string
	Overview userbot.UserAdminOverview
	Error    string
}

type userBotLogsPageData struct {
	BasePath  string
	Level     string
	Component string
	Query     string
	Overview  userbot.LogAdminOverview
	Error     string
}

var userBotUsersPage = template.Must(template.New("user-bot-users").Parse(`<!doctype html>
<html lang="fa" dir="rtl"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow"><title>کاربران ربات و واچ‌لیست‌های شخصی</title>
<style>
body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0;line-height:1.9}header,main{max-width:1080px;margin:auto;padding:20px}header{background:#fff;display:flex;justify-content:space-between;align-items:center;gap:14px;flex-wrap:wrap}nav{display:flex;gap:14px;flex-wrap:wrap}a{color:#1f4d86}.card{background:#fff;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin:14px 0}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(170px,1fr));gap:12px}.stat{background:#f7f9fc;padding:14px;border-radius:9px}.stat strong{display:block;font-size:19px;margin-top:5px}.muted{color:#77869a;font-size:12px}.user{border-top:1px solid #e8edf3;padding:16px 0}.user:first-child{border-top:0}.meta{display:flex;gap:12px;flex-wrap:wrap;font-size:13px}.symbols{display:flex;flex-wrap:wrap;gap:8px;margin-top:12px}.symbol{background:#f7f9fc;border:1px solid #e0e6ee;border-radius:8px;padding:7px 10px;font-size:13px}.member{color:#17663a}.pending{color:#9a5c08}input,button{padding:10px;border:1px solid #cbd4e1;border-radius:8px;font:inherit}input{min-width:220px}button{background:#1f4d86;color:#fff;cursor:pointer}.error{background:#fff0f0;color:#9e2525;padding:10px;border-radius:8px}.empty{color:#77869a}
</style></head><body>
<header><strong>کاربران و واچ‌لیست‌های شخصی</strong><nav><a href="{{.BasePath}}/user-bot/settings">تنظیمات ربات</a><a href="{{.BasePath}}/user-bot/logs">لاگ‌های ربات</a><a href="{{.BasePath}}/">داشبورد</a></nav></header>
<main>
{{if .Error}}<p class="error">{{.Error}}</p>{{end}}
{{if not .Overview.Available}}<section class="card"><p class="empty">دیتابیس ربات کاربران هنوز ساخته نشده یا در دسترس نیست.</p></section>
{{else}}
<section class="grid"><div class="stat">کاربران ثبت‌شده<strong>{{.Overview.TotalUsers}}</strong></div><div class="stat">اشتراک نماد کاربران<strong>{{.Overview.TotalSymbols}}</strong></div><div class="stat">نتایج نمایش‌داده‌شده<strong>{{len .Overview.Users}}</strong></div><div class="stat">نوع دسترسی<strong>فقط مشاهده</strong></div></section>
<section class="card"><form method="get" action="{{.BasePath}}/user-bot/users"><input type="search" name="q" maxlength="80" value="{{.Query}}" placeholder="شناسه، نام کاربری، نام یا نماد"><button type="submit">جست‌وجو</button>{{if .Query}} <a href="{{.BasePath}}/user-bot/users">پاک‌کردن</a>{{end}}</form></section>
<section class="card">
{{range .Overview.Users}}
<article class="user"><strong>{{if .FirstName}}{{.FirstName}}{{else}}کاربر تلگرام{{end}}</strong>
{{if .Username}} <span class="muted" dir="ltr">@{{.Username}}</span>{{end}}
<div class="muted" dir="ltr">Telegram ID: {{.TelegramUserID}}</div>
<div class="meta"><span class="{{if .IsMember}}member{{else}}pending{{end}}">{{if .IsMember}}عضو کانال{{else}}عضویت تأیید نشده{{end}} ({{.MemberStatus}})</span><span>وضعیت حساب: {{.AccessState}}</span><span>تعداد نمادها: {{.SymbolCount}}</span><span>آخرین فعالیت: {{if .LastSeenAt}}{{.LastSeenAt}}{{else}}نامشخص{{end}}</span><span>آخرین بررسی عضویت: {{if .CheckedAt}}{{.CheckedAt}}{{else}}انجام نشده{{end}}</span></div>
{{if .Symbols}}<details><summary>واچ‌لیست شخصی ({{.SymbolCount}})</summary><div class="symbols">{{range .Symbols}}<div class="symbol"><strong>{{.Symbol}}</strong> — {{.Name}}{{if .Flow}} <span class="muted">({{.Flow}})</span>{{end}}</div>{{end}}</div></details>{{else}}<p class="muted">این کاربر هنوز نمادی انتخاب نکرده است.</p>{{end}}
</article>
{{else}}<p class="empty">کاربری مطابق جست‌وجو پیدا نشد یا هنوز کسی ربات را Start نکرده است.</p>{{end}}
</section><p class="muted">این صفحه فقط‌خواندنی است و امکان افزودن، حذف یا تغییر واچ‌لیست کاربران را ندارد.</p>
{{end}}
</main></body></html>`))

var userBotLogsPage = template.Must(template.New("user-bot-logs").Funcs(template.FuncMap{
	"logLevels": func() []string { return []string{"DEBUG", "INFO", "WARNING", "ERROR", "CRITICAL"} },
	"lower":     strings.ToLower,
}).Parse(`<!doctype html>
<html lang="fa" dir="rtl"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow"><title>لاگ‌های ربات کاربران</title>
<style>
body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0;line-height:1.9}header,main{max-width:1180px;margin:auto;padding:20px}header{background:#fff;display:flex;justify-content:space-between;align-items:center;gap:14px;flex-wrap:wrap}nav{display:flex;gap:14px;flex-wrap:wrap}a{color:#1f4d86}.card{background:#fff;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin:14px 0}.muted{color:#77869a;font-size:12px}.error{background:#fff0f0;color:#9e2525;padding:10px;border-radius:8px}.filters{display:flex;gap:10px;flex-wrap:wrap;align-items:end}label{display:block;font-size:12px;font-weight:bold}input,select,button{padding:9px;border:1px solid #cbd4e1;border-radius:8px;font:inherit}button{background:#1f4d86;color:#fff;cursor:pointer}table{width:100%;border-collapse:collapse;font-size:12px}th,td{text-align:right;vertical-align:top;padding:9px;border-bottom:1px solid #e8edf3}code{white-space:pre-wrap;overflow-wrap:anywhere;direction:ltr;display:block;max-width:520px}.level-error,.level-critical{color:#a32222;font-weight:bold}.level-warning{color:#925600}.level-info{color:#17663a}.empty{color:#77869a}
</style></head><body>
<header><strong>لاگ‌های ربات کاربران</strong><nav><a href="{{.BasePath}}/user-bot/users">کاربران و واچ‌لیست‌ها</a><a href="{{.BasePath}}/user-bot/settings">تنظیمات ربات</a><a href="{{.BasePath}}/">داشبورد</a></nav></header>
<main>
{{if .Error}}<p class="error">{{.Error}}</p>{{end}}
{{if not .Overview.Available}}<section class="card"><p class="empty">دیتابیس لاگ ربات هنوز ساخته نشده یا در دسترس نیست.</p></section>
{{else}}
<section class="card"><div>کل رخدادهای ثبت‌شده: <strong>{{.Overview.TotalLogs}}</strong> — نتایج این فیلتر: <strong>{{len .Overview.Logs}}</strong> — حداکثر نمایش: ۳۰۰</div>
<form class="filters" method="get" action="{{.BasePath}}/user-bot/logs">
<div><label for="level">سطح</label><select id="level" name="level"><option value="">همه سطح‌ها</option>{{range logLevels}}<option value="{{.}}" {{if eq $.Level .}}selected{{end}}>{{.}}</option>{{end}}</select></div>
<div><label for="component">بخش</label><input id="component" name="component" maxlength="80" value="{{.Component}}" placeholder="tsetmc_collector..."></div>
<div><label for="query">جست‌وجو</label><input id="query" name="q" maxlength="100" value="{{.Query}}" placeholder="رخداد، نتیجه، شناسه ماسک‌شده"></div>
<button type="submit">اعمال فیلتر</button><a href="{{.BasePath}}/user-bot/logs">پاک‌کردن</a>
</form></section>
<section class="card"><div style="overflow-x:auto"><table><thead><tr><th>زمان</th><th>سطح</th><th>بخش</th><th>رخداد</th><th>نتیجه</th><th>کاربر</th><th>جزئیات</th></tr></thead><tbody>
{{range .Overview.Logs}}<tr><td>{{.Timestamp}}</td><td class="level-{{lower .Level}}">{{.Level}}</td><td dir="ltr">{{.Component}}</td><td>{{.Event}}</td><td>{{.Result}}</td><td dir="ltr">{{if .UserRefMasked}}{{.UserRefMasked}}{{else}}—{{end}}</td><td><code>{{.Details}}</code></td></tr>{{else}}<tr><td colspan="7" class="empty">لاگی مطابق فیلترهای انتخابی پیدا نشد.</td></tr>{{end}}
</tbody></table></div></section>
<p class="muted">شناسه کاربران ماسک شده و مقادیر حساس مانند توکن، Secret، رمز و Cookie از جزئیات حذف یا جایگزین می‌شوند.</p>
{{end}}
</main></body></html>`))

func (s *Server) userBotUsersGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.userBot == nil {
		http.Error(w, "مدیریت ربات کاربران پیکربندی نشده است.", http.StatusServiceUnavailable)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(query) > 80 {
		query = query[:80]
	}
	overview, err := s.userBot.UserAdminOverview(r.Context(), query)
	data := userBotUsersPageData{BasePath: s.basePath, Query: query, Overview: overview}
	if err != nil {
		data.Error = "خواندن فهرست کاربران ربات ناموفق بود."
	}
	renderUserBotUsersPage(w, data, http.StatusOK)
}

func (s *Server) userBotLogsGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.userBot == nil {
		http.Error(w, "مدیریت ربات کاربران پیکربندی نشده است.", http.StatusServiceUnavailable)
		return
	}
	level := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("level")))
	component := strings.TrimSpace(r.URL.Query().Get("component"))
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(component) > 80 {
		component = component[:80]
	}
	if len(query) > 100 {
		query = query[:100]
	}
	overview, err := s.userBot.LogAdminOverview(r.Context(), userbot.AdminLogFilter{Level: level, Component: component, Query: query})
	data := userBotLogsPageData{BasePath: s.basePath, Level: level, Component: component, Query: query, Overview: overview}
	if err != nil {
		data.Error = "خواندن لاگ‌های ربات ناموفق بود."
	}
	renderUserBotLogsPage(w, data, http.StatusOK)
}

func renderUserBotUsersPage(w http.ResponseWriter, data userBotUsersPageData, status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = userBotUsersPage.Execute(w, data)
}

func renderUserBotLogsPage(w http.ResponseWriter, data userBotLogsPageData, status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = userBotLogsPage.Execute(w, data)
}
