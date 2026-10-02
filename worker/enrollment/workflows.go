package enrollment

//condition() becomes workflow.Selector/workflow.AwaitWithTimeout; Promise.all becomes futures from workflow.ExecuteActivity; signals come from workflow.GetSignalChannel
import (
	"go.temporal.io/sdk/workflow"
)

var a *Activities

var nudge NudgeResult

// err := workflow.ExecuteActivity(nudgeCtx, a.Nudge, NudgeInput{
// 	StudentID:     in.StudentID,
// 	FirstName:     firstName,
// 	Item:          "deposit",
// 	Deadline:      "…",
// 	OfficeContact: "…",
// 	NudgeNumber:   1,
// }).Get(ctx, &nudge)

// err = workflow.ExecuteActivity(ctx, a.NotifyAndRecord, NotifyInput{
// 	StudentID: in.StudentID,
// 	Fields:    map[string]string{"enrollment_status": "declined"},
// }).Get(ctx, nil)

// EnrollmentWorkflow is the main workflow for handling student enrollment.
func EnrollmentWorkflow(ctx workflow.Context, in string) error {
	status := EnrollmentStatus{Stage: StageDeposit}
	workflow.SetQueryHandler(ctx, "enrollment_status", func() (EnrollmentStatus, error) { return status, nil })
	ctx = workflow.WithActivityOptions({

	})
	nudgeCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		MaximumAttempts: 1,
	})
	depositPaid := workflow.GetSignalChannel(ctx, SignalDepositPaid)
	checklist := workflow.GetSignalChannel(ctx, SignalChecklist)
	documentUploaded := workflow.GetSignalChannel(ctx, SignalDocumentUploaded)
	officeDecision := workflow.GetSignalChannel(ctx, SignalOfficeDecision)
	var a *Activities

	paid := false 
	deadline := in.DepositDeadline


	//Deadline-7, Deadline-2, Deadline day of for deposit
	for _, at := range []time.Time{deadline.Add(-7*24*time.Hour), deadline.Add(-2*24*time.Hour), deadline} {
		timerCtx, cancelTimer := workflow.WithDeadline(ctx, at)
		timer := workflow.NewTimer(timerCtx, at.Sub(workflow.Now()))
		sel := workflow.Selector(ctx)
		sel.AddReceive(depositPaid, func(c workflow.ReceiveChannel, _ bool) {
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
		if err := workflow.ExecuteActivity(nudgeCtx, a.Nudge, NudgeInput{
			StudentID:     in.StudentID,
			Item:          "deposit",
			Deadline:      deadline.Format("January 2"),
			OfficeContact: "admissions@example.edu", // your decision: fixed contact or from the SIS
			NudgeNumber:   i + 1,
		}).Get(ctx, &res); err != nil {
			workflow.GetLogger(ctx).Warn("deposit nudge failed", "error", err)
		} else {
			status.Messages = append(status.Messages, res)
		}
	}
	if !paid {
		if err := workflow.ExecuteActivity(ctx, a.NotifyAndRecord, NotifyInput{
		StudentID: in.StudentID,
		Fields:    map[string]string{"enrollment_status": "declined"},
		}).Get(ctx, nil); err != nil {
			return status, err
		}
		status.Outcome = OutcomeDeclined
		status.Stage = StageDone
		return status, nil
	}

	status.Stage = StageChecklist
	// Checklist stage handling goes here.
}
