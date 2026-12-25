package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/backuptelegram"
	"github.com/hatinati2/IranStock-Watcher-go/internal/compatbackup"
)

const maxBackupUpload = compatbackup.MaxBackupBytes + (1 << 20)

var restoreStageIDPattern = regexp.MustCompile(`^restore-[A-Za-z0-9_-]{6,64}$`)

type backupPageData struct {
	BasePath      string
	CSRFToken     string
	Error         string
	Notice        string
	StageID       string
	StageDir      string
	CreatedAt     string
	AppVersion    string
	HasUserBot    bool
	HasUserConfig bool
	Telegram      backuptelegram.Summary
}

type restorePlanView struct {
	SourceCreatedAt   string          `json:"source_created_at"`
	SourceAppVersion  string          `json:"source_app_version"`
	SourceContains    map[string]bool `json:"source_contains"`
	HasUserBotConfig  bool            `json:"has_user_bot_config"`
	LiveFilesReplaced bool            `json:"live_files_replaced"`
}

var backupPage = template.Must(template.New("backup").Parse(`<!doctype html>
<html lang="fa" dir="rtl"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex,nofollow"><title>پشتیبان‌گیری و انتقال بین Python و Go</title>
<style>body{font-family:Tahoma,Arial;background:#f3f6fa;color:#17263d;margin:0}header,main{max-width:980px;margin:auto;padding:20px}header{display:flex;justify-content:space-between;gap:14px;flex-wrap:wrap;background:white}nav{display:flex;gap:12px;flex-wrap:wrap}a{color:#1f4d86}.card{background:white;border:1px solid #e0e6ee;border-radius:12px;padding:20px;margin-top:14px}.msg{padding:10px;margin:10px 0;border-radius:8px}.ok{background:#e8f7ee;color:#17663a}.err{background:#fff0f0;color:#9e2525}.warn{background:#fff7e6;border:1px solid #ecd7a8;border-radius:9px;padding:12px;line-height:1.9}.muted{color:#77869a;font-size:12px;line-height:1.9}input[type=file]{display:block;max-width:100%;margin:12px 0}button,.download{display:inline-block;padding:10px 18px;border:0;border-radius:8px;background:#1f4d86;color:#fff;text-decoration:none;font:inherit;cursor:pointer}.download.secondary{background:#52637a}.path{direction:ltr;unicode-bidi:embed;overflow-wrap:anywhere;font-family:monospace;font-size:12px;background:#f5f7fa;padding:9px;border-radius:7px}.actions{display:flex;gap:10px;flex-wrap:wrap}</style>
<header><strong>پشتیبان‌گیری و انتقال بین Python و Go</strong><nav><a href="{{.BasePath}}/">داشبورد</a><a href="{{.BasePath}}/settings">تنظیمات</a><a href="{{.BasePath}}/alerts">هشدارها</a><a href="{{.BasePath}}/messages">پیام‌ها</a></nav><form method="post" action="{{.BasePath}}/logout"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button>خروج</button></form></header>
<main>
{{if .Error}}<div class="msg err">{{.Error}}</div>{{end}}{{if .Notice}}<div class="msg ok">{{.Notice}}</div>{{end}}
<section class="card"><h3>خروجی مشترک Python و Go</h3><p>این خروجی با قالب ZIP نسخهٔ ۱ پروژهٔ Python سازگار است و در برگشت به Python از مسیر بازیابی Full Backup همان نسخه قابل استفاده خواهد بود.</p><p>فایل شامل دیتابیس مدیر، تنظیمات ورود و پنل، دیتابیس همراه ربات کاربران و در صورت وجود فایل تنظیمات آن است. Go ربات کاربران Python را اجرا نمی‌کند، اما اطلاعاتش را برای بازگشت به Python حفظ می‌کند.</p><div class="actions"><a class="download" href="{{.BasePath}}/backup/export">ساخت و دریافت بک‌آپ کامل سازگار با Python</a></div></section>
<section class="card"><h3>ورود بک‌آپ Python یا Go به این نسخهٔ Go</h3><p>فایل ZIP خروجی Full Backup نسخهٔ Python یا بک‌آپ مشترک Go را انتخاب کنید. پیش از staging، ساختار ZIP، manifest، checksum و سلامت هر دو دیتابیس بررسی می‌شوند.</p><form method="post" enctype="multipart/form-data" action="{{.BasePath}}/backup/import"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><input type="file" name="backup_file" accept=".zip,application/zip" required><button type="submit">اعتبارسنجی و آماده‌سازی بازیابی</button></form><p class="muted">حداکثر اندازهٔ فایل ۲۵۶ مگابایت است. این عملیات فقط فایل‌های بازیابی را در پوشهٔ staging می‌سازد و دیتابیس زنده یا فایل تنظیمات فعال را تغییر نمی‌دهد.</p></section>
{{if .StageID}}<section class="card"><h3>بستهٔ بازیابی آماده است</h3><div class="msg ok">ساختار بک‌آپ و هر دو دیتابیس بررسی شدند؛ فایل‌های مقصد آمادهٔ اعمال آفلاین هستند.</div><p>شناسهٔ staging: <code>{{.StageID}}</code></p><p>نسخهٔ مبدأ: {{if .AppVersion}}{{.AppVersion}}{{else}}ثبت نشده{{end}}</p><p>زمان بک‌آپ: {{.CreatedAt}}</p><p>دیتابیس همراه ربات کاربران نیز حفظ شده است. این نسخهٔ Go آن ربات را اجرا نمی‌کند؛ اما بستهٔ بعدی Go→Python آن را دوباره داخل ZIP قرار می‌دهد.</p><p class="warn">برای اعمال، سرویس Go باید متوقف شود. اسکریپت زیر ابتدا از فایل‌های مقصد فعلی نسخهٔ بازگشت محلی می‌گیرد، سپس دیتابیس‌ها و فایل تنظیمات Go را جایگزین و سرویس را راه‌اندازی می‌کند. قبل از اجرا، مسیرها و محتوای اسکریپت را بررسی کنید. هیچ اسکریپتی به‌صورت خودکار از پنل اجرا نمی‌شود.</p><p class="path">{{.StageDir}}</p><div class="actions"><a class="download secondary" href="{{.BasePath}}/backup/restore-script?id={{.StageID}}">دریافت اسکریپت اعمال بازیابی</a></div>{{if .HasUserConfig}}<p class="muted">فایل تنظیمات ربات کاربران Python هم در staging قرار دارد.</p>{{else}}<p class="muted">بک‌آپ مبدأ فایل تنظیمات ربات کاربران نداشت؛ در staging یک فایل پایه فقط با مسیر دیتابیس ساخته می‌شود. توکن و کانال از مبدأ موجود نیستند و برای فعال‌کردن ربات در Python باید جداگانه تنظیم شوند.</p>{{end}}</section>{{end}}
<section class="card"><h3>نکات مهم سازگاری و امنیت</h3><ul><li>دیتابیس مدیر Python و Go از نظر جداول پایهٔ تنظیمات، واچ‌لیست، state، پیام‌ها و صف تحویل مشترک هستند؛ هنگام واردکردن، ارسال‌های معوق به وضعیت skipped تبدیل می‌شوند تا پیام قدیمی ناخواسته دوباره ارسال نشود.</li><li>پس از بازیابی Python، وضعیت عضویت کاربران ربات دوباره نیازمند بررسی خواهد بود؛ صف‌های ارسال معوق و state موقت کاربران برای جلوگیری از ارسال یا اجرای تکراری پاک/غیرفعال می‌شوند.</li><li>ZIP مشترک رمزنگاری نشده است و حاوی هش رمز مدیر، SESSION_SECRET، توکن‌های تلگرام و داده‌های کاربران می‌تواند باشد. فایل را مثل یک فایل محرمانه نگهداری کنید و پس از انتقال امن، نسخه‌های اضافی را حذف کنید.</li><li>این سازگاری برای دیتابیس‌های مدیر و user-bot در قالب Full Backup نسخهٔ ۱ است؛ وضعیت سرویس‌ها، فایل اجرایی، محیط Python، وابستگی‌ها و مجوزهای سیستم‌عامل داخل ZIP نیستند.</li></ul></section>

<section class="card"><h3>ارسال زمان‌بندی‌شدهٔ بک‌آپ کامل به تلگرام</h3>
<p>این بخش از رباتی مستقل برای ارسال ZIP کامل استفاده می‌کند. فایل تنظیمات ربات جدا از ZIP ذخیره می‌شود و توکن دوباره در صفحه نمایش داده نمی‌شود.</p>
<form method="post" action="{{.BasePath}}/full-backup/telegram/save">
<input type="hidden" name="csrf" value="{{.CSRFToken}}">
<label>توکن ربات اختصاصی بک‌آپ</label>
<input type="password" name="bot_token" autocomplete="new-password" placeholder="{{if .Telegram.TokenSaved}}توکن قبلی ذخیره شده؛ برای تغییر، توکن جدید را وارد کنید{{else}}توکن دریافتی از BotFather{{end}}">
<label>شناسهٔ کانال مقصد</label>
<input name="channel_id" value="{{.Telegram.ChannelID}}" placeholder="@ChannelUsername، -100... یا لینک پست خصوصی t.me/c/.../..." dir="ltr">
<p class="muted">لینک پست خصوصی مانند https://t.me/c/1234567890/8080 به شناسهٔ عددی کانال تبدیل می‌شود؛ لینک دعوت t.me/+... به‌تنهایی کافی نیست.</p>
<label>فاصلهٔ ارسال (دقیقه)</label>
<input type="number" name="interval_minutes" min="15" max="10080" value="{{if .Telegram.IntervalMinutes}}{{.Telegram.IntervalMinutes}}{{else}}60{{end}}" required>
<label><input type="checkbox" name="enabled" value="on" {{if .Telegram.Enabled}}checked{{end}}> فعال‌سازی ارسال خودکار</label>
{{if .Telegram.TokenSaved}}<label><input type="checkbox" name="clear_token" value="on"> حذف توکن ذخیره‌شده</label>{{end}}
<button type="submit">ذخیره تنظیمات ربات بک‌آپ</button>
</form>
<div class="muted">
<p>وضعیت زمان‌بندی: {{if .Telegram.Enabled}}فعال{{else}}غیرفعال{{end}}</p>
<p>آخرین ارسال موفق: {{if .Telegram.LastSentAt}}{{.Telegram.LastSentAt}}{{else}}هنوز ارسال نشده{{end}}</p>
<p>ارسال بعدی: {{if .Telegram.NextRun}}{{.Telegram.NextRun}}{{else}}پس از فعال‌سازی زمان‌بندی{{end}}</p>
{{if .Telegram.Queued}}<p>درخواست دستی: در صف ارسال</p>{{end}}
{{if .Telegram.LastError}}<p class="err">آخرین خطای ارسال: {{.Telegram.LastError}}</p>{{end}}
</div>
<div class="actions">
<form method="post" action="{{.BasePath}}/full-backup/telegram/test"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button type="submit">آزمایش ربات و کانال</button></form>
<form method="post" action="{{.BasePath}}/full-backup/telegram/send-now"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button type="submit">ارسال بک‌آپ همین حالا</button></form>
</div>
<p class="muted">برای آزمایش، ربات باید در کانال مدیر و مجاز به انتشار باشد. ارسال مستقیم از طریق HTTPS به Telegram Bot API انجام می‌شود؛ قابلیت پراکسی و تونل در این پیاده‌سازی وجود ندارد. سقف اندازهٔ فایل برای ارسال ۵۰ مگابایت است.</p>
</section>

</main></html>`))

func (s *Server) backupGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	data := backupPageData{BasePath: s.basePath, CSRFToken: current.CSRFToken}
	if s.backupTelegram != nil {
		summary, err := s.backupTelegram.Summary(r.Context())
		if err != nil {
			data.Error = err.Error()
		} else {
			data.Telegram = summary
		}
	}
	switch r.URL.Query().Get("telegram") {
	case "saved":
		data.Notice = "تنظیمات ربات بک‌آپ ذخیره شد؛ زمان‌بندی از فاصلهٔ انتخاب‌شده ادامه پیدا می‌کند."
	case "tested":
		data.Notice = "ربات اختصاصی بک‌آپ به کانال دسترسی دارد و پیام آزمایشی ارسال شد."
	case "queued":
		data.Notice = "درخواست ارسال فوری بک‌آپ ثبت شد؛ نتیجه در وضعیت همین بخش نمایش داده می‌شود."
	}
	if r.URL.Query().Get("staged") == "1" {
		data.Notice = "بستهٔ بازیابی با موفقیت اعتبارسنجی و در staging آماده شد."
	}
	stageID := strings.TrimSpace(r.URL.Query().Get("stage"))
	if stageID != "" && restoreStageIDPattern.MatchString(stageID) {
		stageDir := filepath.Join(s.backupConfig.RestoreRoot, stageID)
		info, err := os.Lstat(stageDir)
		if err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			planPath := filepath.Join(stageDir, "restore-plan.json")
			planInfo, planErr := os.Lstat(planPath)
			if planErr == nil && planInfo.Mode().IsRegular() && planInfo.Mode()&os.ModeSymlink == 0 {
				raw, readErr := os.ReadFile(planPath)
				var plan restorePlanView
				if readErr == nil && json.Unmarshal(raw, &plan) == nil {
					data.StageID = stageID
					data.StageDir = stageDir
					data.CreatedAt = plan.SourceCreatedAt
					data.AppVersion = plan.SourceAppVersion
					data.HasUserBot = plan.SourceContains["user_bot_database"]
					data.HasUserConfig = plan.HasUserBotConfig
				}
			}
		}
	}
	s.renderBackup(w, data, http.StatusOK)
}

func (s *Server) backupExportGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	raw, err := compatbackup.CreatePythonCompatibleBackup(ctx, s.store, s.backupConfig)
	if err != nil {
		s.renderBackup(w, backupPageData{
			BasePath: s.basePath, CSRFToken: current.CSRFToken,
			Error: "ساخت بک‌آپ سازگار با Python ناموفق بود: " + err.Error(),
		}, http.StatusInternalServerError)
		return
	}
	filename := "iranstock-full-instance-" + time.Now().UTC().Format("20060102T150405Z") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Content-Length", fmt.Sprint(len(raw)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(raw)
}

func (s *Server) backupImportPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBackupUpload)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		s.renderBackup(w, backupPageData{
			BasePath: s.basePath, CSRFToken: current.CSRFToken,
			Error: "فرم یا فایل بارگذاری‌شده معتبر نیست یا از سقف ۲۵۶ مگابایت بیشتر است.",
		}, http.StatusBadRequest)
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, header, err := r.FormFile("backup_file")
	if err != nil {
		s.renderBackup(w, backupPageData{
			BasePath: s.basePath, CSRFToken: current.CSRFToken,
			Error: "فایل ZIP بک‌آپ انتخاب نشده است.",
		}, http.StatusBadRequest)
		return
	}
	defer file.Close()
	if header.Size > compatbackup.MaxBackupBytes {
		s.renderBackup(w, backupPageData{
			BasePath: s.basePath, CSRFToken: current.CSRFToken,
			Error: "حجم فایل بک‌آپ از ۲۵۶ مگابایت بیشتر است.",
		}, http.StatusBadRequest)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(file, compatbackup.MaxBackupBytes+1))
	if err != nil || len(raw) > compatbackup.MaxBackupBytes {
		s.renderBackup(w, backupPageData{
			BasePath: s.basePath, CSRFToken: current.CSRFToken,
			Error: "خواندن فایل بک‌آپ ناموفق بود یا اندازهٔ فایل از حد مجاز بیشتر است.",
		}, http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	result, err := compatbackup.StagePythonBackup(ctx, raw, s.backupConfig)
	if err != nil {
		s.renderBackup(w, backupPageData{
			BasePath: s.basePath, CSRFToken: current.CSRFToken,
			Error: "اعتبارسنجی یا آماده‌سازی بازیابی ناموفق بود: " + err.Error(),
		}, http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, s.basePath+"/backup?staged=1&stage="+result.StageID, http.StatusSeeOther)
}

func (s *Server) backupRestoreScriptGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	stageID := strings.TrimSpace(r.URL.Query().Get("id"))
	if !restoreStageIDPattern.MatchString(stageID) {
		http.Error(w, "شناسهٔ staging نامعتبر است.", http.StatusBadRequest)
		return
	}
	stageDir := filepath.Join(s.backupConfig.RestoreRoot, stageID)
	if filepath.Dir(stageDir) != filepath.Clean(s.backupConfig.RestoreRoot) {
		http.Error(w, "مسیر staging نامعتبر است.", http.StatusBadRequest)
		return
	}
	path := filepath.Join(stageDir, "apply-restore.sh")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > 64<<10 {
		http.Error(w, "اسکریپت بازیابی معتبر یا موجود نیست.", http.StatusNotFound)
		return
	}
	body, err := os.ReadFile(path)
	if err != nil {
		http.Error(w, "خواندن اسکریپت بازیابی ناموفق بود.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=apply-restore.sh")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(body)
}

func (s *Server) renderBackup(w http.ResponseWriter, data backupPageData, status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = backupPage.Execute(w, data)
}
