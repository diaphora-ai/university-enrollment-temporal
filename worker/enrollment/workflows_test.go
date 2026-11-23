package enrollment

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
)

// The workflow on a simulated clock against the stub activities, which answer by student ID.

const day = 24 * time.Hour

type run struct {
	t   *testing.T
	env *testsuite.TestWorkflowEnvironment
}

func newRun(t *testing.T) *run {
	var s testsuite.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.RegisterActivity(&Activities{})
	return &run{t, env}
}

// at sends a signal at simulated time d after the start.
func (r *run) at(d time.Duration, name string, arg any) {
	r.env.RegisterDelayedCallback(func() { r.env.SignalWorkflow(name, arg) }, d)
}

// pendingAt records which keys wait on an office at time d.
func (r *run) pendingAt(d time.Duration, pending *[]string) {
	r.env.RegisterDelayedCallback(func() {
		v, err := r.env.QueryWorkflow(QueryStatus)
		var s EnrollmentStatus
		if err == nil {
			err = v.Get(&s)
		}
		if err != nil {
			r.t.Fatal(err)
		}
		*pending = s.Pending
	}, d)
}

// finish runs the workflow (deposit due in 10 days, census in 30) and returns its result.
func (r *run) finish(studentID string) EnrollmentStatus {
	r.t.Helper()
	now := r.env.Now()
	r.env.ExecuteWorkflow(EnrollmentWorkflow, EnrollmentInput{
		StudentID: studentID, Term: "F26", DepositDeadline: now.Add(10 * day), CensusDate: now.Add(30 * day),
		CheckEvery: day, ReviewThreshold: 0.8, ExtendBy: 5 * day,
	})
	var s EnrollmentStatus
	if err := r.env.GetWorkflowResult(&s); err != nil || !r.env.IsWorkflowCompleted() {
		r.t.Fatalf("workflow did not complete: %v", err)
	}
	return s
}

func transcript(s EnrollmentStatus) ChecklistItem {
	return s.Checklist[slices.IndexFunc(s.Checklist, func(it ChecklistItem) bool { return it.Key == "transcript" })]
}

func TestNoDepositIsDeclined(t *testing.T) {
	s := newRun(t).finish("NODEP1")
	if s.Outcome != OutcomeDeclined || len(s.Messages) != 2 {
		t.Fatalf("outcome %q with %d reminders, want declined after 2", s.Outcome, len(s.Messages))
	}
}

func TestCompleteChecklistIsEnrolledAtCensus(t *testing.T) {
	r := newRun(t)
	r.at(time.Hour, SignalDepositPaid, nil)
	s := r.finish("SMOOTH1")
	if s.Outcome != OutcomeEnrolled || len(s.Messages) != 0 {
		t.Fatalf("outcome %q with %d nudges, want enrolled with none", s.Outcome, len(s.Messages))
	}
}

func TestMissingItemEscalatesAfterTwoNudges(t *testing.T) {
	r := newRun(t)
	r.at(time.Hour, SignalDepositPaid, nil)
	var pending []string
	r.pendingAt(4*day, &pending)
	r.at(4*day+time.Minute, SignalOfficeDecision, OfficeDecision{Key: "transcript", Action: DecisionWaive})
	s := r.finish("TRANSCRIPT1")

	if !slices.Equal(pending, []string{"transcript"}) {
		t.Fatalf("pending before the decision = %v, want [transcript]", pending)
	}
	if tr := transcript(s); tr.Nudges != 2 || tr.State != ItemWaived || s.Outcome != OutcomeEnrolled {
		t.Fatalf("transcript %+v outcome %q, want 2 nudges, waived, enrolled", tr, s.Outcome)
	}
}

func TestRejectedUploadNudgesWithReasons(t *testing.T) {
	r := newRun(t)
	r.at(time.Hour, SignalDepositPaid, nil)
	upload := DocumentUploaded{Item: "transcript", DocumentRef: "uploads/transcript.pdf"}
	r.at(2*time.Hour, SignalDocumentUploaded, upload) // attempt 1: rejected
	r.at(3*time.Hour, SignalDocumentUploaded, upload) // attempt 2: accepted
	s := r.finish("BADDOC1")

	if len(s.Reviews) != 2 || s.Reviews[0].Verdict != VerdictRejected || s.Reviews[1].Verdict != VerdictAccepted {
		t.Fatalf("reviews = %+v, want rejected then accepted", s.Reviews)
	}
	if !slices.ContainsFunc(s.Messages, func(m NudgeResult) bool { return strings.Contains(m.Message, "unofficial copy") }) {
		t.Fatalf("no nudge quoted the rejection reason: %+v", s.Messages)
	}
	if transcript(s).State != ItemComplete || s.Outcome != OutcomeEnrolled {
		t.Fatalf("transcript %q outcome %q, want complete/enrolled", transcript(s).State, s.Outcome)
	}
}

func TestUnsureUploadGoesToOffice(t *testing.T) {
	r := newRun(t)
	r.at(time.Hour, SignalDepositPaid, nil)
	r.at(2*time.Hour, SignalDocumentUploaded, DocumentUploaded{Item: "transcript", DocumentRef: "uploads/scan.pdf"})
	var pending []string
	r.pendingAt(5*time.Hour, &pending)
	r.at(5*time.Hour+time.Minute, SignalOfficeDecision, OfficeDecision{Key: "transcript", Action: DecisionAccept})
	s := r.finish("UNCLEAR1")

	if !slices.Equal(pending, []string{"transcript"}) || len(s.Reviews) != 1 || s.Reviews[0].Verdict != VerdictUnsure {
		t.Fatalf("pending %v reviews %+v, want transcript sent to the office after one unsure review", pending, s.Reviews)
	}
	if transcript(s).State != ItemComplete || s.Outcome != OutcomeEnrolled {
		t.Fatalf("transcript %q outcome %q, want complete/enrolled", transcript(s).State, s.Outcome)
	}
}

// --- M2: guardrails and failure handling ---

var acts *Activities // nil receiver: only names the activity methods for OnActivity

func hasWarning(s EnrollmentStatus, substr string) bool {
	return slices.ContainsFunc(s.Warnings, func(w string) bool { return strings.Contains(w, substr) })
}

func TestBadDraftIsNeverSent(t *testing.T) {
	r := newRun(t)
	r.env.OnActivity(acts.DraftNudge, mock.Anything, mock.Anything).
		Return(NudgeDraft{}, temporal.NewNonRetryableApplicationError("no deadline", "PlanOutputInvalid", nil))
	sends := 0
	r.env.OnActivity(acts.SendNudge, mock.Anything, mock.Anything).
		Return(func(context.Context, SendNudgeInput) (NudgeSent, error) {
			sends++
			return NudgeSent{MessageID: "x"}, nil
		})
	r.at(time.Hour, SignalDepositPaid, nil)
	r.at(30*day+time.Hour, SignalOfficeDecision, OfficeDecision{Key: censusKey, Action: DecisionReject})
	s := r.finish("TRANSCRIPT1")

	if sends != 0 || len(s.Messages) != 0 {
		t.Fatalf("%d sends, %d messages: a draft that failed validation was sent", sends, len(s.Messages))
	}
	if !hasWarning(s, "draft failed") || transcript(s).Nudges != 0 {
		t.Fatalf("warnings %v, transcript %+v: want a draft warning and no counted nudges", s.Warnings, transcript(s))
	}
}

func TestDuplicateExtendAppliesOnce(t *testing.T) {
	r := newRun(t)
	start := r.env.Now()
	r.at(time.Hour, SignalDepositPaid, nil)
	// Nudges at 1h and 1d1h, escalation at 2d1h; then the Registrar clicks Extend twice.
	extend := OfficeDecision{Key: "transcript", Action: DecisionExtend}
	r.at(2*day+2*time.Hour, SignalOfficeDecision, extend)
	r.at(2*day+3*time.Hour, SignalOfficeDecision, extend)
	r.at(30*day+time.Hour, SignalOfficeDecision, OfficeDecision{Key: censusKey, Action: DecisionAccept})
	s := r.finish("TRANSCRIPT1")

	if want := start.Add(35 * day); !transcript(s).DueDate.Equal(want) {
		t.Fatalf("due date %v, want %v (census + one 5-day extension)", transcript(s).DueDate, want)
	}
	if !hasWarning(s, "ignored extend for transcript") {
		t.Fatalf("warnings %v: want the second extend reported as ignored", s.Warnings)
	}
}

func TestMissingItemAtCensusGoesToRegistrar(t *testing.T) {
	r := newRun(t)
	r.at(time.Hour, SignalDepositPaid, nil)
	var pending []string
	r.pendingAt(30*day+30*time.Minute, &pending)
	r.at(30*day+time.Hour, SignalOfficeDecision, OfficeDecision{Key: censusKey, Action: DecisionReject})
	s := r.finish("TRANSCRIPT1") // 15 credits, but the transcript never arrives

	if !slices.Equal(pending, []string{censusKey}) || s.Outcome != OutcomeNotEnrolled {
		t.Fatalf("pending at census %v, outcome %q: want [census] and not_enrolled", pending, s.Outcome)
	}
}

func TestNoCreditsAtCensusGoesToRegistrar(t *testing.T) {
	r := newRun(t)
	r.at(time.Hour, SignalDepositPaid, nil)
	var pending []string
	r.pendingAt(30*day+30*time.Minute, &pending)
	r.at(30*day+time.Hour, SignalOfficeDecision, OfficeDecision{Key: censusKey, Action: DecisionAccept})
	s := r.finish("NOCRED1")

	if !slices.Equal(pending, []string{censusKey}) || s.Outcome != OutcomeEnrolled {
		t.Fatalf("pending at census %v, outcome %q: want [census] and enrolled", pending, s.Outcome)
	}
}

func TestFailedReviewGoesToOffice(t *testing.T) {
	r := newRun(t)
	r.env.OnActivity(acts.ReviewDocument, mock.Anything, mock.Anything).
		Return(DocumentReview{}, temporal.NewNonRetryableApplicationError("422", "PlanRejected", nil))
	r.at(time.Hour, SignalDepositPaid, nil)
	r.at(2*time.Hour, SignalDocumentUploaded, DocumentUploaded{Item: "transcript", DocumentRef: "uploads/t.pdf"})
	var pending []string
	r.pendingAt(3*time.Hour, &pending)
	r.at(3*time.Hour+time.Minute, SignalOfficeDecision, OfficeDecision{Key: "transcript", Action: DecisionAccept})
	s := r.finish("BADDOC1")

	if !slices.Equal(pending, []string{"transcript"}) || !hasWarning(s, "automatic review of transcript failed") {
		t.Fatalf("pending %v warnings %v: want the upload handed to the office", pending, s.Warnings)
	}
	if transcript(s).State != ItemComplete || s.Outcome != OutcomeEnrolled {
		t.Fatalf("transcript %q outcome %q, want complete/enrolled", transcript(s).State, s.Outcome)
	}
}

func TestChecklistReadFailureIsRetried(t *testing.T) {
	r := newRun(t)
	reads := 0
	r.env.OnActivity(acts.CheckChecklist, mock.Anything, mock.Anything).
		Return(func(ctx context.Context, id string) (ChecklistStatus, error) {
			if reads++; reads == 1 {
				return ChecklistStatus{}, temporal.NewNonRetryableApplicationError("bad output", "PlanOutputInvalid", nil)
			}
			return (&Activities{}).CheckChecklist(ctx, id)
		})
	r.at(time.Hour, SignalDepositPaid, nil)
	s := r.finish("SMOOTH1")

	if !hasWarning(s, "couldn't read the SIS checklist") || s.Outcome != OutcomeEnrolled {
		t.Fatalf("warnings %v outcome %q: want one failed read survived, then enrolled", s.Warnings, s.Outcome)
	}
}

func TestSetupErrorStopsRun(t *testing.T) {
	r := newRun(t)
	r.env.OnActivity(acts.CheckChecklist, mock.Anything, mock.Anything).
		Return(ChecklistStatus{}, temporal.NewNonRetryableApplicationError("no plan id", "UnknownPlan", nil))
	r.at(time.Hour, SignalDepositPaid, nil)
	now := r.env.Now()
	r.env.ExecuteWorkflow(EnrollmentWorkflow, EnrollmentInput{
		StudentID: "SMOOTH1", Term: "F26", DepositDeadline: now.Add(10 * day), CensusDate: now.Add(30 * day), CheckEvery: day,
	})
	if !r.env.IsWorkflowCompleted() || r.env.GetWorkflowError() == nil {
		t.Fatal("an UnknownPlan error should fail the run")
	}
}

func TestLateSignalsAreReported(t *testing.T) {
	r := newRun(t)
	r.at(time.Hour, SignalDepositPaid, nil)
	r.at(5*day, SignalOfficeDecision, OfficeDecision{Key: "transcript", Action: DecisionWaive}) // nothing is pending
	s := r.finish("SMOOTH1")

	if s.Outcome != OutcomeEnrolled || !hasWarning(s, "late officeDecision signal") {
		t.Fatalf("outcome %q warnings %v: want enrolled and the stray decision reported", s.Outcome, s.Warnings)
	}
}

func TestOfficeRequestsCarryTheQuestion(t *testing.T) {
	r := newRun(t)
	r.at(time.Hour, SignalDepositPaid, nil)
	r.at(2*time.Hour, SignalDocumentUploaded, DocumentUploaded{Item: "transcript", DocumentRef: "uploads/scan.pdf"})
	var got EnrollmentStatus
	r.env.RegisterDelayedCallback(func() {
		v, err := r.env.QueryWorkflow(QueryStatus)
		if err == nil {
			err = v.Get(&got)
		}
		if err != nil {
			t.Fatal(err)
		}
	}, 3*time.Hour)
	r.at(3*time.Hour+time.Minute, SignalOfficeDecision, OfficeDecision{Key: "transcript", Action: DecisionAccept})
	s := r.finish("UNCLEAR1")

	if len(got.Requests) != 1 || got.Requests[0].Office != "Registrar" || !strings.Contains(got.Requests[0].Question, "too blurry") {
		t.Fatalf("requests while waiting = %+v, want one Registrar request quoting the review", got.Requests)
	}
	if len(s.Requests) != 0 {
		t.Fatalf("requests after the decision = %+v, want none", s.Requests)
	}
}
