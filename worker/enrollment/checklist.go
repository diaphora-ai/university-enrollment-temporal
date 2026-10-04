package enrollment

import (
	"fmt"
	"slices"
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
		if err := r.nudgeOrEscalate(); err != nil {
			return err
		}
		if allDone(r.status.Checklist) { // an office may have just waived or accepted the last item
			return nil
		}
		if r.waitForNextEvent(censusTimer, checkEvery) {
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

func (r *enrollmentRun) nudgeOrEscalate() error {
	for i := range r.status.Checklist {
		item := &r.status.Checklist[i]
		if item.State != ItemMissing {
			continue
		}
		if item.Nudges < maxNudges {
			r.nudgeItem(item, nil)
			continue
		}
		d, err := r.waitForOfficeDecision(item.Key, fmt.Sprintf("still missing after %d nudges", maxNudges))
		if err != nil {
			return err
		}
		r.applyDecision(item, d)
	}
	return nil
}

// TODO: add the documentUploaded case here.
func (r *enrollmentRun) waitForNextEvent(censusTimer workflow.Future, checkEvery time.Duration) (censusArrived bool) {
	ctx := r.ctx
	timerCtx, cancelCheck := workflow.WithCancel(ctx)
	defer cancelCheck()
	checkTimer := workflow.NewTimer(timerCtx, checkEvery)

	selector := workflow.NewSelector(ctx)
	selector.AddFuture(checkTimer, func(f workflow.Future) {})
	selector.AddReceive(r.checklistUpdated, func(c workflow.ReceiveChannel, _ bool) {
		c.Receive(ctx, nil) // take the signal off the channel, or it wins every pass
	})
	selector.AddFuture(censusTimer, func(f workflow.Future) {
		censusArrived = true
	})
	selector.Select(ctx)
	return censusArrived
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
	r.status.Messages = append(r.status.Messages, result)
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
