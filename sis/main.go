// sis is the demo Student Information System: an MCP server with two tools, get_student and
// update_student. The plans only see these tools, so a school swaps in an MCP server for its real
// SIS (e.g. Banner through Ethos) without changing the plans or the workflow.
//
// Students live in memory, so a restart resets the demo. Expose it with a tunnel (ngrok or
// cloudflared) and register https://<host>/mcp in Diaphora as "SIS" with the header
// Authorization: Bearer <SIS_TOKEN>.
package main

import (
	"cmp"
	"context"
	"crypto/subtle"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joho/godotenv"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Item struct {
	Key           string `json:"key"`
	State         string `json:"state"`
	DueDate       string `json:"due_date"`
	OfficeContact string `json:"office_contact"`
}

type Student struct {
	StudentID         string   `json:"student_id"`
	FirstName         string   `json:"first_name"`
	LastName          string   `json:"last_name"`
	Email             string   `json:"email"`
	Program           string   `json:"program"`
	RegisteredCredits float64  `json:"registered_credits"`
	Holds             []string `json:"holds"`
	EnrollmentStatus  string   `json:"enrollment_status"`
	Items             []Item   `json:"items"`
}

// allowed is every field update_student may set, with its valid values.
var allowed = map[string][]string{
	"enrollment_status":    {"enrolled", "declined", "not_enrolled"},
	"transcript_status":    {"missing", "complete", "waived"},
	"financial_aid_status": {"missing", "complete", "waived"},
	"orientation_status":   {"missing", "complete", "waived"},
}

// seed returns one student per demo scenario.
func seed(email string) map[string]*Student {
	due := time.Now().UTC().AddDate(0, 0, 30).Truncate(24 * time.Hour).Format(time.RFC3339)
	rows := []struct {
		id, first, last, program string
		credits                  float64
		noTranscript             bool
	}{
		{"SMOOTH1", "Ana", "Lopez", "Biology BS", 12, false},                // everything done: enrolled
		{"NODEP1", "Ben", "Carter", "History BA", 0, false},                 // never pays: declined
		{"TRANSCRIPT1", "Chloe", "Nguyen", "Computer Science BS", 15, true}, // nudged, escalated
		{"BADDOC1", "Dev", "Patel", "Economics BA", 12, true},               // unofficial upload, then official
		{"UNCLEAR1", "Elena", "Rossi", "Nursing BSN", 14, true},             // blurry scan: Registrar decides
		{"NOCRED1", "Farah", "Haddad", "Mathematics BS", 0, false},          // all done, no credits at census
	}
	students := map[string]*Student{}
	for _, r := range rows {
		transcript := "complete"
		if r.noTranscript {
			transcript = "missing"
		}
		students[r.id] = &Student{StudentID: r.id, FirstName: r.first, LastName: r.last, Email: email,
			Program: r.program, RegisteredCredits: r.credits, Holds: []string{}, Items: []Item{
				{"transcript", transcript, due, "registrar@example.edu"},
				{"financial_aid", "complete", due, "finaid@example.edu"},
				{"orientation", "complete", due, "orientation@example.edu"},
			}}
	}
	return students
}

type sis struct {
	mu       sync.Mutex
	students map[string]*Student
}

type GetInput struct {
	StudentID string `json:"student_id"`
}

func (s *sis) getStudent(_ context.Context, _ *mcp.CallToolRequest, in GetInput) (*mcp.CallToolResult, Student, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.students[in.StudentID]
	if !ok {
		return nil, Student{}, fmt.Errorf("no student %q", in.StudentID)
	}
	log.Printf("get_student %s", in.StudentID)
	out := *st
	out.Items = slices.Clone(st.Items)
	return nil, out, nil
}

type UpdateInput struct {
	StudentID string            `json:"student_id"`
	Fields    map[string]string `json:"fields"`
}

type UpdateOutput struct {
	RecordedFields []string `json:"recorded_fields"`
}

// updateStudent sets only allowed fields to valid values, all or nothing.
func (s *sis) updateStudent(_ context.Context, _ *mcp.CallToolRequest, in UpdateInput) (*mcp.CallToolResult, UpdateOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.students[in.StudentID]
	if !ok {
		return nil, UpdateOutput{}, fmt.Errorf("no student %q", in.StudentID)
	}
	for field, value := range in.Fields {
		values, ok := allowed[field]
		if !ok {
			return nil, UpdateOutput{}, fmt.Errorf("field not allowed: %s", field)
		}
		if !slices.Contains(values, value) {
			return nil, UpdateOutput{}, fmt.Errorf("%s must be one of %v", field, values)
		}
	}
	out := UpdateOutput{RecordedFields: []string{}}
	for field, value := range in.Fields {
		if field == "enrollment_status" {
			st.EnrollmentStatus = value
		} else {
			key := strings.TrimSuffix(field, "_status")
			st.Items[slices.IndexFunc(st.Items, func(it Item) bool { return it.Key == key })].State = value
		}
		out.RecordedFields = append(out.RecordedFields, field)
	}
	log.Printf("update_student %s %v", in.StudentID, in.Fields)
	return nil, out, nil
}

func main() {
	_ = godotenv.Load("sis/.env")
	token := os.Getenv("SIS_TOKEN")
	if token == "" {
		log.Fatalln("SIS_TOKEN must be set: Diaphora sends it as Authorization: Bearer <SIS_TOKEN>")
	}
	db := &sis{students: seed(cmp.Or(os.Getenv("SIS_DEMO_EMAIL"), "demo@example.com"))}

	server := mcp.NewServer(&mcp.Implementation{Name: "sis", Version: "1.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "get_student",
		Description: "Read a student's record: name, email, program, holds, registered credits, enrollment status and enrollment checklist."},
		db.getStudent)
	mcp.AddTool(server, &mcp.Tool{Name: "update_student",
		Description: "Set enrollment_status (enrolled, declined, not_enrolled) and/or transcript_status, financial_aid_status, orientation_status (missing, complete, waived). No other field can be changed. Returns the fields set."},
		db.updateStudent)
	// The tunnel forwards requests with its public Host header, which the SDK's DNS-rebinding check
	// rejects on a localhost listener. The bearer token below already guards every request.
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})

	want := []byte("Bearer " + token)
	http.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mcpHandler.ServeHTTP(w, r)
	})
	addr := cmp.Or(os.Getenv("SIS_ADDR"), ":8090")
	log.Printf("SIS MCP server on %s/mcp", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
