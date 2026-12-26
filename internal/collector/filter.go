package collector

import (
	"strings"
	"unicode"
)

var persianTextFix = strings.NewReplacer(
	"ي", "ی", "ى", "ی", "ك", "ک",
	"‌", "", "‍", "",
	"٠", "0", "١", "1", "٢", "2", "٣", "3", "٤", "4",
	"٥", "5", "٦", "6", "٧", "7", "٨", "8", "٩", "9",
	"۰", "0", "۱", "1", "۲", "2", "۳", "3", "۴", "4",
	"۵", "5", "۶", "6", "۷", "7", "۸", "8", "۹", "9",
)

func normalizeKeywordText(value string) string {
	value = strings.ToLower(persianTextFix.Replace(strings.TrimSpace(value)))
	return strings.Join(strings.FieldsFunc(value, unicode.IsSpace), " ")
}

func parseKeywords(value string) []string {
	value = strings.ReplaceAll(value, "،", ",")
	value = strings.ReplaceAll(value, "؛", ",")
	parts := strings.Split(value, ",")
	keywords := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		keyword := normalizeKeywordText(part)
		if keyword == "" {
			continue
		}
		if _, exists := seen[keyword]; exists {
			continue
		}
		seen[keyword] = struct{}{}
		keywords = append(keywords, keyword)
	}
	return keywords
}

// matchesKeywords mirrors the legacy panel's OR semantics for include terms
// and its exclusion-first behavior. An empty include list allows all messages;
// any excluded term rejects the message.
func matchesKeywords(text, includeRaw, excludeRaw string) bool {
	normalized := normalizeKeywordText(text)
	includes := parseKeywords(includeRaw)
	excludes := parseKeywords(excludeRaw)

	if len(includes) > 0 {
		matched := false
		for _, keyword := range includes {
			if strings.Contains(normalized, keyword) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	for _, keyword := range excludes {
		if strings.Contains(normalized, keyword) {
			return false
		}
	}
	return true
}
