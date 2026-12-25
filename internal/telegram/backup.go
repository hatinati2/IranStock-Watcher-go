package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

const MaxDocumentBytes = 50 << 20

var documentFilenamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

type ChatMemberInfo struct {
	Status          string
	CanPostMessages *bool
}

func (c *Client) GetChatMember(ctx context.Context, token, destination string, userID int64) (ChatMemberInfo, error) {
	token = strings.TrimSpace(token)
	if !botTokenPattern.MatchString(token) {
		return ChatMemberInfo{}, &APIError{Code: http.StatusUnauthorized, Description: "توکن ربات تلگرام نامعتبر است."}
	}
	chatID, err := ParseDestination("telegram:" + destination)
	if err != nil {
		return ChatMemberInfo{}, err
	}
	if userID <= 0 {
		return ChatMemberInfo{}, &APIError{Code: http.StatusBadRequest, Description: "شناسهٔ ربات تلگرام معتبر نیست."}
	}
	query := url.Values{}
	query.Set("chat_id", chatID)
	query.Set("user_id", fmt.Sprint(userID))
	endpoint := c.baseURL + "/bot" + token + "/getChatMember?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ChatMemberInfo{}, &APIError{Code: http.StatusBadRequest, Description: "ساخت درخواست بررسی عضویت تلگرام ناموفق بود."}
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ChatMemberInfo{}, &APIError{Description: "درخواست بررسی عضویت تلگرام لغو شد.", temporary: true}
		}
		return ChatMemberInfo{}, &APIError{Description: "ارتباط شبکه با Telegram Bot API ناموفق بود.", temporary: true}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTelegramBody+1))
	if err != nil {
		return ChatMemberInfo{}, &APIError{Code: resp.StatusCode, Description: "خواندن پاسخ بررسی عضویت تلگرام ناموفق بود.", temporary: true}
	}
	if len(body) > maxTelegramBody {
		return ChatMemberInfo{}, &APIError{Code: resp.StatusCode, Description: "پاسخ Telegram Bot API بیش از حد بزرگ است."}
	}
	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		ErrorCode   int    `json:"error_code"`
		Result      struct {
			Status          string `json:"status"`
			CanPostMessages *bool  `json:"can_post_messages"`
		} `json:"result"`
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return ChatMemberInfo{}, &APIError{Code: resp.StatusCode, Description: "پاسخ بررسی عضویت تلگرام قابل خواندن نیست.", temporary: resp.StatusCode >= 500}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !result.OK {
		code := result.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		description := strings.TrimSpace(result.Description)
		if description == "" {
			description = "Telegram وضعیت عضویت ربات را برنگرداند."
		}
		return ChatMemberInfo{}, &APIError{
			Code: code, Description: description,
			RetryAfter: telegramRetryAfter(result.Parameters.RetryAfter, resp.Header.Get("Retry-After")),
			temporary:  code == http.StatusTooManyRequests || code == http.StatusRequestTimeout || code >= 500,
		}
	}
	if result.Result.Status == "" {
		return ChatMemberInfo{}, &APIError{Code: http.StatusBadGateway, Description: "پاسخ Telegram وضعیت عضویت ربات را مشخص نکرد."}
	}
	return ChatMemberInfo{Status: result.Result.Status, CanPostMessages: result.Result.CanPostMessages}, nil
}

// SendDocument uploads a ZIP or other caller-provided document using the official HTTPS Bot API.
func (c *Client) SendDocument(ctx context.Context, token, destination, filename string, content []byte, caption string) (int64, error) {
	token = strings.TrimSpace(token)
	if !botTokenPattern.MatchString(token) {
		return 0, &APIError{Code: http.StatusUnauthorized, Description: "توکن ربات تلگرام نامعتبر است."}
	}
	chatID, err := ParseDestination("telegram:" + destination)
	if err != nil {
		return 0, err
	}
	filename = filepath.Base(strings.TrimSpace(filename))
	if !documentFilenamePattern.MatchString(filename) {
		return 0, &APIError{Code: http.StatusBadRequest, Description: "نام فایل بک‌آپ معتبر نیست."}
	}
	if len(content) == 0 || len(content) > MaxDocumentBytes {
		return 0, &APIError{Code: http.StatusRequestEntityTooLarge, Description: "حجم فایل برای ارسال با Telegram Bot API باید بیشتر از صفر و حداکثر ۵۰ مگابایت باشد."}
	}
	caption = strings.TrimSpace(caption)
	if len([]rune(caption)) > 1024 {
		return 0, &APIError{Code: http.StatusBadRequest, Description: "توضیح فایل از حد مجاز Telegram بیشتر است."}
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("chat_id", chatID); err != nil {
		return 0, &APIError{Code: http.StatusBadRequest, Description: "ساخت فرم ارسال فایل تلگرام ناموفق بود."}
	}
	if caption != "" {
		if err := writer.WriteField("caption", caption); err != nil {
			return 0, &APIError{Code: http.StatusBadRequest, Description: "ساخت توضیح فایل تلگرام ناموفق بود."}
		}
	}
	part, err := writer.CreateFormFile("document", filename)
	if err != nil {
		return 0, &APIError{Code: http.StatusBadRequest, Description: "ساخت فایل ارسالی تلگرام ناموفق بود."}
	}
	if _, err := part.Write(content); err != nil {
		return 0, &APIError{Code: http.StatusBadRequest, Description: "آماده‌سازی فایل ارسالی تلگرام ناموفق بود."}
	}
	if err := writer.Close(); err != nil {
		return 0, &APIError{Code: http.StatusBadRequest, Description: "بستن فرم فایل تلگرام ناموفق بود."}
	}

	endpoint := c.baseURL + "/bot" + token + "/sendDocument"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return 0, &APIError{Code: http.StatusBadRequest, Description: "ساخت درخواست ارسال فایل تلگرام ناموفق بود."}
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, &APIError{Description: "درخواست ارسال فایل تلگرام لغو شد.", temporary: true}
		}
		return 0, &APIError{Description: "ارتباط شبکه با Telegram Bot API ناموفق بود.", temporary: true}
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxTelegramBody+1))
	if err != nil {
		return 0, &APIError{Code: resp.StatusCode, Description: "خواندن پاسخ ارسال فایل تلگرام ناموفق بود.", temporary: true}
	}
	if len(responseBody) > maxTelegramBody {
		return 0, &APIError{Code: resp.StatusCode, Description: "پاسخ Telegram Bot API بیش از حد بزرگ است."}
	}
	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		ErrorCode   int    `json:"error_code"`
		Result      struct {
			MessageID int64 `json:"message_id"`
		} `json:"result"`
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(responseBody, &result); err != nil {
		temporary := resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 || (resp.StatusCode >= 200 && resp.StatusCode < 300)
		return 0, &APIError{Code: resp.StatusCode, Description: "پاسخ ارسال فایل تلگرام قابل خواندن نیست.", temporary: temporary}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !result.OK {
		code := result.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		description := strings.TrimSpace(result.Description)
		if description == "" {
			description = "Telegram فایل بک‌آپ را نپذیرفت."
		}
		return 0, &APIError{
			Code: code, Description: description,
			RetryAfter: telegramRetryAfter(result.Parameters.RetryAfter, resp.Header.Get("Retry-After")),
			temporary:  code == http.StatusTooManyRequests || code == http.StatusRequestTimeout || code >= 500,
		}
	}
	if result.Result.MessageID <= 0 {
		return 0, &APIError{Code: http.StatusBadGateway, Description: "Telegram شناسهٔ پیام فایل را برنگرداند."}
	}
	return result.Result.MessageID, nil
}
