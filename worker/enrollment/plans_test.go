package enrollment

import "testing"

func TestResolvePlanID(t *testing.T) {
	t.Setenv("DIAPHORA_PLAN_NUDGE_DRAFT", "plan-from-env")
	t.Setenv("DIAPHORA_PLAN_CHECKLIST", "")

	tests := []struct {
		name    string
		req     DiaphoraRequest
		want    string
		wantErr bool
	}{
		{"override wins", DiaphoraRequest{Plan: PlanNudgeDraft, PlanID: "plan-override"}, "plan-override", false},
		{"from env", DiaphoraRequest{Plan: PlanNudgeDraft}, "plan-from-env", false},
		{"env not set", DiaphoraRequest{Plan: PlanChecklistStatus}, "", true},
		{"unknown plan", DiaphoraRequest{Plan: "intake"}, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.req.ResolvePlanID()
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("ResolvePlanID() = %q, %v; want %q, wantErr %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}
