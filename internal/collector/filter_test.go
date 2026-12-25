package collector

import "testing"

func TestMatchesKeywords(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		include   string
		exclude   string
		wantMatch bool
	}{
		{name: "empty filters allow", text: "توقف نماد فولاد", wantMatch: true},
		{name: "one of include terms", text: "گزارش افزایش سرمایه فولاد", include: "مجمع, افزایش سرمایه", wantMatch: true},
		{name: "no include match", text: "گزارش فعالیت ماهانه", include: "افزایش سرمایه, مجمع", wantMatch: false},
		{name: "exclude takes precedence", text: "مجمع افزایش سرمایه", include: "مجمع", exclude: "لغو, افزایش سرمایه", wantMatch: false},
		{name: "exclude match", text: "تعلیق نماد", exclude: "تعلیق", wantMatch: false},
		{name: "Arabic and Persian letters normalize", text: "افزايش سرمايه شركت", include: "افزایش سرمایه, شرکت", wantMatch: true},
		{name: "Persian punctuation separators", text: "گزارش مجمع", include: "افزایش سرمایه، مجمع؛ توقف", wantMatch: true},
		{name: "empty entries ignored", text: "گزارش مجمع", include: ", , مجمع ,,", wantMatch: true},
		{name: "case insensitive latin matching", text: "EARNINGS REPORT", include: "earnings", wantMatch: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := matchesKeywords(test.text, test.include, test.exclude); got != test.wantMatch {
				t.Fatalf("matchesKeywords()=%v want %v", got, test.wantMatch)
			}
		})
	}
}
