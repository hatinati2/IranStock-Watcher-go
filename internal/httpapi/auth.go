package httpapi

import (
	"crypto/subtle"
	"errors"
	"html/template"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/auth"
	"github.com/hatinati2/IranStock-Watcher-go/internal/collector"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

type AuthConfig struct {
	AdminUser         string
	AdminPasswordHash string
	SessionSecret     string
}

var adminUserPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,48}$`)

func validateAuthConfig(config AuthConfig) error {
	if !adminUserPattern.MatchString(config.AdminUser) {
		return errors.New("ADMIN_USER must be 3 to 48 characters: letters, numbers, dot, dash or underscore")
	}
	if err := auth.ValidatePasswordHash(config.AdminPasswordHash); err != nil {
		return errors.New("ADMIN_PASSWORD_HASH is missing, invalid or uses an unsupported format")
	}
	if len(config.SessionSecret) < 32 {
		return errors.New("SESSION_SECRET must contain at least 32 bytes")
	}
	return nil
}

type loginLimiter struct {
	mu       sync.Mutex
	failures map[string][]time.Time
	max      int
	window   time.Duration
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{
		failures: make(map[string][]time.Time),
		max:      5,
		window:   15 * time.Minute,
	}
}

func (l *loginLimiter) allowed(ip string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	recent := l.recentLocked(ip, now)
	l.failures[ip] = recent
	if len(recent) < l.max {
		return true, 0
	}
	retryAfter := recent[0].Add(l.window).Sub(now)
	if retryAfter < time.Second {
		retryAfter = time.Second
	}
	return false, retryAfter
}

func (l *loginLimiter) fail(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	recent := l.recentLocked(ip, now)
	l.failures[ip] = append(recent, now)
}

func (l *loginLimiter) success(ip string) {
	l.mu.Lock()
	delete(l.failures, ip)
	l.mu.Unlock()
}

func (l *loginLimiter) recentLocked(ip string, now time.Time) []time.Time {
	values := l.failures[ip]
	cutoff := now.Add(-l.window)
	recent := values[:0]
	for _, value := range values {
		if value.After(cutoff) {
			recent = append(recent, value)
		}
	}
	return recent
}

type loginPageData struct {
	CSRFToken string
	Error     string
	Username  string
}

type dashboardPageData struct {
	Username       string
	PendingCount   int
	StorageStatus  string
	TSETMCStatus   string
	CodalStatus    string
	CSRFToken      string
	BasePath       string
	MonitorRunning bool
	MonitorNotice  string
}

var loginPage = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="fa" dir="rtl">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>ورود مدیر | دیده‌بان بورس ایران</title>
<style>
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f2f5f9;color:#152238;font-family:Tahoma,Arial,sans-serif}
main{width:min(420px,calc(100% - 32px));padding:30px;border:1px solid #dfe5ee;border-radius:16px;background:#fff;box-shadow:0 12px 40px #182b4912}
h1{font-size:22px;margin:0 0 8px}p{line-height:1.9;color:#607086;font-size:14px}.field{display:block;margin:18px 0 6px;font-size:13px;font-weight:bold}
input{width:100%;padding:12px;border:1px solid #cbd4e1;border-radius:9px;font:inherit;direction:ltr}
button{width:100%;margin-top:22px;padding:12px;border:0;border-radius:9px;background:#1f4d86;color:#fff;font:inherit;cursor:pointer}
.error{padding:10px 12px;border-radius:8px;background:#fff0f0;color:#9e2525;font-size:13px}
small{display:block;margin-top:18px;color:#7a8798;line-height:1.8}
</style>
</head>
<body><main>
<h1>ورود مدیر</h1>
<p>برای ورود به پنل مدیریت، نام کاربری و رمز عبور را وارد کنید.</p>
{{if .Error}}<div class="error" role="alert">{{.Error}}</div>{{end}}
<form method="post" action="login" autocomplete="on">
<input type="hidden" name="csrf" value="{{.CSRFToken}}">
<label class="field" for="username">نام کاربری</label>
<input id="username" name="username" value="{{.Username}}" autocomplete="username" required maxlength="48" autofocus>
<label class="field" for="password">رمز عبور</label>
<input id="password" name="password" type="password" autocomplete="current-password" required maxlength="4096">
<button type="submit">ورود به پنل</button>
</form>
<small>ارتباط پنل فقط از طریق HTTP انجام می‌شود. کوکی نشست HttpOnly و SameSite=Strict است.</small>
</main></body></html>`))

var dashboardPage = template.Must(template.New("dashboard").Parse(`<!doctype html>
<html lang="fa" dir="rtl">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>داشبورد | دیده‌بان بورس ایران</title>
<style>
*{box-sizing:border-box}body{margin:0;background:#f3f6fa;color:#17263d;font-family:Tahoma,Arial,sans-serif}
header{display:flex;align-items:center;justify-content:space-between;gap:16px;padding:18px max(20px,calc((100% - 1080px)/2));background:#fff;border-bottom:1px solid #e0e6ee;flex-wrap:wrap}
h1{font-size:20px;margin:0}header p{margin:6px 0 0;color:#6b788b;font-size:13px}
button{border:1px solid #d2dbe7;background:#fff;border-radius:8px;padding:9px 14px;font:inherit;cursor:pointer}
button:disabled{opacity:.45;cursor:not-allowed}.primary{background:#1f4d86;color:#fff;border-color:#1f4d86}
main{width:min(1080px,calc(100% - 32px));margin:28px auto}
.welcome{padding:22px;border-radius:14px;background:#fff;border:1px solid #e0e6ee}
.welcome h2{margin:0 0 10px;font-size:19px}.muted{color:#69788e;line-height:1.9;font-size:14px}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(210px,1fr));gap:14px;margin-top:16px}
.card{padding:18px;background:#fff;border:1px solid #e0e6ee;border-radius:12px}.card h3{margin:0 0 9px;font-size:15px}.card p{margin:0;color:#69788e;font-size:13px;line-height:1.9}
.stat{font-size:26px;font-weight:bold;margin:8px 0}.actions{display:flex;gap:10px;flex-wrap:wrap;margin-top:14px}
.notice{margin-top:14px;padding:12px 14px;border:1px solid #d8e4f2;border-radius:9px;background:#f7faff;color:#244b78}
.ok{color:#17663a}.error{color:#9e2525}
table{width:100%;border-collapse:collapse;margin-top:8px}td,th{text-align:right;padding:10px;border-bottom:1px solid #e8edf3;font-size:13px;vertical-align:top}
a{color:#1f4d86}.nowrap{white-space:nowrap}footer{padding:20px;text-align:center;color:#8190a3;font-size:12px}
</style>
<script src="{{.BasePath}}/assets/dashboard.js" defer></script>
</head>
<body data-base-path="{{.BasePath}}">
<header><div><h1>دیده‌بان بورس ایران</h1><p>نسخه Go | پنل مدیریت</p></div>
<nav><a href="{{.BasePath}}/">داشبورد</a> | <a href="{{.BasePath}}/settings">تنظیمات</a> | <a href="{{.BasePath}}/alerts">هشدارها</a> | <a href="{{.BasePath}}/watchlist">واچ‌لیست</a> | <a href="{{.BasePath}}/symbols">جست‌وجوی نماد</a> | <a href="{{.BasePath}}/codal">کدال</a> | <a href="{{.BasePath}}/messages">پیام‌ها</a> | <a href="{{.BasePath}}/backup">بک‌آپ و انتقال</a></nav>
<form method="post" action="{{.BasePath}}/logout"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button type="submit">خروج امن</button></form></header>
<main>
<section class="welcome"><h2>خوش آمدید، {{.Username}}</h2><p class="muted">وضعیت پایش TSETMC و کدال را کنترل کنید. وضعیت و تاریخچه از APIهای احراز هویت‌شده به‌روزرسانی می‌شود.</p></section>
{{if .MonitorNotice}}<div class="notice" role="status">{{.MonitorNotice}}</div>{{end}}
<section class="card" style="margin-top:16px">
<h3>کنترل پایش</h3>
<p id="monitor-status-detail" class="muted">{{if .MonitorRunning}}سامانه در حال بررسی دوره‌ای داده‌ها است.{{else}}در حال حاضر بررسی دوره‌ای نمادها انجام نمی‌شود.{{end}}</p>
<div class="actions">
<form id="start-monitor-form" method="post" action="{{.BasePath}}/start"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button id="start-monitor-button" class="primary" type="submit" {{if .MonitorRunning}}disabled{{end}}>شروع پایش</button></form>
<form id="stop-monitor-form" method="post" action="{{.BasePath}}/stop"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button id="stop-monitor-button" type="submit" {{if not .MonitorRunning}}disabled{{end}}>توقف پایش</button></form>
<strong id="run-state">{{if .MonitorRunning}}فعال{{else}}متوقف{{end}}</strong>
</div>
</section>
<div class="grid">
<section class="card"><h3>پایگاه داده</h3><div class="stat">فعال</div><p>{{.StorageStatus}}</p></section>
<section class="card"><h3>پیام‌های در صف</h3><div class="stat" id="pending-count">{{.PendingCount}}</div><p>تعداد مقصدهای منتظر ارسال از پایگاه داده Go</p></section>
<section class="card"><h3>پایش پیام ناظر TSETMC</h3><p id="tsetmc-last">{{.TSETMCStatus}}</p><p id="tsetmc-error" class="error"></p></section>
<section class="card"><h3>پایش اطلاعیه‌های کدال</h3><p id="codal-last">{{.CodalStatus}}</p><p id="codal-error" class="error"></p></section>
<section class="card"><h3>خطای تلگرام</h3><p id="telegram-error" class="error">-</p></section>
<section class="card"><h3>تعداد گزارش‌ها</h3><div class="stat" id="message-count">-</div><p>تعداد گزارش‌های ذخیره‌شده (حداکثر ۱۰۰۰ مورد در وضعیت)</p></section>
</div>
<section class="card" style="margin-top:16px">
<h3>آخرین پیام‌های دریافت‌شده</h3>
<table><thead><tr><th>تاریخ</th><th>منبع</th><th>نماد</th><th>عنوان</th><th>وضعیت ارسال</th></tr></thead><tbody id="messages-body"><tr><td colspan="5" class="muted">در حال بارگذاری…</td></tr></tbody></table>
</section>
</main><footer>ارتباط پنل فقط HTTP است | نشست‌ها پس از راه‌اندازی مجدد سرویس منقضی می‌شوند.</footer>
</body></html>`))

func (s *Server) loginGET(w http.ResponseWriter, r *http.Request) {
	if current, ok := s.sessions.load(r); ok && current.Authenticated {
		http.Redirect(w, r, s.basePath+"/", http.StatusSeeOther)
		return
	}
	current, err := s.sessions.ensureAnonymous(w, r)
	if err != nil {
		http.Error(w, "ساخت نشست ورود ناموفق بود.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = loginPage.Execute(w, loginPageData{CSRFToken: current.CSRFToken})
}

func (s *Server) loginPOST(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	now := time.Now()
	if allowed, retry := s.loginLimiter.allowed(ip, now); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(retry.Seconds()))))
		http.Error(w, "تعداد تلاش‌های ورود بیش از حد مجاز است. کمی بعد دوباره تلاش کنید.", http.StatusTooManyRequests)
		return
	}

	username := strings.TrimSpace(r.FormValue("username"))
	password := r.FormValue("password")
	passwordValid := auth.VerifyPasswordHash(s.authConfig.AdminPasswordHash, password)
	usernameValid := subtle.ConstantTimeCompare([]byte(username), []byte(s.authConfig.AdminUser)) == 1
	current, _ := s.sessions.load(r)
	if !usernameValid || !passwordValid || current == nil {
		s.loginLimiter.fail(ip, now)
		token := ""
		if current != nil {
			token = current.CSRFToken
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_ = loginPage.Execute(w, loginPageData{
			CSRFToken: token,
			Username:  username,
			Error:     "نام کاربری یا رمز عبور صحیح نیست.",
		})
		return
	}

	s.loginLimiter.success(ip)
	newSession, err := s.sessions.replace(w, r, s.authConfig.AdminUser)
	if err != nil || newSession == nil {
		http.Error(w, "ساخت نشست کاربری ناموفق بود.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, s.basePath+"/", http.StatusSeeOther)
}

func (s *Server) logoutPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	s.sessions.invalidate(w, r)
	http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	pending := 0
	storageStatus := "SQLite متصل است."
	if s.store == nil {
		storageStatus = "پایگاه داده تنظیم نشده است."
	} else if count, err := s.store.PendingDeliveryCount(r.Context()); err != nil {
		storageStatus = "خواندن اطلاعات صف با خطا روبه‌رو شد."
	} else {
		pending = count
	}
	tsetmcStatus := "در انتظار نخستین چرخهٔ دریافت."
	codalStatus := "در انتظار نخستین چرخهٔ دریافت."
	if status, err := collectorStatus(s.store, r); err == nil {
		tsetmcStatus = describeCollectorProvider(status.TSETMC)
		codalStatus = describeCollectorProvider(status.Codal)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	monitorRunning := s.monitor != nil && s.monitor.Running()
	monitorNotice := ""
	switch r.URL.Query().Get("monitor") {
	case "empty":
		monitorNotice = "ابتدا حداقل یک نماد به واچ‌لیست اضافه کنید."
	case "started":
		monitorNotice = "پایش TSETMC و کدال آغاز شد و پس از راه‌اندازی مجدد نیز فعال می‌ماند."
	case "stopped":
		monitorNotice = "درخواست توقف پایش ثبت شد."
	}
	_ = dashboardPage.Execute(w, dashboardPageData{
		Username: current.Username, PendingCount: pending, StorageStatus: storageStatus,
		TSETMCStatus: tsetmcStatus, CodalStatus: codalStatus,
		CSRFToken: current.CSRFToken, BasePath: s.basePath, MonitorRunning: monitorRunning,
		MonitorNotice: monitorNotice,
	})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func collectorStatus(store *storage.Store, r *http.Request) (collector.Status, error) {
	if store == nil {
		return collector.Status{}, errors.New("storage is not configured")
	}
	var status collector.Status
	found, err := store.GetState(r.Context(), collector.StatusStateKey, &status)
	if err != nil {
		return collector.Status{}, err
	}
	if !found {
		return status, nil
	}
	return status, nil
}

func describeCollectorProvider(status collector.ProviderStatus) string {
	if !status.Enabled {
		return "غیرفعال است."
	}
	if status.LastSuccessAt.IsZero() {
		if status.LastError != "" {
			return "هنوز دریافت موفقی ثبت نشده؛ آخرین خطا: " + status.LastError
		}
		return "در انتظار نخستین چرخهٔ دریافت."
	}
	details := "آخرین موفقیت: " + status.LastSuccessAt.Format("2006-01-02 15:04:05") +
		" | پیام جدید ذخیره‌شده: " + strconv.Itoa(status.LastInserted)
	if status.LastError != "" {
		details += " | خطا: " + status.LastError
	}
	return details
}
