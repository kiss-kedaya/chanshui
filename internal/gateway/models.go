package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

func (c *Client) fetchModelListOnce(ctx context.Context, useAnthropic bool) ([]string, int, string, error) {
	base := apiBase(c.BaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, 0, "", err
	}
	if useAnthropic {
		if c.Key != "" {
			req.Header.Set("x-api-key", c.Key)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("User-Agent", c.ua())
	} else {
		if c.Key != "" {
			req.Header.Set("Authorization", "Bearer "+c.Key)
		}
		req.Header.Set("User-Agent", c.compatibleUA())
	}
	res, err := c.http().Do(req)
	if err != nil {
		return nil, 0, Redact(err.Error()), nil
	}
	defer res.Body.Close()
	status := res.StatusCode
	var data struct{ Data []struct{ ID string } }
	decErr := json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&data)
	if status == http.StatusOK && decErr == nil && data.Data != nil {
		ids := make([]string, 0, len(data.Data))
		for _, m := range data.Data {
			ids = append(ids, m.ID)
		}
		return ids, status, "", nil
	}
	return nil, status, "invalid model list JSON", nil
}

func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	var last string
	status := 0
	for attempt := 0; attempt <= c.retries(); attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var (
			ids []string
			err error
		)
		switch c.Mode {
		case "anthropic":
			ids, status, last, err = c.fetchModelListOnce(ctx, true)
		case "openai", "chat", "responses":
			ids, status, last, err = c.fetchModelListOnce(ctx, false)
		default:
			ids, status, last, err = c.fetchModelListOnce(ctx, false)
			if err == nil && ids == nil && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
				ids, status, last, err = c.fetchModelListOnce(ctx, true)
			}
		}
		if err != nil {
			return nil, err
		}
		if ids != nil {
			return ids, nil
		}
		if attempt < c.retries() {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(1<<attempt) * 250 * time.Millisecond):
			}
		}
	}
	return nil, fmt.Errorf("%s", FriendlyError(status, last, c.retries()+1))
}
