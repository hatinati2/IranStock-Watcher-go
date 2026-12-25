package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Server) telegramTestPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}

	values, err := s.store.Settings(r.Context())
	if err != nil {
		http.Error(w, "خواندن تنظیمات ناموفق بود.", http.StatusInternalServerError)
		return
	}
	token := strings.TrimSpace(values["telegram_token"])
	if token == "" {
		s.renderSettings(w, current.Username, current.CSRFToken, values, "", false, "",
			"ابتدا توکن ربات را در تنظیمات ذخیره کنید.", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	bot, err := s.telegramClient.GetMe(ctx, token)
	if err != nil {
		s.renderSettings(w, current.Username, current.CSRFToken, values, "", false, "",
			"بررسی اتصال ناموفق بود: "+err.Error(), http.StatusOK)
		return
	}

	identity := strings.TrimSpace(bot.FirstName)
	if bot.Username != "" {
		if identity != "" {
			identity += " "
		}
		identity += "(@" + bot.Username + ")"
	}
	if identity == "" {
		identity = "ربات با شناسه " + strconv.FormatInt(bot.ID, 10)
	}
	s.renderSettings(w, current.Username, current.CSRFToken, values, "", false,
		"اتصال برقرار شد؛ توکن معتبر است: "+identity, "", http.StatusOK)
}
