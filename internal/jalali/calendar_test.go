package jalali

import (
	"testing"
	"time"
)

func TestParseAndGregorianRoundTrip(t *testing.T) {
	tests := []struct {
		input string
		want  time.Time
	}{
		{input: "1405/09/25", want: time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)},
		{input: "۱۴۰۵/۰۹/۲۵", want: time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)},
		{input: "١٤٠٥/٠٩/٢٥", want: time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)},
		{input: "1403/01/01", want: time.Date(2024, 3, 20, 0, 0, 0, 0, time.UTC)},
		{input: "1404/01/01", want: time.Date(2025, 3, 21, 0, 0, 0, 0, time.UTC)},
		{input: "1399/12/30", want: time.Date(2021, 3, 20, 0, 0, 0, 0, time.UTC)},
	}
	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			parsed, err := Parse(test.input)
			if err != nil {
				t.Fatal(err)
			}
			if got := parsed.Gregorian(); !got.Equal(test.want) {
				t.Fatalf("Gregorian() = %s, want %s", got.Format(time.DateOnly), test.want.Format(time.DateOnly))
			}
			roundTrip := FromGregorian(test.want)
			if roundTrip != parsed {
				t.Fatalf("round trip = %#v, want %#v", roundTrip, parsed)
			}
		})
	}
}

func TestParseRejectsInvalidDates(t *testing.T) {
	for _, value := range []string{
		"", "1405-09-25", "1405/13/01", "1405/09/00",
		"1405/09/31", "1400/12/30", "1199/01/01", "1601/01/01",
	} {
		if _, err := Parse(value); err == nil {
			t.Errorf("Parse(%q) unexpectedly succeeded", value)
		}
	}
}

func TestCalendarMonthGridMatchesPersianSaturdayFirstLayout(t *testing.T) {
	month, err := Calendar(1405, 9, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if month.MonthName != "آذر" || month.DaysInMonth != 30 || month.MonthTitle != "آذر ۱۴۰۵" {
		t.Fatalf("unexpected month: %#v", month)
	}
	if month.Cells[0] != nil || month.Cells[1] == nil || *month.Cells[1] != 1 {
		t.Fatalf("month should begin on Sunday after one empty Saturday: %#v", month.Cells[:3])
	}
	if month.TodayDay != 0 {
		t.Fatalf("today day = %d, want 0 for different Jalali month", month.TodayDay)
	}
	december, err := Calendar(1405, 10, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if december.TodayDay != 4 {
		t.Fatalf("today day = %d, want 4 (1405/10/04)", december.TodayDay)
	}
}

func TestParsePublishedDateSupportsGregorianAndJalaliUpstreamValues(t *testing.T) {
	tests := []struct {
		input string
		want  time.Time
	}{
		{"20261225", time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)},
		{"2026-12-25T09:30:00", time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)},
		{"۱۴۰۵/۰۹/۲۵", time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)},
	}
	for _, test := range tests {
		got, ok := ParsePublishedDate(test.input)
		if !ok || !got.Equal(test.want) {
			t.Errorf("ParsePublishedDate(%q) = %s, %v; want %s", test.input, got, ok, test.want)
		}
	}
}
