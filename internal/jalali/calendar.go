package jalali

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var monthNames = [...]string{
	"فروردین", "اردیبهشت", "خرداد", "تیر", "مرداد", "شهریور",
	"مهر", "آبان", "آذر", "دی", "بهمن", "اسفند",
}

var persianDigits = strings.NewReplacer(
	"0", "۰", "1", "۱", "2", "۲", "3", "۳", "4", "۴",
	"5", "۵", "6", "۶", "7", "۷", "8", "۸", "9", "۹",
)
var asciiDigits = strings.NewReplacer(
	"۰", "0", "۱", "1", "۲", "2", "۳", "3", "۴", "4",
	"۵", "5", "۶", "6", "۷", "7", "۸", "8", "۹", "9",
	"٠", "0", "١", "1", "٢", "2", "٣", "3", "٤", "4",
	"٥", "5", "٦", "6", "٧", "7", "٨", "8", "٩", "9",
)

const (
	MinYear = 1200
	MaxYear = 1600
)

type Date struct {
	Year  int
	Month int
	Day   int
}

type Month struct {
	Year        int    `json:"year"`
	Month       int    `json:"month"`
	MonthTitle  string `json:"month_title"`
	MonthName   string `json:"month_name"`
	DaysInMonth int    `json:"days_in_month"`
	Cells       []*int `json:"cells"`
	TodayDay    int    `json:"today_day"`
}

func ASCIIDigits(value string) string {
	return asciiDigits.Replace(value)
}

func PersianDigits(value string) string {
	return persianDigits.Replace(value)
}

func MonthName(month int) string {
	if month < 1 || month > 12 {
		return ""
	}
	return monthNames[month-1]
}

func Parse(value string) (Date, error) {
	normalized := strings.TrimSpace(ASCIIDigits(value))
	parts := strings.Split(normalized, "/")
	if len(parts) != 3 || len(parts[0]) != 4 ||
		len(parts[1]) < 1 || len(parts[1]) > 2 ||
		len(parts[2]) < 1 || len(parts[2]) > 2 {
		return Date{}, errors.New("تاریخ باید شمسی و به شکل ۱۴۰۵/۰۹/۲۵ باشد.")
	}
	for _, part := range parts {
		for _, character := range part {
			if character < '0' || character > '9' {
				return Date{}, errors.New("اجزای تاریخ شمسی باید عدد باشند.")
			}
		}
	}
	year, errYear := strconv.Atoi(strings.TrimSpace(parts[0]))
	month, errMonth := strconv.Atoi(strings.TrimSpace(parts[1]))
	day, errDay := strconv.Atoi(strings.TrimSpace(parts[2]))
	if errYear != nil || errMonth != nil || errDay != nil {
		return Date{}, errors.New("اجزای تاریخ شمسی معتبر نیستند.")
	}
	result := Date{Year: year, Month: month, Day: day}
	if err := result.Validate(); err != nil {
		return Date{}, err
	}
	return result, nil
}

func (d Date) Validate() error {
	if d.Year < MinYear || d.Year > MaxYear {
		return fmt.Errorf("سال شمسی باید بین %d و %d باشد.", MinYear, MaxYear)
	}
	if d.Month < 1 || d.Month > 12 {
		return errors.New("ماه شمسی باید بین ۱ تا ۱۲ باشد.")
	}
	maxDay := DaysInMonth(d.Year, d.Month)
	if d.Day < 1 || d.Day > maxDay {
		return fmt.Errorf("روز این ماه شمسی باید بین ۱ تا %d باشد.", maxDay)
	}
	return nil
}

func (d Date) ASCII() string {
	return fmt.Sprintf("%04d/%02d/%02d", d.Year, d.Month, d.Day)
}

func (d Date) Persian() string {
	return PersianDigits(d.ASCII())
}

func (d Date) Gregorian() time.Time {
	return jalaliToGregorian(d.Year, d.Month, d.Day)
}

func FromGregorian(value time.Time) Date {
	return gregorianToJalali(value.Year(), int(value.Month()), value.Day())
}

// ParsePublishedDate accepts Gregorian date/time fields from TSETMC and Codal.
// Some Codal endpoints expose a Jalali YYYYMMDD date; those values are
// recognized and converted as well.
func ParsePublishedDate(value string) (time.Time, bool) {
	normalized := ASCIIDigits(value)
	digits := strings.Builder{}
	for _, r := range normalized {
		if unicode.IsDigit(r) {
			digits.WriteRune(r)
		}
		if digits.Len() >= 8 {
			break
		}
	}
	raw := digits.String()
	if len(raw) < 8 {
		return time.Time{}, false
	}
	year, errYear := strconv.Atoi(raw[:4])
	month, errMonth := strconv.Atoi(raw[4:6])
	day, errDay := strconv.Atoi(raw[6:8])
	if errYear != nil || errMonth != nil || errDay != nil {
		return time.Time{}, false
	}
	if year >= MinYear && year <= MaxYear {
		jDate := Date{Year: year, Month: month, Day: day}
		if jDate.Validate() != nil {
			return time.Time{}, false
		}
		return jDate.Gregorian(), true
	}
	if year < 1601 || month < 1 || month > 12 || day < 1 || day > 31 {
		return time.Time{}, false
	}
	date := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if date.Year() != year || int(date.Month()) != month || date.Day() != day {
		return time.Time{}, false
	}
	return date, true
}


var codalDateTimePattern = regexp.MustCompile(`(\d{4})[/.-](\d{1,2})[/.-](\d{1,2})(?:[ T]+(\d{1,2}):(\d{1,2})(?::(\d{1,2}))?)?`)

// FormatCodalDateTime mirrors the Python manager's codal_datetime_text:
// dates are stored as Jalali dates with Persian digits, and a supplied clock
// is preserved as HH:mm:ss without applying timezone conversion.
func FormatCodalDateTime(value string) string {
	raw := strings.TrimSpace(ASCIIDigits(value))
	if raw == "" {
		return ""
	}
	match := codalDateTimePattern.FindStringSubmatch(raw)
	if len(match) == 0 {
		if parsed, ok := ParsePublishedDate(raw); ok {
			return FromGregorian(parsed).Persian()
		}
		return PersianDigits(raw)
	}

	year, errYear := strconv.Atoi(match[1])
	month, errMonth := strconv.Atoi(match[2])
	day, errDay := strconv.Atoi(match[3])
	if errYear != nil || errMonth != nil || errDay != nil {
		return PersianDigits(raw)
	}

	var jalaliDate Date
	if year >= MinYear && year <= MaxYear {
		jalaliDate = Date{Year: year, Month: month, Day: day}
		if jalaliDate.Validate() != nil {
			return PersianDigits(raw)
		}
	} else {
		gregorianDate := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
		if gregorianDate.Year() != year || int(gregorianDate.Month()) != month || gregorianDate.Day() != day {
			return PersianDigits(raw)
		}
		jalaliDate = FromGregorian(gregorianDate)
	}

	result := jalaliDate.ASCII()
	if match[4] != "" && match[5] != "" {
		hour, errHour := strconv.Atoi(match[4])
		minute, errMinute := strconv.Atoi(match[5])
		second := 0
		var errSecond error
		if match[6] != "" {
			second, errSecond = strconv.Atoi(match[6])
		}
		if errHour != nil || errMinute != nil || errSecond != nil {
			return PersianDigits(raw)
		}
		result += fmt.Sprintf(" %02d:%02d:%02d", hour, minute, second)
	}
	return PersianDigits(result)
}

func DaysInMonth(year, month int) int {
	switch {
	case month >= 1 && month <= 6:
		return 31
	case month >= 7 && month <= 11:
		return 30
	case month == 12:
		first := jalaliToGregorian(year, 12, 1)
		next := jalaliToGregorian(year+1, 1, 1)
		return int(next.Sub(first).Hours() / 24)
	default:
		return 0
	}
}

// Calendar returns a Saturday-first month grid. Empty cells are JSON null,
// preserving the shape used by the legacy Persian dashboard calendar.
func Calendar(year, month int, today time.Time) (Month, error) {
	if year < MinYear || year > MaxYear || month < 1 || month > 12 {
		return Month{}, errors.New("سال یا ماه شمسی نامعتبر است.")
	}
	first := jalaliToGregorian(year, month, 1)
	days := DaysInMonth(year, month)
	leading := (int(first.Weekday()) + 1) % 7 // Saturday=0, Sunday=1, ..., Friday=6.
	cells := make([]*int, 0, 42)
	for i := 0; i < leading; i++ {
		cells = append(cells, nil)
	}
	for day := 1; day <= days; day++ {
		value := day
		cells = append(cells, &value)
	}
	for len(cells)%7 != 0 {
		cells = append(cells, nil)
	}
	todayJalali := FromGregorian(today)
	todayDay := 0
	if todayJalali.Year == year && todayJalali.Month == month {
		todayDay = todayJalali.Day
	}
	name := MonthName(month)
	return Month{
		Year: year, Month: month,
		MonthTitle: name + " " + PersianDigits(strconv.Itoa(year)),
		MonthName:  name, DaysInMonth: days, Cells: cells, TodayDay: todayDay,
	}, nil
}

func jalaliToGregorian(year, month, day int) time.Time {
	jy := year - 979
	jDayNo := 365*jy + (jy/33)*8 + ((jy%33 + 3) / 4)
	if month < 7 {
		jDayNo += (month - 1) * 31
	} else {
		jDayNo += 6*31 + (month-7)*30
	}
	gDayNo := jDayNo + day - 1 + 79

	gy := 1600 + 400*(gDayNo/146097)
	gDayNo %= 146097
	leap := true
	if gDayNo >= 36525 {
		gDayNo--
		gy += 100 * (gDayNo / 36524)
		gDayNo %= 36524
		if gDayNo >= 365 {
			gDayNo++
		} else {
			leap = false
		}
	}
	gy += 4 * (gDayNo / 1461)
	gDayNo %= 1461
	if gDayNo >= 366 {
		leap = false
		gDayNo--
		gy += gDayNo / 365
		gDayNo %= 365
	}

	gd := gDayNo + 1
	monthDays := [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	if leap {
		monthDays[1] = 29
	}
	gm := 1
	for _, days := range monthDays {
		if gd > days {
			gd -= days
			gm++
			continue
		}
		break
	}
	return time.Date(gy, time.Month(gm), gd, 0, 0, 0, 0, time.UTC)
}

func gregorianToJalali(year, month, day int) Date {
	gy := year - 1600
	gDayNo := 365*gy + (gy+3)/4 - (gy+99)/100 + (gy+399)/400
	monthDays := [...]int{0, 31, 59, 90, 120, 151, 181, 212, 243, 273, 304, 334}
	gDayNo += monthDays[month-1] + day - 1
	if month > 2 && isGregorianLeap(year) {
		gDayNo++
	}
	jDayNo := gDayNo - 79
	jNP := jDayNo / 12053
	jDayNo %= 12053
	jy := 979 + 33*jNP + 4*(jDayNo/1461)
	jDayNo %= 1461
	if jDayNo >= 366 {
		jy += (jDayNo - 1) / 365
		jDayNo = (jDayNo - 1) % 365
	}
	jm, jd := 1, 1
	if jDayNo < 186 {
		jm = 1 + jDayNo/31
		jd = 1 + jDayNo%31
	} else {
		jm = 7 + (jDayNo-186)/30
		jd = 1 + (jDayNo-186)%30
	}
	return Date{Year: jy, Month: jm, Day: jd}
}

func isGregorianLeap(year int) bool {
	return year%4 == 0 && (year%100 != 0 || year%400 == 0)
}
