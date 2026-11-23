package enrollment

//Structs with json:"..." tags

import "time"

type EnrollmentInput struct {
	StudentID       string        `json:"student_id"`
	Term            string        `json:"term"`
	DepositDeadline time.Time     `json:"deposit_deadline"`
	CensusDate      time.Time     `json:"census_date"`
	CheckEvery      time.Duration `json:"check_every"`
	ReviewThreshold float64       `json:"review_threshold"` // 0–1 confidence
	ExtendBy        time.Duration `json:"extend_by"`
	// How long before the deposit deadline to send reminders. Empty means 7 and 2 days.
	DepositReminders []time.Duration `json:"deposit_reminders"`
}

// Stage is where the workflow is right now.
type Stage string

const (
	StageDeposit   Stage = "awaiting_deposit"
	StageChecklist Stage = "checklist"
	StageCensus    Stage = "awaiting_census"
	StageDone      Stage = "done"
)

// Outcome is the recorded result; "" until it's decided.
type Outcome string

const (
	OutcomeEnrolled    Outcome = "enrolled"
	OutcomeDeclined    Outcome = "declined"     // no deposit
	OutcomeNotEnrolled Outcome = "not_enrolled" // Registrar rejected at census
)

type ItemState string

const (
	ItemMissing  ItemState = "missing"
	ItemComplete ItemState = "complete"
	ItemWaived   ItemState = "waived"
)

type ChecklistItem struct {
	Key     string    `json:"key"` // "transcript", "financial_aid", "orientation"
	State   ItemState `json:"state"`
	Nudges  int       `json:"nudges"`
	DueDate time.Time `json:"due_date"`
}

type DecisionAction string

const (
	DecisionWaive  DecisionAction = "waive"
	DecisionExtend DecisionAction = "extend"
	DecisionAccept DecisionAction = "accept"
	DecisionReject DecisionAction = "reject"
)

type OfficeDecision struct {
	Key    string         `json:"key"`
	Action DecisionAction `json:"action"`
	Reason string         `json:"reason"`
}

// OfficeRequest is a decision an office has been asked to make, shown in the portal's Office inbox.
type OfficeRequest struct {
	Key      string    `json:"key"`    // checklist item, or "census"
	Office   string    `json:"office"` // Registrar, Financial Aid, Orientation
	Question string    `json:"question"`
	Since    time.Time `json:"since"`
}

type DocumentUploaded struct {
	Item        string `json:"item"`
	DocumentRef string `json:"document_ref"`
}

// EnrollmentStatus is what the "status" query returns.
type EnrollmentStatus struct {
	Stage     Stage            `json:"stage"`
	Outcome   Outcome          `json:"outcome"`
	Checklist []ChecklistItem  `json:"checklist"`
	Pending   []string         `json:"pending"`  // item keys waiting on an office
	Requests  []OfficeRequest  `json:"requests"` // the same, with what each office was asked
	Reviews   []DocumentReview `json:"reviews"`
	Messages  []NudgeResult    `json:"messages"`
	Warnings  []string         `json:"warnings"` // problems the run survived, newest last
}

const (
	SignalDepositPaid      = "depositPaid"
	SignalChecklistUpdated = "checklistUpdated"
	SignalDocumentUploaded = "documentUploaded"
	SignalOfficeDecision   = "officeDecision"
	QueryStatus            = "status"
)
