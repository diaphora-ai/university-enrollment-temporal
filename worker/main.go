package main

import (
	"cmp"
	"enrollment/worker/enrollment"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"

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

	enabled := envOn("DIAPHORA_ENABLED")
	acts := &enrollment.Activities{DiaphoraEnabled: enabled}
	if enabled {
		key := os.Getenv("DIAPHORA_API_KEY")
		if key == "" {
			log.Fatalln("set DIAPHORA_API_KEY when DIAPHORA_ENABLED is on (or set DIAPHORA_ENABLED=0 for stub mode)")
		}
		for plan, env := range enrollment.PlanEnv() {
			if os.Getenv(env) == "" {
				log.Fatalf("%s is not set: create the %s plan in Diaphora and put its id there", env, plan)
			}
		}
		acts.Client = &enrollment.DiaphoraClient{
			BaseURL: strings.TrimSuffix(cmp.Or(os.Getenv("DIAPHORA_BASE_URL"), enrollment.DefaultDiaphoraURL), "/"),
			APIKey:  key,
			HTTP:    &http.Client{Timeout: enrollment.DiaphoraHTTPTimeout},
		}
	}
	if enabled {
		log.Println("live Diaphora; email is faked: nudges are drafted and logged, not sent")
	}
	w := worker.New(c, "enrollment", worker.Options{})
	w.RegisterActivity(acts)
	w.RegisterWorkflow(enrollment.EnrollmentWorkflow)
	if err := w.Run(worker.InterruptCh()); err != nil {
		log.Fatalln("worker stopped:", err)
	}
}

// envOn reads an on/off switch; anything but 0, false or off counts as on, and unset means on.
func envOn(name string) bool {
	return !slices.Contains([]string{"0", "false", "off"}, strings.ToLower(cmp.Or(os.Getenv(name), "1")))
}
