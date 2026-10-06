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

	for {
		if err := r.readChecklist(); err != nil {
			return err
		}
		if allDone(r.status.Checklist) {
			return nil
		}
		if err := r.nudgeOrEscalate(checkEvery); err != nil {
			return err
		}
		if allDone(r.status.Checklist) { // an office may have just waived or accepted the last item
			return nil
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
	r.status.Checklist = mergeChecklist(cs.Items, r.status.Checklist)
	return nil
}

// nudgeOrEscalate runs on every pass, including passes woken by a signal
func (r *enrollmentRun) nudgeOrEscalate(checkEvery time.Duration) error {
	for i := range r.status.Checklist {
		item := &r.status.Checklist[i]
		if item.State != ItemMissing {
			continue
		}
		if workflow.Now(r.ctx).Sub(r.lastNudge[item.Key]) < checkEvery {
			continue
		}
		if item.Nudges < maxNudges {
			r.nudgeItem(item, nil)
			continue
		}
		d, decided, err := r.waitForOfficeDecision(item.Key, fmt.Sprintf("still missing after %d nudges", maxNudges))
		if err != nil {
			return err
		}
		if !decided {
			return nil // census or an upload ended the wait; the loop takes it from here
		}
		r.applyDecision(item, d)
	}
	return nil
}

func (r *enrollmentRun) waitForNextEvent(censusTimer workflow.Future, checkEvery time.Duration) (censusArrived bool, err error) {
	ctx := r.ctx

	// An upload that arrived while we were waiting on an office is handled first.
	if up := r.queuedUpload; up != nil {
		r.queuedUpload = nil
		return false, r.handleUpload(*up)
	}

	timerCtx, cancelCheck := workflow.WithCancel(ctx)
	defer cancelCheck()
	checkTimer := workflow.NewTimer(timerCtx, checkEvery)
	var uploaded *DocumentUploaded // stays nil unless an upload is what woke us
	selector := workflow.NewSelector(ctx)
	selector.AddReceive(r.documentUploaded, func(c workflow.ReceiveChannel, _ bool) {
		var up DocumentUploaded
		c.Receive(ctx, &up) // take the signal off the channel, or it wins every pass
		uploaded = &up
	})
	selector.AddFuture(checkTimer, func(f workflow.Future) {})
	selector.AddReceive(r.checklistUpdated, func(c workflow.ReceiveChannel, _ bool) {
		c.Receive(ctx, nil) // take the signal off the channel, or it wins every pass
	})
	selector.AddFuture(censusTimer, func(f workflow.Future) {
		censusArrived = true
	})
	selector.Select(ctx)

	// Handle the upload after Select, not inside the callback
	if uploaded != nil {
		if err := r.handleUpload(*uploaded); err != nil {
			return false, err
		}
	}
	return censusArrived, nil
}

// A failed nudge is logged and not counted, so the next pass tries again.
func (r *enrollmentRun) nudgeItem(item *ChecklistItem, reasons []string) {
	ctx := r.ctx
	due := item.DueDate
	if due.IsZero() {
		due = r.in.CensusDate
	}

	var result NudgeResult
	if err := workflow.ExecuteActivity(r.nudgeCtx, r.a.Nudge, NudgeInput{
		StudentID:     r.in.StudentID,
		FirstName:     r.checkstat.FirstName,
		Item:          item.Key,
		Deadline:      due.Format("January 2"),
		OfficeContact: r.officeContact(item.Key),
		NudgeNumber:   item.Nudges + 1,
		Reasons:       reasons,
	}).Get(ctx, &result); err != nil {
		workflow.GetLogger(ctx).Warn("Nudge failed", "error", err)
		return
	}
	item.Nudges++
	r.lastNudge[item.Key] = workflow.Now(ctx)
	r.status.Messages = append(r.status.Messages, result)
}

// handleUpload asks Diaphora to review an upload, then acts on its verdict
func (r *enrollmentRun) handleUpload(up DocumentUploaded) error {
	r.uploads[up.Item]++

	var review DocumentReview
	if err := workflow.ExecuteActivity(r.ctx, r.a.ReviewDocument, ReviewInput{
		StudentID:   r.in.StudentID,
		Item:        up.Item,
		DocumentRef: up.DocumentRef,
		Attempt:     r.uploads[up.Item],
	}).Get(r.ctx, &review); err != nil {
		return err
	}
	r.status.Reviews = append(r.status.Reviews, review)

	var item *ChecklistItem
	for i := range r.status.Checklist {
		if r.status.Checklist[i].Key == up.Item {
			item = &r.status.Checklist[i]
			break
		}
	}
	if item == nil {
		// Not on this student's checklist: log it rather than fail the whole workflow.
		workflow.GetLogger(r.ctx).Warn("upload for an unknown item", "item", up.Item)
		return nil
	}

	switch {
	case review.Verdict == VerdictAccepted && review.Confidence >= r.in.ReviewThreshold:
		item.State = ItemComplete
		return workflow.ExecuteActivity(r.ctx, r.a.NotifyAndRecord, NotifyInput{
			StudentID: r.in.StudentID,
			Fields:    map[string]string{up.Item + "_status": "complete"},
		}).Get(r.ctx, nil)

	case review.Verdict == VerdictRejected:
		item.Nudges = 0
		r.nudgeItem(item, review.Reasons)

	default:
		d, decided, err := r.waitForOfficeDecision(item.Key, "unsure document: "+strings.Join(review.Reasons, "; "))
		if err != nil {
			return err
		}
		if decided {
			r.applyDecision(item, d)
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

func (r *enrollmentRun) applyDecision(item *ChecklistItem, decision OfficeDecision) {
	switch decision.Action {
	case DecisionAccept:
		item.State = ItemComplete
	case DecisionReject:
		item.Nudges = 0
		r.nudgeItem(item, []string{decision.Reason})
	case DecisionWaive:
		item.State = ItemWaived
	case DecisionExtend:
		item.Nudges = 0
		base := item.DueDate
		if base.IsZero() {
			base = workflow.Now(r.ctx)
		}
		item.DueDate = base.Add(r.in.ExtendBy)
	}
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
