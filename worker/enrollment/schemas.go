package enrollment

//No Zod: decode JSON into typed structs, then a Validate() error method per output

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// decodeOutput unmarshals a plan's output into T and validates it (replaces Zod).
func decodeOutput[T any, PT interface {
	*T
	Validate() error
}](raw []byte) (T, error) {
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("decode %T: %w", out, err)
	}
	return out, PT(&out).Validate()
}

type ChecklistStatus struct {
	FirstName         string       `json:"first_name"`
	Program           string       `json:"program"`
	Items             []StatusItem `json:"items"`
	Holds             []string     `json:"holds"`
	RegisteredCredits float64      `json:"registered_credits"`
}

type StatusItem struct {
	Key           string    `json:"key"`
	State         ItemState `json:"state"`
	DueDate       time.Time `json:"due_date"`
	OfficeContact string    `json:"office_contact"`
}

func (s ChecklistStatus) Validate() error {
	if len(s.Items) == 0 {
		return errors.New("no checklist items")
	}
	for _, it := range s.Items {
		if it.Key == "" || it.OfficeContact == "" {
			return fmt.Errorf("item %q is missing its key or office contact", it.Key)
		}
		if it.State != ItemMissing && it.State != ItemComplete && it.State != ItemWaived {
			return fmt.Errorf("item %q has unknown state %q", it.Key, it.State)
		}
	}
	return nil
}

type Verdict string

const (
	VerdictAccepted Verdict = "accepted"
	VerdictRejected Verdict = "rejected"
	VerdictUnsure   Verdict = "unsure"
)

// DocumentReview is a recommendation; the workflow decides what to do with it.
type DocumentReview struct {
	Item       string            `json:"item"` // set by the workflow, not the plan
	Verdict    Verdict           `json:"verdict"`
	Reasons    []string          `json:"reasons"`
	Confidence float64           `json:"confidence"` // 0–1
	Fields     map[string]string `json:"fields"`     // extracted, e.g. issuing school and date
}

func (r DocumentReview) Validate() error {
	switch {
	case r.Verdict != VerdictAccepted && r.Verdict != VerdictRejected && r.Verdict != VerdictUnsure:
		return fmt.Errorf("unknown verdict %q", r.Verdict)
	case r.Verdict == VerdictRejected && len(r.Reasons) == 0:
		return errors.New("rejected without a reason")
	case r.Confidence < 0 || r.Confidence > 1:
		return fmt.Errorf("confidence %v is outside 0–1", r.Confidence)
	}
	return nil
}

// NudgeDraft is a message the nudge-draft plan wrote but nobody has sent. It echoes the deadline
// and contact as written, so we can check the message has them before it goes out.
type NudgeDraft struct {
	Subject       string `json:"subject"`
	Message       string `json:"message"`
	Deadline      string `json:"deadline"`
	OfficeContact string `json:"office_contact"`
}

func (n NudgeDraft) Validate() error {
	if strings.TrimSpace(n.Message) == "" {
		return errors.New("message is empty")
	}
	if n.Deadline == "" || !strings.Contains(n.Message, n.Deadline) {
		return errors.New("message does not state the deadline")
	}
	if n.OfficeContact == "" || !strings.Contains(n.Message, n.OfficeContact) {
		return errors.New("message does not include the office contact")
	}
	return nil
}

// NudgeSent is what SendNudge returns: the id the message was sent under.
type NudgeSent struct {
	MessageID string `json:"message_id"`
}

// NudgeResult is the audit record of one sent nudge, kept in EnrollmentStatus.Messages.
type NudgeResult struct {
	MessageID     string `json:"message_id"`
	Item          string `json:"item"`
	Message       string `json:"message"`
	Deadline      string `json:"deadline"`
	OfficeContact string `json:"office_contact"`
}

// RecordResult is what the record plan wrote to the SIS.
type RecordResult struct {
	RecordedFields []string `json:"recorded_fields"`
}

func (r RecordResult) Validate() error {
	if len(r.RecordedFields) == 0 {
		return errors.New("nothing was recorded")
	}
	return nil
}
