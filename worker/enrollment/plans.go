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
	PlanNudge           PlanKey = "nudge"
	PlanNotifyAndRecord PlanKey = "notify-and-record"
)

// planEnv maps each plan to the env var that holds its default plan id.
var planEnv = map[PlanKey]string{
	PlanChecklistStatus: "DIAPHORA_PLAN_CHECKLIST",
	PlanReviewDocument:  "DIAPHORA_PLAN_REVIEW_DOC",
	PlanNudge:           "DIAPHORA_PLAN_NUDGE",
	PlanNotifyAndRecord: "DIAPHORA_PLAN_NOTIFY_RECORD",
}

// planOutput is the session whose output is the plan's result
var planOutput = map[PlanKey]string{
	PlanChecklistStatus: "read_record",
	PlanReviewDocument:  "review",
	PlanNudge:           "response",
	PlanNotifyAndRecord: "response",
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
