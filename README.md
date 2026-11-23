# University enrollment workflow (Temporal + Go)

One durable Temporal workflow per admitted student, running from the deposit to **census day**. It reads the student's checklist from the SIS, reviews uploaded documents, nudges the student, hands stuck items to an office, and records the outcome. Diaphora plans do the judgment work: reading documents and writing messages. The workflow makes every decision and every SIS write.

Design: [docs/enrollment-plan-go.md](docs/enrollment-plan-go.md) · Roadmap: [docs/build-roadmap.md](docs/build-roadmap.md)

```
browser console ─┐
curl / scenarios ┼─▶ portal :8081 ─▶ Temporal :7233 ◀─ worker ─▶ Diaphora plans ─▶ SIS MCP :8090
                 │                   (UI :8233)          └─ or stub responses (DIAPHORA_ENABLED=0)
```

| Folder | What it is |
|---|---|
| `worker/` | The workflow and activities (`worker/enrollment`), and the worker process |
| `portal/` | HTTP API plus the staff console at `/` (plain HTML/JS in `portal/web`, embedded in the binary) |
| `sis/` | Demo Student Information System as an MCP server, with 6 seeded students (live mode only) |
| `plans/` | The Diaphora plans: `checklist-status` (read the SIS), `review-document`, `nudge-draft` (write a reminder) and `record` (write the SIS) |
| `cmd/scenarios/` | Drives all 6 demo students through the portal and checks the outcomes |

## Prerequisites
- Go 1.26 or later
- Docker Desktop, for Temporal
- Live mode only: ngrok (or cloudflared) and a Diaphora account

## Run it in stub mode
Stub mode needs no Diaphora: the activities return canned answers, keyed on the student ID. Run every command from the repo root, because each program loads its `.env` from a relative path.

**1. Start Temporal** (once, and leave it running):
```powershell
docker compose up -d
```
The Temporal UI is at http://localhost:8233.

**2. Start the worker** (terminal 1):
```powershell
$env:DIAPHORA_ENABLED="0"; go run ./worker
```

**3. Start the portal** (terminal 2). `DEADLINE_SCALE=minutes` makes the "days" in requests mean minutes, so a whole run takes a few minutes:
```powershell
$env:DEADLINE_SCALE="minutes"; go run ./portal
```
In Git Bash, use `DIAPHORA_ENABLED=0 go run ./worker` and `DEADLINE_SCALE=minutes go run ./portal` instead.

**4. Open the console** at http://localhost:8081. Decisions that need an office also collect in the **Office inbox** at http://localhost:8081/office.html:
1. Pick a student, such as `TRANSCRIPT1`, and press **Start**.
2. Press **Deposit paid**.
3. Watch the nudges arrive.
4. When the transcript shows **with office**, decide it: Waive, Extend, Accept or Reject.
5. At census the run ends Enrolled.

To try uploads, use `BADDOC1` (the first upload is rejected, the second accepted) or `UNCLEAR1` (an unsure review goes to the office).

**5. Or run every scenario automatically** (terminal 3). This takes about 5 minutes:
```powershell
go run ./cmd/scenarios
go run ./cmd/scenarios -only TRANSCRIPT1,BADDOC1
```
It exits non-zero if any run ends differently from what the stub expects.

**Durability check:** while a scenario is running, stop the worker with Ctrl+C and start it again. The run carries on where it was.

### The demo students
| Student | What happens |
|---|---|
| `SMOOTH1` | Everything is done: Enrolled at census |
| `NODEP1` | Never pays: two reminders, then Declined |
| `TRANSCRIPT1` | Transcript missing: 2 nudges, then the Registrar waives or extends it |
| `BADDOC1` | First transcript rejected as unofficial, second accepted |
| `UNCLEAR1` | Blurry scan: the review is unsure, so the Registrar decides |
| `NOCRED1` | Everything is done but there are no credits at census: the Registrar decides |

Any other ID behaves like `SMOOTH1` in stub mode. In live mode, the ID must exist in the SIS.

## Run it live (real Diaphora)
1. **SIS:** copy `sis/.env.example` to `sis/.env`, and set `SIS_TOKEN` to any secret. Then run `go run ./sis`, which listens on `:8090`.
2. **Tunnel:** run `ngrok http 8090`. In your Diaphora tools profile, add the MCP server `SIS_Test` at `https://<host>/mcp`, with **Bearer** auth and your `SIS_TOKEN`. It's the only connection the plans need.
3. **Plans:** create the 4 plans in `plans/` in Diaphora.
4. **Worker settings:** copy `worker/.env.example` to `worker/.env`. Set `DIAPHORA_ENABLED=1`, set `DIAPHORA_API_KEY`, and fill in the 4 `DIAPHORA_PLAN_*` ids. The worker won't start in live mode until all of them are set.
5. **Start:** run the worker and portal as above, without `DIAPHORA_ENABLED=0`. Live plans are slower, so give the script more room: `go run ./cmd/scenarios -census 12`.

The SIS keeps its students in memory, and every live run writes to it: an accepted transcript stays complete. Restart `go run ./sis` before each live batch, so every student starts from its seed. The ngrok URL doesn't change when you restart the SIS.

If every activity starts failing with a 401, the API key was rejected: fix `DIAPHORA_API_KEY` and restart the worker. Open runs pick up where they stopped.

### Email and office decisions
- **Email is faked for now.** Diaphora writes every nudge and the workflow checks it (it must state the deadline and the office contact), but `SendNudge` only logs it. The text shows under **Messages sent** in the console. Wiring a real sender means replacing the body of `SendNudge` in `worker/enrollment/activities.go`.
- **Offices decide in the portal.** When the workflow needs a person (an item still missing after 2 nudges, an unsure document review, or census), the request appears in the **Office inbox** at http://localhost:8081/office.html. Staff accept, reject, waive or extend it there, or from the enrollment's page in the console.

## API
| Method and path | What it does |
|---|---|
| `POST /enrollments` | Start a run: `{"student_id","term","deposit_in","census_in"}`. Optional: `check_every`, `extend_by`, `review_threshold`, `deposit_reminders`. The workflow ID is `enroll-<student>-<term>` |
| `GET /enrollments` | List runs |
| `GET /enrollments/{id}` | Status: stage, checklist, pending decisions, reviews, messages, warnings |
| `POST /enrollments/{id}/signals/{name}` | `depositPaid`, `checklistUpdated`, or `officeDecision` with `{"key","action","reason"}` |
| `POST /enrollments/{id}/documents` | Multipart upload with fields `item` and `file` (10 MB at most) |
| `DELETE /enrollments/{id}` | Terminate a run |
| `GET /config` | `{"unit":"days"\|"minutes"}` |

## Tests
```powershell
go test ./...
```
The workflow tests run on Temporal's simulated clock, so months of timers finish in under a second.

## Troubleshooting
- **Old runs fail after you change workflow code.** Replay hits a nondeterminism error. During development, terminate them: use **Terminate** in the console, or `docker compose down -v` to wipe Temporal.
- **"Couldn't load status".** The status query is answered by the worker, so it has to be running, even for finished runs.
- **A run shows warnings.** These are problems the run worked around, such as a failed SIS read or a draft that didn't pass its checks. They are listed in the console and in `GET /enrollments/{id}`.
