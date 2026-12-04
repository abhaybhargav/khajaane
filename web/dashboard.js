"use strict";
const el = id => document.getElementById(id);
const theme = el("theme");
const systemTheme = matchMedia("(prefers-color-scheme: dark)");
const dateFormat = new Intl.DateTimeFormat(undefined, {dateStyle: "medium", timeStyle: "medium"});
const outcomes = {ok:"Succeeded", denied:"Denied", pending:"Pending", vault_error:"Vault error", revoke_failed:"Revocation failed", database_error:"Database error", invalid_body:"Invalid request", response_blocked:"Response blocked", response_rejected:"Response rejected", upstream_error:"Upstream unavailable", upstream_rejected:"Upstream rejected"};
let snapshot;
let preference = "system";
try { preference = localStorage.getItem("broker-theme") || "system"; } catch {}
if (!["system","light","dark"].includes(preference)) preference = "system";
theme.value = preference;

function applyTheme() {
  document.documentElement.dataset.theme = theme.value === "system" ? (systemTheme.matches ? "dark" : "light") : theme.value;
}
theme.addEventListener("change", () => {
  applyTheme();
  try { localStorage.setItem("broker-theme", theme.value); } catch {}
});
systemTheme.addEventListener("change", applyTheme);
applyTheme();

function node(tag, text, className) {
  const item = document.createElement(tag);
  if (text !== undefined) item.textContent = text;
  if (className) item.className = className;
  return item;
}

function renderAudit() {
  if (!snapshot) return;
  const filter = el("role-filter").value;
  const events = snapshot.events.filter(event => !filter || event.Role === filter);
  const rows = events.map(event => {
    const row = node("tr");
    const date = new Date(event.Started);
    row.append(node("td", dateFormat.format(date)), node("td", event.Role || "—"), node("td", event.Operation));
    const outcome = node("td");
    const style = event.Outcome === "ok" ? " ok" : event.Outcome === "pending" ? "" : " bad";
    outcome.append(node("span", outcomes[event.Outcome] || event.Outcome, "badge" + style));
    const request = node("td");
    request.append(node("code", event.VaultRequestID || "—"));
    row.append(outcome, request);
    return row;
  });
  el("audit-rows").replaceChildren(...rows);
  const empty = el("empty-audit");
  empty.hidden = events.length > 0;
  empty.textContent = !snapshot.auditEnabled ? "Broker audit logging is disabled." : filter ? "No recent events for this role." : "No broker events yet.";
}

function render(data) {
  snapshot = data;
  el("role-count").textContent = data.roles.length;
  el("op-count").textContent = data.operations.length;
  el("audit-state").textContent = data.auditEnabled ? "Enabled" : "Disabled";
  const kinds = new Map(data.operations.map(op => [op.name, op.kind]));
  const roles = data.roles.map(role => {
    const card = node("article");
    const ops = node("div", undefined, "ops");
    for (const name of role.operations) {
      const tag = node("span", name, "op");
      tag.append(node("small", kinds.get(name)));
      ops.append(tag);
    }
    if (!role.operations.length) ops.append(node("span", "No permitted operations"));
    card.append(node("h3", role.name), ops);
    return card;
  });
  el("roles").replaceChildren(...roles);
  const filter = el("role-filter");
  const selection = filter.value;
  filter.replaceChildren(new Option("All roles", ""), ...data.roles.map(role => new Option(role.name, role.name)));
  filter.value = data.roles.some(role => role.name === selection) ? selection : "";
  filter.disabled = !data.auditEnabled;
  renderAudit();
}

async function refresh() {
  const button = el("refresh");
  button.disabled = true;
  try {
    const response = await fetch("/api/overview", {cache:"no-store"});
    if (response.status === 401) { location.assign("/login"); return; }
    if (!response.ok) throw new Error("Overview unavailable");
    render(await response.json());
    el("error").hidden = true;
    el("connection").textContent = "Broker online";
    el("connection-dot").className = "dot online";
  } catch {
    el("error").textContent = snapshot ? "Refresh failed. Showing the last loaded data." : "Could not load broker data. Try refreshing.";
    el("error").hidden = false;
    el("connection").textContent = "Connection unavailable";
    el("connection-dot").className = "dot offline";
  } finally {
    button.disabled = false;
  }
}
function activeSection() {
  const section = location.hash.slice(1) || "overview";
  for (const link of document.querySelectorAll("[data-section]")) {
    if (link.dataset.section === section) link.setAttribute("aria-current", "location");
    else link.removeAttribute("aria-current");
  }
}
el("role-filter").addEventListener("change", renderAudit);
el("refresh").addEventListener("click", refresh);
addEventListener("hashchange", activeSection);
activeSection();
refresh();
