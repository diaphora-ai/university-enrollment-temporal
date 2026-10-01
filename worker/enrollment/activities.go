package enrollment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

//An Activities struct whose methods are the activities; it holds the HTTP client and plan ids

type Activities struct {
	DiaphoraEnabled bool
	// TODO: build in worker/main.go with BaseURL, DIAPHORA_API_KEY and an http.Client.
	Client *DiaphoraClient
}

func toFml(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool, int, float64:
		return fmt.Sprintf("%v", x)
	default:
		data, _ := json.Marshal(x)
		return string(data)
	}
}

func toFMLParams(params map[string]any) map[string]string {
	result := make(map[string]string)
	for key, value := range params {
		result[key] = toFml(value)
	}
	return result
}

// TODO: add Item, DocumentRef and Attempt, plus NudgeInput and NotifyInput.
type ReviewInput struct {
	StudentID string `json:"student_id"`
}

// invokeDiaphora runs one plan (the stub when Diaphora is off) and decodes its output into T.
func invokeDiaphora[T any, PT interface {
	*T
	Validate() error
}](ctx context.Context, a *Activities, req DiaphoraRequest) (T, error) {
	var zero T
	params := toFMLParams(req.Parameters)

	var raw []byte
	var err error
	if !a.DiaphoraEnabled {
		raw, err = stubOutput(req.Plan, params)
	} else {
		planID, idErr := req.ResolvePlanID()
		if idErr != nil {
			return zero, temporal.NewNonRetryableApplicationError(idErr.Error(), "UnknownPlan", idErr)
		}
		//I still need to make a client fuck, go sdk would be very useful
		if a.Client == nil {
			return zero, errors.New("invokeDiaphora: Diaphora is enabled but no client is configured")
		}
		raw, err = a.Client.Run(ctx, req.Plan, planID, params)
	}
	if err != nil {
		return zero, err
	}

	out, err := decodeOutput[T, PT](raw)
	if err != nil {
		if activity.GetInfo(ctx).Attempt >= 2 {
			return zero, temporal.NewNonRetryableApplicationError(err.Error(), "PlanOutputInvalid", err)
		}
		return zero, fmt.Errorf("plan %s output failed schema check, retrying: %w", req.Plan, err)
	}
	return out, nil
}

// TODO: the four activities, each a method on *Activities that builds a
// DiaphoraRequest and returns invokeDiaphora[...]:
//   - CheckChecklist(ctx, studentID) (ChecklistStatus, error)
//   - ReviewDocument(ctx, ReviewInput) (DocumentReview, error): set out.Item = in.Item afterwards
//   - Nudge(ctx, NudgeInput) (NudgeResult, error): send idempotency_key from activity.GetInfo(ctx)
//   - NotifyAndRecord(ctx, NotifyInput) (NotifyAndRecordResult, error): check Fields against an
//     allow-list first; fail with a non-retryable "FieldNotAllowed" error
