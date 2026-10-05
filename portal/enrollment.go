package main

//GET /enrollments/{id} returns the status query DELETE terminates the run

import (
	"net/http"

	"enrollment/worker/enrollment"
)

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
