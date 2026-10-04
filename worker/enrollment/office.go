package enrollment

import (
	"fmt"
	"slices"

	"go.temporal.io/sdk/workflow"
)

// blocks until the office decides, re-posting to Slack meanwhile.
func (r *enrollmentRun) waitForOfficeDecision(key, reason string) (OfficeDecision, error) {
	ctx := r.ctx
	r.decision = nil
	r.status.Pending = append(r.status.Pending, key)
	channel := officeChannel[itemOffice[key]]

	text := fmt.Sprintf("Student %s needs a decision on %s: %s", r.in.StudentID, key, reason)
	if err := workflow.ExecuteActivity(ctx, r.a.NotifyAndRecord, NotifyInput{
		Text:      text,
		Channel:   channel,
		StudentID: r.in.StudentID,
	}).Get(ctx, nil); err != nil {
		return OfficeDecision{}, err
	}
	for {
		ok, err := workflow.AwaitWithTimeout(ctx, officeRepingEvery, func() bool {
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
