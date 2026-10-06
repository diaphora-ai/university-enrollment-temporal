package main

import (
	"encoding/json"
	"net/http"
	"slices"

	"enrollment/worker/enrollment"
)

//POST /enrollments/{id}/signal/{name} for depositPaid, checklistUpdated, and officeDecision

func (s *server) sendSignal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	name := r.PathValue("name")
	if name != enrollment.SignalDepositPaid && name != enrollment.SignalChecklistUpdated && name != enrollment.SignalOfficeDecision {
		writeError(w, http.StatusBadRequest, "invalid signal name")
		return
	}

	var payload any // stays nil for depositPaid and checklistUpdated, which carry no data
	if name == enrollment.SignalOfficeDecision {
		var d enrollment.OfficeDecision
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			writeError(w, http.StatusBadRequest, "body is not valid JSON")
			return
		}
		validActions := []enrollment.DecisionAction{
			enrollment.DecisionWaive, enrollment.DecisionExtend, enrollment.DecisionAccept, enrollment.DecisionReject,
		}
		if !slices.Contains(validActions, d.Action) {
			writeError(w, http.StatusBadRequest, "action must be waive, extend, accept or reject")
			return
		}
		if d.Key == "" {
			writeError(w, http.StatusBadRequest, "key is required")
			return
		}
		payload = d
	}

	if err := s.temporal.SignalWorkflow(r.Context(), id, "", name, payload); err != nil {
		temporalFailed(w, err, id)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
