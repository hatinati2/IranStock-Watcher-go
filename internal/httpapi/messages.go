package httpapi

import (
	"html/template"
	"net/http"
	"strconv"
	"strings"
)

type messagesPageData struct {
	Username    string
	BasePath    string
	CSRFToken   string
	Items       []messageView
	Failures    []deliveryFailureView
	RetryNotice string
}

type messageView struct {
	Source, Symbol, Title, PublishedAt, CreatedAt, DeliveryStatus string
	DeliveryCount, SentCount, PendingCount, FailedCount           int
}

type deliveryFailureView struct {
	ID          int64
	Source      string
	Symbol      string
	Title       string
	Destination string
	Attempts    int
	LastError   string
}

var messagesPage = template.Must(template.New("messages").Parse(`<!doctype html>
<html lang="fa" dir="rtl"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex,nofollow"><title>پیام‌ها</title>
<style>body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0}header,main{max-width:1080px;margin:auto;padding:20px}header{display:flex;justify-content:space-between;gap:14px;flex-wrap:wrap;background:white}nav{display:flex;gap:12px}a{color:#1f4d86}.card{background:white;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin-top:14px}table{width:100%;border-collapse:collapse}td,th{text-align:right;padding:10px;border-bottom:1px solid #e8edf3;font-size:13px}.muted{color:#77869a;font-size:12px}.failure{border:1px solid #f0caca;border-radius:9px;padding:12px;margin:12px 0;background:#fffafa}.failure p{white-space:pre-wrap;overflow-wrap:anywhere;font-size:13px}.failure form{margin-top:8px}button{padding:9px 16px;border:1px solid #cbd4e1;border-radius:8px;background:white;font:inherit;cursor:pointer}</style>
<header><strong>تاریخچه پیام‌ها - آخرین ۱۰۰ مورد</strong><nav><a href="{{.BasePath}}/">داشبورد</a><a href="{{.BasePath}}/settings">تنظیمات</a><a href="{{.BasePath}}/watchlist">واچ‌لیست</a><a href="{{.BasePath}}/symbols">جست‌وجوی نماد</a><a href="{{.BasePath}}/codal">کدال</a><a href="{{.BasePath}}/alerts">هشدارها</a><a href="{{.BasePath}}/backup">بک‌آپ</a></nav><form method="post" action="{{.BasePath}}/logout"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>خروج</button></form></header>
<main>{{if .RetryNotice}}<div class="card">{{.RetryNotice}}</div>{{end}}
<section class="card"><h3>تاریخچه پیام‌ها</h3>{{if .Items}}<table><thead><tr><th>منبع</th><th>نماد</th><th>عنوان</th><th>تاریخ</th><th>وضعیت</th><th>ارسال</th></tr></thead><tbody>
{{range .Items}}<tr><td>{{.Source}}</td><td>{{.Symbol}}</td><td>{{.Title}}</td><td dir="ltr">{{if .PublishedAt}}{{.PublishedAt}}{{else}}{{.CreatedAt}}{{end}}</td><td>{{.DeliveryStatus}}</td><td>{{.SentCount}} از {{.DeliveryCount}}<div class="muted">صف: {{.PendingCount}} | خطا: {{.FailedCount}}</div></td></tr>{{end}}
</tbody></table>{{else}}<p>هنوز پیامی در دیتابیس Go ثبت نشده است. پس از اتصال جمع‌آورنده‌های TSETMC و کدال، پیام‌ها در این صفحه ظاهر می‌شوند.</p>{{end}}</section>
{{if .Failures}}<section class="card"><h3>تحویل‌های ناموفق و خطاهای هر مقصد</h3><p class="muted">پس از اصلاح توکن، مقصد یا مجوز ربات می‌توانید هر تحویل ناموفق را جداگانه دوباره در صف قرار دهید.</p>
{{range .Failures}}<article class="failure"><strong>{{.Source}} — {{.Symbol}}</strong><div>{{.Title}}</div><div class="muted">مقصد: {{.Destination}} | تلاش‌ها: {{.Attempts}} | شناسه تحویل: {{.ID}}</div><p>{{.LastError}}</p><form method="post" action="{{$.BasePath}}/messages/retry"><input type="hidden" name="csrf" value="{{$.CSRFToken}}"><input type="hidden" name="delivery_id" value="{{.ID}}"><button type="submit">تلاش مجدد برای این مقصد</button></form></article>{{end}}
</section>{{end}}</main></html>`))

func (s *Server) messagesGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	stored, err := s.store.Messages(r.Context(), 100)
	if err != nil {
		http.Error(w, "خواندن تاریخچه پیام‌ها ناموفق بود.", http.StatusInternalServerError)
		return
	}
	failed, err := s.store.FailedDeliveries(r.Context(), 100)
	if err != nil {
		http.Error(w, "خواندن خطاهای ارسال ناموفق بود.", http.StatusInternalServerError)
		return
	}
	items := make([]messageView, 0, len(stored))
	for _, m := range stored {
		items = append(items, messageView{
			Source: m.Source, Symbol: m.Symbol, Title: m.Title, PublishedAt: m.PublishedAt,
			CreatedAt: m.CreatedAt, DeliveryStatus: m.DeliveryStatus, DeliveryCount: m.DeliveryCount,
			SentCount: m.SentCount, PendingCount: m.PendingCount, FailedCount: m.FailedCount,
		})
	}
	failures := make([]deliveryFailureView, 0, len(failed))
	for _, item := range failed {
		failures = append(failures, deliveryFailureView{
			ID: item.ID, Source: item.Source, Symbol: item.Symbol, Title: item.Title,
			Destination: item.Destination, Attempts: item.Attempts, LastError: item.LastError,
		})
	}
	notice := ""
	switch r.URL.Query().Get("retry") {
	case "success":
		notice = "تحویل ناموفق دوباره به صف ارسال اضافه شد."
	case "notfound":
		notice = "این تحویل دیگر در وضعیت ناموفق نیست یا وجود ندارد."
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = messagesPage.Execute(w, messagesPageData{
		Username: current.Username, BasePath: s.basePath, CSRFToken: current.CSRFToken,
		Items: items, Failures: failures, RetryNotice: notice,
	})
}

func (s *Server) messagesRetryPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	deliveryID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("delivery_id")), 10, 64)
	if err != nil || deliveryID < 1 {
		http.Error(w, "شناسه تحویل نامعتبر است.", http.StatusBadRequest)
		return
	}
	retried, err := s.store.RetryFailedDelivery(r.Context(), deliveryID)
	if err != nil {
		http.Error(w, "قرار دادن مجدد تحویل در صف ناموفق بود.", http.StatusInternalServerError)
		return
	}
	if !retried {
		http.Redirect(w, r, s.basePath+"/messages?retry=notfound", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, s.basePath+"/messages?retry=success", http.StatusSeeOther)
}
