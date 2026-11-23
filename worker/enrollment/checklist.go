package enrollment

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"
)

func (r *enrollmentRun) checklistLoop() error {
	ctx := r.ctx

	// counting down across every pass of the loop.
	censusCtx, cancelCensus := workflow.WithCancel(ctx)
	defer cancelCensus()
	censusTimer := workflow.NewTimer(censusCtx, r.in.CensusDate.Sub(workflow.Now(ctx)))
	checkEvery := r.in.CheckEvery
	if checkEvery <= 0 {
		checkEvery = defaultCheckEvery
	}
	// At census, open item decisions no longer matter.
	defer func() {
		for _, key := range slices.Clone(r.status.Pending) {
			r.resolve(key)
		}
	}()

	for {
		if err := r.readChecklist(); err != nil {
			if mustStop(err) {
				return err
			}
			// Skip this pass's nudges (the checklist may be empty or stale) and try again after the wait.
			r.warnf("couldn't read the SIS checklist, retrying next pass: %v", err)
		} else {
			if allDone(r.status.Checklist) {
				return nil
			}
			if err := r.nudgeOrEscalate(checkEvery); err != nil {
				return err
			}
			if allDone(r.status.Checklist) { // an office may have just waived or accepted the last item
				return nil
			}
		}
		censusArrived, err := r.waitForNextEvent(censusTimer, checkEvery)
		if err != nil {
			return err
		}
		if censusArrived {
			return nil
		}
	}
}

func (r *enrollmentRun) readChecklist() error {
	var cs ChecklistStatus
	if err := workflow.ExecuteActivity(r.ctx, r.a.CheckChecklist, r.in.StudentID).Get(r.ctx, &cs); err != nil {
		return err
	}
	r.checkstat = cs
	for i := range cs.Items {
		if cs.Items[i].DueDate.IsZero() {
			cs.Items[i].DueDate = r.in.CensusDate // no due date in the SIS: the item is due by census
		}
	}
	r.status.Checklist = mergeChecklist(cs.Items, r.status.Checklist)
	return nil
}

// nudgeOrEscalate runs on every pass, including passes woken by a signal. Items waiting on an
// office are left alone until it decides.
func (r *enrollmentRun) nudgeOrEscalate(checkEvery time.Duration) error {
	r.settleRequests()
	for i := range r.status.Checklist {
		item := &r.status.Checklist[i]
		if item.State != ItemMissing || slices.Contains(r.status.Pending, item.Key) {
			continue
		}
		if workflow.Now(r.ctx).Sub(r.lastNudge[item.Key]) < checkEvery {
			continue
		}
		if item.Nudges < maxNudges {
			if err := r.nudgeItem(item, nil); err != nil {
				return err
			}
			continue
		}
		r.escalate(item.Key, fmt.Sprintf("still missing after %d nudges", item.Nudges))
	}
	return nil
}

// waitForNextEvent is the one place the checklist waits: for the check timer, census, an upload,
// an SIS change or an office decision, whichever comes first.
func (r *enrollmentRun) waitForNextEvent(censusTimer workflow.Future, checkEvery time.Duration) (censusArrived bool, err error) {
	ctx := r.ctx

	timerCtx, cancelCheck := workflow.WithCancel(ctx)
	defer cancelCheck()
	checkTimer := workflow.NewTimer(timerCtx, checkEvery)
	var uploaded *DocumentUploaded // stays nil unless an upload is what woke us
	var decision *OfficeDecision   // likewise for an office decision
	selector := workflow.NewSelector(ctx)
	selector.AddReceive(r.documentUploaded, func(c workflow.ReceiveChannel, _ bool) {
		var up DocumentUploaded
		c.Receive(ctx, &up) // take the signal off the channel, or it wins every pass
		uploaded = &up
	})
	selector.AddReceive(r.officeDecision, func(c workflow.ReceiveChannel, _ bool) {
		var d OfficeDecision
		c.Receive(ctx, &d)
		decision = &d
	})
	selector.AddFuture(checkTimer, func(f workflow.Future) {})
	selector.AddReceive(r.checklistUpdated, func(c workflow.ReceiveChannel, _ bool) {
		c.Receive(ctx, nil) // take the signal off the channel, or it wins every pass
	})
	selector.AddFuture(censusTimer, func(f workflow.Future) {
		censusArrived = true
	})
	selector.Select(ctx)

	// Handle signals after Select, not inside the callback, since both run activities.
	if uploaded != nil {
		if err := r.handleUpload(*uploaded); err != nil {
			return false, err
		}
	}
	if decision != nil {
		if err := r.handleDecision(*decision); err != nil {
			return false, err
		}
	}
	return censusArrived, nil
}

// handleDecision applies an office's decision, but only while that office is being asked. A second
// click on the same button, or a decision for something already settled, is ignored and
// reported, so an Extend can't move a due date twice.
func (r *enrollmentRun) handleDecision(d OfficeDecision) error {
	if !slices.Contains(r.status.Pending, d.Key) {
		r.warnf("ignored %s for %s: no decision is pending on it (already decided?)", d.Action, d.Key)
		return nil
	}
	item := r.item(d.Key)
	if item == nil {
		r.warnf("ignored %s for %s: not a checklist item", d.Action, d.Key)
		return nil
	}
	r.resolve(d.Key)
	return r.applyDecision(item, d)
}

// nudgeItem reminds the student about one item. A nudge that wasn't sent isn't counted, so the
// next pass tries again.
func (r *enrollmentRun) nudgeItem(item *ChecklistItem, reasons []string) error {
	sent, err := r.sendNudge(NudgeInput{
		StudentID:     r.in.StudentID,
		FirstName:     r.checkstat.FirstName,
		Item:          item.Key,
		Deadline:      item.DueDate.Format("January 2"),
		OfficeContact: r.officeContact(item.Key),
		NudgeNumber:   item.Nudges + 1,
		Reasons:       reasons,
	})
	if err != nil || !sent {
		return err
	}
	item.Nudges++
	r.lastNudge[item.Key] = workflow.Now(r.ctx)
	return nil
}

// sendNudge drafts a message, which DraftNudge validates (deadline and contact present), and only
// then sends it with one attempt. A draft that fails validation is never sent.
func (r *enrollmentRun) sendNudge(in NudgeInput) (sent bool, err error) {
	var draft NudgeDraft
	if err := workflow.ExecuteActivity(r.ctx, r.a.DraftNudge, in).Get(r.ctx, &draft); err != nil {
		if mustStop(err) {
			return false, err
		}
		r.warnf("nudge about %s not sent: the draft failed: %v", in.Item, err)
		return false, nil
	}
	var res NudgeSent
	if err := workflow.ExecuteActivity(r.nudgeCtx, r.a.SendNudge, SendNudgeInput{
		StudentID: in.StudentID,
		Subject:   draft.Subject,
		Message:   draft.Message,
	}).Get(r.ctx, &res); err != nil {
		if mustStop(err) {
			return false, err
		}
		r.warnf("nudge about %s may not have been sent: %v", in.Item, err)
		return false, nil
	}
	r.status.Messages = append(r.status.Messages, NudgeResult{
		MessageID:     res.MessageID,
		Item:          in.Item,
		Message:       draft.Message,
		Deadline:      draft.Deadline,
		OfficeContact: draft.OfficeContact,
	})
	return true, nil
}

// handleUpload asks Diaphora to review an upload, then acts on its verdict
func (r *enrollmentRun) handleUpload(up DocumentUploaded) error {
	r.uploads[up.Item]++
	item := r.item(up.Item)

	var review DocumentReview
	if err := workflow.ExecuteActivity(r.ctx, r.a.ReviewDocument, ReviewInput{
		StudentID:   r.in.StudentID,
		Item:        up.Item,
		DocumentRef: up.DocumentRef,
		Attempt:     r.uploads[up.Item],
	}).Get(r.ctx, &review); err != nil {
		if mustStop(err) {
			return err
		}
		// The student did upload something: hand it to a person rather than lose it.
		r.warnf("automatic review of %s failed: %v", up.Item, err)
		if item != nil && item.State == ItemMissing {
			r.escalate(item.Key, "automatic review failed, please check the upload "+up.DocumentRef)
		}
		return nil
	}
	r.status.Reviews = append(r.status.Reviews, review)

	if item == nil {
		// Not on this student's checklist: report it rather than fail the whole workflow.
		r.warnf("upload for %s ignored: not on this student's checklist", up.Item)
		return nil
	}

	switch {
	case review.Verdict == VerdictAccepted && review.Confidence >= r.in.ReviewThreshold:
		item.State = ItemComplete
		return r.recordItem(item)

	case review.Verdict == VerdictRejected:
		// Counts toward escalation, so repeated bad uploads still reach an office.
		return r.nudgeItem(item, review.Reasons)

	default:
		r.escalate(item.Key, "unsure document: "+strings.Join(review.Reasons, "; "))
	}
	return nil
}

// item returns the checklist item with key, or nil.
func (r *enrollmentRun) item(key string) *ChecklistItem {
	for i := range r.status.Checklist {
		if r.status.Checklist[i].Key == key {
			return &r.status.Checklist[i]
		}
	}
	return nil
}

func (r *enrollmentRun) officeContact(key string) string {
	for _, s := range r.checkstat.Items {
		if s.Key == key {
			return s.OfficeContact
		}
	}
	return ""
}

func (r *enrollmentRun) applyDecision(item *ChecklistItem, decision OfficeDecision) error {
	switch decision.Action {
	case DecisionAccept:
		item.State = ItemComplete
		return r.recordItem(item)
	case DecisionReject:
		item.Nudges = 0
		reasons := []string{decision.Reason}
		if decision.Reason == "" {
			reasons = []string{"the office could not accept what you sent; please contact them"}
		}
		return r.nudgeItem(item, reasons)
	case DecisionWaive:
		item.State = ItemWaived
		return r.recordItem(item)
	case DecisionExtend:
		item.Nudges = 0
		item.DueDate = item.DueDate.Add(r.in.ExtendBy)
	}
	return nil
}

// recordItem writes an item's complete or waived state to the SIS.
func (r *enrollmentRun) recordItem(item *ChecklistItem) error {
	return r.record(map[string]string{item.Key + "_status": string(item.State)})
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

// missingItems returns the keys of items neither complete nor waived, in checklist order.
func missingItems(items []ChecklistItem) []string {
	var keys []string
	for _, item := range items {
		if item.State != ItemComplete && item.State != ItemWaived {
			keys = append(keys, item.Key)
		}
	}
	return keys
}

func allDone(items []ChecklistItem) bool {
	for _, item := range items {
		if item.State != ItemComplete && item.State != ItemWaived {
			return false
		}
	}
	return true
}
