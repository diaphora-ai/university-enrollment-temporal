package main

//a shared Temporal client and a route table on port 8081

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/envconfig"
)

const taskQueue = "enrollment" // must match worker/main.go

// server is what every handler needs: one Temporal client, created once in main and shared,
// like Helix's lib/temporal.ts.
type server struct {
	temporal client.Client
	unit     time.Duration // what "1" means in request bodies: a day, or a minute for demos
}

func newServer() (*server, error) {
	c, err := client.Dial(envconfig.MustLoadDefaultClientOptions()) // reads TEMPORAL_ADDRESS, _NAMESPACE, _API_KEY
	if err != nil {
		return nil, err
	}
	unit := 24 * time.Hour
	if os.Getenv("DEADLINE_SCALE") == "minutes" {
		unit = time.Minute
	}
	return &server{temporal: c, unit: unit}, nil
}

// writeJSON sends v as a JSON response with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError sends {"error": msg}, so every failure has the same shape.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// temporalFailed writes the right error for a failed Temporal call: 404 if the run doesn't
// exist, 503 otherwise (the real error goes to the log).
func temporalFailed(w http.ResponseWriter, err error, id string) {
	var notFound *serviceerror.NotFound
	if errors.As(err, &notFound) {
		writeError(w, http.StatusNotFound, "no enrollment with id "+id)
		return
	}
	log.Printf("%s: %v", id, err)
	writeError(w, http.StatusServiceUnavailable, "Temporal is unavailable")
}
