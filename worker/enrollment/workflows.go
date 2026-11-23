package enrollment

//condition() becomes workflow.Selector/workflow.AwaitWithTimeout; Promise.all becomes futures from workflow.ExecuteActivity; signals come from workflow.GetSignalChannel
import (
	"errors"
	"fmt"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// Adjustable settings
const (
	maxNudges         = 2
	defaultCheckEvery = 24 * time.Hour
	admissionsContact = "admissions@example.edu"
	censusKey         = "census" // the Registrar's decision at census, not a checklist item
	maxWarnings       = 50       // keep the status query small on a run that lasts months

	// ActivityTimeout bounds one plan run. Live plans chain up to 3 sessions, so a minute was too
	// tight; the Diaphora HTTP timeout sits just under this (see DiaphoraHTTPTimeout).
	ActivityTimeout = 3 * time.Minute
)

var defaultDepositReminders = []time.Duration{7 * 24 * time.Hour, 2 * 24 * time.Hour}

type enrollmentRun struct {
	ctx              workflow.Context
	nudgeCtx         workflow.Context // one attempt, so a retry can't double-send
	in               EnrollmentInput
	status           EnrollmentStatus
	checkstat        ChecklistStatus      // latest SIS read: first name and office contacts
	a                *Activities          // nil: only names the activity methods
	uploads          map[string]int       // uploads per item, so a review knows a re-upload
	lastNudge        map[string]time.Time // when each item was last nudged
	depositPaid      workflow.ReceiveChannel
	checklistUpdated workflow.ReceiveChannel
	documentUploaded workflow.ReceiveChannel
	officeDecision   workflow.ReceiveChannel
}

func EnrollmentWorkflow(ctx workflow.Context, in EnrollmentInput) (EnrollmentStatus, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: ActivityTimeout,
	})
	r := &enrollmentRun{
		ctx: ctx,
		nudgeCtx: workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: ActivityTimeout,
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

	err := r.run()
	r.drainSignals()
	return r.status, err
}

// run is the three steps in order: deposit, checklist, census.
func (r *enrollmentRun) run() error {
	paid, err := r.depositStep()
	if err != nil || !paid {
		return err
	}

	r.status.Stage = StageChecklist
	if err := r.checklistLoop(); err != nil {
		return err
	}

	r.status.Stage = StageCensus
	return r.censusStep()
}

// censusStep waits for census day and records Enrolled. The Registrar decides instead when the
// student has no registered credits or an item is still missing.
func (r *enrollmentRun) censusStep() error {
	ctx := r.ctx
	if err := workflow.Sleep(ctx, r.in.CensusDate.Sub(workflow.Now(ctx))); err != nil {
		return err
	}

	var reasons []string
	if err := r.readChecklist(); err != nil {
		if mustStop(err) {
			return err
		}
		r.warnf("couldn't read the SIS at census: %v", err)
		reasons = append(reasons, "couldn't read the SIS at census")
	} else {
		if r.checkstat.RegisteredCredits <= 0 {
			reasons = append(reasons, "no registered credits")
		}
		if missing := missingItems(r.status.Checklist); len(missing) > 0 {
			reasons = append(reasons, "still missing: "+strings.Join(missing, ", "))
		}
	}

	if len(reasons) == 0 {
		r.status.Outcome = OutcomeEnrolled
	} else {
		d, err := r.waitForCensusDecision(strings.Join(reasons, "; "))
		if err != nil {
			return err
		}
		if d.Action == DecisionAccept {
			r.status.Outcome = OutcomeEnrolled
		} else {
			r.status.Outcome = OutcomeNotEnrolled
		}
	}

	if err := r.record(map[string]string{"enrollment_status": string(r.status.Outcome)}); err != nil {
		return err
	}
	r.status.Stage = StageDone
	return nil
}

// record writes allow-listed fields to the SIS. A failed write is reported in the status and the
// run goes on: the workflow's own state is still right, and staff can fix the SIS by hand. Only
// a setup error stops the run.
func (r *enrollmentRun) record(fields map[string]string) error {
	if err := workflow.ExecuteActivity(r.ctx, r.a.Record, RecordInput{
		StudentID: r.in.StudentID,
		Fields:    fields,
	}).Get(r.ctx, nil); err != nil {
		if mustStop(err) {
			return err
		}
		r.warnf("SIS write failed, set it by hand: %v: %v", fields, err)
	}
	return nil
}

// warnf logs a problem the run survived and shows it in the status query, so staff can see it.
func (r *enrollmentRun) warnf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	workflow.GetLogger(r.ctx).Warn(msg)
	r.status.Warnings = append(r.status.Warnings, msg)
	if n := len(r.status.Warnings); n > maxWarnings {
		r.status.Warnings = r.status.Warnings[n-maxWarnings:]
	}
}

// mustStop reports whether an activity error should end the run. A run lasts months, so one bad
// plan output or an outage is survived and retried on the next pass. Setup errors (an unknown plan,
// a field outside the allow-list) and cancellation won't fix themselves, so they stop it.
func mustStop(err error) bool {
	if temporal.IsCanceledError(err) {
		return true
	}
	var appErr *temporal.ApplicationError
	return errors.As(err, &appErr) && (appErr.Type() == "UnknownPlan" || appErr.Type() == "FieldNotAllowed")
}

// drainSignals reports signals nobody read before the run ended (a second depositPaid, a decision
// that arrived during census), rather than dropping them silently.
func (r *enrollmentRun) drainSignals() {
	channels := []struct {
		name string
		ch   workflow.ReceiveChannel
	}{
		{SignalDepositPaid, r.depositPaid},
		{SignalChecklistUpdated, r.checklistUpdated},
		{SignalDocumentUploaded, r.documentUploaded},
		{SignalOfficeDecision, r.officeDecision},
	}
	for _, c := range channels {
		for c.ch.ReceiveAsync(nil) {
			r.warnf("ignored a late %s signal: it arrived when nothing was waiting for it", c.name)
		}
	}
}
