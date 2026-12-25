package marketdata

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

func (c *TSETMCClient) CodalPreparedGlobal(ctx context.Context, top int) ([]CodalPreparedItem, error) {
	if top < 1 || top > 100 {
		return nil, fmt.Errorf("global Codal item limit must be between 1 and 100")
	}
	endpoint := c.baseURL + "/Codal/GetPreparedData/" + strconv.Itoa(top)
	var payload codalPreparedResponse
	if err := getJSON(ctx, c.http, endpoint, &payload); err != nil {
		return nil, fmt.Errorf("TSETMC global Codal prepared feed: %w", err)
	}
	for i := range payload.Items {
		payload.Items[i].Symbol = strings.TrimSpace(payload.Items[i].Symbol)
		payload.Items[i].Name = strings.TrimSpace(payload.Items[i].Name)
		payload.Items[i].Title = strings.TrimSpace(payload.Items[i].Title)
	}
	return payload.Items, nil
}
