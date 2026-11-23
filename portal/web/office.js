// Office inbox: every open decision across all running enrollments, in place of Slack.
"use strict";

const OFFICES = ["All", "Registrar", "Financial Aid", "Orientation"];
let office = new URLSearchParams(location.search).get("office") || "All";
let items = [];
let lastRendered = "";
const reasons = {}; // reason text per card, kept across redraws

function cardKey(it) { return `${it.workflow_id}/${it.key}`; }

function renderFilters() {
  const counts = Object.fromEntries(OFFICES.map((o) => [o, o === "All" ? items.length : items.filter((i) => i.office === o).length]));
  document.getElementById("filters").replaceChildren(...OFFICES.map((o) =>
    h("button", { class: `chip${o === office ? " active" : ""}`, "aria-pressed": o === office ? "true" : "false",
      onclick: () => { office = o; history.replaceState(null, "", o === "All" ? "office.html" : `?office=${encodeURIComponent(o)}`); lastRendered = ""; render(); } },
      o, counts[o] ? h("span", { class: "count" }, counts[o]) : null)));
}

function render() {
  renderFilters();
  const shown = items.filter((i) => office === "All" || i.office === office);
  const key = JSON.stringify([office, shown]);
  if (key === lastRendered) return;
  lastRendered = key;
  const list = document.getElementById("requests");
  if (!shown.length) {
    list.replaceChildren(h("div", { class: "card empty-inbox" }, h("p", {}, "Nothing waiting."),
      h("p", { class: "hint" }, "When a student is stuck after two reminders, or a document needs a human eye, it shows up here.")));
    return;
  }
  list.replaceChildren(...shown.map(requestCard));
}

function requestCard(it) {
  const k = cardKey(it);
  const isCensus = it.key === "census";
  const decide = async (action, done) => {
    try {
      await api("POST", `/enrollments/${encodeURIComponent(it.workflow_id)}/signals/officeDecision`,
        { key: it.key, action, reason: reasons[k] || "" });
      delete reasons[k];
      toast(`${it.student_id} · ${label(it.key)}: ${done}`);
      // Drop the card at once; the next poll confirms it.
      items = items.filter((x) => cardKey(x) !== k);
      lastRendered = "";
      render();
      setTimeout(load, 1500);
    } catch (e) { toast(e.message, true); }
  };
  const btn = (action, text, done, cls = "") => h("button", { class: cls, onclick: () => decide(action, done) }, text);
  return h("article", { class: "card request" },
    h("div", { class: "request-head" },
      pill(it.office || "Office", "warn"),
      h("strong", {}, it.student_id),
      h("span", { class: "muted" }, isCensus ? "Census decision" : label(it.key)),
      h("span", { class: "since", title: new Date(it.since).toLocaleString() }, `waiting ${ago(it.since).replace(" ago", "")}`),
      h("a", { class: "open", href: `/#${encodeURIComponent(it.workflow_id)}` }, "Open enrollment →")),
    h("p", { class: "question" }, it.question),
    isCensus ? null : h("input", { placeholder: "Reason, shown to the student if you reject (optional)", value: reasons[k] || "",
      oninput: (e) => (reasons[k] = e.target.value) }),
    h("div", { class: "buttons" }, isCensus
      ? [btn("accept", "Accept: enrolled", "accepted", "primary"), btn("reject", "Reject: not enrolled", "rejected", "danger")]
      : [btn("accept", "Accept", "accepted", "primary"), btn("reject", "Reject", "rejected", "danger"),
         btn("waive", "Waive", "waived"), btn("extend", "Extend deadline", "extended")]));
}

async function load() {
  try { ({ items } = await api("GET", "/office")); }
  catch (e) { toast(e.message, true); return; }
  render();
}

load();
setInterval(load, 3000);
