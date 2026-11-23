package main

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"enrollment/worker/enrollment"

	"go.temporal.io/api/workflowservice/v1"
)

// GET /office lists every decision an office is being asked for, across all running enrollments.
// It replaces Slack: the Office inbox page (web/office.html) polls it, and staff decide there.

type inboxItem struct {
	WorkflowID string `json:"workflow_id"`
	StudentID  string `json:"student_id"`
	enrollment.OfficeRequest
}

func (s *server) officeInbox(w http.ResponseWriter, r *http.Request) {
	resp, err := s.temporal.ListWorkflow(r.Context(), &workflowservice.ListWorkflowExecutionsRequest{
		Query: `WorkflowType="EnrollmentWorkflow" AND ExecutionStatus="Running"`,
	})
	if err != nil {
		temporalFailed(w, err, "office inbox")
		return
	}

	var (
		mu    sync.Mutex
		items = []inboxItem{}
		wg    sync.WaitGroup
		sem   = make(chan struct{}, 8) // at most 8 status queries at once
	)
	for _, e := range resp.Executions {
		id := e.Execution.WorkflowId
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			val, err := s.temporal.QueryWorkflow(r.Context(), id, "", enrollment.QueryStatus)
			var st enrollment.EnrollmentStatus
			if err != nil || val.Get(&st) != nil {
				return // a run that can't answer right now just doesn't show this time
			}
			mu.Lock()
			defer mu.Unlock()
			for _, q := range st.Requests {
				items = append(items, inboxItem{WorkflowID: id, StudentID: studentOf(id), OfficeRequest: q})
			}
		})
	}
	wg.Wait()

	// Oldest first: whoever has waited longest is at the top.
	slices.SortFunc(items, func(a, b inboxItem) int {
		return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(a.WorkflowID, b.WorkflowID))
	})
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "as_of": time.Now().UTC()})
}

// studentOf pulls the student ID out of "enroll-<student>-<term>".
func studentOf(workflowID string) string {
	rest, ok := strings.CutPrefix(workflowID, "enroll-")
	if !ok {
		return workflowID
	}
	if i := strings.LastIndexByte(rest, '-'); i > 0 {
		return rest[:i]
	}
	return rest
}
