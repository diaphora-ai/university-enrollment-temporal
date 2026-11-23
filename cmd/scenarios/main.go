// scenarios drives every demo student through the portal and checks how each run ends.
//
// It needs Temporal, the worker and the portal running, with the portal on DEADLINE_SCALE=minutes:
//
//	go run ./cmd/scenarios                   # all 6, in parallel, about 5 minutes
//	go run ./cmd/scenarios -only BADDOC1,NODEP1
//	go run ./cmd/scenarios -census 12        # more room for live Diaphora, which is slower
//
// The expectations are the stub's (DIAPHORA_ENABLED=0). Live Diaphora reviews real text, so an
// upload verdict can differ there.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"enrollment/worker/enrollment"
)

var (
	portal = flag.String("portal", "http://localhost:8081", "portal base URL")
	term   = flag.String("term", fmt.Sprintf("s%d", time.Now().Unix()), "term for this batch; a fresh one keeps runs apart")
	census = flag.Float64("census", 5, "minutes until census day")
	only   = flag.String("only", "", "comma-separated student IDs to run (default: all)")
)

type scenario struct {
	student string
	want    enrollment.Outcome
	drive   func(r *run) error // signals and uploads, as a student and the offices would send them
}

var scenarios = []scenario{
	{"SMOOTH1", enrollment.OutcomeEnrolled, func(r *run) error {
		return r.signal(enrollment.SignalDepositPaid, nil)
	}},
	{"NODEP1", enrollment.OutcomeDeclined, func(r *run) error {
		return nil // never pays: two reminders, then Declined at the deadline
	}},
	{"TRANSCRIPT1", enrollment.OutcomeEnrolled, func(r *run) error {
		if err := r.signal(enrollment.SignalDepositPaid, nil); err != nil {
			return err
		}
		if _, err := r.waitFor("transcript escalated after 2 nudges", pending("transcript")); err != nil {
			return err
		}
		return r.decide("transcript", enrollment.DecisionWaive)
	}},
	{"BADDOC1", enrollment.OutcomeEnrolled, func(r *run) error {
		if err := r.signal(enrollment.SignalDepositPaid, nil); err != nil {
			return err
		}
		if _, err := r.waitFor("checklist", stage(enrollment.StageChecklist)); err != nil {
			return err
		}
		if err := r.upload("transcript", "transcript-unofficial.txt", unofficialTranscript); err != nil {
			return err
		}
		s, err := r.waitFor("first review", reviews(1))
		if err != nil {
			return err
		}
		if s.Reviews[0].Verdict != enrollment.VerdictRejected {
			return fmt.Errorf("first upload was %s, want rejected", s.Reviews[0].Verdict)
		}
		return r.upload("transcript", "transcript-official.txt", officialTranscript)
	}},
	{"UNCLEAR1", enrollment.OutcomeEnrolled, func(r *run) error {
		if err := r.signal(enrollment.SignalDepositPaid, nil); err != nil {
			return err
		}
		if _, err := r.waitFor("checklist", stage(enrollment.StageChecklist)); err != nil {
			return err
		}
		if err := r.upload("transcript", "transcript-scan.txt", blurryTranscript); err != nil {
			return err
		}
		s, err := r.waitFor("review sent to the Registrar", pending("transcript"))
		if err != nil {
			return err
		}
		if len(s.Reviews) == 0 || s.Reviews[0].Verdict != enrollment.VerdictUnsure {
			return fmt.Errorf("the blurry scan should be reviewed as unsure, got %+v", s.Reviews)
		}
		return r.decide("transcript", enrollment.DecisionAccept)
	}},
	{"NOCRED1", enrollment.OutcomeNotEnrolled, func(r *run) error {
		if err := r.signal(enrollment.SignalDepositPaid, nil); err != nil {
			return err
		}
		if _, err := r.waitFor("census decision", pending("census")); err != nil {
			return err
		}
		return r.decide("census", enrollment.DecisionReject)
	}},
}

func main() {
	flag.Parse()
	var cfg struct{ Unit string }
	if err := getJSON("/config", &cfg); err != nil {
		fail("can't reach the portal at %s (is `go run ./portal` running?): %v", *portal, err)
	}
	if cfg.Unit != "minutes" {
		fail("the portal counts deadlines in %s: restart it with DEADLINE_SCALE=minutes", cfg.Unit)
	}

	var picked []scenario
	for _, sc := range scenarios {
		if *only == "" || slices.Contains(strings.Split(strings.ToUpper(*only), ","), sc.student) {
			picked = append(picked, sc)
		}
	}
	fmt.Printf("running %d scenarios, term %q, census in %g minutes\n\n", len(picked), *term, *census)

	results := make([]error, len(picked))
	var wg sync.WaitGroup
	for i, sc := range picked {
		wg.Go(func() { results[i] = runScenario(sc) })
	}
	wg.Wait()

	fmt.Println()
	failed := 0
	for i, sc := range picked {
		if results[i] != nil {
			failed++
			fmt.Printf("FAIL  %-12s %v\n", sc.student, results[i])
		} else {
			fmt.Printf("ok    %-12s %s\n", sc.student, sc.want)
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}

func runScenario(sc scenario) error {
	var started struct {
		WorkflowID string `json:"workflow_id"`
	}
	err := send(http.MethodPost, "/enrollments", "application/json", mustJSON(map[string]any{
		"student_id": sc.student, "term": *term,
		"deposit_in": 2, "census_in": *census, "check_every": 0.25,
		"deposit_reminders": []float64{1.5, 1}, // 30s and 60s in
	}), &started)
	if err != nil {
		return fmt.Errorf("start: %w", err)
	}
	r := &run{id: started.WorkflowID, student: sc.student}
	r.logf("started %s", r.id)

	if err := sc.drive(r); err != nil {
		return err
	}
	s, err := r.waitFor("done", stage(enrollment.StageDone))
	if err != nil {
		return err
	}
	if s.Outcome != sc.want {
		return fmt.Errorf("outcome %q, want %q (warnings: %v)", s.Outcome, sc.want, s.Warnings)
	}
	r.logf("done: %s, %d messages, %d reviews", s.Outcome, len(s.Messages), len(s.Reviews))
	return nil
}

// ---- one run ----

type run struct{ id, student string }

func (r *run) logf(format string, args ...any) {
	fmt.Printf("%s  %-12s %s\n", time.Now().Format("15:04:05"), r.student, fmt.Sprintf(format, args...))
}

func (r *run) signal(name string, body any) error {
	r.logf("signal %s", name)
	var payload []byte
	if body != nil {
		payload = mustJSON(body)
	}
	return send(http.MethodPost, "/enrollments/"+r.id+"/signals/"+name, "application/json", payload, nil)
}

func (r *run) decide(key string, action enrollment.DecisionAction) error {
	r.logf("office decides %s: %s", key, action)
	return r.signal(enrollment.SignalOfficeDecision, enrollment.OfficeDecision{Key: key, Action: action})
}

func (r *run) upload(item, name, content string) error {
	r.logf("upload %s (%s)", item, name)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("item", item)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		return err
	}
	_, _ = io.WriteString(fw, content)
	_ = mw.Close()
	return send(http.MethodPost, "/enrollments/"+r.id+"/documents", mw.FormDataContentType(), buf.Bytes(), nil)
}

// waitFor polls the status query until cond holds, or gives up a minute after census.
func (r *run) waitFor(what string, cond func(enrollment.EnrollmentStatus) bool) (enrollment.EnrollmentStatus, error) {
	deadline := time.Now().Add(time.Duration((*census + 1) * float64(time.Minute)))
	var s enrollment.EnrollmentStatus
	for time.Now().Before(deadline) {
		if err := getJSON("/enrollments/"+r.id, &s); err == nil && cond(s) {
			r.logf("reached: %s", what)
			return s, nil
		}
		time.Sleep(2 * time.Second)
	}
	return s, fmt.Errorf("timed out waiting for %s (stage %q, pending %v, warnings %v)", what, s.Stage, s.Pending, s.Warnings)
}

func stage(want enrollment.Stage) func(enrollment.EnrollmentStatus) bool {
	return func(s enrollment.EnrollmentStatus) bool { return s.Stage == want }
}
func pending(key string) func(enrollment.EnrollmentStatus) bool {
	return func(s enrollment.EnrollmentStatus) bool { return slices.Contains(s.Pending, key) }
}
func reviews(n int) func(enrollment.EnrollmentStatus) bool {
	return func(s enrollment.EnrollmentStatus) bool { return len(s.Reviews) >= n }
}

// ---- HTTP ----

func getJSON(path string, out any) error { return send(http.MethodGet, path, "", nil, out) }

func send(method, path, contentType string, body []byte, out any) error {
	req, err := http.NewRequest(method, *portal+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		var e struct{ Error string }
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(2)
}

// ---- uploads: plain text, which the SIS's get_document reads, so live mode can use them too ----

const unofficialTranscript = `UNOFFICIAL TRANSCRIPT - STUDENT COPY
Lincoln High School, Springfield
Student: Dev Patel
Printed from the student portal 2026-06-01. Not valid without the registrar's seal.
Status: in progress`

const officialTranscript = `OFFICIAL TRANSCRIPT
Lincoln High School, Springfield
Office of the Registrar
Student: Dev Patel
Date of graduation: 2026-06-05
Final transcript. Certified electronic copy, sent directly by the issuing school.
[Registrar's seal]  Signed: M. Alvarez, Registrar`

// blurryTranscript is meant to be undecidable, not wrong: nothing says it's unofficial, but the
// name only partly matches and the seal can't be confirmed, which the plan's rules call "unsure".
const blurryTranscript = `[Phone photo of a paper document, low resolution, slight blur]
...SCRIPT OF RECORD (top of page cut off)
Student: E. R?ss?  (surname partly legible)
School: Linc... High Sch... (rest of line out of frame)
Courses and grades: illegible
[A round stamp may be present in the lower right corner; too faint to tell if it is a registrar's seal]
Date: 2026-0?-??`
