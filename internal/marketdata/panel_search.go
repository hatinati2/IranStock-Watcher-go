package marketdata

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const panelSymbolSearchLimit = 30

// PanelSymbol is the JSON contract returned by the Python panel's
// authenticated /api/symbol-search endpoint.
type PanelSymbol struct {
	InsCode string `json:"ins_code"`
	Symbol  string `json:"symbol"`
	Name    string `json:"name"`
	Flow    string `json:"flow"`
}

// SearchPanelSymbols preserves the upstream order and duplicates, matching
// app.py's search_symbols helper rather than the sorted watchlist-page search.
func (c *TSETMCClient) SearchPanelSymbols(ctx context.Context, query string) ([]PanelSymbol, error) {
	query = strings.TrimSpace(query)
	if len([]rune(query)) < 2 {
		return []PanelSymbol{}, nil
	}

	searchCtx := ctx
	cancel := func() {}
	if _, ok := ctx.Deadline(); !ok {
		searchCtx, cancel = context.WithTimeout(ctx, 20*time.Second)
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
		return nil, fmt.Errorf("TSETMC symbol search: %w", err)
	}

	capacity := len(payload.Items)
	if capacity > panelSymbolSearchLimit {
		capacity = panelSymbolSearchLimit
	}
	results := make([]PanelSymbol, 0, capacity)
	for _, item := range payload.Items {
		code := strings.TrimSpace(string(item.InsCode))
		symbol := strings.TrimSpace(item.Symbol)
		if code == "" || symbol == "" {
			continue
		}
		results = append(results, PanelSymbol{
			InsCode: code,
			Symbol:  symbol,
			Name:    strings.TrimSpace(item.Name),
			Flow:    strings.TrimSpace(item.FlowTitle),
		})
		if len(results) >= panelSymbolSearchLimit {
			break
		}
	}
	return results, nil
}
