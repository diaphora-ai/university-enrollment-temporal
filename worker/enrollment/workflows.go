package enrollment

//condition() becomes workflow.Selector/workflow.AwaitWithTimeout; Promise.all becomes futures from workflow.ExecuteActivity; signals come from workflow.GetSignalChannel
import (
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// Adjustable settings
const (
	maxNudges         = 2
	officeRepingEvery = 4 * time.Hour
	defaultCheckEvery = 24 * time.Hour
	admissionsContact = "admissions@example.edu"
)

type enrollmentRun struct {
	ctx              workflow.Context
	nudgeCtx         workflow.Context // one attempt, so a retry can't double-send
	in               EnrollmentInput
	status           EnrollmentStatus
	checkstat        ChecklistStatus      // latest SIS read: first name and office contacts
	a                *Activities          // nil: only names the activity methods
	decision         *OfficeDecision      // nil while waiting
	uploads          map[string]int       // uploads per item, so a review knows a re-upload
	lastNudge        map[string]time.Time // when each item was last nudged
	depositPaid      workflow.ReceiveChannel
	checklistUpdated workflow.ReceiveChannel
	documentUploaded workflow.ReceiveChannel
	officeDecision   workflow.ReceiveChannel
}

func EnrollmentWorkflow(ctx workflow.Context, in EnrollmentInput) (EnrollmentStatus, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute,
	})
	r := &enrollmentRun{
		ctx: ctx,
		nudgeCtx: workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: time.Minute,
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
		}),
		in:               in,
		status:           EnrollmentStatus{Stage: StageDeposit},
		depositPaid:      workflow.GetSignalChannel(ctx, SignalDepositPaid),
		checklistUpdated: workflow.GetSignalChannel(ctx, SignalChecklistUpdated),
		documentUploaded: workflow.GetSignalChannel(ctx, SignalDocumentUploaded),
		officeDecision:   workflow.GetSignalChannel(ctx, SignalOfficeDecision),
		uploads:          make(map[string]int),
		lastNudge:        make(map[string]time.Time),
	}

	if err := workflow.SetQueryHandler(ctx, QueryStatus, func() (EnrollmentStatus, error) {
		return r.status, nil
	}); err != nil {
		return r.status, err
	}

	// Store every office decision as it arrives
	workflow.Go(ctx, func(ctx workflow.Context) {
		for {
			var d OfficeDecision
			r.officeDecision.Receive(ctx, &d)
			r.decision = &d
		}
	})

	paid, err := r.depositStep()
	if err != nil || !paid {
		return r.status, err
	}

	r.status.Stage = StageChecklist
	if err := r.checklistLoop(); err != nil {
		return r.status, err
	}

	r.status.Stage = StageCensus
	if err := r.censusStep(); err != nil {
		return r.status, err
	}
	return r.status, nil
}

// censusStep waits for census day and records Enrolled, or asks the Registrar if there are no credits.
func (r *enrollmentRun) censusStep() error {
	ctx := r.ctx
	if err := workflow.Sleep(ctx, r.in.CensusDate.Sub(workflow.Now(ctx))); err != nil {
		return err
	}
	if err := r.readChecklist(); err != nil {
		return err
	}

	if r.checkstat.RegisteredCredits > 0 {
		r.status.Outcome = OutcomeEnrolled
	} else {
		d, err := r.waitForOfficeDecision("census", "no registered credits at census")
		if err != nil {
			return err
		}
		if d.Action == DecisionAccept {
			r.status.Outcome = OutcomeEnrolled
		} else {
			r.status.Outcome = OutcomeNotEnrolled
		}
	}

	if err := workflow.ExecuteActivity(ctx, r.a.NotifyAndRecord, NotifyInput{
		StudentID: r.in.StudentID,
		Fields:    map[string]string{"enrollment_status": string(r.status.Outcome)},
	}).Get(ctx, nil); err != nil {
		return err
	}
	r.status.Stage = StageDone
	return nil
}
