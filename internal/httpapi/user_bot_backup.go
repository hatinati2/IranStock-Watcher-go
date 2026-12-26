package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/userbot"
)

const userBotBackupUploadLimit int64 = userbot.MaxUserBotBackupBytes + (64 << 10)

func (s *Server) userBotBackupGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.userBot == nil {
		http.Error(w, "مدیریت ربات کاربران پیکربندی نشده است.", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	payload, err := s.userBot.ExportMembersBackup(ctx)
	if err != nil {
		http.Error(w, "ساخت فایل پشتیبان کاربران ربات ناموفق بود؛ وضعیت دیتابیس مستقل ربات را بررسی کن.", http.StatusInternalServerError)
		return
	}
	filename := "iranstock-userbot-members-" + time.Now().Format("20060102-150405") + ".json"
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Cache-Control", "no-store, private")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func (s *Server) userBotRestorePOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.userBot == nil {
		http.Error(w, "مدیریت ربات کاربران پیکربندی نشده است.", http.StatusServiceUnavailable)
		return
	}
	if s.userBot.Status(r.Context()).Active {
		s.renderUserBotRestoreError(w, r, current.CSRFToken, "برای جلوگیری از تداخل با صف و پردازش ربات، ابتدا سرویس را متوقف کن.", http.StatusConflict)
		return
	}
	file, header, err := r.FormFile("backup_file")
	if err != nil {
		s.renderUserBotRestoreError(w, r, current.CSRFToken, "ابتدا فایل پشتیبان JSON را انتخاب کن.", http.StatusBadRequest)
		return
	}
	defer file.Close()
	if strings.ToLower(filepath.Ext(header.Filename)) != ".json" {
		s.renderUserBotRestoreError(w, r, current.CSRFToken, "فقط فایل پشتیبان با پسوند JSON پذیرفته می‌شود.", http.StatusBadRequest)
		return
	}
	rawBackup, err := io.ReadAll(io.LimitReader(file, userbot.MaxUserBotBackupBytes+1))
	if err != nil {
		s.renderUserBotRestoreError(w, r, current.CSRFToken, "خواندن فایل پشتیبان ناموفق بود.", http.StatusBadRequest)
		return
	}
	if len(rawBackup) > userbot.MaxUserBotBackupBytes {
		s.renderUserBotRestoreError(w, r, current.CSRFToken, "حجم فایل پشتیبان از حد مجاز ۱۰ مگابایت بیشتر است.", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, err := s.userBot.RestoreMembersBackup(ctx, rawBackup)
	if err != nil {
		message := "بازیابی اطلاعات کاربران ناموفق بود؛ فایل و دیتابیس مقصد را بررسی کن."
		var backupErr *userbot.UserBotBackupError
		if errors.As(err, &backupErr) {
			message = backupErr.Error()
		} else if strings.Contains(err.Error(), "ابتدا سرویس را متوقف کن") {
			message = err.Error()
		} else if strings.Contains(err.Error(), "دیتابیس ربات کاربران") {
			message = err.Error()
		}
		s.renderUserBotRestoreError(w, r, current.CSRFToken, message, http.StatusBadRequest)
		return
	}
	location := fmt.Sprintf("%s/user-bot/settings?result=restored&users=%d&symbols=%d", s.basePath, result.Users, result.Symbols)
	http.Redirect(w, r, location, http.StatusSeeOther)
}

func (s *Server) renderUserBotRestoreError(w http.ResponseWriter, r *http.Request, csrfToken, message string, status int) {
	overview, overviewErr := s.userBot.AdminOverview(r.Context())
	data := userBotPageData{
		BasePath:  s.basePath,
		CSRFToken: csrfToken,
		Status:    s.userBot.Status(r.Context()),
		Error:     message,
	}
	applyUserBotAdminOverview(&data, overview)
	if overviewErr != nil {
		data.Error += " خواندن آمار فعلی نیز ناموفق بود."
	}
	renderUserBotPage(w, data, status)
}
