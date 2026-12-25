package marketdata

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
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
	StatusCode          int
	RetryAfter          string
	RetryAfterHeader    string
	RetryAfterHeaderSet bool
	Body                string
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
	InsCode   StringValue     `json:"insCode"`
	Symbol    string          `json:"lVal18AFC"`
	Name      string          `json:"lVal30"`
	Flow      StringValue     `json:"flow"`
	FlowTitle string          `json:"flowTitle"`
	ISIN      string          `json:"cIsin"`
	LastDate  json.RawMessage `json:"lastDate"`
}

type tsetmcSearchResponse struct {
	Items []Instrument `json:"instrumentSearch"`
}

type TSETMCClient struct {
	baseURL            string
	http               *http.Client
	searchCacheEnabled bool
	searchCacheMu      sync.Mutex
	searchCache        map[string]userBotSearchCacheEntry
	userBotRequestMu   sync.Mutex
	nextUserBotRequest time.Time
}

type userBotSearchCacheEntry struct {
	expiresAt time.Time
	items     []Instrument
}

func NewTSETMCClient(client *http.Client, baseURL string) *TSETMCClient {
	useSearchCache := client == nil
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultTSETMCBaseURL
	}
	return &TSETMCClient{
		baseURL: strings.TrimRight(baseURL, "/"), http: client,
		searchCacheEnabled: useSearchCache,
		searchCache:        make(map[string]userBotSearchCacheEntry),
	}
}

// SearchUserBotInstruments mirrors the standalone Python user-bot search.
func (c *TSETMCClient) SearchUserBotInstruments(ctx context.Context, query string) ([]Instrument, error) {
	query = strings.Join(strings.Fields(strings.TrimSpace(query)), " ")
	if len([]rune(query)) < 2 || len([]rune(query)) > 40 {
		return nil, errors.New("عبارت جست‌وجو باید بین ۲ تا ۴۰ نویسه باشد.")
	}
	cacheKey := strings.ToLower(query)
	if c.searchCacheEnabled {
		if items, ok := c.cachedUserBotSearch(cacheKey); ok {
			return items, nil
		}
	}

	searchCtx := ctx
	cancel := func() {}
	if _, ok := ctx.Deadline(); !ok {
		searchCtx, cancel = context.WithTimeout(ctx, 8*time.Second)
	}
	defer cancel()

	endpoint := c.baseURL + "/Instrument/GetInstrumentSearch/" + url.PathEscape(query)
	var payload tsetmcSearchResponse
	if err := getJSONWithHeaders(searchCtx, c.http, endpoint, &payload, map[string]string{
		"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/126 Safari/537.36",
		"Accept":     "application/json,text/plain,*/*",
		"Referer":    "https://tsetmc.ir/",
		"Origin":     "https://tsetmc.ir",
	}); err != nil {
		return nil, fmt.Errorf("TSETMC user-bot symbol search: %w", err)
	}

	results := make([]Instrument, 0, 10)
	for _, item := range payload.Items {
		if item.LastDate != nil {
			raw := strings.TrimSpace(string(item.LastDate))
			if raw == "null" {
				raw = ""
			}
			raw = strings.Trim(raw, "\"")
			if raw == "" || raw == "false" {
				continue
			}
			if lastDate, err := strconv.ParseInt(raw, 10, 64); err == nil && lastDate == 0 {
				continue
			}
		}
		code := strings.TrimSpace(string(item.InsCode))
		symbol := strings.TrimSpace(item.Symbol)
		if code == "" || symbol == "" || len(code) > 48 {
			continue
		}
		item.InsCode = StringValue(code)
		item.Symbol = symbol
		item.Name = strings.TrimSpace(item.Name)
		item.FlowTitle = strings.TrimSpace(item.FlowTitle)
		results = append(results, item)
		if len(results) >= 10 {
			break
		}
	}
	if c.searchCacheEnabled {
		c.storeUserBotSearch(cacheKey, results)
	}
	return append([]Instrument(nil), results...), nil
}

func (c *TSETMCClient) cachedUserBotSearch(key string) ([]Instrument, bool) {
	now := time.Now()
	c.searchCacheMu.Lock()
	defer c.searchCacheMu.Unlock()
	entry, ok := c.searchCache[key]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.searchCache, key)
		return nil, false
	}
	return append([]Instrument(nil), entry.items...), true
}

func (c *TSETMCClient) storeUserBotSearch(key string, items []Instrument) {
	now := time.Now()
	c.searchCacheMu.Lock()
	defer c.searchCacheMu.Unlock()
	for cacheKey, entry := range c.searchCache {
		if !now.Before(entry.expiresAt) {
			delete(c.searchCache, cacheKey)
		}
	}
	if len(c.searchCache) >= 256 {
		var oldestKey string
		var oldestExpiry time.Time
		for cacheKey, entry := range c.searchCache {
			if oldestKey == "" || entry.expiresAt.Before(oldestExpiry) {
				oldestKey = cacheKey
				oldestExpiry = entry.expiresAt
			}
		}
		delete(c.searchCache, oldestKey)
	}
	c.searchCache[key] = userBotSearchCacheEntry{
		expiresAt: now.Add(90 * time.Second),
		items:     append([]Instrument(nil), items...),
	}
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

type UserBotMarketMessage struct {
	ID          StringValue
	Alternative StringValue
	LegacyID    StringValue
	LegacyIDN   StringValue
	Date        StringValue
	Time        StringValue
	Title       StringValue
	Body        StringValue
	raw         []byte
}

func (m *UserBotMarketMessage) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID          StringValue `json:"tseMsgIdn"`
		Alternative StringValue `json:"msgId"`
		LegacyID    StringValue `json:"id"`
		LegacyIDN   StringValue `json:"idn"`
		Date        StringValue `json:"dEven"`
		DateAlt     StringValue `json:"date"`
		Time        StringValue `json:"hEven"`
		TimeAlt     StringValue `json:"time"`
		Title       StringValue `json:"tseTitle"`
		TitleAlt    StringValue `json:"title"`
		Body        StringValue `json:"tseDesc"`
		Content     StringValue `json:"content"`
		Desc        StringValue `json:"desc"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	m.ID = wire.ID
	m.Alternative = wire.Alternative
	m.LegacyID = wire.LegacyID
	m.LegacyIDN = wire.LegacyIDN
	m.Date = wire.Date
	if m.Date == "" {
		m.Date = wire.DateAlt
	}
	m.Time = wire.Time
	if m.Time == "" {
		m.Time = wire.TimeAlt
	}
	m.Title = wire.Title
	if m.Title == "" {
		m.Title = wire.TitleAlt
	}
	m.Body = wire.Body
	if m.Body == "" {
		m.Body = wire.Content
	}
	if m.Body == "" {
		m.Body = wire.Desc
	}
	m.raw = append(m.raw[:0], data...)
	return nil
}

// ExternalID follows the standalone Python user-bot's ID preference and
// deterministic JSON SHA-256 fallback for rows without a source ID.
func (m UserBotMarketMessage) ExternalID() string {
	for _, value := range []StringValue{m.ID, m.Alternative, m.LegacyID, m.LegacyIDN} {
		if strings.TrimSpace(string(value)) != "" {
			return strings.TrimSpace(string(value))
		}
	}
	raw := m.raw
	if len(raw) == 0 {
		raw, _ = json.Marshal(map[string]string{
			"dEven": string(m.Date), "hEven": string(m.Time),
			"tseTitle": string(m.Title), "tseDesc": string(m.Body),
		})
	}
	var canonical any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&canonical); err == nil {
		var payload bytes.Buffer
		encoder := json.NewEncoder(&payload)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(canonical); err == nil {
			raw = bytes.TrimSpace(payload.Bytes())
		}
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (c *TSETMCClient) waitUserBotRequestSlot(ctx context.Context) error {
	c.userBotRequestMu.Lock()
	now := time.Now()
	wait := time.Duration(0)
	if now.Before(c.nextUserBotRequest) {
		wait = c.nextUserBotRequest.Sub(now)
		c.nextUserBotRequest = c.nextUserBotRequest.Add(350 * time.Millisecond)
	} else {
		c.nextUserBotRequest = now.Add(350 * time.Millisecond)
	}
	c.userBotRequestMu.Unlock()

	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// MessagesByInsCode reads the per-instrument observer-message history used by
// the independent personal-watchlist bot. Requests share a 350ms gate.
func (c *TSETMCClient) MessagesByInsCode(ctx context.Context, insCode string) ([]UserBotMarketMessage, error) {
	insCode = strings.TrimSpace(insCode)
	if insCode == "" || len(insCode) > 64 {
		return nil, errors.New("TSETMC instrument code is invalid")
	}
	for _, r := range insCode {
		if r < '0' || r > '9' {
			return nil, errors.New("TSETMC instrument code must be numeric")
		}
	}
	requestCtx := ctx
	cancel := func() {}
	if _, ok := ctx.Deadline(); !ok {
		requestCtx, cancel = context.WithTimeout(ctx, 20*time.Second)
	}
	defer cancel()
	if err := c.waitUserBotRequestSlot(requestCtx); err != nil {
		return nil, err
	}

	endpoint := c.baseURL + "/Msg/GetMsgByInsCode/" + url.PathEscape(insCode)
	var payload struct {
		Items json.RawMessage `json:"msg"`
	}
	if err := getJSONWithHeaders(requestCtx, c.http, endpoint, &payload, map[string]string{
		"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/126 Safari/537.36",
		"Accept":     "application/json,text/plain,*/*",
		"Referer":    "https://tsetmc.ir/",
		"Origin":     "https://tsetmc.ir",
	}); err != nil {
		return nil, fmt.Errorf("TSETMC user-bot instrument messages: %w", err)
	}
	if len(payload.Items) == 0 {
		return []UserBotMarketMessage{}, nil
	}
	if strings.TrimSpace(string(payload.Items)) == "null" {
		return nil, errors.New("TSETMC user-bot message list is invalid")
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(payload.Items, &rows); err != nil {
		return nil, fmt.Errorf("decode TSETMC user-bot message list: %w", err)
	}
	messages := make([]UserBotMarketMessage, 0, len(rows))
	for _, row := range rows {
		trimmed := bytes.TrimSpace(row)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var message UserBotMarketMessage
		if err := json.Unmarshal(trimmed, &message); err != nil {
			return nil, fmt.Errorf("decode TSETMC user-bot message row: %w", err)
		}
		messages = append(messages, message)
	}
	return messages, nil
}

type TSETMCInstrumentState struct {
	ID               StringValue
	InsCode          StringValue
	Date             StringValue
	Time             StringValue
	Symbol           StringValue
	StateTitle       StringValue
	StateValue       StringValue
	UnderSupervision StringValue
}

func (s *TSETMCInstrumentState) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID               StringValue `json:"idn"`
		InsCode          StringValue `json:"insCode"`
		Date             StringValue `json:"dEven"`
		Time             StringValue `json:"hEven"`
		Symbol           StringValue `json:"lVal18AFC"`
		StateTitle       StringValue `json:"cEtavalTitle"`
		StateValue       StringValue `json:"cEtaval"`
		UnderSupervision StringValue `json:"underSupervision"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	s.ID = wire.ID
	s.InsCode = wire.InsCode
	s.Date = wire.Date
	s.Time = wire.Time
	s.Symbol = wire.Symbol
	s.StateTitle = wire.StateTitle
	s.StateValue = wire.StateValue
	s.UnderSupervision = wire.UnderSupervision
	return nil
}

// InstrumentStateTop reads the rolling market-wide state feed. The same
// request gate is shared with per-instrument user-bot collection, as in Python.
func (c *TSETMCClient) InstrumentStateTop(ctx context.Context, top int) ([]TSETMCInstrumentState, int, error) {
	if top < 1 || top > 500 {
		return nil, 0, errors.New("TSETMC instrument-state limit must be between 1 and 500")
	}
	if err := c.waitUserBotRequestSlot(ctx); err != nil {
		return nil, 0, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	endpoint := c.baseURL + "/MarketData/GetInstrumentStateTop/" + strconv.Itoa(top)
	var payload struct {
		Rows json.RawMessage `json:"instrumentState"`
	}
	if err := getJSONWithHeaders(requestCtx, c.http, endpoint, &payload, map[string]string{
		"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/126 Safari/537.36",
		"Accept":     "application/json,text/plain,*/*",
		"Referer":    "https://tsetmc.ir/",
		"Origin":     "https://tsetmc.ir",
	}); err != nil {
		return nil, 0, fmt.Errorf("TSETMC instrument state top: %w", err)
	}
	if len(payload.Rows) == 0 {
		return []TSETMCInstrumentState{}, 0, nil
	}
	if strings.TrimSpace(string(payload.Rows)) == "null" {
		return nil, 0, errors.New("TSETMC instrument-state list is invalid")
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(payload.Rows, &rows); err != nil {
		return nil, 0, fmt.Errorf("decode TSETMC instrument-state list: %w", err)
	}
	items := make([]TSETMCInstrumentState, 0, len(rows))
	for _, raw := range rows {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var item TSETMCInstrumentState
		if err := json.Unmarshal(trimmed, &item); err != nil {
			return nil, 0, fmt.Errorf("decode TSETMC instrument-state row: %w", err)
		}
		items = append(items, item)
	}
	return items, len(rows), nil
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
	if err := c.waitUserBotRequestSlot(ctx); err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	endpoint := c.baseURL + "/Codal/GetPreparedDataByInsCode/" + strconv.Itoa(top) + "/" + instrumentCode
	var payload codalPreparedResponse
	if err := getJSONWithHeaders(requestCtx, c.http, endpoint, &payload, map[string]string{
		"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/126 Safari/537.36",
		"Accept":     "application/json,text/plain,*/*",
		"Referer":    "https://tsetmc.ir/",
		"Origin":     "https://tsetmc.ir",
	}); err != nil {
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
	if err := getCodalSearchResult(ctx, c.http, endpoint.String(), &result); err != nil {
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
		return &HTTPError{
			StatusCode:          resp.StatusCode,
			RetryAfter:          resp.Header.Get("Retry-After"),
			RetryAfterHeader:    resp.Header.Get("Retry-After"),
			RetryAfterHeaderSet: true,
			Body:                detail,
		}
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

type codalXMLNode struct {
	XMLName  xml.Name
	Text     string         `xml:",chardata"`
	Children []codalXMLNode `xml:",any"`
}

func getCodalSearchResult(ctx context.Context, client *http.Client, endpoint string, destination *CodalSearchResult) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("create Codal request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/126 Safari/537.36")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "fa-IR,fa;q=0.9,en;q=0.8")
	req.Header.Set("Referer", "https://www.codal.ir/")
	req.Header.Set("Origin", "https://www.codal.ir")
	response, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("send Codal request: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read Codal response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return fmt.Errorf("Codal response exceeds %d bytes", maxResponseBytes)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		detail := strings.TrimSpace(string(body))
		if len(detail) > 512 {
			detail = detail[:512]
		}
		return &HTTPError{
			StatusCode:          response.StatusCode,
			RetryAfter:          response.Header.Get("Retry-After"),
			RetryAfterHeader:    response.Header.Get("Retry-After"),
			RetryAfterHeaderSet: true,
			Body:                detail,
		}
	}
	if err := json.Unmarshal(body, destination); err == nil {
		return nil
	}
	if err := parseCodalXMLResponse(body, destination); err == nil {
		return nil
	}
	return errors.New("Codal response is neither valid JSON nor supported XML")
}

func parseCodalXMLResponse(body []byte, destination *CodalSearchResult) error {
	var root codalXMLNode
	if err := xml.Unmarshal(body, &root); err != nil {
		return err
	}
	var totalText string
	letters := make([]CodalLetter, 0)
	var visit func(codalXMLNode)
	visit = func(node codalXMLNode) {
		name := strings.ToLower(strings.TrimSpace(node.XMLName.Local))
		switch name {
		case "total":
			if totalText == "" {
				totalText = strings.TrimSpace(node.Text)
			}
		case "codalletterheaderdto":
			letter := CodalLetter{}
			for _, child := range node.Children {
				value := strings.TrimSpace(child.Text)
				switch strings.ToLower(strings.TrimSpace(child.XMLName.Local)) {
				case "tracingno":
					letter.TracingNo = StringValue(value)
				case "symbol":
					letter.Symbol = value
				case "companyname":
					letter.CompanyName = value
				case "title":
					letter.Title = value
				case "lettercode":
					letter.LetterCode = value
				case "publishdatetime":
					letter.PublishDate = value
				case "sentdatetime":
					letter.SentDate = value
				case "publishdatetime_gregorian":
					letter.PublishDateTimeGregorian = StringValue(value)
				case "sentdatetime_gregorian":
					letter.SentDateTimeGregorian = StringValue(value)
				case "published":
					letter.Published = StringValue(value)
				case "sent":
					letter.Sent = StringValue(value)
				case "url":
					letter.URL = value
				case "pdfurl":
					letter.PDFURL = value
				case "excelurl":
					letter.ExcelURL = value
				case "attachmenturl":
					letter.AttachmentURL = value
				}
			}
			letters = append(letters, letter)
			return
		}
		for _, child := range node.Children {
			visit(child)
		}
	}
	visit(root)
	normalizedTotal := strings.ReplaceAll(strings.ReplaceAll(NormalizePersian(totalText), ",", ""), "٬", "")
	total := 0
	if normalizedTotal != "" {
		parsed, err := strconv.Atoi(normalizedTotal)
		if err != nil || parsed < 0 {
			return errors.New("Codal XML total count is invalid")
		}
		total = parsed
	}
	if totalText == "" && len(letters) == 0 {
		return errors.New("Codal XML response does not contain a total or report entries")
	}
	destination.Total = total
	destination.Letters = letters
	return nil
}
