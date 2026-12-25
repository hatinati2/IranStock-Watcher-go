package httpapi

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/jalali"
	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

func (s *Server) codalTestPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}

	settings, err := s.store.Settings(r.Context())
	if err != nil {
		s.redirectCodalTest(w, r, "codal_test_error", "خواندن تنظیمات ناموفق بود.")
		return
	}
	watchlist, err := s.store.Watchlist(r.Context())
	if err != nil {
		s.redirectCodalTest(w, r, "codal_test_error", "خواندن واچ‌لیست ناموفق بود.")
		return
	}
	startDate, err := calendarInputDate(strings.TrimSpace(settings["start_date"]))
	if err != nil {
		s.redirectCodalTest(w, r, "codal_test_error", err.Error())
		return
	}
	jalaliCutoff, err := jalali.Parse(startDate)
	if err != nil {
		s.redirectCodalTest(w, r, "codal_test_error", "تاریخ شروع پایش معتبر نیست.")
		return
	}
	cutoff := jalaliCutoff.Gregorian()
	toDate := jalali.FromGregorian(time.Now()).ASCII()

	seen := make(map[string]struct{}, len(watchlist))
	summaries := make([]string, 0, len(watchlist))
	for _, item := range watchlist {
		symbol := strings.TrimSpace(item.Symbol)
		if symbol == "" {
			continue
		}
		if _, duplicate := seen[symbol]; duplicate {
			continue
		}
		seen[symbol] = struct{}{}

		result, fetchErr := s.codal.SearchFilingsRange(r.Context(), symbol, 1, startDate, toDate)
		if fetchErr != nil {
			s.redirectCodalTest(w, r, "codal_test_error", upstreamErrorMessage("کدال", fetchErr))
			return
		}
		eligible := 0
		for _, letter := range result.Letters {
			if marketdata.NormalizePersian(letter.Symbol) != marketdata.NormalizePersian(symbol) {
				continue
			}
			published, valid := jalali.ParsePublishedDate(codalTestPublishedAt(letter))
			if valid && !published.Before(cutoff) {
				eligible++
			}
		}
		summaries = append(summaries, symbol+": "+strconv.Itoa(eligible)+" گزارش واجد تاریخ")
	}
	if len(summaries) == 0 {
		summaries = append(summaries, "واچ‌لیست خالی است؛ نمادی برای بررسی وجود ندارد.")
	}
	s.redirectCodalTest(w, r, "codal_test_success", "آزمایش کدال انجام شد؛ "+strings.Join(summaries, " | "))
}

func codalTestPublishedAt(letter marketdata.CodalLetter) string {
	for _, value := range []string{
		strings.TrimSpace(letter.PublishDate),
		strings.TrimSpace(letter.SentDate),
		strings.TrimSpace(string(letter.PublishDateTimeGregorian)),
		strings.TrimSpace(string(letter.SentDateTimeGregorian)),
		strings.TrimSpace(string(letter.Published)),
		strings.TrimSpace(string(letter.Sent)),
	} {
		if value != "" {
			return value
		}
	}
	return ""
}

func (s *Server) redirectCodalTest(w http.ResponseWriter, r *http.Request, key, message string) {
	query := url.Values{}
	query.Set(key, message)
	http.Redirect(w, r, s.basePath+"/settings?"+query.Encode(), http.StatusSeeOther)
}
