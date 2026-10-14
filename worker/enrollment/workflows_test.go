package enrollment

import (
	"slices"
	"strings"
	"testing"
	"time"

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
