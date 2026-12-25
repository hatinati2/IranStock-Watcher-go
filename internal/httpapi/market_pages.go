package httpapi

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

type symbolSearchPageData struct {
	BasePath  string
	CSRFToken string
	Query     string
	Error     string
	Results   []marketdata.Instrument
}

var symbolSearchPage = template.Must(template.New("symbol-search").Parse(`<!doctype html>
<html lang="fa" dir="rtl"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex,nofollow"><title>جست‌وجوی نمادها</title>
<style>body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0}header,main{max-width:1080px;margin:auto;padding:20px}header{display:flex;justify-content:space-between;gap:14px;flex-wrap:wrap;background:white}nav{display:flex;gap:12px;flex-wrap:wrap}a{color:#1f4d86}.card{background:white;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin:14px 0}.search{display:flex;gap:10px;flex-wrap:wrap}.search input{flex:1;min-width:220px;padding:11px;border:1px solid #cbd4e1;border-radius:8px;font:inherit}button{padding:9px 16px;border:1px solid #cbd4e1;border-radius:8px;background:white;font:inherit;cursor:pointer}.primary{background:#1f4d86;color:white}.err{background:#fff0f0;color:#9e2525;padding:12px;border-radius:8px}.muted{color:#77869a;font-size:12px}.result{display:grid;grid-template-columns:1fr auto;gap:15px;align-items:center;padding:14px 0;border-bottom:1px solid #e8edf3}.result:last-child{border-bottom:0}form.inline{margin:0} @media(max-width:600px){.result{grid-template-columns:1fr}}</style>
<header><strong>جست‌وجوی نماد در TSETMC</strong><nav><a href="{{.BasePath}}/">داشبورد</a><a href="{{.BasePath}}/settings">تنظیمات</a><a href="{{.BasePath}}/watchlist">واچ‌لیست</a><a href="{{.BasePath}}/codal">کدال</a><a href="{{.BasePath}}/messages">پیام‌ها</a></nav><form method="post" action="{{.BasePath}}/logout"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>خروج</button></form></header>
<main><section class="card"><h3>جست‌وجوی ابزار بورسی</h3><form class="search" method="get" action="{{.BasePath}}/symbols"><input name="q" value="{{.Query}}" maxlength="64" required placeholder="نام یا نماد؛ مثلاً فولاد"><button class="primary">جست‌وجو</button></form><p class="muted">نتایج از سرویس جست‌وجوی TSETMC دریافت می‌شوند؛ ممکن است سرویس اصلی محدودیت دسترسی یا نرخ درخواست اعمال کند.</p></section>
{{if .Error}}<div class="err">{{.Error}}</div>{{end}}
{{if .Query}}<section class="card"><h3>نتایج جست‌وجو ({{len .Results}})</h3>{{if .Results}}
{{range .Results}}<div class="result"><div><strong>{{.Symbol}}</strong> — {{.Name}}<div class="muted">InsCode: <span dir="ltr">{{.InsCode}}</span> | {{.FlowTitle}}</div></div>
<form class="inline" method="post" action="{{$.BasePath}}/watchlist/add"><input type="hidden" name="csrf" value="{{$.CSRFToken}}"><input type="hidden" name="ins_code" value="{{.InsCode}}"><input type="hidden" name="symbol" value="{{.Symbol}}"><input type="hidden" name="name" value="{{.Name}}"><input type="hidden" name="flow" value="{{.FlowTitle}}"><button class="primary">افزودن به واچ‌لیست</button></form></div>{{end}}
{{else}}<p>نتیجه‌ای برای این عبارت پیدا نشد.</p>{{end}}</section>{{end}}
</main></html>`))

func (s *Server) symbolsGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	data := symbolSearchPageData{BasePath: s.basePath, CSRFToken: current.CSRFToken, Query: query}
	if query != "" {
		items, err := s.tsetmc.SearchInstruments(r.Context(), query)
		if err != nil {
			data.Error = upstreamErrorMessage("TSETMC", err)
		} else {
			data.Results = items
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = symbolSearchPage.Execute(w, data)
}

type codalPageData struct {
	BasePath  string
	CSRFToken string
	Symbol    string
	Error     string
	Letters   []codalLetterView
	Page      int
	Total     int
	HasPrev   bool
	HasNext   bool
	PrevURL   string
	NextURL   string
}

type codalLetterView struct {
	Title         string
	CompanyName   string
	Symbol        string
	LetterCode    string
	TracingNo     string
	PublishDate   string
	SentDate      string
	URL           string
	PDFURL        string
	ExcelURL      string
	AttachmentURL string
}

var codalPage = template.Must(template.New("codal").Parse(`<!doctype html>
<html lang="fa" dir="rtl"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex,nofollow"><title>اطلاعیه‌های کدال</title>
<style>body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0}header,main{max-width:1080px;margin:auto;padding:20px}header{display:flex;justify-content:space-between;gap:14px;flex-wrap:wrap;background:white}nav{display:flex;gap:12px;flex-wrap:wrap}a{color:#1f4d86}.card{background:white;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin:14px 0}.search{display:flex;gap:10px;flex-wrap:wrap}.search input{flex:1;min-width:220px;padding:11px;border:1px solid #cbd4e1;border-radius:8px;font:inherit}button{padding:9px 16px;border:1px solid #cbd4e1;border-radius:8px;background:white;font:inherit}.primary{background:#1f4d86;color:white}.err{background:#fff0f0;color:#9e2525;padding:12px;border-radius:8px}.muted{color:#77869a;font-size:12px}.letter{padding:14px 0;border-bottom:1px solid #e8edf3;line-height:1.9}.letter:last-child{border-bottom:0}.letter-links{display:flex;gap:12px;flex-wrap:wrap}.pager{display:flex;justify-content:space-between;margin-top:16px}</style>
<header><strong>اطلاعیه‌های کدال</strong><nav><a href="{{.BasePath}}/">داشبورد</a><a href="{{.BasePath}}/settings">تنظیمات</a><a href="{{.BasePath}}/watchlist">واچ‌لیست</a><a href="{{.BasePath}}/symbols">جست‌وجوی نماد</a><a href="{{.BasePath}}/messages">پیام‌ها</a></nav><form method="post" action="{{.BasePath}}/logout"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>خروج</button></form></header>
<main><section class="card"><h3>جست‌وجوی اطلاعیه‌ها</h3><form class="search" method="get" action="{{.BasePath}}/codal"><input name="symbol" value="{{.Symbol}}" maxlength="40" required placeholder="نماد؛ مثلاً وبملت"><button class="primary">دریافت اطلاعیه‌ها</button></form><p class="muted">هر صفحه معمولاً ۲۰ اطلاعیه دارد. این صفحه داده را مستقیم از API جست‌وجوی عمومی کدال می‌خواند.</p></section>
{{if .Error}}<div class="err">{{.Error}}</div>{{end}}
{{if .Symbol}}<section class="card"><h3>نتایج {{.Symbol}} — صفحه {{.Page}} از {{.Total}} اطلاعیه</h3>
{{if .Letters}}{{range .Letters}}<article class="letter"><strong>{{.Title}}</strong><div class="muted">{{.CompanyName}} | {{.Symbol}} | {{.LetterCode}}{{if .TracingNo}} | شناسه پیگیری: <span dir="ltr">{{.TracingNo}}</span>{{end}}{{if .PublishDate}} | تاریخ انتشار: {{.PublishDate}}{{end}}{{if .SentDate}} | تاریخ ارسال: {{.SentDate}}{{end}}</div><div class="letter-links">{{if .URL}}<a href="{{.URL}}" target="_blank" rel="noopener noreferrer">مشاهده اطلاعیه در کدال</a>{{end}}{{if .PDFURL}}<a href="{{.PDFURL}}" target="_blank" rel="noopener noreferrer">دریافت PDF</a>{{end}}{{if .ExcelURL}}<a href="{{.ExcelURL}}" target="_blank" rel="noopener noreferrer">دریافت Excel</a>{{end}}{{if .AttachmentURL}}<a href="{{.AttachmentURL}}" target="_blank" rel="noopener noreferrer">دریافت فایل پیوست</a>{{end}}</div></article>{{end}}{{else}}<p>اطلاعیه‌ای پیدا نشد.</p>{{end}}
<div class="pager">{{if .HasPrev}}<a href="{{.PrevURL}}">صفحه قبل</a>{{else}}<span></span>{{end}}{{if .HasNext}}<a href="{{.NextURL}}">صفحه بعد</a>{{end}}</div></section>{{end}}
</main></html>`))

func (s *Server) codalGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	symbol := strings.TrimSpace(r.URL.Query().Get("symbol"))
	data := codalPageData{BasePath: s.basePath, CSRFToken: current.CSRFToken, Symbol: symbol, Page: 1}
	if symbol != "" {
		page := 1
		if rawPage := r.URL.Query().Get("page"); rawPage != "" {
			parsed, err := strconv.Atoi(rawPage)
			if err != nil || parsed < 1 || parsed > 10000 {
				data.Error = "شماره صفحه معتبر نیست."
				renderCodalPage(w, data)
				return
			}
			page = parsed
		}
		data.Page = page
		result, err := s.codal.SearchFilings(r.Context(), symbol, page)
		if err != nil {
			data.Error = upstreamErrorMessage("کدال", err)
		} else {
			data.Total = result.Total
			for _, letter := range result.Letters {
				data.Letters = append(data.Letters, codalLetterView{
					Title: letter.Title, CompanyName: letter.CompanyName, Symbol: letter.Symbol,
					LetterCode: letter.LetterCode, TracingNo: string(letter.TracingNo),
					PublishDate: letter.PublishDate, SentDate: letter.SentDate,
					URL: codalReportURL(letter), PDFURL: codalLink(letter.PDFURL),
					ExcelURL: codalLink(letter.ExcelURL), AttachmentURL: codalLink(letter.AttachmentURL),
				})
			}
			data.HasPrev = page > 1
			data.HasNext = page*20 < result.Total && len(result.Letters) > 0
			data.PrevURL = codalPageURL(s.basePath, symbol, page-1)
			data.NextURL = codalPageURL(s.basePath, symbol, page+1)
		}
	}
	renderCodalPage(w, data)
}

func codalPageURL(basePath, symbol string, page int) string {
	query := url.Values{}
	query.Set("symbol", symbol)
	query.Set("page", strconv.Itoa(page))
	return basePath + "/codal?" + query.Encode()
}

func codalReportURL(letter marketdata.CodalLetter) string {
	if link := codalLink(letter.URL); link != "" {
		return link
	}
	tracingNo := strings.TrimSpace(string(letter.TracingNo))
	if tracingNo == "" {
		return ""
	}
	return "https://www.codal.ir/ReportList.aspx?search&TracingNo=" + url.QueryEscape(tracingNo)
}

func codalLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\\\r\n\t") {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil || parsed.Opaque != "" {
		return ""
	}
	if parsed.Scheme != "" {
		if !strings.EqualFold(parsed.Scheme, "https") || parsed.Port() != "" {
			return ""
		}
		host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
		if host != "codal.ir" && host != "www.codal.ir" {
			return ""
		}
		path := parsed.EscapedPath()
		if path == "" {
			path = "/"
		}
		return "https://www.codal.ir" + path + querySuffix(parsed.RawQuery)
	}
	// Relative Codal links are accepted, but network-path references and
	// arbitrary absolute hosts are never turned into clickable links.
	if parsed.Host != "" {
		return ""
	}
	path := parsed.EscapedPath()
	if path == "" {
		return ""
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return "https://www.codal.ir" + path + querySuffix(parsed.RawQuery)
}

func querySuffix(query string) string {
	if query == "" {
		return ""
	}
	return "?" + query
}

func renderCodalPage(w http.ResponseWriter, data codalPageData) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = codalPage.Execute(w, data)
}

func upstreamErrorMessage(provider string, err error) string {
	var upstream *marketdata.HTTPError
	if errors.As(err, &upstream) {
		switch upstream.StatusCode {
		case http.StatusTooManyRequests:
			return provider + " موقتاً نرخ درخواست‌ها را محدود کرده است؛ کمی بعد دوباره تلاش کنید."
		case http.StatusForbidden:
			return provider + " دسترسی این سرور را رد کرده است؛ ممکن است محدودیت IP یا منطقه‌ای باشد."
		}
	}
	return "دریافت اطلاعات از " + provider + " ناموفق بود. اتصال یا وضعیت سرویس مبدأ را بررسی کنید."
}
