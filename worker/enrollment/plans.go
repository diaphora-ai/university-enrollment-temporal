package enrollment

//Plan keys become const strings. No generic output map; each call decodes into its own struct.
import (
	"fmt"
	"os"
)

// PlanKey names a Diaphora plan. It picks the default plan id and the output schema.
type PlanKey string

const (
	PlanChecklistStatus PlanKey = "checklist-status"
	PlanReviewDocument  PlanKey = "review-document"
	PlanNudgeDraft      PlanKey = "nudge-draft" // writes the message; checked in Go before anything is sent
	PlanRecord          PlanKey = "record" // writes allow-listed SIS fields
)

// planEnv maps each plan to the env var that holds its default plan id.
var planEnv = map[PlanKey]string{
	PlanChecklistStatus: "DIAPHORA_PLAN_CHECKLIST",
	PlanReviewDocument:  "DIAPHORA_PLAN_REVIEW_DOC",
	PlanNudgeDraft:      "DIAPHORA_PLAN_NUDGE_DRAFT",
	PlanRecord:          "DIAPHORA_PLAN_RECORD",
}

// PlanEnv returns each plan's env var, so the worker can check them all at startup.
func PlanEnv() map[PlanKey]string { return planEnv }

// planOutput is the session whose output is the plan's result
var planOutput = map[PlanKey]string{
	PlanChecklistStatus: "read_record",
	PlanReviewDocument:  "review",
	PlanNudgeDraft:      "draft",
	PlanRecord:          "response",
}

// DiaphoraRequest is one plan invocation.
type DiaphoraRequest struct {
	Plan       PlanKey           `json:"plan"`
	Parameters map[string]any    `json:"parameters"`          // converted for FML: booleans "true"/"false", objects JSON
	Resources  map[string]string `json:"resources,omitempty"` // files the plan loads with `resource "name"`
	PlanID     string            `json:"planId,omitempty"`    // optional override, e.g. a new plan version under test
}

// ResolvePlanID returns the override if set, otherwise the plan's default id from the environment.
func (r DiaphoraRequest) ResolvePlanID() (string, error) {
	if r.PlanID != "" {
		return r.PlanID, nil
	}
	env, ok := planEnv[r.Plan]
	if !ok {
		return "", fmt.Errorf("unknown plan %q", r.Plan)
	}
	id := os.Getenv(env)
	if id == "" {
		return "", fmt.Errorf("plan %q has no id: set %s", r.Plan, env)
	}
	return id, nil
}
