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
		credits := 12.0
		if strings.Contains(id, "NOCRED") { // everything done, but never registered for classes
			credits = 0
		}
		return json.Marshal(ChecklistStatus{
			FirstName: "Ana",
			Program:   "Biology BS",
			Items: []StatusItem{
				{Key: "transcript", State: transcript, OfficeContact: "registrar@example.edu"},
				{Key: "financial_aid", State: ItemComplete, OfficeContact: "finaid@example.edu"},
				{Key: "orientation", State: ItemComplete, OfficeContact: "orientation@example.edu"},
			},
			RegisteredCredits: credits,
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

	case PlanNudgeDraft:
		greeting := "Hi there"
		if p["first_name"] != "" {
			greeting = "Hi " + p["first_name"]
		}
		msg := fmt.Sprintf("%s, we still need your %s. It's due %s. Questions? Contact %s.",
			greeting, p["item"], p["deadline"], p["office_contact"])
		if p["reasons"] != "" {
			msg += " About your last upload: " + p["reasons"]
		}
		return json.Marshal(NudgeDraft{
			Subject:       "Reminder: your " + p["item"],
			Message:       msg,
			Deadline:      p["deadline"],
			OfficeContact: p["office_contact"],
		})

	case PlanRecord:
		// fields arrives as JSON: toFml turns the map into a string.
		var fields map[string]string
		if err := json.Unmarshal([]byte(p["fields"]), &fields); err != nil {
			return nil, fmt.Errorf("stub record: fields: %w", err)
		}
		out := RecordResult{}
		for k := range fields {
			out.RecordedFields = append(out.RecordedFields, k)
		}
		sort.Strings(out.RecordedFields)
		return json.Marshal(out)

	default:
		return nil, fmt.Errorf("unknown plan: %s", plan)
	}
}
