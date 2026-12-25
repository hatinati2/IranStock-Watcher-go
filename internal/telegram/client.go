package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

const (
	DefaultAPIBaseURL = "https://api.telegram.org"
	maxTelegramBody   = 1 << 20
	maxTelegramText   = 4096
)

var (
	botTokenPattern = regexp.MustCompile(`^[0-9]{5,15}:[A-Za-z0-9_-]{20,}$`)
	numericChatID   = regexp.MustCompile(`^-?[0-9]{1,24}$`)
	channelUsername = regexp.MustCompile(`^@[A-Za-z0-9_]{5,32}$`)
)

type APIError struct {
	Code        int
	Description string
	RetryAfter  time.Duration
	temporary   bool
}

func (e *APIError) Error() string {
	if e.Description == "" {
		return fmt.Sprintf("Telegram API returned error %d", e.Code)
	}
	return fmt.Sprintf("Telegram API error %d: %s", e.Code, e.Description)
}

func (e *APIError) Temporary() bool {
	return e.temporary
}

type Client struct {
	http    *http.Client
	baseURL string
}

func NewClient(client *http.Client, baseURL string) *Client {
	return NewClientWithTimeout(client, baseURL, 15*time.Second)
}

func NewClientWithTimeout(client *http.Client, baseURL string, timeout time.Duration) *Client {
	if client == nil {
		if timeout <= 0 {
			timeout = 15 * time.Second
		}
		client = &http.Client{Timeout: timeout}
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultAPIBaseURL
	}
	return &Client{http: client, baseURL: baseURL}
}

type sendMessageRequest struct {
	ChatID string `json:"chat_id"`
	Text   string `json:"text"`
}

type BotInfo struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

type apiResponse struct {
	OK          bool    `json:"ok"`
	Description string  `json:"description"`
	ErrorCode   int     `json:"error_code"`
	Result      BotInfo `json:"result"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// SendMessage posts plain text using the official HTTPS Bot API endpoint.
// The token is never included in returned errors or log-friendly strings.
// GetMe verifies that the configured token is accepted by Telegram. It does
// not send a message or verify a destination's posting permissions.
func (c *Client) GetMe(ctx context.Context, token string) (BotInfo, error) {
	token = strings.TrimSpace(token)
	if !botTokenPattern.MatchString(token) {
		return BotInfo{}, &APIError{Code: http.StatusUnauthorized, Description: "توکن ربات تلگرام نامعتبر است."}
	}
	endpoint := c.baseURL + "/bot" + token + "/getMe"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return BotInfo{}, &APIError{Code: http.StatusBadRequest, Description: "ساخت درخواست بررسی تلگرام ناموفق بود."}
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return BotInfo{}, &APIError{Code: 0, Description: "درخواست بررسی تلگرام لغو شد.", temporary: true}
		}
		return BotInfo{}, &APIError{Code: 0, Description: "ارتباط شبکه با Telegram Bot API ناموفق بود.", temporary: true}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTelegramBody+1))
	if err != nil {
		return BotInfo{}, &APIError{Code: resp.StatusCode, Description: "خواندن پاسخ Telegram Bot API ناموفق بود.", temporary: true}
	}
	if len(body) > maxTelegramBody {
		return BotInfo{}, &APIError{Code: resp.StatusCode, Description: "پاسخ Telegram Bot API بیش از حد بزرگ است.", temporary: resp.StatusCode >= 500}
	}

	var result apiResponse
	if err := json.Unmarshal(body, &result); err != nil {
		temporary := resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests ||
			resp.StatusCode >= 500 || (resp.StatusCode >= 200 && resp.StatusCode < 300)
		return BotInfo{}, &APIError{Code: resp.StatusCode, Description: "پاسخ Telegram Bot API قابل خواندن نیست.", temporary: temporary}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !result.OK {
		code := result.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		description := strings.TrimSpace(result.Description)
		if description == "" {
			description = "Telegram توکن ربات را نپذیرفت."
		}
		return BotInfo{}, &APIError{
			Code: code, Description: description,
			RetryAfter: telegramRetryAfter(result.Parameters.RetryAfter, resp.Header.Get("Retry-After")),
			temporary:  code == http.StatusTooManyRequests || code == http.StatusRequestTimeout || code >= 500,
		}
	}
	if !result.Result.IsBot || result.Result.ID <= 0 {
		return BotInfo{}, &APIError{Code: http.StatusBadGateway, Description: "پاسخ Telegram هویت معتبر ربات را برنگرداند."}
	}
	return result.Result, nil
}

func (c *Client) SendMessage(ctx context.Context, token, destination string, message storage.Message) error {
	return c.SendTextMessage(ctx, token, destination, FormatMessage(message))
}

// SendTextMessage sends caller-provided plain text through the official Bot API.
// Text is rune-bounded so Persian and other multi-byte scripts are not split.
func (c *Client) SendTextMessage(ctx context.Context, token, destination, text string) error {
	token = strings.TrimSpace(token)
	if !botTokenPattern.MatchString(token) {
		return &APIError{Code: http.StatusUnauthorized, Description: "توکن ربات تلگرام نامعتبر است."}
	}
	chatID, err := ParseDestination(destination)
	if err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	text = truncateRunes(text, maxTelegramText)
	if text == "" {
		return &APIError{Code: http.StatusBadRequest, Description: "متن پیام خالی است."}
	}

	payload, err := json.Marshal(sendMessageRequest{ChatID: chatID, Text: text})
	if err != nil {
		return &APIError{Code: http.StatusBadRequest, Description: "ساخت درخواست تلگرام ناموفق بود."}
	}
	endpoint := c.baseURL + "/bot" + token + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return &APIError{Code: http.StatusBadRequest, Description: "ساخت درخواست تلگرام ناموفق بود."}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return &APIError{Code: 0, Description: "درخواست تلگرام لغو شد.", temporary: true}
		}
		return &APIError{Code: 0, Description: "ارتباط شبکه با Telegram Bot API ناموفق بود.", temporary: true}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTelegramBody+1))
	if err != nil {
		return &APIError{Code: resp.StatusCode, Description: "خواندن پاسخ Telegram Bot API ناموفق بود.", temporary: true}
	}
	if len(body) > maxTelegramBody {
		return &APIError{Code: resp.StatusCode, Description: "پاسخ Telegram Bot API بیش از حد بزرگ است.", temporary: resp.StatusCode >= 500}
	}

	var result apiResponse
	decodeErr := json.Unmarshal(body, &result)
	if decodeErr != nil {
		temporary := resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 || (resp.StatusCode >= 200 && resp.StatusCode < 300)
		return &APIError{Code: resp.StatusCode, Description: "پاسخ Telegram Bot API قابل خواندن نیست.", temporary: temporary}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !result.OK {
		code := result.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		description := strings.TrimSpace(result.Description)
		if description == "" {
			description = "Telegram پیام را نپذیرفت."
		}
		return &APIError{
			Code: code, Description: description,
			RetryAfter: telegramRetryAfter(result.Parameters.RetryAfter, resp.Header.Get("Retry-After")),
			temporary:  code == http.StatusTooManyRequests || code == http.StatusRequestTimeout || code >= 500,
		}
	}
	return nil
}

func ParseDestination(destination string) (string, error) {
	scheme, value, found := strings.Cut(strings.TrimSpace(destination), ":")
	if !found || scheme != "telegram" {
		return "", &APIError{Code: http.StatusBadRequest, Description: "مقصد ارسال تلگرام معتبر نیست."}
	}
	value = strings.TrimSpace(value)
	if !numericChatID.MatchString(value) && !channelUsername.MatchString(value) {
		return "", &APIError{Code: http.StatusBadRequest, Description: "شناسه چت یا کانال تلگرام معتبر نیست."}
	}
	return value, nil
}

func FormatMessage(message storage.Message) string {
	source := "پیام بازار"
	switch strings.ToLower(strings.TrimSpace(message.Source)) {
	case "tsetmc":
		source = "پیام ناظر بازار"
	case "codal":
		source = "اطلاعیه کدال"
	}
	parts := []string{
		"📣 " + source,
		"نماد: " + strings.TrimSpace(message.Symbol),
		strings.TrimSpace(message.Title),
	}
	if body := strings.TrimSpace(message.Body); body != "" {
		parts = append(parts, body)
	}
	if published := strings.TrimSpace(message.PublishedAt); published != "" {
		parts = append(parts, "تاریخ: "+published)
	}
	if link := safeLink(message.URL); link != "" {
		parts = append(parts, link)
	}
	return truncateRunes(strings.Join(parts, "\n"), maxTelegramText)
}

func safeLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return ""
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "codal.ir", "www.codal.ir", "tsetmc.com", "www.tsetmc.com", "cdn.tsetmc.com":
		return parsed.String()
	default:
		return ""
	}
}

func telegramRetryAfter(bodySeconds int, headerValue string) time.Duration {
	if bodySeconds > 0 {
		return time.Duration(bodySeconds) * time.Second
	}
	headerValue = strings.TrimSpace(headerValue)
	if seconds, err := strconv.Atoi(headerValue); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if date, err := http.ParseTime(headerValue); err == nil {
		if delay := time.Until(date); delay > 0 {
			return delay
		}
	}
	return 0
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
