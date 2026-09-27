# Enrollment workflow (Go version)

It has the same design as `enrollment-plan.md`, built on the Temporal Go SDK instead of TypeScript.

## Problem
"Summer melt": admitted students pay a deposit but never enroll because they got stuck on a transcript, financial aid or orientation. There is one durable workflow per student, running from the deposit to **census day** (the official date that counts a student as enrolled). It checks the student's to-do list, reviews the documents they upload, nudges them on a timer, hands stuck items to an office, and confirms enrollment.

Diaphora does the judgment work: reading uploaded documents and writing outreach for each student's situation. Temporal owns the deadlines, the waiting and the escalations.

**Out of scope: class registration.** Picking and registering for sections is a separate system. This workflow only reads the result (registered credits in the SIS) at census.

## Architecture
```
Go API (net/http) ─┐                        ┌─ Go worker: workflow + activities
Student uploads ───┤                        │   InvokePlan(plan, params) → Diaphora REST
Slack buttons ─────┼─▶ Temporal (Docker) ◀──┤
                   │   signals / query      └─ plans/*.fml (MCP: SIS, Email, Slack)
```
- **Temporal:** the same `docker-compose.yml` as Helix.
- **Diaphora:** there's no Go SDK, so a small REST client (`net/http`) calls it. Mark the endpoint and response shape `CONFIRM`, as Helix does.
- **Documents:** the portal stores each upload and passes only a reference (object key or URL) through Temporal, because Temporal payloads are limited to about 2MB. Mark the storage backend `CONFIRM`.
- **UI:** optional. Staff can start runs and send signals through the API or the Temporal UI (:8080). If you want a UI, you can reuse the Next.js portal, since it only calls the API.

## Layout
It mirrors Helix (`life-sciences-temporal-react`): a `worker/` program, a `portal/` program and `plans/`. The Go-specific differences:
- Helix's `activities/` and `shared/` folders become files in one package, `worker/enrollment`. The TypeScript workflow sandbox forced that folder split; Go doesn't need it.
- `worker/main.go` stays thin, as Go `main` packages usually do. The portal imports `worker/enrollment` for the signal names and types, as Helix's portal imports from `@lsci/worker`.
- Tests sit next to the code (`_test.go`), not in a separate `test/` folder.
```
go.mod                          module enrollment; go.temporal.io/sdk          (Helix: package.json + pnpm workspace)
docker-compose.yml
worker/
  .env.example
  main.go                       connect, register workflow + activities, task queue "enrollment"   ← src/worker.ts
  enrollment/                   package enrollment
    workflows.go                EnrollmentWorkflow                                              ← src/workflows.ts
    workflows_test.go           testsuite.WorkflowTestSuite with mocked activities              ← test/workflow.test.ts
    activities.go               Activities struct: InvokePlan, Nudge, NotifyAndRecord (field allow-list)  ← src/activities/index.ts
    diaphora.go                 REST client, error classification                               ← src/activities/diaphora.ts
    stub.go                     DIAPHORA_ENABLED=0 responses keyed on student ID                ← stubPlan() in diaphora.ts
    types.go                    EnrollmentInput, EnrollmentStatus, OfficeDecision, DocumentUploaded, DocumentReview  ← src/shared/types.ts
    plans.go                    PlanKey, plan request, plan-id map                              ← src/shared/plans.ts
    schemas.go                  plan output structs + Validate() incl. DocumentReview, NudgeResult (replaces Zod)  ← src/shared/schemas.ts
    helpers.go                  item→office map, office→channel map, Slack blocks               ← src/shared/helpers.ts
portal/                         net/http server (the Next.js API routes, ported)
  .env.example
  main.go                       server setup and route table
  temporal.go                   shared Temporal client (envconfig)                              ← lib/temporal.ts
  enrollments.go                POST start, GET list                                            ← app/api/cases/route.ts
  enrollment.go                 GET status + event history, DELETE                              ← app/api/cases/[id]/route.ts
  signal.go                     POST depositPaid, checklistUpdated, officeDecision
  documents.go                  POST upload for a checklist item: store it, signal documentUploaded
  slack.go                      POST Slack interactions (signature check → officeDecision)     ← app/api/slack/interactions/route.ts
  scenarios.go                  demo scenarios                                                  ← lib/scenarios.ts
plans/  checklist-status.fml  review-document.fml  nudge.fml  notify-and-record.fml
```

## The 4 plans
| Plan | What it does | Retry |
|---|---|---|
| `checklist-status` | Reads the SIS: transcript, financial aid, orientation, holds, registered credits. Also returns what outreach needs: first name, program, due dates and each item's office contact | retried |
| `review-document` | Reads an upload for one checklist item. Returns `verdict` (`accepted`, `rejected` or `unsure`), `reasons[]`, `confidence` and extracted fields (for example issuing school and date). **Never writes to the SIS** | retried |
| `nudge` | Writes and sends a message for this student: missing items, nudge number (tone escalates), earlier messages, rejection reasons, days to the deadline, office contact. Returns the message it sent, for the audit trail | **one attempt** (MaximumAttempts: 1) |
| `notify-and-record` | Posts to an office's Slack channel and writes the allow-listed SIS fields | retried |

## The workflow: `EnrollmentWorkflow(ctx, input)`, workflow ID `enroll-<studentId>-<term>`
**Input:** `StudentID`, `Term`, `DepositDeadline`, `CensusDate`, `CheckEvery`, `ReviewThreshold` (the lowest review confidence accepted without an office) and `ExtendBy` (how far an extension moves an item's due date).

**Handlers:**
- **Query `status`:** `workflow.SetQueryHandler(ctx, "status", ...)` returns the stage, checklist, pending requests, document reviews and the messages sent.
- **Signals:** `depositPaid`, `checklistUpdated`, `documentUploaded {item, documentRef}` and `officeDecision`, each read through `workflow.GetSignalChannel`.

**Steps:**
1. **Deposit.** A `workflow.Selector` waits on the `depositPaid` channel or on `workflow.NewTimer`, and sends a personalized `nudge` at D−7 and D−2. At the deadline with no deposit: record `Declined` and return.
2. **Checklist loop.** Run `checklist-status`, then nudge about the missing items.
   - After 2 nudges on an item, a `workflow.Go` goroutine escalates it to its office and waits for an `officeDecision` matched by key:
     - **Waive:** the item counts as done.
     - **Extend:** the item's nudge count resets to 0 and its due date moves out by `input.ExtendBy`, so the student is nudged again and can be escalated again.
     - **Accept / reject** (uploaded documents only): the item is marked complete, or the student is nudged with the office's reason.
   - Between passes the Selector waits on the check-every timer, a `checklistUpdated` signal (a change made directly in the SIS, such as the aid office clearing an item) or a `documentUploaded` signal.
   - On `documentUploaded`, run `review-document`:
     - **Accepted**, with confidence at or above `input.ReviewThreshold`: `notify-and-record` marks the item complete in the SIS.
     - **Rejected:** `nudge` right away with the reasons. This counts toward the 2-nudge escalation.
     - **Unsure, or below the threshold:** escalate to the item's office; the office accepts or rejects through `officeDecision`.
   - The loop exits when every item is complete or waived, or census arrives.
3. **Census.** `workflow.Sleep` until census day, then `checklist-status`. More than 0 registered credits (set by the separate registration system) records `Enrolled`. Otherwise the Registrar decides through `officeDecision` with key `census`: accept records `Enrolled`, reject records `NotEnrolled`.

## Guardrails
- Diaphora only recommends. The workflow decides what to do with a review and does the SIS write itself through `notify-and-record`.
- `NudgeResult.Validate()` rejects a message missing the deadline or the office contact (`PlanOutputInvalid`), so a bad draft never counts as sent.
- Send Diaphora only the fields a plan needs: no SSN, no aid amounts.

## Go-specific rules
- Only use `workflow.Now`, `workflow.Sleep`, `workflow.NewTimer`, `workflow.Go` and `workflow.Channel` inside the workflow. Never use `time.Now`, goroutines or native channels there. Temporal's replay depends on it.
- Non-retryable errors use `temporal.NewNonRetryableApplicationError(msg, "PlanRejected" | "PlanOutputInvalid" | "UnknownPlan" | "FieldNotAllowed", nil)`.
- Idempotency keys for nudges come from `activity.GetInfo(ctx)`: the workflow ID plus the activity ID.
- Output validation uses `encoding/json` into typed structs plus a `Validate()` method on each output, which replaces Zod.

## Scenarios (stub mode)
1. **Smooth:** deposit, all items complete, registered credits at census, enrolled.
2. **Missing transcript** (student ID contains `TRANSCRIPT`): 2 nudges, then the Registrar waives or extends, then enrolled.
3. **No deposit:** reminders, then declined.
4. **Bad upload** (student ID contains `BADDOC`): the first transcript is rejected (unofficial copy), a nudge explains why, the second upload is accepted, then enrolled.
5. **Unsure document** (student ID contains `UNCLEAR`): the review is unsure, the Registrar accepts it in Slack, then enrolled.

## Testing
- **Unit tests:** `testsuite.WorkflowTestSuite` runs on a simulated clock, so timers finish instantly.
  - Use `env.RegisterDelayedCallback` to send signals at a simulated time.
  - Use `env.OnActivity(...)` to mock plan results.
  - Assert the no-deposit → Declined, two nudges → escalation, census → Enrolled, rejected upload → nudge carrying the reasons, and unsure upload → escalation → accepted paths.
- **End to end:** `docker compose up -d`, `go run ./worker`, `go run ./portal`, then run each scenario with curl and watch it in the Temporal UI.
