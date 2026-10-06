package enrollment

import (
	"fmt"
	"slices"

	"go.temporal.io/sdk/workflow"
)

// waitForOfficeDecision asks key's office to decide in Slack and waits.
func (r *enrollmentRun) waitForOfficeDecision(key, reason string) (d OfficeDecision, decided bool, err error) {
	ctx := r.ctx
	checklistItem := key != censusKey
	if checklistItem && !workflow.Now(ctx).Before(r.in.CensusDate) {
		return d, false, nil // too late to ask: census has arrived
	}

	r.status.Pending = append(r.status.Pending, key)
	defer func() {
		r.status.Pending = slices.DeleteFunc(r.status.Pending, func(k string) bool { return k == key })
	}()

	channel := officeChannel[itemOffice[key]]
	text := fmt.Sprintf("Student %s needs a decision on %s: %s", r.in.StudentID, key, reason)
	post := func(t string) error {
		return workflow.ExecuteActivity(ctx, r.a.NotifyAndRecord, NotifyInput{
			StudentID: r.in.StudentID, Channel: channel, Text: t,
		}).Get(ctx, nil)
	}
	if err := post(text); err != nil {
		return d, false, err
	}

	for {
		wait := officeRepingEvery
		if untilCensus := r.in.CensusDate.Sub(workflow.Now(ctx)); checklistItem && untilCensus < wait {
			wait = untilCensus
		}
		timerCtx, cancelTimer := workflow.WithCancel(ctx)
		timer := workflow.NewTimer(timerCtx, wait)

		var got *OfficeDecision
		uploaded, timerFired := false, false
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(r.officeDecision, func(c workflow.ReceiveChannel, _ bool) {
			var x OfficeDecision
			c.Receive(ctx, &x)
			if x.Key == key { // a decision about some other item is dropped
				got = &x
			}
		})
		if checklistItem {
			sel.AddReceive(r.documentUploaded, func(c workflow.ReceiveChannel, _ bool) {
				var up DocumentUploaded
				c.Receive(ctx, &up)
				r.queuedUpload = &up // the checklist loop reviews it next
				uploaded = true
			})
		}
		sel.AddFuture(timer, func(workflow.Future) { timerFired = true })
		sel.Select(ctx)
		cancelTimer()

		switch {
		case got != nil:
			return *got, true, nil
		case uploaded:
			return d, false, nil
		case checklistItem && !workflow.Now(ctx).Before(r.in.CensusDate):
			return d, false, nil
		case timerFired:
			_ = post("Still waiting: " + text) // a failed reminder isn't worth failing the workflow
		}
	}
}
