package userbot

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

// normalizeTSETMCContent mirrors the Python user-bot's Unicode/content
// normalization before comparing TSETMC notices that may be reissued under
// a different external ID.
func normalizeTSETMCContent(value string) string {
	value = norm.NFKC.String(value)
	value = strings.NewReplacer(
		"ي", "ی",
		"ى", "ی",
		"ك", "ک",
		"\u200c", "",
		"\u200d", "",
		"\ufeff", "",
	).Replace(value)
	return strings.Join(strings.Fields(value), " ")
}
