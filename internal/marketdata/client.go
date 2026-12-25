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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/jalali"
)

const (
	DefaultTSETMCBaseURL    = "https://cdn.tsetmc.com/api"
	DefaultCodalBaseURL     = "https://search.codal.ir/api/search/v2/q"
	defaultUserAgent        = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
	maxResponseBytes        = 4 << 20
	CodalPageSize           = 20
	CodalBackfillPageBudget = 8
	CodalMinRequestGap      = 2500 * time.Millisecond
)

var ErrRateLimited = errors.New("upstream rate limited the request")

type HTTPError struct {
	StatusCode int
	RetryAfter string
	Body       string
}

func (e *HTTPError) Error() string {
	if e.StatusCode == http.StatusTooManyRequests {
		return fmt.Sprintf("%v (HTTP %d, Retry-After %q)", ErrRateLimited, e.StatusCode, e.RetryAfter)
	}
	return fmt.Sprintf("upstream returned HTTP %d: %s", e.StatusCode, e.Body)
}

func (e *HTTPError) Unwrap() error {
	if e.StatusCode == http.StatusTooManyRequests {
		return ErrRateLimited
	}
	return nil
}

type StringValue string

func (s *StringValue) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		*s = ""
		return nil
	}
	if len(data) > 0 && data[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*s = StringValue(value)
		return nil
	}
	*s = StringValue(strings.TrimSpace(string(data)))
	return nil
}

type Instrument struct {
	InsCode   StringValue `json:"insCode"`
	Symbol    string      `json:"lVal18AFC"`
	Name      string      `json:"lVal30"`
	Flow      StringValue `json:"flow"`
	FlowTitle string      `json:"flowTitle"`
	ISIN      string      `json:"cIsin"`
}

type tsetmcSearchResponse struct {
	Items []Instrument `json:"instrumentSearch"`
}

type TSETMCClient struct {
	baseURL string
	http    *http.Client
}

func NewTSETMCClient(client *http.Client, baseURL string) *TSETMCClient {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultTSETMCBaseURL
	}
	return &TSETMCClient{baseURL: strings.TrimRight(baseURL, "/"), http: client}
}

func (c *TSETMCClient) SearchInstruments(ctx context.Context, query string) ([]Instrument, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("instrument search query is required")
	}
	if len([]rune(query)) > 64 {
		return nil, errors.New("instrument search query exceeds 64 characters")
	}

	endpoint := c.baseURL + "/Instrument/GetInstrumentSearch/" + url.PathEscape(query)
	var payload tsetmcSearchResponse
	if err := getJSON(ctx, c.http, endpoint, &payload); err != nil {
		return nil, fmt.Errorf("TSETMC instrument search: %w", err)
	}

	normalizedQuery := NormalizePersian(query)
	seen := make(map[string]struct{}, len(payload.Items))
	items := make([]Instrument, 0, len(payload.Items))
	for _, item := range payload.Items {
		code := strings.TrimSpace(string(item.InsCode))
		if code == "" {
			continue
		}
		if _, exists := seen[code]; exists {
			continue
		}
		seen[code] = struct{}{}
		item.InsCode = StringValue(code)
		item.Symbol = strings.TrimSpace(item.Symbol)
		item.Name = strings.TrimSpace(item.Name)
		item.FlowTitle = strings.TrimSpace(item.FlowTitle)
		if item.FlowTitle == "" && item.Flow != "" {
			item.FlowTitle = "کد بازار " + string(item.Flow)
		}
		items = append(items, item)
	}

	sort.SliceStable(items, func(i, j int) bool {
		left := NormalizePersian(items[i].Symbol) == normalizedQuery
		right := NormalizePersian(items[j].Symbol) == normalizedQuery
		if left != right {
			return left
		}
		return NormalizePersian(items[i].Symbol) < NormalizePersian(items[j].Symbol)
	})
	return items, nil
}

type SupervisorMessage struct {
	ID     StringValue `json:"tseMsgIdn"`
	Date   StringValue `json:"dEven"`
	Time   StringValue `json:"hEven"`
	Title  string      `json:"tseTitle"`
	Body   string      `json:"tseDesc"`
	Flow   StringValue `json:"flow"`
	Symbol string      `json:"lVal18AFC"`
	Name   string      `json:"lVal30"`
}

type tsetmcMessagesResponse struct {
	Items []SupervisorMessage `json:"msg"`
}

func (c *TSETMCClient) MessagesByFlow(ctx context.Context, flow string, top int) ([]SupervisorMessage, error) {
	flow = strings.TrimSpace(flow)
	if flow == "" || len(flow) > 2 {
		return nil, errors.New("TSETMC flow is invalid")
	}
	for _, r := range flow {
		if r < '0' || r > '9' {
			return nil, errors.New("TSETMC flow must be numeric")
		}
	}
	if top < 1 || top > 500 {
		return nil, errors.New("TSETMC message limit must be between 1 and 500")
	}
	endpoint := c.baseURL + "/Msg/GetMsgByFlow/" + flow + "/" + strconv.Itoa(top)
	var payload tsetmcMessagesResponse
	if err := getJSON(ctx, c.http, endpoint, &payload); err != nil {
		return nil, fmt.Errorf("TSETMC supervisor messages: %w", err)
	}
	for i := range payload.Items {
		payload.Items[i].Title = strings.TrimSpace(payload.Items[i].Title)
		payload.Items[i].Body = strings.TrimSpace(payload.Items[i].Body)
		payload.Items[i].Symbol = strings.TrimSpace(payload.Items[i].Symbol)
		payload.Items[i].Name = strings.TrimSpace(payload.Items[i].Name)
	}
	return payload.Items, nil
}

type CodalPreparedItem struct {
	ID                       StringValue `json:"id"`
	Symbol                   string      `json:"symbol"`
	Name                     string      `json:"name"`
	CompanyName              string      `json:"CompanyName"`
	Company                  string      `json:"company"`
	L30                      string      `json:"l30"`
	Title                    string      `json:"title"`
	PublishDate              string      `json:"PublishDateTime"`
	SentDate                 string      `json:"SentDateTime"`
	SentDateTimeGregorian    string      `json:"sentDateTime_Gregorian"`
	PublishDateTimeGregorian string      `json:"publishDateTime_Gregorian"`
	Published                StringValue `json:"published"`
	Sent                     StringValue `json:"sent"`
	PublishDateTimeDEven     StringValue `json:"publishDateTime_DEven"`
	URL                      string      `json:"Url"`
	MainTableRowID           StringValue `json:"mainTableRowID"`
	HasHTMLReport            StringValue `json:"hasHtmlReport"`
	HasPDFReport             StringValue `json:"hasPDFReport"`
	HasExcelReport           StringValue `json:"hasExcelReport"`
	TracingNo                StringValue `json:"tracingNo"`
	TracingNoSnake           StringValue `json:"tracing_no"`
}

type codalPreparedResponse struct {
	Items []CodalPreparedItem `json:"preparedData"`
}

func (c *TSETMCClient) CodalByInsCode(ctx context.Context, top int, instrumentCode string) ([]CodalPreparedItem, error) {
	instrumentCode = strings.TrimSpace(instrumentCode)
	if len(instrumentCode) < 5 || len(instrumentCode) > 24 {
		return nil, errors.New("instrument code must contain between 5 and 24 digits")
	}
	for _, r := range instrumentCode {
		if r < '0' || r > '9' {
			return nil, errors.New("instrument code must be numeric")
		}
	}
	if top < 1 || top > 100 {
		return nil, errors.New("Codal item limit must be between 1 and 100")
	}
	endpoint := c.baseURL + "/Codal/GetPreparedDataByInsCode/" + strconv.Itoa(top) + "/" + instrumentCode
	var payload codalPreparedResponse
	if err := getJSON(ctx, c.http, endpoint, &payload); err != nil {
		return nil, fmt.Errorf("TSETMC Codal filings for %s: %w", instrumentCode, err)
	}
	for i := range payload.Items {
		payload.Items[i].Symbol = strings.TrimSpace(payload.Items[i].Symbol)
		payload.Items[i].Name = strings.TrimSpace(payload.Items[i].Name)
		payload.Items[i].Title = strings.TrimSpace(payload.Items[i].Title)
	}
	return payload.Items, nil
}

type CodalLetter struct {
	TracingNo                StringValue `json:"TracingNo"`
	Symbol                   string      `json:"Symbol"`
	CompanyName              string      `json:"CompanyName"`
	Title                    string      `json:"Title"`
	LetterCode               string      `json:"LetterCode"`
	PublishDate              string      `json:"PublishDateTime"`
	SentDate                 string      `json:"SentDateTime"`
	PublishDateTimeGregorian StringValue `json:"publishDateTime_Gregorian"`
	SentDateTimeGregorian    StringValue `json:"sentDateTime_Gregorian"`
	Published                StringValue `json:"published"`
	Sent                     StringValue `json:"sent"`
	URL                      string      `json:"Url"`
	PDFURL                   string      `json:"PdfUrl"`
	ExcelURL                 string      `json:"ExcelUrl"`
	AttachmentURL            string      `json:"AttachmentUrl"`
}

type CodalSearchResult struct {
	Total   int           `json:"Total"`
	Page    int           `json:"Page"`
	Letters []CodalLetter `json:"Letters"`
}

func (r *CodalSearchResult) UnmarshalJSON(data []byte) error {
	var wire struct {
		Total   json.RawMessage `json:"Total"`
		Page    int             `json:"Page"`
		Letters []CodalLetter   `json:"Letters"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	rawTotal := strings.TrimSpace(strings.Trim(string(wire.Total), "\""))
	rawTotal = strings.ReplaceAll(strings.ReplaceAll(NormalizePersian(rawTotal), ",", ""), "٬", "")
	if rawTotal != "" && rawTotal != "null" {
		total, err := strconv.Atoi(rawTotal)
		if err != nil || total < 0 {
			return errors.New("Codal total count is invalid")
		}
		r.Total = total
	} else {
		r.Total = 0
	}
	r.Page = wire.Page
	r.Letters = wire.Letters
	return nil
}

type CodalClient struct {
	baseURL       string
	http          *http.Client
	requestMu     sync.Mutex
	lastRequest   time.Time
	minRequestGap time.Duration
	cooldownUntil time.Time
}

func NewCodalClient(client *http.Client, baseURL string) *CodalClient {
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultCodalBaseURL
	}
	return &CodalClient{baseURL: baseURL, http: client, minRequestGap: CodalMinRequestGap}
}

func (c *CodalClient) SetMinRequestGap(gap time.Duration) {
	if gap < 0 {
		gap = 0
	}
	c.requestMu.Lock()
	c.minRequestGap = gap
	c.requestMu.Unlock()
}

func (c *CodalClient) SearchFilings(ctx context.Context, symbol string, page int) (CodalSearchResult, error) {
	return c.SearchFilingsRange(ctx, symbol, page, "1300/01/01", jalali.FromGregorian(time.Now()).ASCII())
}

// SearchFilingsRange matches the manager panel's configured Jalali date window.
func (c *CodalClient) SearchFilingsRange(
	ctx context.Context,
	symbol string,
	page int,
	fromDate, toDate string,
) (CodalSearchResult, error) {
	symbol = strings.TrimSpace(symbol)
	if symbol == "" {
		return CodalSearchResult{}, errors.New("Codal symbol is required")
	}
	if len([]rune(symbol)) > 40 {
		return CodalSearchResult{}, errors.New("Codal symbol exceeds 40 characters")
	}
	if page < 1 || page > 10000 {
		return CodalSearchResult{}, errors.New("Codal page must be between 1 and 10000")
	}
	fromDate = strings.TrimSpace(fromDate)
	if fromDate == "" {
		fromDate = "1300/01/01"
	}
	toDate = strings.TrimSpace(toDate)
	if toDate == "" {
		toDate = jalali.FromGregorian(time.Now()).ASCII()
	}

	endpoint, err := url.Parse(c.baseURL)
	if err != nil {
		return CodalSearchResult{}, fmt.Errorf("parse Codal endpoint: %w", err)
	}
	params := endpoint.Query()
	for key, value := range map[string]string{
		"Audited": "true", "AuditorRef": "-1", "Category": "-1", "Childs": "false",
		"CompanyState": "-1", "CompanyType": "-1", "Consolidatable": "true",
		"IsNotAudited": "false", "Length": "-1", "LetterType": "-1", "Mains": "true",
		"NotAudited": "true", "NotConsolidatable": "true", "PageNumber": strconv.Itoa(page),
		"Publisher": "false", "ReportingType": "-1", "TracingNo": "-1", "search": "true",
		"Symbol": symbol, "FromDate": fromDate, "ToDate": toDate,
	} {
		params.Set(key, value)
	}
	endpoint.RawQuery = params.Encode()

	c.requestMu.Lock()
	defer c.requestMu.Unlock()
	now := time.Now()
	if c.cooldownUntil.After(now) {
		remaining := int(c.cooldownUntil.Sub(now).Seconds())
		if time.Duration(remaining)*time.Second < c.cooldownUntil.Sub(now) {
			remaining++
		}
		if remaining < 1 {
			remaining = 1
		}
		return CodalSearchResult{}, fmt.Errorf("Codal filing search: %w", &HTTPError{
			StatusCode: http.StatusTooManyRequests, RetryAfter: strconv.Itoa(remaining),
		})
	}
	if remaining := c.minRequestGap - time.Since(c.lastRequest); remaining > 0 {
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return CodalSearchResult{}, ctx.Err()
		case <-timer.C:
		}
	}
	c.lastRequest = time.Now()

	var result CodalSearchResult
	if err := getJSONWithHeaders(ctx, c.http, endpoint.String(), &result, map[string]string{
		"User-Agent":      "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/126 Safari/537.36",
		"Accept":          "application/json, text/plain, */*",
		"Accept-Language": "fa-IR,fa;q=0.9,en;q=0.8",
		"Referer":         "https://www.codal.ir/",
		"Origin":          "https://www.codal.ir",
	}); err != nil {
		var upstream *HTTPError
		if errors.As(err, &upstream) && upstream.StatusCode == http.StatusTooManyRequests {
			retrySeconds := codalRetryAfterSeconds(upstream.RetryAfter)
			upstream.RetryAfter = strconv.Itoa(retrySeconds)
			c.cooldownUntil = time.Now().Add(time.Duration(retrySeconds) * time.Second)
		}
		return CodalSearchResult{}, fmt.Errorf("Codal filing search: %w", err)
	}
	if result.Page == 0 {
		result.Page = page
	}
	return result, nil
}

func codalRetryAfterSeconds(raw string) int {
	raw = strings.TrimSpace(raw)
	if seconds, err := strconv.Atoi(raw); err == nil {
		if seconds < 60 {
			return 60
		}
		return seconds
	}
	if retryAt, err := http.ParseTime(raw); err == nil {
		if seconds := int(time.Until(retryAt).Seconds()); seconds >= 60 {
			return seconds
		}
	}
	return 1800
}
func getJSON(ctx context.Context, client *http.Client, endpoint string, destination any) error {
	return getJSONWithHeaders(ctx, client, endpoint, destination, nil)
}

func getJSONWithHeaders(ctx context.Context, client *http.Client, endpoint string, destination any, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("create upstream request: %w", err)
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "fa-IR,fa;q=0.9,en;q=0.7")
	for name, value := range headers {
		req.Header.Set(name, value)
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("send upstream request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read upstream response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return fmt.Errorf("upstream response exceeds %d bytes", maxResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := strings.TrimSpace(string(body))
		if len(detail) > 512 {
			detail = detail[:512]
		}
		return &HTTPError{StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After"), Body: detail}
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return errors.New("upstream returned an empty response")
	}
	if err := json.Unmarshal(body, destination); err != nil {
		return fmt.Errorf("decode upstream JSON: %w", err)
	}
	return nil
}

func NormalizePersian(value string) string {
	replacer := strings.NewReplacer(
		"ي", "ی", "ى", "ی", "ك", "ک",
		"۰", "0", "۱", "1", "۲", "2", "۳", "3", "۴", "4",
		"۵", "5", "۶", "6", "۷", "7", "۸", "8", "۹", "9",
		"٠", "0", "١", "1", "٢", "2", "٣", "3", "٤", "4",
		"٥", "5", "٦", "6", "٧", "7", "٨", "8", "٩", "9",
		"\u200c", "", "\u200f", "", "\u200e", "",
	)
	return strings.ToLower(strings.TrimSpace(replacer.Replace(value)))
}
