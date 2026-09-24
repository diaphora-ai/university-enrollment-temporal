# University version: New Student Enrollment workflow (smaller scope)

## Context
The user wants a university counterpart to the Helix case-automation demo, applied to **enrollment**, and asked to keep it small: **4 Diaphora plans**.

**The problem this solves: "summer melt."** Admitted students who pay a deposit but never enroll. Usually they get stuck on something small: a missing transcript, unfinished financial aid, or never registering for classes. Each office only sees its own piece, so nobody notices in time.

**Outcome:** one durable workflow per admitted student, running from the deposit to **census day**, the official date that counts a student as enrolled. It checks the student's to-do list, nudges them on a timer, and hands stuck items to a person. It registers them for an advisor-approved schedule, then confirms enrollment on census day.

## Architecture (same shape as Helix)
```
Go API (net/http) ─┐                        ┌─ Go worker: workflow + activities
Slack buttons ─────┼─▶ Temporal (Docker) ◀──┤   InvokePlan(plan, params) → Diaphora REST
                   │   signals / update     └─ plans/*.fml (MCP: SIS, Email, Slack)
```
See [enrollment-plan-go.md](enrollment-plan-go.md) for the Go layout and SDK specifics.
**Port the Helix code to Go** (the paths below are Helix's TypeScript files):
- `worker/src/activities/diaphora.ts`: plan-key → id map, Zod output check, retryable vs non-retryable errors, stub mode. Only the plan keys change.
- `waitForHuman` with its reminder loop (`worker/src/workflows.ts:47`)
- The `retrying` vs `once` proxies
- `humanRequestBlocks` (`worker/src/shared/helpers.ts`)
- The field allow-list from `updateCase` (`worker/src/activities/index.ts:29`), which becomes the SIS fields the workflow may write
- `portal/lib/temporal.ts`, the Slack interactions route, and the event-history timeline route
- Clock rule from Helix: the portal stamps the deadlines into the input, and the workflow never reads "now".

**Privacy (FERPA):** the workflow input carries only the student ID, term and deadlines.

## The 4 plans (`plans/*.fml`)
1. **`checklist-status`**: reads the SIS and returns the status of the three onboarding items (transcript, financial aid, orientation), plus any holds.
2. **`nudge`**: writes and sends an email or SMS about whatever is missing. It's called with `once`, so a retry never sends a duplicate.
3. **`build-and-register`**:
   - Mode `propose`: suggests a first-term schedule from the major and open seats.
   - Mode `register`: enrolls the student in the sections the advisor approved.
4. **`notify-and-record`**: posts to an office's Slack channel and writes allow-listed SIS fields (`Stage`, `Blocked_On`, `Enrollment_Status`). It merges Helix's `notify` and `caseUpdate` plans.

## One workflow: `EnrollmentWorkflow(ctx, input)`, workflow ID `enroll-<studentId>-<term>`
1. **Deposit.**
   - Waits for the `depositPaid` signal, sending a `nudge` at D−7 and D−2.
   - No deposit by the deadline: `notify-and-record` marks the student `Declined` and the run ends.
2. **Checklist loop.** Every 3 days (a durable timer) until orientation day:
   - Runs `checklist-status` and nudges the student about each missing item.
   - If an item is still missing after 2 nudges: `waitForHuman` to the office that owns it, which can waive the item, extend the deadline or keep it required.
   - A `checklistUpdated` signal from the portal or a webhook triggers an early re-check.
3. **Register.**
   - Runs `build-and-register` in `propose` mode.
   - An advisor approves the schedule or edits it through an **Update**, which returns a result so the console knows it was accepted.
   - Then `build-and-register` runs in `register` mode.
4. **Census.**
   - A timer runs to census day, then `checklist-status` confirms at least one registered credit.
   - Registered: record `Enrolled`. Not registered: `waitForHuman` to the Registrar.
5. **Status query.** A `status` query returns the stage, the checklist and what the student is blocked on. The student page and the staff console both read it live. That fixes the Helix gap where the query existed but nothing used it.

## Where AI decides and where people decide
| AI (plans) | People (signals/updates) |
|---|---|
| Reading the SIS, drafting nudges, proposing a schedule, registering for approved sections | Waivers and extensions, schedule sign-off, final enrollment exceptions |

## Build layout
A new sibling repo `university-enrollment-temporal/`, copied from the Helix skeleton.

**Top-level folders:**
- `docker-compose.yml`: unchanged
- `worker/`: the worker program; `worker/enrollment/` holds the workflow, activities and shared types, with the schemas cut down to the 4 plan outputs
- `portal/`: the Go HTTP server with the portal's API routes
- `plans/`: the 4 `.fml` files

**UI (optional).** It calls the Go API; the Next.js portal can be reused:
- **Student checklist page:** reads the status query.
- **Staff queue:** approve a schedule, or waive or extend an item.
- **Demo scenario cards**

**Env override.** `DEADLINE_SCALE=minutes` shortens deadlines for demos, the way `AE_REMINDER_AFTER` works.

**Stub mode (`DIAPHORA_ENABLED=0`)** with 3 scenarios:
1. **Smooth path:** deposit, checklist complete, schedule approved, enrolled.
2. **Missing transcript:** two nudges, then the registrar waives or extends the item, then enrolled.
3. **No deposit:** reminders, then declined.

## Deliverables for this round (requested by the user)
The user wants (a) a readable planning document and (b) a scaffolding directory they can drop into another project. We are not building the full app yet.

**Location:** `C:\Users\joedc\life-sciences-temporal\university-enrollment-temporal\`. It's a sibling of the Helix repo, so the Helix repo stays untouched.

```
university-enrollment-temporal/
  README.md                     how to run it, what's stubbed, what's still TODO
  docs/enrollment-plan.md       the full planning document (below)
  docs/enrollment-plan-go.md    Go SDK specifics
  go.mod, go.sum                module enrollment; go.temporal.io/sdk
  .gitignore
  docker-compose.yml            copied from Helix
  worker/
    .env.example
    main.go                     connect, register workflow + activities, task queue "enrollment"
    enrollment/                 workflows.go, workflows_test.go, activities.go, diaphora.go, stub.go,
                                types.go, plans.go, schemas.go, helpers.go
  portal/
    .env.example
    main.go, temporal.go, enrollments.go, enrollment.go, signal.go, schedule.go, slack.go, scenarios.go
  plans/
    checklist-status.fml, nudge.fml, build-and-register.fml, notify-and-record.fml   (skeletons: parameters, MCP, sessions, output schema, TODO tool names)
```
- **The worker code is real and should compile.**
- **`docs/enrollment-plan.md` covers:** the problem, the architecture diagram, the 4 plans with their inputs and outputs, the workflow step by step with its signals, update and query, who decides what (AI vs people), privacy, the demo scenarios, the testing approach, and what's left to build.
- Afterwards I'll offer to publish the plan document as a shareable page.

## Verification
- **Unit tests** (`go test ./...`) with `go.temporal.io/sdk/testsuite` and time skipping:
  - The deposit deadline leads to `Declined`.
  - Two missed nudges lead to `waitForHuman`.
  - Census day leads to `Enrolled`.
- **End to end in stub mode:** `docker compose up -d`, `go run ./worker`, `go run ./portal`, then run the 3 scenarios with curl.
  - Approve the schedule in the staff console.
  - Watch the run in the Temporal UI (:8080).
