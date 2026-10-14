package enrollment

import (
	"fmt"
	"slices"
	"time"

	"go.temporal.io/sdk/workflow"
)

// Escalating doesn't wait. It asks key's office in Slack and marks key pending; the decision
// arrives later as an officeDecision signal, which the checklist loop applies to that item.

type escalation struct {
	text     string    // what the office was asked
	lastPost time.Time // when it was last posted, for reminders
}

// escalate asks key's office to decide. Escalating a key that is already pending posts again
func (r *enrollmentRun) escalate(key, reason string) {
	text := fmt.Sprintf("Student %s needs a decision on %s: %s", r.in.StudentID, key, reason)
	if !slices.Contains(r.status.Pending, key) {
		r.status.Pending = append(r.status.Pending, key)
	}
	e := &escalation{text: text, lastPost: workflow.Now(r.ctx)}
	r.escalations[key] = e
	if err := r.postToOffice(key, text); err != nil {
		workflow.GetLogger(r.ctx).Warn("escalation post failed, will retry", "key", key, "error", err)
		e.lastPost = time.Time{}
	}
}

// resolve stops waiting on key's office.
func (r *enrollmentRun) resolve(key string) {
	r.status.Pending = slices.DeleteFunc(r.status.Pending, func(k string) bool { return k == key })
	delete(r.escalations, key)
}

// remindOffices drops pending items that got done some other way (an accepted upload, the SIS)
// and re-posts any decision that has waited longer than officeRepingEvery.
func (r *enrollmentRun) remindOffices() {
	for _, key := range slices.Clone(r.status.Pending) { // ranges over the slice, not the map: replay needs a fixed order
		if item := r.item(key); item != nil && item.State != ItemMissing {
			r.resolve(key)
			continue
		}
		e := r.escalations[key]
		if workflow.Now(r.ctx).Sub(e.lastPost) < officeRepingEvery {
			continue
		}
		e.lastPost = workflow.Now(r.ctx)
		_ = r.postToOffice(key, "Still waiting: "+e.text) // a failed reminder isn't worth failing the workflow
	}
}

func (r *enrollmentRun) postToOffice(key, text string) error {
	return workflow.ExecuteActivity(r.ctx, r.a.NotifyAndRecord, NotifyInput{
		StudentID: r.in.StudentID,
		Channel:   officeChannel[itemOffice[key]],
		Text:      text,
	}).Get(r.ctx, nil)
}

// waitForCensusDecision asks the Registrar about a student with no credits at census and waits,
// with reminders. Nothing else is happening at census, so here a blocking wait is fine.
func (r *enrollmentRun) waitForCensusDecision() (OfficeDecision, error) {
	ctx := r.ctx
	r.escalate(censusKey, "no registered credits at census")
	defer r.resolve(censusKey)

	for {
		timerCtx, cancelTimer := workflow.WithCancel(ctx)
		timer := workflow.NewTimer(timerCtx, officeRepingEvery)
		var got *OfficeDecision
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(r.officeDecision, func(c workflow.ReceiveChannel, _ bool) {
			var d OfficeDecision
			c.Receive(ctx, &d)
			if d.Key == censusKey { // the checklist is over; late decisions about items don't matter
				got = &d
			}
		})
		sel.AddFuture(timer, func(workflow.Future) {})
		sel.Select(ctx)
		cancelTimer()

		if got != nil {
			return *got, nil
		}
		r.remindOffices()
	}
}
