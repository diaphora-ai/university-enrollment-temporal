package main

//POST /enrollments starts a run with ID enroll-<student>-<term>
// the body gives deadlines as dates from now and the portal turns them into dates

//GET /enrollments lists runs

import (
	"cmp"
	"encoding/json"
	"net/http"
	"time"

	"enrollment/worker/enrollment"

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

	// the workflow only sees fixed dates.
	now := time.Now().UTC()
	in := enrollment.EnrollmentInput{
		StudentID:       req.StudentID,
		Term:            req.Term,
		DepositDeadline: now.Add(s.units(req.DepositIn)),
		CensusDate:      now.Add(s.units(req.CensusIn)),
		CheckEvery:      s.units(cmp.Or(req.CheckEvery, 1)),
		ExtendBy:        s.units(cmp.Or(req.ExtendBy, 5)),
		ReviewThreshold: cmp.Or(req.ReviewThreshold, 0.8),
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
