// Enrollment console: talks only to the portal's JSON API on the same origin.
"use strict";

const SCENARIOS = {
  SMOOTH1: "Everything is done. Pay the deposit and it enrolls at census.",
  NODEP1: "Never pays. Reminders go out, then it records Declined.",
  TRANSCRIPT1: "Transcript missing. Two nudges, then the Registrar decides (waive or extend).",
  BADDOC1: "Upload a transcript: the first is rejected as unofficial, the second accepted.",
  UNCLEAR1: "Upload a transcript: the review is unsure, so the Registrar accepts or rejects it.",
  NOCRED1: "Everything done but no credits at census: the Registrar decides.",
};
const STAGES = [
  ["awaiting_deposit", "Deposit"],
  ["checklist", "Checklist"],
  ["awaiting_census", "Census"],
  ["done", "Done"],
];

let selected = null;   // workflow id shown in the detail pane
let runs = [];         // latest list from GET /enrollments
let lastRendered = ""; // JSON of the status last drawn, so polling doesn't wipe the form fields
const reasons = {};    // reason text typed per pending key, kept across redraws

async function act(fn, okMsg) {
  try { await fn(); if (okMsg) toast(okMsg); await refreshDetail(true); loadRuns(); }
  catch (e) { toast(e.message, true); }
}

// ---------- sidebar ----------
async function loadConfig() {
  try {
    const { unit } = await api("GET", "/config");
    document.getElementById("unit").textContent = `deadlines in ${unit}`;
  } catch { /* the console still works without it */ }
}

const STATUS_KIND = { RUNNING: "info", COMPLETED: "ok", TERMINATED: "", FAILED: "bad", TIMEDOUT: "bad", CANCELED: "" };
// The portal sends Temporal's status name ("Running", "TimedOut"); compare it in one case.
const runStatus = (s) => (s || "").replace("WORKFLOW_EXECUTION_STATUS_", "").replaceAll("_", "").toUpperCase();

async function loadRuns() {
  try { runs = await api("GET", "/enrollments"); }
  catch (e) { toast(e.message, true); return; }
  runs.sort((a, b) => new Date(b.start_time) - new Date(a.start_time));
  const list = document.getElementById("runs");
  list.replaceChildren(...(runs.length ? runs.map((r) => {
    const st = runStatus(r.status);
    return h("li", { class: r.workflow_id === selected ? "selected" : "", onclick: () => select(r.workflow_id) },
      h("div", {}, h("div", { class: "id" }, r.workflow_id), h("div", { class: "when" }, ago(r.start_time))),
      pill(st.toLowerCase(), STATUS_KIND[st] ?? ""));
  }) : [h("li", { class: "none" }, "No enrollments yet.")]));
}

function select(id) {
  selected = id;
  history.replaceState(null, "", "#" + encodeURIComponent(id)); // a link to #<workflow id> opens this run
  lastRendered = "";
  loadRuns();
  refreshDetail(true);
}

document.getElementById("refresh-list").addEventListener("click", loadRuns);

const form = document.getElementById("start-form");
form.student_id.addEventListener("input", () => {
  document.getElementById("scenario-hint").textContent = SCENARIOS[form.student_id.value.trim().toUpperCase()] || "";
});
form.addEventListener("submit", (ev) => {
  ev.preventDefault();
  const f = new FormData(form);
  const body = {
    student_id: f.get("student_id").trim(),
    term: f.get("term").trim(),
    deposit_in: Number(f.get("deposit_in")),
    census_in: Number(f.get("census_in")),
  };
  if (f.get("check_every")) body.check_every = Number(f.get("check_every"));
  // The default reminders are 7 and 2 units before the deadline. For a shorter deadline those times
  // have already passed, so remind at a third and two thirds of the way instead.
  if (body.deposit_in <= 7) body.deposit_reminders = [body.deposit_in * 2 / 3, body.deposit_in / 3];
  act(async () => {
    const { workflow_id } = await api("POST", "/enrollments", body);
    select(workflow_id);
  }, "Started");
});

// ---------- detail pane ----------
async function refreshDetail(force = false) {
  if (!selected) return;
  const pane = document.getElementById("detail");
  let status;
  try { status = await api("GET", `/enrollments/${encodeURIComponent(selected)}`); }
  catch (e) {
    pane.replaceChildren(h("div", { class: "card" }, h("h3", {}, selected), h("p", { class: "none" }, `Couldn't load status: ${e.message}`),
      h("p", { class: "hint" }, "The status query needs the worker running, even for finished runs.")));
    lastRendered = "";
    return;
  }
  const run = runs.find((r) => r.workflow_id === selected);
  const key = JSON.stringify([status, run && run.status]);
  if (!force && key === lastRendered) return;
  lastRendered = key;
  pane.replaceChildren(...renderDetail(status, run ? runStatus(run.status) : ""));
}

function renderDetail(s, wfStatus) {
  const running = wfStatus === "RUNNING" || wfStatus === "";
  const id = selected;
  const signal = (name, body) => api("POST", `/enrollments/${encodeURIComponent(id)}/signals/${name}`, body);

  const outcomeKind = { enrolled: "ok", declined: "bad", not_enrolled: "bad" }[s.outcome] || "";
  const stageIdx = STAGES.findIndex(([k]) => k === s.stage);
  const head = h("section", { class: "card" },
    h("div", { class: "run-head" },
      h("h3", {}, id),
      s.outcome ? pill(s.outcome.replace("_", " "), outcomeKind) : pill(STAGES[stageIdx]?.[1] || s.stage, "info"),
      wfStatus && wfStatus !== "RUNNING" ? pill(wfStatus.toLowerCase()) : null,
      h("div", { class: "actions" },
        h("button", { disabled: !running || s.stage !== "awaiting_deposit", onclick: () => act(() => signal("depositPaid"), "Deposit marked paid") }, "Deposit paid"),
        h("button", { disabled: !running || s.stage !== "checklist", title: "Tell the workflow the SIS changed, so it re-reads now",
          onclick: () => act(() => signal("checklistUpdated"), "Re-reading the SIS") }, "SIS updated"),
        h("button", { class: "danger", disabled: !running, onclick: () => {
          if (confirm(`Terminate ${id}? This stops the workflow without recording an outcome.`))
            act(() => api("DELETE", `/enrollments/${encodeURIComponent(id)}`), "Terminated");
        } }, "Terminate"))),
    h("div", { class: "steps" }, STAGES.map(([k, name], i) =>
      h("div", { class: `step ${i < stageIdx || s.stage === "done" ? "done" : i === stageIdx ? "current" : ""}` },
        s.outcome === "declined" && i > 0 && i < 3 ? `${name} (skipped)` : name))));

  const out = [head];

  // Decisions waiting on an office
  const pending = s.pending || [];
  if (pending.length) {
    out.push(h("section", { class: "card" }, h("h2", {}, "Waiting on an office"),
      pending.map((k) => decisionCard(k, signal, running, (s.requests || []).find((q) => q.key === k)))));
  }

  if (s.warnings && s.warnings.length) {
    out.push(h("section", { class: "card warnings" }, h("h2", {}, "Problems the run worked around"),
      h("ul", {}, s.warnings.slice().reverse().map((w) => h("li", {}, w)))));
  }

  // Checklist
  const items = s.checklist || [];
  out.push(h("section", { class: "card" }, h("h2", {}, "Checklist"),
    items.length ? h("table", {},
      h("thead", {}, h("tr", {}, h("th", {}, "Item"), h("th", {}, "State"), h("th", {}, "Nudges"), h("th", {}, "Due"), h("th", {}, "Student upload"))),
      h("tbody", {}, items.map((it) => {
        const kind = { complete: "ok", waived: "info", missing: "warn" }[it.state] || "";
        const withOffice = pending.includes(it.key);
        return h("tr", {},
          h("td", {}, label(it.key)),
          h("td", {}, pill(withOffice ? "with office" : it.state, withOffice ? "warn" : kind)),
          h("td", {}, String(it.nudges)),
          h("td", {}, fmtDate(it.due_date)),
          h("td", {}, it.state === "missing" && running && s.stage === "checklist" ? uploadControl(it.key, id) : h("span", { class: "none" }, "—")));
      })))
      : h("p", { class: "none" }, s.stage === "awaiting_deposit" ? "The checklist is read from the SIS once the deposit is paid." : "No checklist yet.")));

  // Reviews and messages side by side
  const reviews = s.reviews || [];
  const messages = s.messages || [];
  out.push(h("div", { class: "grid2" },
    h("section", { class: "card" }, h("h2", {}, `Document reviews (${reviews.length})`),
      reviews.length ? h("ul", { class: "feed" }, reviews.slice().reverse().map(reviewEntry)) : h("p", { class: "none" }, "No uploads reviewed yet.")),
    h("section", { class: "card" }, h("h2", {}, `Messages sent (${messages.length})`),
      messages.length ? h("ul", { class: "feed" }, messages.slice().reverse().map((m) =>
        h("li", {}, h("div", { class: "meta" }, pill(label(m.item || "reminder")), h("span", {}, `due ${m.deadline}`)),
          h("div", { class: "body" }, m.message),
          h("div", { class: "kv" }, `message id ${m.message_id}`))))
        : h("p", { class: "none" }, "No reminders sent yet."))));

  return out;
}

function decisionCard(key, signal, running, request) {
  const isCensus = key === "census";
  const reason = h("input", { placeholder: "Reason, shown to the student on reject (optional)", value: reasons[key] || "",
    oninput: (e) => (reasons[key] = e.target.value) });
  const decide = (action, msg) => act(async () => {
    await signal("officeDecision", { key, action, reason: reasons[key] || "" });
    delete reasons[key];
  }, msg);
  const btn = (action, text, cls = "") => h("button", { class: cls, disabled: !running, onclick: () => decide(action, `${label(key)}: ${text.toLowerCase()}`) }, text);
  return h("div", { class: "decision" },
    h("div", { class: "what" }, isCensus ? "Census: count this student as enrolled?" : `${label(key)}: needs an office decision`),
    request ? h("p", { class: "question" }, `${request.office}: ${request.question}`) : null,
    isCensus ? null : reason,
    h("div", { class: "buttons" }, isCensus
      ? [btn("accept", "Accept: enrolled", "primary"), btn("reject", "Reject: not enrolled", "danger")]
      : [btn("accept", "Accept", "primary"), btn("reject", "Reject", "danger"), btn("waive", "Waive"), btn("extend", "Extend")]));
}

function uploadControl(item, id) {
  const file = h("input", { type: "file", accept: ".pdf,.txt,application/pdf,text/plain" });
  return h("div", { class: "upload" }, file,
    h("button", { class: "small", onclick: () => {
      if (!file.files.length) { toast("Choose a file first", true); return; }
      const fd = new FormData();
      fd.append("item", item);
      fd.append("file", file.files[0]);
      act(() => api("POST", `/enrollments/${encodeURIComponent(id)}/documents`, fd), "Uploaded: the review runs now");
    } }, "Upload"));
}

function reviewEntry(r) {
  const kind = { accepted: "ok", rejected: "bad", unsure: "warn" }[r.verdict] || "";
  const fields = Object.entries(r.fields || {}).filter(([, v]) => v);
  return h("li", {},
    h("div", { class: "meta" }, pill(r.verdict, kind), h("span", {}, label(r.item)), h("span", {}, `${Math.round((r.confidence || 0) * 100)}% confident`)),
    (r.reasons || []).length ? h("ul", { class: "reasons" }, r.reasons.map((x) => h("li", {}, x))) : null,
    fields.length ? h("div", { class: "kv" }, fields.map(([k, v]) => `${k.replace("_", " ")}: ${v}`).join(" · ")) : null);
}

// ---------- start ----------
loadConfig();
if (location.hash.length > 1) select(decodeURIComponent(location.hash.slice(1)));
else loadRuns();
setInterval(loadRuns, 4000);
setInterval(() => refreshDetail(), 2000);
