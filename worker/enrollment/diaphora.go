package enrollment

//Replaces the TypeScript SDK with plain http calls. I need to make a go sdk.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"go.temporal.io/sdk/temporal"
)

type DiaphoraClient struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
}

// Run calls one plan and returns its output as raw JSON.
func (c *DiaphoraClient) Run(ctx context.Context, plan PlanKey, planID string, params map[string]string) ([]byte, error) {
	body, err := json.Marshal(map[string]any{"planId": planID, "parameters": params}) // CONFIRM request shape
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/plans/run", bytes.NewReader(body)) // CONFIRM endpoint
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

	if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("Diaphora %d on %s: %s", resp.StatusCode, plan, raw), "PlanRejected", nil)
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Diaphora %d on %s", resp.StatusCode, plan) // 429 or 5xx: Temporal retries
	}

	var run struct {
		Status string          `json:"status"` // CONFIRM field names
		Error  string          `json:"error"`
		Output json.RawMessage `json:"output"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &run); err != nil {
		return nil, fmt.Errorf("plan %s: response is not JSON: %w", plan, err)
	}

	if run.Status != "" && run.Status != "success" {
		detail := run.Error
		if detail == "" {
			detail = "no detail"
		}
		return nil, fmt.Errorf("plan %s ended %s: %s", plan, run.Status, detail) // plain error: Temporal retries
	}
	out := run.Output
	if isEmpty(out) {
		out = run.Result
	}
	if isEmpty(out) {
		out = raw
	}

	var s string
	if json.Unmarshal(out, &s) == nil {
		out = json.RawMessage(s)
	}
	return out, nil
}

func isEmpty(m json.RawMessage) bool {
	return len(m) == 0 || string(m) == "null"
}
