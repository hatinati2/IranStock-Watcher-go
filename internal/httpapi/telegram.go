package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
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


const telegramPanelTestMessage = "✅ اتصال آزمایشی پنل وب دیده‌بان بورس برقرار شد."

// telegramTestDestinations matches Python destinations(settings): the personal
// chat always receives the test; dedicated source channels replace the legacy
// shared channel as soon as either dedicated channel is configured.
func telegramTestDestinations(settings map[string]string) []string {
	destinations := make([]string, 0, 3)
	seen := make(map[string]struct{}, 3)
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		destinations = append(destinations, value)
	}

	add(settings["telegram_chat_id"])
	tsetmc := strings.TrimSpace(settings["telegram_tsetmc_channel_id"])
	codal := strings.TrimSpace(settings["telegram_codal_channel_id"])
	if tsetmc != "" || codal != "" {
		add(tsetmc)
		add(codal)
	} else {
		add(settings["telegram_channel_id"])
	}
	return destinations
}

func (s *Server) telegramSendTestPOST(w http.ResponseWriter, r *http.Request) {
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

	targets := telegramTestDestinations(values)
	if len(targets) == 0 {
		s.renderSettings(w, current.Username, current.CSRFToken, values, "", false, "",
			"آزمایش تلگرام ناموفق بود: Chat ID یا آیدی کانال وارد نشده است.", http.StatusOK)
		return
	}

	token := strings.TrimSpace(values["telegram_token"])
	if token == "" {
		s.renderSettings(w, current.Username, current.CSRFToken, values, "", false, "",
			"آزمایش تلگرام ناموفق بود: توکن ربات وارد نشده است.", http.StatusOK)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	failures := make([]string, len(targets))
	var workers sync.WaitGroup
	for index, target := range targets {
		workers.Add(1)
		go func(index int, destination string) {
			defer workers.Done()
			if err := s.telegramClient.SendTextMessage(ctx, token, "telegram:"+destination, telegramPanelTestMessage); err != nil {
				failures[index] = fmt.Sprintf("%s: %v", destination, err)
			}
		}(index, target)
	}
	workers.Wait()

	failed := make([]string, 0, len(failures))
	for _, failure := range failures {
		if failure != "" {
			failed = append(failed, failure)
		}
	}
	if len(failed) > 0 {
		message := "آزمایش تلگرام ناموفق بود: " + strings.Join(failed, "؛ ")
		if len([]rune(message)) > 1200 {
			message = string([]rune(message)[:1200])
		}
		s.renderSettings(w, current.Username, current.CSRFToken, values, "", false, "", message, http.StatusOK)
		return
	}

	s.renderSettings(w, current.Username, current.CSRFToken, values, "", false,
		"پیام آزمایشی به همه مقصدهای تنظیم‌شده ارسال شد.", "", http.StatusOK)
}
