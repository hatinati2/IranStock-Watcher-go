package marketdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultBrsAPICodalURL = "https://api.brsapi.ir/Codal/v2/Announcement.php"
	BrsAPIMinRequestGap   = 360 * time.Millisecond
)

type BrsAPIAnnouncement struct {
	TracingNo   StringValue `json:"tracing_no"`
	Symbol      string      `json:"l18"`
	CompanyName string      `json:"l30"`
	Title       string      `json:"title"`
	PublishDate string      `json:"date_publish"`
	PublishTime string      `json:"time_publish"`
	URL         string      `json:"link"`
}

type BrsAPIAccount struct {
	UsageToday      int `json:"usage_today"`
	UsageTodayLimit int `json:"usage_today_limit"`
	UsageFiveMin    int `json:"usage_5min"`
	UsageFiveLimit  int `json:"usage_5min_limit"`
}

type BrsAPIPage struct {
	Status            string
	CountAnnouncement int
	CountPages        int
	Page              int
	Data              []BrsAPIAnnouncement
	Account           BrsAPIAccount
}

type brsAPIResponse struct {
	Successful        bool                 `json:"successful"`
	Status            string               `json:"status"`
	CountAnnouncement int                  `json:"count_announcement"`
	CountPages        int                  `json:"count_page"`
	Page              int                  `json:"page"`
	Data              []BrsAPIAnnouncement `json:"data"`
	Account           BrsAPIAccount        `json:"account"`
}

type BrsAPIClient struct {
	baseURL string
	http    *http.Client
}

var brsAPIRequestGate struct {
	sync.Mutex
	lastEnd time.Time
}

func NewBrsAPIClient(client *http.Client, baseURL string) *BrsAPIClient {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultBrsAPICodalURL
	}
	return &BrsAPIClient{baseURL: baseURL, http: client}
}

func (c *BrsAPIClient) FetchCodalPage(
	ctx context.Context,
	apiKey string,
	page int,
	dateStart, dateEnd string,
) (BrsAPIPage, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" || len(apiKey) > 512 {
		return BrsAPIPage{}, errors.New("BrsApi API key is missing or invalid")
	}
	if page < 1 || page > 10000 {
		return BrsAPIPage{}, errors.New("BrsApi page is outside the allowed range")
	}
	for _, r := range apiKey {
		if r < 33 || r > 126 || strings.ContainsRune("\"#'\\", r) {
			return BrsAPIPage{}, errors.New("BrsApi API key has an invalid format")
		}
	}
	endpoint, err := url.Parse(c.baseURL)
	if err != nil {
		return BrsAPIPage{}, fmt.Errorf("parse BrsApi endpoint: %w", err)
	}
	params := endpoint.Query()
	params.Set("key", apiKey)
	params.Set("date_field", "date_publish")
	params.Set("page", strconv.Itoa(page))
	if dateStart != "" {
		params.Set("date_start", dateStart)
	}
	if dateEnd != "" {
		params.Set("date_end", dateEnd)
	}
	endpoint.RawQuery = params.Encode()

	brsAPIRequestGate.Lock()
	defer brsAPIRequestGate.Unlock()
	if remaining := BrsAPIMinRequestGap - time.Since(brsAPIRequestGate.lastEnd); remaining > 0 {
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return BrsAPIPage{}, ctx.Err()
		case <-timer.C:
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return BrsAPIPage{}, fmt.Errorf("create BrsApi request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)
	resp, err := c.http.Do(req)
	brsAPIRequestGate.lastEnd = time.Now()
	if err != nil {
		return BrsAPIPage{}, errors.New("ارتباط با BrsApi برقرار نشد.")
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return BrsAPIPage{}, errors.New("خواندن پاسخ BrsApi ناموفق بود.")
	}
	if len(body) > maxResponseBytes {
		return BrsAPIPage{}, errors.New("پاسخ BrsApi بیش از اندازه بزرگ است.")
	}
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusTooManyRequests:
			return BrsAPIPage{}, &HTTPError{StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}
		case http.StatusPaymentRequired:
			return BrsAPIPage{}, errors.New("سهمیه یا اشتراک BrsApi کافی نیست.")
		default:
			return BrsAPIPage{}, fmt.Errorf("BrsApi returned HTTP %d", resp.StatusCode)
		}
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return BrsAPIPage{}, errors.New("پاسخ BrsApi خالی است.")
	}
	var payload brsAPIResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return BrsAPIPage{}, errors.New("پاسخ JSON سرویس BrsApi معتبر نیست.")
	}
	if !payload.Successful || (payload.Status != "success" && payload.Status != "no_data") {
		switch payload.Status {
		case "unauthorized":
			return BrsAPIPage{}, errors.New("کلید یا دسترسی BrsApi معتبر نیست.")
		case "payment_required":
			return BrsAPIPage{}, errors.New("سهمیه یا اشتراک BrsApi کافی نیست.")
		case "rate_limit":
			return BrsAPIPage{}, errors.New("محدودیت درخواست BrsApi فعال شده است.")
		default:
			return BrsAPIPage{}, fmt.Errorf("BrsApi request was not successful (status %q)", safeProviderStatus(payload.Status))
		}
	}
	if payload.Data == nil {
		payload.Data = []BrsAPIAnnouncement{}
	}
	for i := range payload.Data {
		payload.Data[i].TracingNo = StringValue(strings.TrimSpace(string(payload.Data[i].TracingNo)))
		payload.Data[i].Symbol = strings.TrimSpace(payload.Data[i].Symbol)
		payload.Data[i].CompanyName = strings.TrimSpace(payload.Data[i].CompanyName)
		payload.Data[i].Title = strings.TrimSpace(payload.Data[i].Title)
		payload.Data[i].PublishDate = strings.TrimSpace(payload.Data[i].PublishDate)
		payload.Data[i].PublishTime = strings.TrimSpace(payload.Data[i].PublishTime)
		payload.Data[i].URL = strings.TrimSpace(payload.Data[i].URL)
	}
	return BrsAPIPage{
		Status: payload.Status, CountAnnouncement: payload.CountAnnouncement,
		CountPages: payload.CountPages, Page: payload.Page,
		Data: payload.Data, Account: payload.Account,
	}, nil
}

func safeProviderStatus(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 32 {
		return "invalid"
	}
	for _, r := range value {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_') {
			return "invalid"
		}
	}
	if value == "" {
		return "unknown"
	}
	return value
}
