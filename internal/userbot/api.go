package userbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	defaultTelegramAPIURL = "https://api.telegram.org"
	maxTelegramResponse   = 1 << 20
	longPollTimeout           = 25
	interactiveRequestTimeout = 6 * time.Second
	longPollRequestTimeout    = 45 * time.Second
)

var tokenInText = regexp.MustCompile(`(?i)(https?://api\.telegram\.org/bot)[^/\s]+|[0-9]{5,}:[A-Za-z0-9_-]{6,}`)

type APIError struct {
	Code        int
	Description string
	RetryAfter  time.Duration
	temporary   bool
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Description == "" {
		return fmt.Sprintf("Telegram API error %d", e.Code)
	}
	return fmt.Sprintf("Telegram API error %d: %s", e.Code, e.Description)
}

func (e *APIError) Temporary() bool { return e != nil && e.temporary }

type API struct {
	token   string
	baseURL string
	http    *http.Client
}

func NewAPI(token string, client *http.Client, baseURL string) *API {
	token = strings.TrimSpace(token)
	if client == nil {
		client = &http.Client{Timeout: 50 * time.Second}
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = defaultTelegramAPIURL
	}
	return &API{token: token, baseURL: baseURL, http: client}
}

type BotInfo struct {
	ID        int64  `json:"id"`,
	IsBot     bool   `json:"is_bot"`,
	FirstName string `json:"first_name"`,
	Username  string `json:"username"`,
}

type ChatMember struct {
	Status  string `json:"status"`,
	IsMember bool  `json:"is_member"`,
}

type Update struct {
	ID            int64          `json:"update_id"`,
	Message       *MessageUpdate `json:"message"`,
	CallbackQuery *CallbackQuery `json:"callback_query"`,
}

type UserIdentity struct {
	ID        int64  `json:"id"`,
	Username  string `json:"username"`,
	FirstName string `json:"first_name"`,
}

type Chat struct {
	ID   int64  `json:"id"`,
	Type string `json:"type"`,
}

type MessageUpdate struct {
	ID   int64        `json:"message_id"`,
	Chat Chat         `json:"chat"`,
	From UserIdentity `json:"from"`,
	Text string       `json:"text"`,
}

type CallbackQuery struct {
	ID      string        `json:"id"`,
	From    UserIdentity  `json:"from"`,
	Message MessageUpdate `json:"message"`,
	Data    string        `json:"data"`,
}

type InlineButton struct {
	Text         string `json:"text"`,
	URL          string `json:"url,omitempty"`,
	CallbackData string `json:"callback_data,omitempty"`,
}

type ReplyMarkup struct {
	InlineKeyboard [][]InlineButton `json:"inline_keyboard"`,
}

type apiEnvelope struct {
	OK          bool            `json:"ok"`,
	Result      json.RawMessage `json:"result"`,
	ErrorCode   int             `json:"error_code"`,
	Description string          `json:"description"`,
	Parameters  struct {
		RetryAfter int `json:"retry_after"`,
	} `json:"parameters"`,
}

func (a *API) Call(ctx context.Context, method string, payload any, destination any) error {
	if a == nil || a.http == nil || strings.TrimSpace(a.token) == "" {
		return errors.New("user-bot Telegram API is not configured")
	}
	if method == "" || strings.ContainsAny(method, "/\\\r\n") {
		return errors.New("invalid Telegram Bot API method")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode Telegram request: %w", err)
	}
	endpoint := a.baseURL + "/bot" + a.token + "/" + method
	requestTimeout := interactiveRequestTimeout
	if method == "getUpdates" {
		requestTimeout = longPollRequestTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("create Telegram Bot API request")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := a.http.Do(request)
	if err != nil {
		if errors.Is(requestCtx.Err(), context.Canceled) {
			return &APIError{Code: 0, Description: "درخواست تلگرام لغو شد.", temporary: true}
		}
		if errors.Is(requestCtx.Err(), context.DeadlineExceeded) {
			return &APIError{Code: 0, Description: "مهلت ارتباط با Telegram Bot API پایان یافت.", temporary: true}
		}
		return &APIError{Code: 0, Description: "ارتباط شبکه با Telegram Bot API ناموفق بود.", temporary: true}
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxTelegramResponse+1))
	if err != nil {
		return &APIError{Code: response.StatusCode, Description: "خواندن پاسخ Telegram Bot API ناموفق بود.", temporary: true}
	}
	if len(raw) > maxTelegramResponse {
		return &APIError{Code: response.StatusCode, Description: "پاسخ Telegram Bot API بیش از حد بزرگ است.", temporary: response.StatusCode >= 500}
	}
	var envelope apiEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		temporary := response.StatusCode == http.StatusRequestTimeout ||
			response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 ||
			(response.StatusCode >= 200 && response.StatusCode < 300)
		return &APIError{Code: response.StatusCode, Description: "پاسخ Telegram Bot API قابل خواندن نیست.", temporary: temporary}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || !envelope.OK {
		code := envelope.ErrorCode
		if code == 0 {
			code = response.StatusCode
		}
		description := strings.TrimSpace(envelope.Description)
		if description == "" {
			description = "Telegram Bot API درخواست را نپذیرفت."
		}
		description = strings.ReplaceAll(description, a.token, "[REDACTED]")
		description = tokenInText.ReplaceAllString(description, "[REDACTED]")
		return &APIError{
			Code: code, Description: description,
			RetryAfter: time.Duration(envelope.Parameters.RetryAfter) * time.Second,
			temporary: code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500,
		}
	}
	if destination == nil || len(envelope.Result) == 0 || string(envelope.Result) == "null" {
		return nil
	}
	if err := json.Unmarshal(envelope.Result, destination); err != nil {
		return fmt.Errorf("decode Telegram %s response: %w", method, err)
	}
	return nil
}

func (a *API) GetMe(ctx context.Context) (BotInfo, error) {
	var result BotInfo
	err := a.Call(ctx, "getMe", map[string]any{}, &result)
	if err == nil && (!result.IsBot || result.ID <= 0) {
		err = errors.New("Telegram پاسخ هویت معتبر ربات را برنگرداند.")
	}
	return result, err
}

func (a *API) GetChatMember(ctx context.Context, channel string, userID int64) (ChatMember, error) {
	var result ChatMember
	err := a.Call(ctx, "getChatMember", map[string]any{"chat_id": channel, "user_id": userID}, &result)
	return result, err
}

func (a *API) GetUpdates(ctx context.Context, offset int64) ([]Update, error) {
	var result []Update
	err := a.Call(ctx, "getUpdates", map[string]any{
		"offset": offset, "timeout": longPollTimeout,
		"allowed_updates": []string{"message", "callback_query"},
	}, &result)
	return result, err
}

func (a *API) SendMessage(ctx context.Context, chatID int64, text string, markup *ReplyMarkup) (int64, error) {
	payload := map[string]any{"chat_id": chatID, "text": truncateRunes(text, 3900)}
	if markup != nil {
		payload["reply_markup"] = markup
	}
	var result struct {
		MessageID int64 `json:"message_id"`,
	}
	err := a.Call(ctx, "sendMessage", payload, &result)
	return result.MessageID, err
}

func (a *API) EditMessageText(ctx context.Context, chatID, messageID int64, text string, markup *ReplyMarkup) error {
	payload := map[string]any{"chat_id": chatID, "message_id": messageID, "text": truncateRunes(text, 3900)}
	if markup != nil {
		payload["reply_markup"] = markup
	}
	return a.Call(ctx, "editMessageText", payload, nil)
}

func (a *API) EditMessageReplyMarkup(ctx context.Context, chatID, messageID int64, markup *ReplyMarkup) error {
	payload := map[string]any{"chat_id": chatID, "message_id": messageID}
	if markup != nil {
		payload["reply_markup"] = markup
	}
	return a.Call(ctx, "editMessageReplyMarkup", payload, nil)
}

func (a *API) AnswerCallback(ctx context.Context, callbackID, text string) error {
	return a.Call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": callbackID, "text": text}, nil)
}

func (a *API) SetCommands(ctx context.Context) error {
	commands := []map[string]string{
		{"command": "start", "description": "شروع و منوی اصلی"},
		{"command": "search", "description": "جستجو و افزودن نماد"},
		{"command": "symbols", "description": "نمایش نمادهای من"},
	}
	return a.Call(ctx, "setMyCommands", map[string]any{"commands": commands}, nil)
}

func (a *API) SetMenuButton(ctx context.Context) error {
	return a.Call(ctx, "setChatMenuButton", map[string]any{"menu_button": map[string]string{"type": "commands"}}, nil)
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

