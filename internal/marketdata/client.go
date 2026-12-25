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
	"time"
)

const (
	DefaultTSETMCBaseURL = "https://cdn.tsetmc.com/api"
	DefaultCodalBaseURL  = "https://search.codal.ir/api/search/v2/q"
	defaultUserAgent     = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
	maxResponseBytes     = 4 << 20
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

type CodalLetter struct {
	TracingNo     StringValue `json:"TracingNo"`
	Symbol        string      `json:"Symbol"`
	CompanyName   string      `json:"CompanyName"`
	Title         string      `json:"Title"`
	LetterCode    string      `json:"LetterCode"`
	PublishDate   string      `json:"PublishDateTime"`
	SentDate      string      `json:"SentDateTime"`
	URL           string      `json:"Url"`
	PDFURL        string      `json:"PdfUrl"`
	ExcelURL      string      `json:"ExcelUrl"`
	AttachmentURL string      `json:"AttachmentUrl"`
}

type CodalSearchResult struct {
	Total   int           `json:"Total"`
	Page    int           `json:"Page"`
	Letters []CodalLetter `json:"Letters"`
}

type CodalClient struct {
	baseURL string
	http    *http.Client
}

func NewCodalClient(client *http.Client, baseURL string) *CodalClient {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultCodalBaseURL
	}
	return &CodalClient{baseURL: baseURL, http: client}
}

func (c *CodalClient) SearchFilings(ctx context.Context, symbol string, page int) (CodalSearchResult, error) {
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

	endpoint, err := url.Parse(c.baseURL)
	if err != nil {
		return CodalSearchResult{}, fmt.Errorf("parse Codal endpoint: %w", err)
	}
	params := endpoint.Query()
	params.Set("Symbol", symbol)
	params.Set("PageNumber", strconv.Itoa(page))
	params.Set("search", "true")
	endpoint.RawQuery = params.Encode()

	var result CodalSearchResult
	if err := getJSON(ctx, c.http, endpoint.String(), &result); err != nil {
		return CodalSearchResult{}, fmt.Errorf("Codal filing search: %w", err)
	}
	if result.Page == 0 {
		result.Page = page
	}
	return result, nil
}

func getJSON(ctx context.Context, client *http.Client, endpoint string, destination any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("create upstream request: %w", err)
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "fa-IR,fa;q=0.9,en;q=0.7")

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
