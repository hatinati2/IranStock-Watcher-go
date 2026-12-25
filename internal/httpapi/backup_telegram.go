package httpapi

import (
	"context"
	"net/http"
	"time"
)

func (s *Server) backupTelegramSavePOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.backupTelegram == nil {
		http.Error(w, "سرویس ربات بک‌آپ در دسترس نیست.", http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderBackupTelegramError(w, r, current.CSRFToken, "فرم تنظیمات ربات بک‌آپ معتبر نیست.")
		return
	}
	if err := s.backupTelegram.Save(r.Form); err != nil {
		s.renderBackupTelegramError(w, r, current.CSRFToken, err.Error())
		return
	}
	http.Redirect(w, r, s.basePath+"/backup?telegram=saved", http.StatusSeeOther)
}

func (s *Server) backupTelegramTestPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.backupTelegram == nil {
		http.Error(w, "سرویس ربات بک‌آپ در دسترس نیست.", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.backupTelegram.Verify(ctx); err != nil {
		s.renderBackupTelegramError(w, r, current.CSRFToken, "آزمایش ربات بک‌آپ ناموفق بود: "+err.Error())
		return
	}
	http.Redirect(w, r, s.basePath+"/backup?telegram=tested", http.StatusSeeOther)
}

func (s *Server) backupTelegramSendNowPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.backupTelegram == nil {
		http.Error(w, "سرویس ربات بک‌آپ در دسترس نیست.", http.StatusServiceUnavailable)
		return
	}
	if err := s.backupTelegram.Queue(r.Context()); err != nil {
		s.renderBackupTelegramError(w, r, current.CSRFToken, err.Error())
		return
	}
	http.Redirect(w, r, s.basePath+"/backup?telegram=queued", http.StatusSeeOther)
}

func (s *Server) renderBackupTelegramError(w http.ResponseWriter, r *http.Request, csrf, message string) {
	data := backupPageData{BasePath: s.basePath, CSRFToken: csrf, Error: message}
	if s.backupTelegram != nil {
		summary, err := s.backupTelegram.Summary(r.Context())
		if err == nil {
			data.Telegram = summary
		}
	}
	s.renderBackup(w, data, http.StatusBadRequest)
}
