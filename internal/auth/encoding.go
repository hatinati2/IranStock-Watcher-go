package auth

import "encoding/base64"

func encodeRawURL(value []byte) string {
	return base64.RawURLEncoding.EncodeToString(value)
}
