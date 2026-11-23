package main

import (
	"enrollment/worker/enrollment"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

const maxUpload = 10 << 20 // 10 MB: transcripts and letters, not videos

// POST /enrollments/{id}/documents saves uploaded file under uploads/ and signals documentUploaded

func (s *server) uploadDocument(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	item := r.FormValue("item")
	if item == "" {
		writeError(w, http.StatusBadRequest, "item is required")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file is required (at most 10 MB)")
		return
	}
	defer file.Close()
	path, err := saveUpload(id, item, header.Filename, file)
	if err != nil {
		log.Printf("%s: save upload: %v", id, err)
		writeError(w, http.StatusInternalServerError, "failed to save upload")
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

// saveUpload writes the file to uploads/<id>/ and returns its path
func saveUpload(id, item, filename string, r io.Reader) (string, error) {
	dir := filepath.Join("uploads", id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("%s-%s-%s", item, uuid.NewString()[:8], filepath.Base(filename)))
	out, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer out.Close()
	if _, err := io.Copy(out, r); err != nil {
		return "", err
	}
	return path, nil
}
