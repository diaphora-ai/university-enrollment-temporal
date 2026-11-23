# Enrollment workflow: roadmap to done

Updated 2026-11-23. Design: [enrollment-plan-go.md](enrollment-plan-go.md).

## Definition of done
1. All 6 scenarios pass end to end in stub mode, from a script, including a worker restart mid-run.
2. The missing-transcript scenario passes live: real Diaphora drafts the nudges, and the Registrar resolves it in the Office inbox.
3. A stranger can clone the repo and run the demo from the README.

## Where it stands
| Area | State |
|---|---|
| Types, schemas, plans map | Done, tested |
| Workflow: deposit, checklist, uploads, escalation, census | Done; 13 workflow tests pass, including the M2 fixes |
| Activities + stub mode | Done; nudges are drafted, checked, then sent; no activity-level tests |
| Worker main | Done |
| Portal: start, list, status, terminate, signals, upload | Done; no tests |
| Staff console (`portal/web`) | Done: start runs, act as student and office, watch status |
| Diaphora REST client | Done; no tests |
| 5 `.fml` plans | Written. `nudge` is now `nudge-draft` + `nudge-send`, which still need registering in Diaphora |
| SIS MCP server (`sis/`) | Done: in-memory, 6 seeded students |
| Office inbox (in place of Slack) | Done |
| README | Done |
| Scripted end-to-end run | Done: `go run ./cmd/scenarios` |

## Milestones
Do them in order. Each one ends in a checkpoint you can run. Sizes: S is under 2 hours, M is half a day, L is a day or more.

### M1: Make the current state reproducible (done 2026-11-23)
- [x] **Fix `.gitignore`.** `*md` ignores every Markdown file, so this roadmap and any new README edits never get committed. Replace it with explicit lines for the personal notes.
- [x] **Write the README:** prerequisites (Go, Docker, a tunnel), the four processes (compose, `sis`, `worker`, `portal`), the env files, and how to run stub mode against live mode.
- [x] **Scenario script** (`cmd/scenarios`): start each of SMOOTH1, NODEP1, TRANSCRIPT1, BADDOC1, UNCLEAR1 and NOCRED1 through the portal with `DEADLINE_SCALE=minutes`, send the signals and uploads, poll `GET /enrollments/{id}`, and assert the final outcome.
- [x] Add a `NOCRED` case to `stub.go` (0 registered credits), so stub mode matches the SIS seed.

**Checkpoint:** a single command runs all 6 scenarios green in stub mode. Restart the worker during TRANSCRIPT1 and the run still finishes correctly.

### M2: Correctness fixes in the workflow (done 2026-11-23)
All seven are fixed, each with a workflow test. Failures the run survives are listed in `status.warnings`.
In order of how much they matter:
1. **The nudge email goes out before it's validated.** `nudge.fml` sends in its `send` session, then `NudgeResult.Validate()` runs in Go. A bad draft is still emailed, isn't counted, and is re-sent on the next pass. Fix: split the plan into `nudge-draft` (retryable, validated in Go) and `nudge-send` (one attempt, sends the validated text as is). Two activities, `DraftNudge` and `SendNudge`.
2. **Duplicate office decisions are applied twice.** `handleDecision` applies every decision, "pending or not", so a double-clicked Slack **Extend** moves the due date twice and a double **Reject** nudges twice. Ignore a decision whose key isn't in `status.Pending`, and log it. M5 depends on this.
3. **One bad plan output kills a run that lasts months.** A non-retryable error (`PlanOutputInvalid` after 2 attempts, `PlanRejected`) from `CheckChecklist`, or from the SIS write after an accepted upload, returns from the workflow and fails it. In the checklist loop, log it, keep the state and retry on the next pass. Fail only on config errors (`UnknownPlan`, `FieldNotAllowed`).
4. **Timeouts are tighter than live plans run.** `StartToCloseTimeout` is 1 minute and the HTTP client timeout is 50s, but `nudge` and `review-document` run 3 sessions each. Time the live runs, then set per-activity timeouts, for example 3 minutes, with the HTTP timeout just under it.
5. **Census ignores outstanding items** (known gap 2). Decided: yes, a missing item at census sends the student to the Registrar.
6. **Late signals are dropped silently.** Before `EnrollmentWorkflow` returns, drain `officeDecision` and `documentUploaded` and log anything left.
7. Doc drift: `workflow-explained.md` says a rejected upload resets the nudge count. The code (correctly) doesn't.

**Checkpoint:** a new workflow test for each fix, and the M1 script still green.

### M3: Test gaps (M)
Fill these alongside M2:
- Workflow: an extend decision (nudges again, then escalates again), census with no credits (accept leads to Enrolled, reject to NotEnrolled), a late start that skips past reminders, and a duplicate decision.
- `mergeChecklist` table test.
- Activities, with `TestActivityEnvironment`: `FieldNotAllowed`, and `PlanOutputInvalid` only on attempt 2 or later.
- `DiaphoraClient` against `httptest.Server`: 401, 4xx, 429, 5xx, an `error` field in the body, and a missing session output.
- Portal handlers: rejects bad input before calling Temporal (use a fake client interface).
- SIS: `update_student` is all-or-nothing; `get_document` refuses `../` paths.
- **Replay test:** save the history of one live run as JSON, and replay it with `worker.NewWorkflowReplayer` in CI. This catches nondeterminism whenever the workflow changes.

**Checkpoint:** `go test ./...` covers every package except the `main`s.

### M4: Lock down live Diaphora (S)
Mostly done already; this is verification.
- [ ] Run every scenario live once, and note the plan IDs and versions in the README.
- [ ] Re-test the split nudge plans from M2.
- [x] Auth: the worker uses a Diaphora API key (`DIAPHORA_API_KEY`); session tokens are gone. A 401 is still retried forever, which is safe because runs resume once the key is fixed.

**Checkpoint:** SMOOTH1, BADDOC1 and UNCLEAR1 pass live.

### M5: Office decisions in the portal (done 2026-11-23)
Slack is dropped. Office requests show in the portal's **Office inbox** (`/office.html`), with the question, the office and how long it has waited, and staff decide there. Email is faked: Diaphora drafts and the workflow checks every nudge, but `SendNudge` only logs it.
- [x] The workflow records each request (`status.requests`), and `GET /office` collects them across running enrollments.
- [x] Live on `api.diaphora.ai` with an API key: `checklist-status`, `review-document`, `nudge-draft` and `record`. The only MCP connection is `SIS_Test`.
- [ ] Later: a real email sender in `SendNudge`, and staff sign-in on the portal.

### M6: Demo polish (S, optional)
- A single startup command (Makefile or `scripts/dev.sh`) for compose, SIS, worker and portal.
- A SIS `reset` tool or endpoint, so you can re-run the demo without restarting it.
- A 5-minute demo script: which student to start, what to click, what to show in the Temporal UI.

## Out of scope for "done"
These are only needed if this becomes a real pilot:
- Portal authentication.
- Real document storage (S3 or GCS) in place of `uploads/`.
- A real SIS integration.
- Temporal Cloud.
- `ContinueAsNew` if histories grow large.
- `workflow.GetVersion` for code changes while runs are open.
- Metrics and alerts.
- A FERPA/PII review of what reaches Diaphora and Slack.

## Pitfalls (still true)
- Never range over a Go map inside the workflow: replay needs a fixed order. Sort the keys, or range over a slice.
- Inside the workflow, use only `workflow.Now`, `workflow.Go`, `workflow.Channel` and `workflow.Sleep`.
- Changing workflow code while runs are open breaks replay. Terminate old runs in development; use `workflow.GetVersion` later.
- Pass references, not file bytes, through signals and activities (the payload limit is about 2MB).
