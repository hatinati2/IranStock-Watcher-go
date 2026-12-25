package marketdata

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

func (c *TSETMCClient) CodalPreparedGlobal(ctx context.Context, top int) ([]CodalPreparedItem, error) {
	if top < 1 || top > 100 {
		return nil, fmt.Errorf("global Codal item limit must be between 1 and 100")
	}
	if err := c.waitUserBotRequestSlot(ctx); err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	endpoint := c.baseURL + "/Codal/GetPreparedData/" + strconv.Itoa(top)
	var payload codalPreparedResponse
	if err := getJSONWithHeaders(requestCtx, c.http, endpoint, &payload, map[string]string{
		"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/126 Safari/537.36",
		"Accept":     "application/json,text/plain,*/*",
		"Referer":    "https://tsetmc.ir/",
		"Origin":     "https://tsetmc.ir",
	}); err != nil {
		return nil, fmt.Errorf("TSETMC global Codal prepared feed: %w", err)
	}
	for i := range payload.Items {
		payload.Items[i].Symbol = strings.TrimSpace(payload.Items[i].Symbol)
		payload.Items[i].Name = strings.TrimSpace(payload.Items[i].Name)
		payload.Items[i].Title = strings.TrimSpace(payload.Items[i].Title)
	}
	return payload.Items, nil
}
