package enrollment

// Auth is an API key (DIAPHORA_API_KEY), sent as a bearer token.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"go.temporal.io/sdk/temporal"
)

const DefaultDiaphoraURL = "https://api.diaphora.ai/router" // per automations.barndoor.ai/docs/api

// DiaphoraHTTPTimeout stays under ActivityTimeout, so a slow plan fails as a retryable HTTP error
// instead of an activity timeout.
const DiaphoraHTTPTimeout = ActivityTimeout - 10*time.Second

type DiaphoraClient struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
}

// Run calls one plan synchronously and returns its result object as raw JSON. resources are files
// the plan loads with `resource "name"`; nil for plans that take none.
func (c *DiaphoraClient) Run(ctx context.Context, plan PlanKey, planID string, params, resources map[string]string) ([]byte, error) {
	req := map[string]any{"parameters": params}
	if resources != nil { // Diaphora rejects "resources": null
		req["resources"] = resources
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	endpoint := c.BaseURL + "/plan/" + url.PathEscape(planID) + "/_run"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)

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
		// Plain error: Temporal keeps retrying, so runs resume once the credential is fixed.
		return nil, fmt.Errorf("Diaphora 401 on %s: API key rejected, check DIAPHORA_API_KEY and restart the worker", plan)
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
	var sessions map[string]json.RawMessage
	if err := json.Unmarshal(run.Result, &sessions); err != nil {
		return nil, fmt.Errorf("plan %s: result is not an object: %w", plan, err)
	}
	out := sessions[planOutput[plan]]
	if len(out) == 0 || string(out) == "null" {
		return nil, fmt.Errorf("plan %s returned no %q session output", plan, planOutput[plan])
	}
	return out, nil
}
