package httpapi

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/jalali"
)

type calendarDayView struct {
	Day       int
	Text      string
	URL       string
	Empty     bool
	Today     bool
	Selected  bool
	Friday    bool
}

type settingsCalendarView struct {
	Title      string
	Weekdays   []string
	Days       []calendarDayView
	PrevURL    string
	NextURL    string
	StartDate  string
}

var jalaliWeekdays = []string{
	"شنبه", "یکشنبه", "دوشنبه", "سه‌شنبه", "چهارشنبه", "پنجشنبه", "جمعه",
}

func buildSettingsCalendar(basePath string, selected jalali.Date, year, month int, today time.Time) (settingsCalendarView, error) {
	grid, err := jalali.Calendar(year, month, today)
	if err != nil {
		return settingsCalendarView{}, err
	}
	view := settingsCalendarView{
		Title: grid.MonthTitle, Weekdays: jalaliWeekdays, StartDate: selected.ASCII(),
		Days: make([]calendarDayView, 0, len(grid.Cells)),
	}
	for _, day := range grid.Cells {
		if day == nil {
			view.Days = append(view.Days, calendarDayView{Empty: true})
			continue
		}
		date := jalali.Date{Year: year, Month: month, Day: *day}
		view.Days = append(view.Days, calendarDayView{
			Day: *day, Text: jalali.PersianDigits(strconv.Itoa(*day)),
			URL: calendarURL(basePath, date, year, month),
			Today: *day == grid.TodayDay,
			Selected: date == selected,
			Friday: len(view.Days)%7 == 6,
		})
	}
	if year > jalali.MinYear || (year == jalali.MinYear && month > 1) {
		prevYear, prevMonth := year, month-1
		if prevMonth == 0 {
			prevYear--
			prevMonth = 12
		}
		view.PrevURL = calendarURL(basePath, selected, prevYear, prevMonth)
	}
	if year < jalali.MaxYear || (year == jalali.MaxYear && month < 12) {
		nextYear, nextMonth := year, month+1
		if nextMonth == 13 {
			nextYear++
			nextMonth = 1
		}
		view.NextURL = calendarURL(basePath, selected, nextYear, nextMonth)
	}
	return view, nil
}

func calendarURL(basePath string, selected jalali.Date, year, month int) string {
	query := url.Values{}
	query.Set("date", selected.ASCII())
	query.Set("year", strconv.Itoa(year))
	query.Set("month", strconv.Itoa(month))
	return basePath + "/settings?" + query.Encode()
}

func (s *Server) jalaliCalendarGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	year, yearErr := strconv.Atoi(r.URL.Query().Get("year"))
	month, monthErr := strconv.Atoi(r.URL.Query().Get("month"))
	if yearErr != nil || monthErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "سال و ماه شمسی نامعتبر است."})
		return
	}
	grid, err := jalali.Calendar(year, month, time.Now())
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, grid)
}

func selectedCalendarDate(raw string, fallback time.Time) jalali.Date {
	if parsed, err := jalali.Parse(raw); err == nil {
		return parsed
	}
	return jalali.FromGregorian(fallback)
}

func calendarInputDate(raw string) (string, error) {
	if raw == "" {
		return jalali.FromGregorian(time.Now()).ASCII(), nil
	}
	parsed, err := jalali.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("تاریخ شروع شمسی معتبر نیست: %w", err)
	}
	return parsed.ASCII(), nil
}
