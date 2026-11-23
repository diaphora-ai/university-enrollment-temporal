package main

import (
	"log"
	"net/http"

	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load("portal/.env") // optional: falls back to the real environment

	s, err := newServer()
	if err != nil {
		log.Fatalln("unable to connect to Temporal:", err)
	}
	defer s.temporal.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /enrollments", s.startEnrollment)
	mux.HandleFunc("GET /enrollments/{id}", s.getEnrollment)
	mux.HandleFunc("GET /enrollments", s.listEnrollments)
	mux.HandleFunc("DELETE /enrollments/{id}", s.terminateEnrollment)
	mux.HandleFunc("POST /enrollments/{id}/signals/{name}", s.sendSignal)
	mux.HandleFunc("POST /enrollments/{id}/documents", s.uploadDocument)
	mux.HandleFunc("GET /config", s.getConfig)
	mux.HandleFunc("GET /office", s.officeInbox)
	mux.Handle("GET /", staticFiles())

	log.Println("portal listening on http://localhost:8081 (open it in a browser for the console)")
	log.Fatal(http.ListenAndServe(":8081", mux))
}
