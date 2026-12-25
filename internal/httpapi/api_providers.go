package httpapi

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/apiproviders"
	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

type apiProviderRow struct {
	ID          string
	Title       string
	Description string
	Enabled     bool
	Priority    int
	NeedsKey    bool
}

type apiProvidersPageData struct {
	Username       string
	BasePath       string
	CSRFToken      string
	Providers      []apiProviderRow
	KeyConfigured  bool
	PagesPerCycle  int
	LastProvider   string
	Error          string
	Success        string
}

var apiProvidersPage = template.Must(template.New("api-providers").Parse(`<!doctype html>
<html lang="fa" dir="rtl">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow"><title>مدیریت APIها</title>
<style>
body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0}
header,main{max-width:980px;margin:auto;padding:20px}header{display:flex;justify-content:space-between;align-items:center;gap:12px;flex-wrap:wrap;background:#fff}
nav{display:flex;gap:12px;flex-wrap:wrap}a{color:#1f4d86}.card{background:white;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin:14px 0}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:14px}
label{display:block;font-size:13px;font-weight:bold;margin:8px 0}
input{width:100%;padding:10px;box-sizing:border-box;border:1px solid #cbd4e1;border-radius:8px;font:inherit}
.check{display:flex;align-items:center;gap:8px}.check input{width:auto}.msg{padding:10px;margin:10px 0;border-radius:8px}
.ok{background:#e8f7ee;color:#17663a}.err{background:#fff0f0;color:#9e2525}
button{padding:10px 18px;border:0;border-radius:8px;background:#1f4d86;color:#fff;font:inherit}
small{color:#77869a;line-height:1.9}.provider{margin:12px 0}.provider-grid{display:grid;grid-template-columns:1fr 120px;gap:12px;align-items:center}
input[type=number]{direction:ltr}
</style></head>
<body>
<header><div><h2>مدیریت APIها و منابع داده</h2><small>مدیر: {{.Username}}</small></div>
<nav><a href="{{.BasePath}}/">داشبورد</a><a href="{{.BasePath}}/settings">تنظیمات</a><a href="{{.BasePath}}/watchlist">واچ‌لیست</a><a href="{{.BasePath}}/messages">پیام‌ها</a><a href="{{.BasePath}}/codal">کدال</a><a href="{{.BasePath}}/alerts">هشدارها</a></nav></header>
<main>
{{if .Success}}<div class="msg ok">{{.Success}}</div>{{end}}{{if .Error}}<div class="msg err">{{.Error}}</div>{{end}}
<section class="card"><h3>وضعیت منابع</h3><div class="grid">
<div><small>منبع موفق در چرخهٔ اخیر</small><p><strong>{{if .LastProvider}}{{.LastProvider}}{{else}}هنوز ثبت نشده{{end}}</strong></p></div>
<div><small>کلید BrsApi</small><p><strong>{{if .KeyConfigured}}ثبت شده (مخفی){{else}}ثبت نشده{{end}}</strong></p></div>
<div><small>منابع قابل تنظیم</small><p><strong>۴ منبع کدال</strong></p></div>
</div></section>

<section class="card"><h3>ترتیب و فعال‌سازی منابع کدال</h3>
<p><small>اولویت کمتر زودتر اجرا می‌شود. در صورت شکست یک منبع، منبع فعال بعدی امتحان می‌شود. دریافت TSETMC پیام ناظر مستقل از این زنجیره است.</small></p>
<form method="post" action="{{.BasePath}}/api-providers/save">
<input type="hidden" name="csrf" value="{{.CSRFToken}}">
{{range .Providers}}
<div class="card provider"><div class="provider-grid">
<div><strong>{{.Title}}</strong><p><small>{{.Description}}</small></p>
<label class="check"><input type="checkbox" name="enabled_{{.ID}}" value="1" {{if .Enabled}}checked{{end}}>فعال باشد</label></div>
<div><label for="priority_{{.ID}}">اولویت (۱ تا ۴)</label><input type="number" id="priority_{{.ID}}" name="priority_{{.ID}}" min="1" max="4" value="{{.Priority}}" required></div>
</div></div>
{{end}}
<div class="grid">
<div><label for="brsapi_api_key">کلید BrsApi</label><input type="password" id="brsapi_api_key" name="brsapi_api_key" autocomplete="new-password" placeholder="{{if .KeyConfigured}}ذخیره شده؛ برای حفظ، خالی بگذارید{{else}}اختیاری؛ برای فعال‌کردن منبع لازم است{{end}}"><small>کلید قبلی هرگز نمایش داده نمی‌شود.</small>
<label class="check"><input type="checkbox" name="clear_brsapi_api_key" value="1">پاک کردن کلید ذخیره‌شده</label></div>
<div><label for="brsapi_pages_per_cycle">حداکثر صفحات BrsApi در هر چرخه</label><input type="number" id="brsapi_pages_per_cycle" name="brsapi_pages_per_cycle" min="2" max="100" value="{{.PagesPerCycle}}" required><small>بین ۲ تا ۱۰۰ صفحه؛ هر درخواست حداقل ۳۶۰ میلی‌ثانیه فاصله دارد.</small></div>
</div>
<p><small>کلید در SQLite محلی با مجوز فایل محدود نگهداری می‌شود و در HTML، state و logها درج نمی‌شود. ارتباط خروجی BrsApi فقط HTTPS است؛ listener پنل همچنان HTTP-only می‌ماند.</small></p>
<button type="submit">ذخیره تنظیمات منابع</button>
</form></section>

<section class="card"><h3>آزمون اتصال BrsApi</h3><p><small>یک درخواست آزمایشی به صفحهٔ اول می‌فرستد؛ هیچ تنظیمی را تغییر نمی‌دهد و کلید را در پاسخ نمایش نمی‌دهد.</small></p>
<form method="post" action="{{.BasePath}}/api-providers/test/brsapi"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button type="submit">آزمایش کلید و اتصال</button></form>
</section>
</main></body></html>`))

func apiProviderMetadata(id string) (string, string, bool) {
	switch id {
	case apiproviders.BrsAPICodal:
		return "BrsApi · Codal V2", "دریافت سراسری اطلاعیه‌های کدال با API key و صفحه‌بندی محدود.", true
	case apiproviders.CodalSearch:
		return "Codal · جست‌وجوی مستقیم", "جست‌وجوی اطلاعیه‌ها به تفکیک نماد از سرویس مستقیم کدال.", false
	case apiproviders.TSETMCPreparedSymbol:
		return "TSETMC · فهرست نمادمحور", "دریافت اطلاعیه‌های آماده‌شده برای هر نماد واچ‌لیست.", false
	case apiproviders.TSETMCPreparedGlobal:
		return "TSETMC · فهرست عمومی", "منبع پشتیبان عمومی TSETMC برای اطلاعیه‌های نمادهای واچ‌لیست.", false
	default:
		return id, "", false
	}
}

func (s *Server) apiProvidersGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	values, err := s.store.Settings(r.Context())
	if err != nil {
		http.Error(w, "خواندن تنظیمات منابع ناموفق بود.", http.StatusInternalServerError)
		return
	}
	config, err := apiproviders.FromValues(values)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	lastProvider := ""
	_, _ = s.store.GetState(r.Context(), "collector.codal.last_provider", &lastProvider)
	data := s.apiProvidersPageData(current.Username, current.CSRFToken, config, lastProvider, "", "")
	if r.URL.Query().Get("saved") == "1" {
		data.Success = "تنظیمات منابع کدال ذخیره شد و در چرخهٔ بعدی اعمال می‌شود."
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = apiProvidersPage.Execute(w, data)
}

func (s *Server) apiProvidersPageData(
	username, csrf string,
	config apiproviders.Settings,
	lastProvider, message, success string,
) apiProvidersPageData {
	rows := make([]apiProviderRow, 0, len(config.Order))
	enabled := make(map[string]bool, len(config.Enabled))
	for _, id := range config.Enabled {
		enabled[id] = true
	}
	for i, id := range config.Order {
		title, description, needsKey := apiProviderMetadata(id)
		rows = append(rows, apiProviderRow{
			ID: id, Title: title, Description: description,
			Enabled: enabled[id], Priority: i + 1, NeedsKey: needsKey,
		})
	}
	return apiProvidersPageData{
		Username: username, BasePath: s.basePath, CSRFToken: csrf,
		Providers: rows, KeyConfigured: config.BrsAPIKey != "",
		PagesPerCycle: config.PagesPerCycle, LastProvider: lastProvider,
		Error: message, Success: success,
	}
}

func (s *Server) apiProvidersSavePOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	values, err := s.store.Settings(r.Context())
	if err != nil {
		http.Error(w, "خواندن تنظیمات فعلی ناموفق بود.", http.StatusInternalServerError)
		return
	}
	currentConfig, err := apiproviders.FromValues(values)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	type priorityPair struct {
		id       string
		priority int
	}
	priorities := make([]priorityPair, 0, len(apiproviders.AllCodalProviders))
	seenPriorities := make(map[int]bool, len(apiproviders.AllCodalProviders))
	enabled := make([]string, 0, len(apiproviders.AllCodalProviders))
	for _, id := range apiproviders.AllCodalProviders {
		priority, parseErr := strconv.Atoi(strings.TrimSpace(r.FormValue("priority_" + id)))
		if parseErr != nil || priority < 1 || priority > 4 || seenPriorities[priority] {
			s.renderAPIProvidersError(w, current.Username, current.CSRFToken, currentConfig,
				"اولویت‌ها باید عددی، یکتا و بین ۱ تا ۴ باشند.")
			return
		}
		seenPriorities[priority] = true
		priorities = append(priorities, priorityPair{id: id, priority: priority})
		if checkboxValue(r, "enabled_"+id) == "1" {
			enabled = append(enabled, id)
		}
	}
	sort.Slice(priorities, func(i, j int) bool { return priorities[i].priority < priorities[j].priority })
	order := make([]string, 0, len(priorities))
	for _, item := range priorities {
		order = append(order, item.id)
	}

	apiKey := currentConfig.BrsAPIKey
	switch {
	case checkboxValue(r, "clear_brsapi_api_key") == "1":
		apiKey = ""
	case strings.TrimSpace(r.FormValue("brsapi_api_key")) != "":
		apiKey = strings.TrimSpace(r.FormValue("brsapi_api_key"))
	}
	pages, parseErr := strconv.Atoi(strings.TrimSpace(r.FormValue("brsapi_pages_per_cycle")))
	if parseErr != nil {
		s.renderAPIProvidersError(w, current.Username, current.CSRFToken, currentConfig,
			"تعداد صفحات BrsApi باید بین ۲ تا ۱۰۰ باشد.")
		return
	}
	next, validateErr := apiproviders.Validate(apiproviders.Settings{
		Order: order, Enabled: enabled, BrsAPIKey: apiKey, PagesPerCycle: pages,
	})
	if validateErr != nil {
		s.renderAPIProvidersError(w, current.Username, current.CSRFToken, currentConfig, validateErr.Error())
		return
	}
	if err := s.store.SaveSettings(r.Context(), map[string]string{
		"codal_provider_order":   next.OrderValue(),
		"codal_provider_enabled": next.EnabledValue(),
		"brsapi_api_key":         next.BrsAPIKey,
		"brsapi_pages_per_cycle": strconv.Itoa(next.PagesPerCycle),
	}); err != nil {
		http.Error(w, "ذخیره تنظیمات منابع ناموفق بود.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, s.basePath+"/api-providers?saved=1", http.StatusSeeOther)
}

func (s *Server) renderAPIProvidersError(w http.ResponseWriter, username, csrf string, config apiproviders.Settings, message string) {
	data := s.apiProvidersPageData(username, csrf, config, "", message, "")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	_ = apiProvidersPage.Execute(w, data)
}

func (s *Server) apiProvidersTestBrsAPIPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	values, err := s.store.Settings(r.Context())
	if err != nil {
		http.Error(w, "خواندن تنظیمات منابع ناموفق بود.", http.StatusInternalServerError)
		return
	}
	config, err := apiproviders.FromValues(values)
	if err != nil {
		s.renderAPIProvidersError(w, current.Username, current.CSRFToken, config, err.Error())
		return
	}
	if config.BrsAPIKey == "" {
		s.renderAPIProvidersError(w, current.Username, current.CSRFToken, config, "ابتدا کلید BrsApi را ذخیره کنید.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	page, testErr := s.brsapi.FetchCodalPage(ctx, config.BrsAPIKey, 1, "", "")
	message := ""
	success := ""
	if testErr != nil {
		message = "آزمایش اتصال BrsApi ناموفق بود: " + testErr.Error()
	} else {
		success = fmt.Sprintf("اتصال BrsApi موفق بود؛ وضعیت %s و تعداد صفحه %d.", page.Status, page.CountPages)
	}
	data := s.apiProvidersPageData(current.Username, current.CSRFToken, config, "", message, success)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = apiProvidersPage.Execute(w, data)
}
