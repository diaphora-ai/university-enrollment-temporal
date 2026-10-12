package enrollment

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

//An Activities struct whose methods are the activities; it holds the HTTP client and plan ids

type Activities struct {
	DiaphoraEnabled bool
	Client          *DiaphoraClient // built in worker/main.go; nil in stub mode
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
		raw, err = a.Client.Run(ctx, req.Plan, planID, params, req.Resources)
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

//Input structs

type ReviewInput struct {
	StudentID   string `json:"student_id"`
	Item        string `json:"item"`
	DocumentRef string `json:"document_ref"`
	Attempt     int    `json:"attempt"`
}

type NudgeInput struct {
	StudentID     string   `json:"student_id"`
	FirstName     string   `json:"first_name"`
	Item          string   `json:"item"`
	Deadline      string   `json:"deadline"`
	OfficeContact string   `json:"office_contact"`
	NudgeNumber   int      `json:"nudge_number"`
	Reasons       []string `json:"reasons"`
}

type NotifyInput struct {
	StudentID string            `json:"student_id"`
	Channel   string            `json:"channel"`
	Text      string            `json:"text"`
	Fields    map[string]string `json:"fields"`
}

func (a *Activities) CheckChecklist(ctx context.Context, studentID string) (ChecklistStatus, error) {
	return invokeDiaphora[ChecklistStatus](ctx, a, DiaphoraRequest{
		Plan:       PlanChecklistStatus,
		Parameters: map[string]any{"student_id": studentID},
	})
}

func (a *Activities) ReviewDocument(ctx context.Context, in ReviewInput) (DocumentReview, error) {
	req := DiaphoraRequest{
		Plan:       PlanReviewDocument,
		Parameters: map[string]any{"student_id": in.StudentID, "item": in.Item, "document_ref": in.DocumentRef, "attempt": in.Attempt},
	}
	if a.DiaphoraEnabled { // the stub never opens the file
		doc, err := readDocument(in.DocumentRef)
		if err != nil {
			return DocumentReview{}, err
		}
		req.Resources = map[string]string{"document": doc}
	}
	out, err := invokeDiaphora[DocumentReview](ctx, a, req)
	if err != nil {
		return DocumentReview{}, err
	}
	out.Item = in.Item
	return out, nil
}

func readDocument(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", temporal.NewNonRetryableApplicationError("upload not found: "+path, "DocumentMissing", err)
	}
	if err != nil {
		return "", err
	}
	if utf8.Valid(data) {
		return string(data), nil
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

func (a *Activities) Nudge(ctx context.Context, in NudgeInput) (NudgeResult, error) {
	info := activity.GetInfo(ctx)
	idempotencyKey := info.WorkflowExecution.ID + "/" + info.ActivityID

	return invokeDiaphora[NudgeResult](ctx, a, DiaphoraRequest{
		Plan: PlanNudge,
		Parameters: map[string]any{
			"student_id":      in.StudentID,
			"first_name":      in.FirstName,
			"item":            in.Item,
			"deadline":        in.Deadline,
			"office_contact":  in.OfficeContact,
			"nudge_number":    in.NudgeNumber,
			"reasons":         strings.Join(in.Reasons, "; "),
			"idempotency_key": idempotencyKey,
		},
	})
}

var allowedFields = map[string]bool{
	"enrollment_status":    true,
	"transcript_status":    true,
	"financial_aid_status": true,
	"orientation_status":   true,
}

func (a *Activities) NotifyAndRecord(ctx context.Context, in NotifyInput) (NotifyAndRecordResult, error) {
	for key := range in.Fields {
		if !allowedFields[key] {
			return NotifyAndRecordResult{}, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("field not allowed: %s", key), "FieldNotAllowed", nil)
		}
	}
	return invokeDiaphora[NotifyAndRecordResult](ctx, a, DiaphoraRequest{
		Plan:       PlanNotifyAndRecord,
		Parameters: map[string]any{"student_id": in.StudentID, "channel": in.Channel, "text": in.Text, "fields": in.Fields},
	})
}
