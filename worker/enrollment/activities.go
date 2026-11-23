package enrollment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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

type RecordInput struct {
	StudentID string            `json:"student_id"`
	Fields    map[string]string `json:"fields"`
}

func (a *Activities) CheckChecklist(ctx context.Context, studentID string) (ChecklistStatus, error) {
	return invokeDiaphora[ChecklistStatus](ctx, a, DiaphoraRequest{
		Plan:       PlanChecklistStatus,
		Parameters: map[string]any{"student_id": studentID},
	})
}

func (a *Activities) ReviewDocument(ctx context.Context, in ReviewInput) (DocumentReview, error) {
	out, err := invokeDiaphora[DocumentReview](ctx, a, DiaphoraRequest{
		Plan:       PlanReviewDocument,
		Parameters: map[string]any{"student_id": in.StudentID, "item": in.Item, "document_ref": in.DocumentRef, "attempt": in.Attempt},
	})
	if err != nil {
		return DocumentReview{}, err
	}
	out.Item = in.Item
	return out, nil
}

// DraftNudge writes a reminder without sending it. Its output is validated (deadline and office
// contact present) before the workflow hands it to SendNudge, so a bad draft never reaches a student.
// Safe to retry: nothing leaves the building.
func (a *Activities) DraftNudge(ctx context.Context, in NudgeInput) (NudgeDraft, error) {
	return invokeDiaphora[NudgeDraft](ctx, a, DiaphoraRequest{
		Plan: PlanNudgeDraft,
		Parameters: map[string]any{
			"student_id":     in.StudentID,
			"first_name":     in.FirstName,
			"item":           in.Item,
			"deadline":       in.Deadline,
			"office_contact": in.OfficeContact,
			"nudge_number":   in.NudgeNumber,
			"reasons":        strings.Join(in.Reasons, "; "),
		},
	})
}

type SendNudgeInput struct {
	StudentID string `json:"student_id"`
	Subject   string `json:"subject"`
	Message   string `json:"message"`
}

// SendNudge is the outbox for nudges. Email isn't wired up yet, so it fakes the send: it logs the
// message and returns an id. Diaphora still writes and the workflow still checks every message; the
// text is kept in the run's status, where the console shows it. A real sender (an email plan, or
// an email API) replaces this body and nothing else. The workflow runs it with one attempt.
func (a *Activities) SendNudge(ctx context.Context, in SendNudgeInput) (NudgeSent, error) {
	info := activity.GetInfo(ctx)
	id := "fake-email/" + info.WorkflowExecution.ID + "/" + info.ActivityID
	activity.GetLogger(ctx).Info("fake email: not sent", "student", in.StudentID, "subject", in.Subject, "id", id)
	return NudgeSent{MessageID: id}, nil
}

var allowedFields = map[string]bool{
	"enrollment_status":    true,
	"transcript_status":    true,
	"financial_aid_status": true,
	"orientation_status":   true,
}

// Record writes allow-listed fields to the SIS through the record plan.
func (a *Activities) Record(ctx context.Context, in RecordInput) (RecordResult, error) {
	for key := range in.Fields {
		if !allowedFields[key] {
			return RecordResult{}, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("field not allowed: %s", key), "FieldNotAllowed", nil)
		}
	}
	return invokeDiaphora[RecordResult](ctx, a, DiaphoraRequest{
		Plan:       PlanRecord,
		Parameters: map[string]any{"student_id": in.StudentID, "fields": in.Fields},
	})
}
