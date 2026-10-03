package enrollment

//condition() becomes workflow.Selector/workflow.AwaitWithTimeout; Promise.all becomes futures from workflow.ExecuteActivity; signals come from workflow.GetSignalChannel
import (
	"fmt"
	"slices"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// enrollmentRun holds what every step needs, so the step functions don't take six arguments.
type enrollmentRun struct {
	ctx      workflow.Context // default activity options (retries)
	nudgeCtx workflow.Context // one attempt, so a retry can't double-send
	in       EnrollmentInput
	status   EnrollmentStatus
	a        *Activities // nil: only names the activity methods
	decision *OfficeDecision

	depositPaid      workflow.ReceiveChannel
	checklistUpdated workflow.ReceiveChannel
	documentUploaded workflow.ReceiveChannel
	officeDecision   workflow.ReceiveChannel
}

// EnrollmentWorkflow is the main workflow for handling student enrollment.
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
	}

	if err := workflow.SetQueryHandler(ctx, QueryStatus, func() (EnrollmentStatus, error) {
		return r.status, nil
	}); err != nil {
		return r.status, err
	}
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

// depositStep waits for depositPaid, nudging at D-7 and D-2. If the deadline arrives first it
// records Declined and returns paid = false.
func (r *enrollmentRun) depositStep() (paid bool, err error) {
	ctx := r.ctx
	deadline := r.in.DepositDeadline

	//Deadline-7, Deadline-2, Deadline day of for deposit
	for i, at := range []time.Time{deadline.Add(-7 * 24 * time.Hour), deadline.Add(-2 * 24 * time.Hour), deadline} {
		// Started late? Skip reminder times that already passed, or both nudges go out at once.
		if !at.Equal(deadline) && at.Before(workflow.Now(ctx)) {
			continue
		}

		timerCtx, cancelTimer := workflow.WithCancel(ctx)
		timer := workflow.NewTimer(timerCtx, at.Sub(workflow.Now(ctx)))
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(r.depositPaid, func(c workflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, nil)
			paid = true
		})
		sel.AddFuture(timer, func(f workflow.Future) {})
		sel.Select(ctx)
		cancelTimer()

		if paid || at.Equal(deadline) {
			break
		}

		var res NudgeResult
		if err := workflow.ExecuteActivity(r.nudgeCtx, r.a.Nudge, NudgeInput{
			StudentID:     r.in.StudentID,
			Item:          "deposit",
			Deadline:      deadline.Format("January 2"),
			OfficeContact: "admissions@example.edu", // your decision: fixed contact or from the SIS
			NudgeNumber:   i + 1,
		}).Get(ctx, &res); err != nil {
			workflow.GetLogger(ctx).Warn("deposit nudge failed", "error", err)
		} else {
			r.status.Messages = append(r.status.Messages, res)
		}
	}

	if !paid {
		if err := workflow.ExecuteActivity(ctx, r.a.NotifyAndRecord, NotifyInput{
			StudentID: r.in.StudentID,
			Fields:    map[string]string{"enrollment_status": "declined"},
		}).Get(ctx, nil); err != nil {
			return false, err
		}
		r.status.Outcome = OutcomeDeclined
		r.status.Stage = StageDone
	}
	return paid, nil
}

// Copy new information from the university status into the existing checklist items.
func mergeChecklist(status []StatusItem, existing []ChecklistItem) []ChecklistItem {
	merged := slices.Clone(existing)
	//Look up exisiting items by key
	index := make(map[string]int, len(merged))
	for i, item := range merged {
		index[item.Key] = i
	}
	for _, item := range status {
		i, ok := index[item.Key]
		//new item has to be created
		if !ok {
			merged = append(merged, ChecklistItem{
				Key:     item.Key,
				State:   item.State,
				DueDate: item.DueDate,
			})
			index[item.Key] = len(merged) - 1
			continue
		}
		cur := &merged[i]
		if cur.State == ItemComplete || cur.State == ItemWaived {
			continue // the workflow's decision wins
		}
		cur.State = item.State // e.g. the student submitted it directly
		if item.DueDate.After(cur.DueDate) {
			cur.DueDate = item.DueDate // keep an extension
		}
	}
	return merged
}

func allDone(items []ChecklistItem) bool {
	for _, item := range items {
		if item.State != ItemComplete && item.State != ItemWaived {
			return false
		}
	}
	return true
}

// checklistLoop reads the SIS, nudges and escalates missing items, and handles uploads and
// office decisions until every item is done or census arrives.
func (r *enrollmentRun) checklistLoop() error {
	ctx := r.ctx
	censusCtx, cancelContext := workflow.WithCancel(ctx)
	defer cancelContext()
	censusTimer := workflow.NewTimer(censusCtx, r.in.CensusDate.Sub(workflow.Now(ctx)))
	for {
		var cs ChecklistStatus
		if err := workflow.ExecuteActivity(r.ctx, r.a.CheckChecklist, r.in.StudentID).Get(r.ctx, &cs); err != nil {
			return err
		}
		r.status.Checklist = mergeChecklist(cs.Items, r.status.Checklist)
		if allDone(r.status.Checklist) {
			return nil
		}
		//something is missing wait for: check-every timer, checklistUpdated, or the census timer census timer fired → return nil
		timerCtx, cancelCheck := workflow.WithCancel(ctx)
		checkTimer := workflow.NewTimer(timerCtx, r.in.CheckEvery)
		checkEvery := r.in.CheckEvery
		if checkEvery <= 0 {
			checkEvery = 24 * time.Hour
		}
		censusArrived := false
		selector := workflow.NewSelector(ctx)
		selector.AddFuture(checkTimer, func(f workflow.Future) {})
		selector.AddReceive(r.checklistUpdated, func(c workflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, nil)
		})
		selector.AddFuture(censusTimer, func(f workflow.Future) {
			censusArrived = true
		})
		selector.Select(ctx)
		cancelCheck()
		if censusArrived {
			return nil
		}
	}
}

func (r *enrollmentRun) waitForOfficeDecision(key, reason string) (OfficeDecision, error) {
	ctx := r.ctx
	r.decision = nil
	r.status.Pending = append(r.status.Pending, key)
	channel := officeChannel[itemOffice[key]]

	text := fmt.Sprintf("Student %s needs to make a decision on %s: %s", r.in.StudentID, key, reason)
	if err := workflow.ExecuteActivity(ctx, r.a.NotifyAndRecord, NotifyInput{
		Text:      text,
		Channel:   channel,
		StudentID: r.in.StudentID,
	}).Get(ctx, nil); err != nil {
		return OfficeDecision{}, err
	}
	for {
		ok, err := workflow.AwaitWithTimeout(ctx, 4*time.Hour, func() bool {
			return r.decision != nil && r.decision.Key == key
		})
		if err != nil {
			return OfficeDecision{}, err
		}
		if ok {
			break
		}
		_ = workflow.ExecuteActivity(ctx, r.a.NotifyAndRecord, NotifyInput{
			StudentID: r.in.StudentID, Channel: channel, Text: "Still waiting: " + text,
		}).Get(ctx, nil)
	}
	r.status.Pending = slices.DeleteFunc(r.status.Pending, func(k string) bool { return k == key })
	return *r.decision, nil
}

// censusStep waits for census day and records Enrolled, or asks the Registrar if there are no credits.
func (r *enrollmentRun) censusStep() error {
	// TODO: not implemented yet.
	return nil
}
