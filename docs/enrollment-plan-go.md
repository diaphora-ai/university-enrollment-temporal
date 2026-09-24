# Enrollment workflow (Go version)

It has the same design as `enrollment-plan.md`, built on the Temporal Go SDK instead of TypeScript.

## Problem
"Summer melt": admitted students pay a deposit but never enroll because they got stuck on a transcript, financial aid, orientation or registration. There is one durable workflow per student, running from the deposit to **census day** (the official date that counts a student as enrolled). It checks the student's to-do list, nudges them on a timer, hands stuck items to an office, registers the student for an advisor-approved schedule, and confirms enrollment.

## Architecture
```
Go API (net/http) ─┐                        ┌─ Go worker: workflow + activities
Slack buttons ─────┼─▶ Temporal (Docker) ◀──┤   InvokePlan(plan, params) → Diaphora REST
                   │   signals / update     └─ plans/*.fml (MCP: SIS, Email, Slack)
```
- **Temporal:** the same `docker-compose.yml` as Helix.
- **Diaphora:** there's no Go SDK, so a small REST client (`net/http`) calls it. Mark the endpoint and response shape `CONFIRM`, as Helix does.
- **UI:** optional. Staff can start runs, send signals and approve schedules through the API or the Temporal UI (:8080). If you want a UI, you can reuse the Next.js portal, since it only calls the API.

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
    types.go                    EnrollmentInput, EnrollmentStatus, OfficeDecision, ScheduleApproval, Section  ← src/shared/types.ts
    plans.go                    PlanKey, plan request, plan-id map                              ← src/shared/plans.ts
    schemas.go                  plan output structs + Validate() (replaces Zod)                 ← src/shared/schemas.ts
    helpers.go                  item→office map, office→channel map, Slack blocks               ← src/shared/helpers.ts
portal/                         net/http server (the Next.js API routes, ported)
  .env.example
  main.go                       server setup and route table
  temporal.go                   shared Temporal client (envconfig)                              ← lib/temporal.ts
  enrollments.go                POST start, GET list                                            ← app/api/cases/route.ts
  enrollment.go                 GET status + event history, DELETE                              ← app/api/cases/[id]/route.ts
  signal.go                     POST depositPaid, checklistUpdated, officeDecision
  schedule.go                   POST approveSchedule update
  slack.go                      POST Slack interactions (signature check → officeDecision)     ← app/api/slack/interactions/route.ts
  scenarios.go                  demo scenarios                                                  ← lib/scenarios.ts
plans/  checklist-status.fml  nudge.fml  build-and-register.fml  notify-and-record.fml
```

## The 4 plans
| Plan | What it does | Retry |
|---|---|---|
| `checklist-status` | Reads the SIS: transcript, financial aid, orientation, holds, registered credits | retried |
| `nudge` | Emails or texts the student about what's missing | **one attempt** (MaximumAttempts: 1) |
| `build-and-register` | `propose` suggests a schedule; `register` enrolls in the approved sections | retried |
| `notify-and-record` | Posts to an office's Slack channel and writes the allow-listed SIS fields | retried |

## The workflow: `EnrollmentWorkflow(ctx, input)`, workflow ID `enroll-<studentId>-<term>`
**Handlers:**
- **Query `status`:** `workflow.SetQueryHandler(ctx, "status", ...)` returns the stage, checklist, pending requests and schedule.
- **Signals:** `depositPaid`, `checklistUpdated` and `officeDecision`, each read through `workflow.GetSignalChannel`.
- **Update `approveSchedule`:** `workflow.SetUpdateHandlerWithOptions` with a validator that rejects the update unless the stage is `awaiting_schedule_approval`.

**Steps:**
1. **Deposit.** A `workflow.Selector` waits on the `depositPaid` channel or on `workflow.NewTimer`, and nudges at D−7 and D−2. At the deadline with no deposit: record `Declined` and return.
2. **Checklist loop.** Run `checklist-status`, then nudge about the missing items.
   - After 2 nudges on an item, a `workflow.Go` goroutine escalates it to its office and waits for an `officeDecision` (waive or extend) matched by key.
   - Between passes the Selector waits on the check-every timer or a `checklistUpdated` signal.
   - The loop exits when every item is complete or waived, or census arrives.
3. **Register.** Run `build-and-register` in propose mode, then `workflow.Await` until the advisor's update arrives (or census). Then run it in register mode.
4. **Census.** `workflow.Sleep` until census day, then `checklist-status`. More than 0 registered credits records `Enrolled`. Otherwise the Registrar decides approve or deny.

## Go-specific rules
- Only use `workflow.Now`, `workflow.Sleep`, `workflow.NewTimer`, `workflow.Go` and `workflow.Channel` inside the workflow. Never use `time.Now`, goroutines or native channels there. Temporal's replay depends on it.
- Non-retryable errors use `temporal.NewNonRetryableApplicationError(msg, "PlanRejected" | "PlanOutputInvalid" | "UnknownPlan" | "FieldNotAllowed", nil)`.
- Idempotency keys for nudges come from `activity.GetInfo(ctx)`: the workflow ID plus the activity ID.
- Output validation uses `encoding/json` into typed structs plus a `Validate()` method on each output, which replaces Zod.

## Scenarios (stub mode)
1. **Smooth:** deposit, all items complete, schedule approved, enrolled.
2. **Missing transcript** (student ID contains `TRANSCRIPT`): 2 nudges, then the Registrar waives or extends, then enrolled.
3. **No deposit:** reminders, then declined.

## Testing
- **Unit tests:** `testsuite.WorkflowTestSuite` runs on a simulated clock, so timers finish instantly.
  - Use `env.RegisterDelayedCallback` to send signals and updates at a simulated time.
  - Use `env.OnActivity(...)` to mock plan results.
  - Assert the no-deposit → Declined, two nudges → escalation, and census → Enrolled paths.
- **End to end:** `docker compose up -d`, `go run ./worker`, `go run ./portal`, then run each scenario with curl and watch it in the Temporal UI.
