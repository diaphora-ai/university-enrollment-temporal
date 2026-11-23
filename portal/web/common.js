// Helpers shared by the console (app.js) and the Office inbox (office.js).
"use strict";

const LABEL = { transcript: "Transcript", financial_aid: "Financial aid", orientation: "Orientation", census: "Census", deposit: "Deposit" };

function h(tag, attrs = {}, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v === false || v == null) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const kid of kids.flat()) if (kid != null && kid !== false) el.append(kid instanceof Node ? kid : String(kid));
  return el;
}
const label = (k) => LABEL[k] || k;
const pill = (text, kind = "") => h("span", { class: `pill ${kind}` }, text);

async function api(method, path, body) {
  const opts = { method };
  if (body instanceof FormData) opts.body = body;
  else if (body !== undefined) { opts.body = JSON.stringify(body); opts.headers = { "Content-Type": "application/json" }; }
  const res = await fetch(path, opts);
  if (res.status === 204) return null;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `${res.status} ${res.statusText}`);
  return data;
}

let toastTimer;
function toast(msg, isError = false) {
  const t = document.getElementById("toast");
  t.textContent = msg;
  t.className = `toast show${isError ? " error" : ""}`;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (t.className = "toast"), isError ? 5000 : 2500);
}

function ago(iso) {
  const s = Math.max(0, (Date.now() - new Date(iso)) / 1000);
  if (s < 60) return `${Math.round(s)}s ago`;
  if (s < 3600) return `${Math.round(s / 60)}m ago`;
  if (s < 86400) return `${Math.round(s / 3600)}h ago`;
  return new Date(iso).toLocaleDateString();
}
function fmtDate(iso) {
  if (!iso || iso.startsWith("0001")) return "—";
  return new Date(iso).toLocaleString([], { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
}

// The nav shows how many decisions are waiting, on every page.
async function refreshInboxCount() {
  const el = document.getElementById("inbox-count");
  if (!el) return;
  try {
    const { items } = await api("GET", "/office");
    el.textContent = items.length;
    el.hidden = items.length === 0;
  } catch { el.hidden = true; }
}
refreshInboxCount();
setInterval(refreshInboxCount, 5000);
