package httpapi

import (
	"html/template"
	"net/http"
	"regexp"
	"strings"

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

type watchlistPageData struct {
	Username  string
	BasePath  string
	CSRFToken string
	Items     []storage.WatchItem
	Error     string
	Notice    string
}

var instrumentCodePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{5,32}$`)

var watchlistPage = template.Must(template.New("watchlist").Parse(`<!doctype html>
<html lang="fa" dir="rtl"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex,nofollow"><title>واچ‌لیست</title>
<style>body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0}header,main{max-width:1080px;margin:auto;padding:20px}header{display:flex;justify-content:space-between;gap:14px;flex-wrap:wrap;background:white}nav{display:flex;gap:12px}a{color:#1f4d86}.card{background:white;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin:14px 0}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(180px,1fr));gap:12px}label{display:block;font-size:13px;font-weight:bold;margin:8px 0}input{width:100%;padding:10px;box-sizing:border-box;border:1px solid #cbd4e1;border-radius:8px;font:inherit}button{padding:9px 16px;border:1px solid #cbd4e1;border-radius:8px;background:white;font:inherit}.primary{background:#1f4d86;color:white}.err{background:#fff0f0;color:#9e2525;padding:10px}.ok{background:#e8f7ee;color:#17663a;padding:10px}table{width:100%;border-collapse:collapse}td,th{text-align:right;padding:10px;border-bottom:1px solid #e8edf3;font-size:13px}</style>
<header><strong>واچ‌لیست نمادها</strong><nav><a href="{{.BasePath}}/">داشبورد</a><a href="{{.BasePath}}/settings">تنظیمات</a><a href="{{.BasePath}}/symbols">جست‌وجوی نماد</a><a href="{{.BasePath}}/codal">کدال</a><a href="{{.BasePath}}/messages">پیام‌ها</a></nav><form method="post" action="{{.BasePath}}/logout"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>خروج</button></form></header>
<main>{{if .Error}}<p class="err">{{.Error}}</p>{{end}}{{if .Notice}}<p class="ok">{{.Notice}}</p>{{end}}
<section class="card"><h3>افزودن نماد</h3><p>فعلاً InsCode را وارد کنید؛ جست‌وجوی زنده نماد در مرحله اتصال منبع داده اضافه می‌شود.</p>
<form method="post" action="{{.BasePath}}/watchlist/add"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><div class="grid">
<div><label>کد یکتای نماد (InsCode)</label><input name="ins_code" required minlength="5" maxlength="32" pattern="[A-Za-z0-9_-]{5,32}"></div>
<div><label>نماد</label><input name="symbol" required maxlength="40" placeholder="مثلاً فولاد"></div>
<div><label>نام شرکت</label><input name="name" maxlength="160"></div>
<div><label>نوع بازار/جریان</label><input name="flow" maxlength="80"></div></div><p><button class="primary">افزودن</button></p></form></section>
<section class="card"><h3>نمادهای ثبت‌شده ({{len .Items}})</h3>{{if .Items}}<table><thead><tr><th>نماد</th><th>نام شرکت</th><th>InsCode</th><th>جریان</th><th>تاریخ</th><th></th></tr></thead><tbody>
{{range .Items}}<tr><td>{{.Symbol}}</td><td>{{.Name}}</td><td dir="ltr">{{.InstrumentCode}}</td><td>{{.Flow}}</td><td dir="ltr">{{.AddedAt}}</td><td><form method="post" action="{{$.BasePath}}/watchlist/delete"><input type="hidden" name="csrf" value="{{$.CSRFToken}}"><input type="hidden" name="ins_code" value="{{.InstrumentCode}}"><button>حذف</button></form></td></tr>{{end}}
</tbody></table>{{else}}<p>هنوز نمادی ثبت نشده است.</p>{{end}}</section></main></html>`))

func (s *Server) watchlistGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	items, err := s.store.Watchlist(r.Context())
	if err != nil {
		http.Error(w, "خواندن واچ‌لیست ناموفق بود.", http.StatusInternalServerError)
		return
	}
	data := watchlistPageData{
		Username: current.Username, BasePath: s.basePath, CSRFToken: current.CSRFToken, Items: items,
	}
	switch r.URL.Query().Get("result") {
	case "added":
		data.Notice = "نماد اضافه شد."
	case "duplicate":
		data.Notice = "این نماد قبلاً ثبت شده است."
	case "deleted":
		data.Notice = "نماد حذف شد."
	}
	renderWatchlist(w, data, http.StatusOK)
}

func (s *Server) watchlistAddPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	item := storage.WatchItem{
		InstrumentCode: strings.TrimSpace(r.FormValue("ins_code")),
		Symbol:         strings.TrimSpace(r.FormValue("symbol")),
		Name:           strings.TrimSpace(r.FormValue("name")),
		Flow:           strings.TrimSpace(r.FormValue("flow")),
	}
	if !instrumentCodePattern.MatchString(item.InstrumentCode) || item.Symbol == "" ||
		len([]rune(item.Symbol)) > 40 || len([]rune(item.Name)) > 160 || len(item.Flow) > 80 {
		items, _ := s.store.Watchlist(r.Context())
		renderWatchlist(w, watchlistPageData{
			Username: current.Username, BasePath: s.basePath, CSRFToken: current.CSRFToken,
			Items: items, Error: "کد نماد یا یکی از مقادیر معتبر نیست.",
		}, http.StatusBadRequest)
		return
	}
	added, err := s.store.AddWatchItem(r.Context(), item)
	if err != nil {
		http.Error(w, "افزودن نماد ناموفق بود.", http.StatusInternalServerError)
		return
	}
	result := "added"
	if !added {
		result = "duplicate"
	}
	http.Redirect(w, r, s.basePath+"/watchlist?result="+result, http.StatusSeeOther)
}

func (s *Server) watchlistDeletePOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	code := strings.TrimSpace(r.FormValue("ins_code"))
	if !instrumentCodePattern.MatchString(code) {
		http.Error(w, "کد نماد نامعتبر است.", http.StatusBadRequest)
		return
	}
	if _, err := s.store.DeleteWatchItem(r.Context(), code); err != nil {
		http.Error(w, "حذف نماد ناموفق بود.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, s.basePath+"/watchlist?result=deleted", http.StatusSeeOther)
}

func renderWatchlist(w http.ResponseWriter, data watchlistPageData, status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = watchlistPage.Execute(w, data)
}
