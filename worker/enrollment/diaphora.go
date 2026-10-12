package enrollment

// Auth is a session token pasted into the env for the demo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"go.temporal.io/sdk/temporal"
)

const DefaultDiaphoraURL = "https://api.diaphora.ai/router"

type DiaphoraClient struct {
	BaseURL      string
	SessionToken string
	HTTP         *http.Client
}

// Run calls one plan synchronously and returns its result object as raw JSON. resources are files
// the plan loads with `resource "name"`; nil for plans that take none.
func (c *DiaphoraClient) Run(ctx context.Context, plan PlanKey, planID string, params, resources map[string]string) ([]byte, error) {
	body, err := json.Marshal(map[string]any{"parameters": params, "resources": resources})
	if err != nil {
		return nil, err
	}
	endpoint := c.BaseURL + "/plan/" + url.PathEscape(planID) + "/_run"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Session-Token", c.SessionToken)

	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("Diaphora 401 on %s: session token rejected, set a fresh DIAPHORA_SESSION_TOKEN", plan)
	case resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests:
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("Diaphora %d on %s: %s", resp.StatusCode, plan, raw), "PlanRejected", nil)
	case resp.StatusCode >= 300:
		return nil, fmt.Errorf("Diaphora %d on %s", resp.StatusCode, plan) // 429 or 5xx: Temporal retries
	}

	var run struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &run); err != nil {
		return nil, fmt.Errorf("plan %s: response is not JSON: %w", plan, err)
	}
	if run.Error != nil && run.Error.Message != "" {
		return nil, fmt.Errorf("plan %s failed: %s", plan, run.Error.Message) // plain error: Temporal retries
	}
	if len(run.Result) == 0 || string(run.Result) == "null" {
		return nil, fmt.Errorf("plan %s returned no result", plan)
	}
	return run.Result, nil
}
