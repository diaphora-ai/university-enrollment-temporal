package enrollment

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// stubOutput returns canned plan output for DIAPHORA_ENABLED=0 for testing (also good for me to figure out what I need for the real implementation).
func stubOutput(plan PlanKey, p map[string]string) ([]byte, error) {
	id := p["student_id"]
	transcriptMissing := strings.Contains(id, "TRANSCRIPT") || strings.Contains(id, "BADDOC") || strings.Contains(id, "UNCLEAR")
	switch plan {
	case PlanChecklistStatus:
		transcript := ItemComplete
		if transcriptMissing {
			transcript = ItemMissing
		}
		return json.Marshal(ChecklistStatus{
			FirstName: "Ana",
			Program:   "Biology BS",
			Items: []StatusItem{
				{Key: "transcript", State: transcript, OfficeContact: "registrar@example.edu"},
				{Key: "financial_aid", State: ItemComplete, OfficeContact: "finaid@example.edu"},
				{Key: "orientation", State: ItemComplete, OfficeContact: "orientation@example.edu"},
			},
			RegisteredCredits: 12,
		})

	case PlanReviewDocument:
		review := DocumentReview{Verdict: VerdictAccepted, Confidence: 0.95}
		switch {
		case strings.Contains(id, "BADDOC") && p["attempt"] == "1":
			review = DocumentReview{Verdict: VerdictRejected, Reasons: []string{"unofficial copy: the transcript has no registrar seal"}, Confidence: 0.9}
		case strings.Contains(id, "UNCLEAR"):
			review = DocumentReview{Verdict: VerdictUnsure, Reasons: []string{"scan is too blurry to read the issuing school"}, Confidence: 0.4}
		}
		return json.Marshal(review)

	case PlanNudge:
		msg := fmt.Sprintf("Hi %s, we still need your %s. It's due %s. Questions? Contact %s.",
			p["first_name"], p["item"], p["deadline"], p["office_contact"])
		if p["reasons"] != "" {
			msg += " About your last upload: " + p["reasons"]
		}
		return json.Marshal(NudgeResult{
			MessageID:     "stub-" + p["idempotency_key"],
			Message:       msg,
			Deadline:      p["deadline"],
			OfficeContact: p["office_contact"],
		})

	case PlanNotifyAndRecord:
		out := NotifyAndRecordResult{}
		if p["channel"] != "" {
			out.SlackMessageTS = "stub-ts"
		}
		// fields arrives as JSON: toFml turns the map into a string.
		var fields map[string]string
		if p["fields"] != "" {
			if err := json.Unmarshal([]byte(p["fields"]), &fields); err != nil {
				return nil, fmt.Errorf("stub notify-and-record: fields: %w", err)
			}
		}
		for k := range fields {
			out.RecordedFields = append(out.RecordedFields, k)
		}
		sort.Strings(out.RecordedFields)
		return json.Marshal(out)

	default:
		return nil, fmt.Errorf("unknown plan: %s", plan)
	}
}
