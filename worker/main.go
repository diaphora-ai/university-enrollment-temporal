package main

import (
	"cmp"
	"enrollment/worker/enrollment"
	"log"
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

	enabled := !slices.Contains([]string{"0", "false", "off"}, strings.ToLower(cmp.Or(os.Getenv("DIAPHORA_ENABLED"), "1")))
	if enabled {
		log.Println("warning: DIAPHORA_ENABLED is on but no Diaphora client is configured yet; plan calls will fail")
	}
	acts := &enrollment.Activities{
		DiaphoraEnabled: enabled,
	}
	//Client is nil until later when I figure that out
	w := worker.New(c, "enrollment", worker.Options{})
	w.RegisterActivity(acts)
	//Workflow not created yet so uncomment this later
	//w.RegisterWorkflow(enrollment.EnrollmentWorkflow)
	if err := w.Run(worker.InterruptCh()); err != nil {
		log.Fatalln("worker stopped:", err)
	}
}
