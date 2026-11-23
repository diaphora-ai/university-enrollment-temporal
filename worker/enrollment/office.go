package enrollment

import (
	"fmt"
	"slices"

	"go.temporal.io/sdk/workflow"
)

// Escalating doesn't wait. It puts a request in the office's inbox (status.Requests, which the
// portal's Office inbox shows) and marks key pending; the decision arrives later as an
// officeDecision signal, which the checklist loop applies to that item.

// escalate asks key's office to decide. Escalating a key that is already pending updates the question.
func (r *enrollmentRun) escalate(key, reason string) {
	text := fmt.Sprintf("Student %s needs a decision on %s: %s", r.in.StudentID, key, reason)
	if !slices.Contains(r.status.Pending, key) {
		r.status.Pending = append(r.status.Pending, key)
		r.status.Requests = append(r.status.Requests, OfficeRequest{
			Key: key, Office: itemOffice[key], Question: text, Since: workflow.Now(r.ctx),
		})
	} else if i := slices.IndexFunc(r.status.Requests, func(q OfficeRequest) bool { return q.Key == key }); i >= 0 {
		r.status.Requests[i].Question = text // asked again with a new reason, e.g. another unsure upload
	}
}

// resolve takes key out of the office's inbox.
func (r *enrollmentRun) resolve(key string) {
	r.status.Pending = slices.DeleteFunc(r.status.Pending, func(k string) bool { return k == key })
	r.status.Requests = slices.DeleteFunc(r.status.Requests, func(q OfficeRequest) bool { return q.Key == key })
}

// settleRequests drops requests for items that got done some other way (an accepted upload, a
// change in the SIS), so the office isn't asked about something already finished.
func (r *enrollmentRun) settleRequests() {
	for _, key := range slices.Clone(r.status.Pending) { // a slice, not a map: replay needs a fixed order
		if item := r.item(key); item != nil && item.State != ItemMissing {
			r.resolve(key)
		}
	}
}

// waitForCensusDecision asks the Registrar whether to count a student as enrolled at census, and
// waits for the answer. Nothing else is happening at census, so here a blocking wait is fine.
func (r *enrollmentRun) waitForCensusDecision(reason string) (OfficeDecision, error) {
	ctx := r.ctx
	r.escalate(censusKey, reason+" at census; accept to count them as enrolled")
	defer r.resolve(censusKey)

	for {
		var d OfficeDecision
		r.officeDecision.Receive(ctx, &d)
		if d.Key == censusKey {
			return d, nil
		}
		// The checklist is over; late decisions about items don't matter.
		r.warnf("ignored %s for %s: the checklist closed at census", d.Action, d.Key)
	}
}
