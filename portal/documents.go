package main

import (
	"enrollment/worker/enrollment"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// POST /enrollments/{id}/documents saves uploaded file under uploads/ and signals documentUploaded

func (s *server) uploadDocument(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	item := r.FormValue("item")
	if item == "" {
		writeError(w, http.StatusBadRequest, "item is required")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file is required")
		return
	}
	defer file.Close()
	dir := filepath.Join("uploads", id)
	path := filepath.Join(dir, filepath.Base(header.Filename))
	if err := os.MkdirAll(dir, 0755); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create upload directory")
		return
	}
	outFile, err := os.Create(path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create upload file")
		return
	}
	defer outFile.Close()
	if _, err := io.Copy(outFile, file); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to write upload file")
		return
	}
	err = s.temporal.SignalWorkflow(r.Context(), id, "", enrollment.SignalDocumentUploaded,
		enrollment.DocumentUploaded{Item: item, DocumentRef: path})
	if err != nil {
		temporalFailed(w, err, id)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
