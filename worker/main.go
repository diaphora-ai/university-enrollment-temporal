package main

import (
	"cmp"
	"enrollment/worker/enrollment"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/envconfig"
	"go.temporal.io/sdk/worker"
)

// client.Dial + worker.New, then RegisterWorkflow and RegisterActivity
func main() {
	_ = godotenv.Load("worker/.env")
	// Load environment variables and initialize the Temporal client.

	c, err := client.Dial(envconfig.MustLoadDefaultClientOptions())
	if err != nil {
		log.Fatalln("unable to connect to Temporal:", err)
	}
	defer c.Close()

	enabled := !slices.Contains([]string{"0", "false", "off"}, strings.ToLower(cmp.Or(os.Getenv("DIAPHORA_ENABLED"), "1")))
	acts := &enrollment.Activities{DiaphoraEnabled: enabled}
	if enabled {
		token := os.Getenv("DIAPHORA_SESSION_TOKEN")
		if token == "" {
			log.Fatalln("DIAPHORA_SESSION_TOKEN must be set when DIAPHORA_ENABLED is on (or set DIAPHORA_ENABLED=0 for stub mode)")
		}
		acts.Client = &enrollment.DiaphoraClient{
			BaseURL:      strings.TrimSuffix(cmp.Or(os.Getenv("DIAPHORA_BASE_URL"), enrollment.DefaultDiaphoraURL), "/"),
			SessionToken: token,
			HTTP:         &http.Client{Timeout: 50 * time.Second}, 
		}
	}
	w := worker.New(c, "enrollment", worker.Options{})
	w.RegisterActivity(acts)
	w.RegisterWorkflow(enrollment.EnrollmentWorkflow)
	if err := w.Run(worker.InterruptCh()); err != nil {
		log.Fatalln("worker stopped:", err)
	}
}
