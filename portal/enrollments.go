package main

//POST /enrollments starts a run with ID enroll-<student>-<term>
// the body gives deadlines as dates from now and the portal turns them into dates

//GET /enrollments lists runs

//GET /enrollments/{id} returns the status query DELETE terminates the run

import (
	"cmp"
	"encoding/json"
	"net/http"
	"time"

	"enrollment/worker/enrollment"

	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
)

type startRequest struct {
	StudentID       string  `json:"student_id"`
	Term            string  `json:"term"`
	DepositIn       float64 `json:"deposit_in"`
	CensusIn        float64 `json:"census_in"`
	CheckEvery      float64 `json:"check_every"`      // optional, default 1
	ExtendBy        float64 `json:"extend_by"`        // optional, default 5
	ReviewThreshold float64 `json:"review_threshold"` // optional, default 0.8
	// optional: how long before the deposit deadline to remind, default [7, 2]
	DepositReminders []float64 `json:"deposit_reminders"`
}

func (s *server) startEnrollment(w http.ResponseWriter, r *http.Request) {
	var req startRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "body is not valid JSON")
		return
	}
	//  Reject bad input before anything reaches Temporal.
	if req.StudentID == "" || req.Term == "" || req.DepositIn <= 0 || req.CensusIn <= req.DepositIn {
		writeError(w, http.StatusBadRequest, "need student_id, term, deposit_in > 0 and census_in > deposit_in")
		return
	}

	reminders := []time.Duration{s.units(7), s.units(2)}
	if req.DepositReminders != nil {
		reminders = []time.Duration{}
		for _, b := range req.DepositReminders {
			reminders = append(reminders, s.units(b))
		}
	}

	// the workflow only sees fixed dates.
	now := time.Now().UTC()
	in := enrollment.EnrollmentInput{
		StudentID:        req.StudentID,
		Term:             req.Term,
		DepositDeadline:  now.Add(s.units(req.DepositIn)),
		CensusDate:       now.Add(s.units(req.CensusIn)),
		CheckEvery:       s.units(cmp.Or(req.CheckEvery, 1)),
		ExtendBy:         s.units(cmp.Or(req.ExtendBy, 5)),
		ReviewThreshold:  cmp.Or(req.ReviewThreshold, 0.8),
		DepositReminders: reminders,
	}

	// One run per student per term. If that ID is already running, the SDK returns the existing
	// run instead of an error, so a double submit is harmless.
	id := "enroll-" + req.StudentID + "-" + req.Term
	run, err := s.temporal.ExecuteWorkflow(r.Context(), client.StartWorkflowOptions{ID: id, TaskQueue: taskQueue},
		enrollment.EnrollmentWorkflow, in)
	if err != nil {
		temporalFailed(w, err, id)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"workflow_id": run.GetID(), "run_id": run.GetRunID()})
}

// units turns a request number into a duration: 1.5 means a day and a half
func (s *server) units(n float64) time.Duration {
	return time.Duration(n * float64(s.unit))
}

// getConfig tells the frontend what "1" means in a start request.
func (s *server) getConfig(w http.ResponseWriter, r *http.Request) {
	unit := "days"
	if s.unit == time.Minute {
		unit = "minutes"
	}
	writeJSON(w, http.StatusOK, map[string]string{"unit": unit})
}

func (s *server) getEnrollment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	val, err := s.temporal.QueryWorkflow(r.Context(), id, "", enrollment.QueryStatus)
	if err != nil {
		temporalFailed(w, err, id)
		return
	}
	var st enrollment.EnrollmentStatus
	if err := val.Get(&st); err != nil { // the query result arrives encoded; Get decodes it
		temporalFailed(w, err, id)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *server) listEnrollments(w http.ResponseWriter, r *http.Request) {
	response, err := s.temporal.ListWorkflow(r.Context(), &workflowservice.ListWorkflowExecutionsRequest{
		Query: `WorkflowType="EnrollmentWorkflow"`,
	})
	if err != nil {
		temporalFailed(w, err, "list enrollments")
		return
	}
	type summary struct {
		WorkflowID string    `json:"workflow_id"`
		Status     string    `json:"status"`
		StartTime  time.Time `json:"start_time"`
	}
	out := []summary{}
	for _, e := range response.Executions {
		out = append(out, summary{
			WorkflowID: e.Execution.WorkflowId,
			Status:     e.Status.String(),
			StartTime:  e.StartTime.AsTime(),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) terminateEnrollment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.temporal.TerminateWorkflow(r.Context(), id, "", "terminated by API")
	if err != nil {
		temporalFailed(w, err, id)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
