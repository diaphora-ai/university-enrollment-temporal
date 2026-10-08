package enrollment

import (
	"time"

	"go.temporal.io/sdk/workflow"
)

// depositStep waits for depositPaid, nudging at D-7 and D-2. If the deadline arrives first it
// records Declined and returns paid = false.
func (r *enrollmentRun) depositStep() (paid bool, err error) {
	ctx := r.ctx
	deadline := r.in.DepositDeadline

	// One stop per reminder (D-7 and D-2 by default), then the deadline itself.
	before := r.in.DepositReminders
	if len(before) == 0 {
		before = defaultDepositReminders
	}
	var stops []time.Time
	for _, b := range before {
		stops = append(stops, deadline.Add(-b))
	}
	stops = append(stops, deadline)

	for i, at := range stops {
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
			OfficeContact: admissionsContact,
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
