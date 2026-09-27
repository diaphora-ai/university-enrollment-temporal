package enrollment

import "testing"

func TestValidate(t *testing.T) {
	item := StatusItem{Key: "transcript", State: ItemMissing, OfficeContact: "registrar@example.edu"}
	msg := "Hi Ana, your transcript is due August 1. Questions? registrar@example.edu"

	tests := []struct {
		name    string
		out     interface{ Validate() error }
		wantErr bool
	}{
		{"status ok", ChecklistStatus{Items: []StatusItem{item}}, false},
		{"status no items", ChecklistStatus{}, true},
		{"status no contact", ChecklistStatus{Items: []StatusItem{{Key: "transcript", State: ItemMissing}}}, true},
		{"status bad state", ChecklistStatus{Items: []StatusItem{{Key: "transcript", State: "done", OfficeContact: "x"}}}, true},

		{"review accepted", DocumentReview{Verdict: VerdictAccepted, Confidence: 0.9}, false},
		{"review rejected with reason", DocumentReview{Verdict: VerdictRejected, Reasons: []string{"unofficial copy"}}, false},
		{"review rejected without reason", DocumentReview{Verdict: VerdictRejected}, true},
		{"review bad verdict", DocumentReview{Verdict: "ok"}, true},
		{"review confidence above 1", DocumentReview{Verdict: VerdictUnsure, Confidence: 1.5}, true},

		{"nudge ok", NudgeResult{Message: msg, Deadline: "August 1", OfficeContact: "registrar@example.edu"}, false},
		{"nudge deadline not in message", NudgeResult{Message: msg, Deadline: "July 15", OfficeContact: "registrar@example.edu"}, true},
		{"nudge no contact", NudgeResult{Message: msg, Deadline: "August 1"}, true},

		{"notify posted", NotifyAndRecordResult{SlackMessageTS: "1727.0001"}, false},
		{"notify recorded", NotifyAndRecordResult{RecordedFields: []string{"enrollment_status"}}, false},
		{"notify nothing", NotifyAndRecordResult{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.out.Validate(); (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestDecodeOutput(t *testing.T) {
	if _, err := decodeOutput[DocumentReview]([]byte(`{"verdict":"accepted","confidence":0.9}`)); err != nil {
		t.Fatalf("valid output: %v", err)
	}
	if _, err := decodeOutput[DocumentReview]([]byte(`{"verdict":"maybe"}`)); err == nil {
		t.Fatal("invalid verdict: want error")
	}
	if _, err := decodeOutput[DocumentReview]([]byte(`not json`)); err == nil {
		t.Fatal("bad JSON: want error")
	}
}
