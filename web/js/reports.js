// Reports page: generate a report for a run, an incident or a time range
// (SPEC §7), list them, open report.html, download the ZIP, delete.
"use strict";

(function () {
  const { h, api, toast, fmtTime } = fbmon;
  let state = null;

  function pad(n) { return String(n).padStart(2, "0"); }
  function localInput(ms) {
    const d = new Date(ms);
    return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()) + "T" + pad(d.getHours()) + ":" + pad(d.getMinutes());
  }

  async function loadList() {
    const s = state;
    let list;
    try { list = await api("GET", "reports"); } catch (err) { toast("Reports: " + err.message, true); return; }
    if (state !== s) return;
    if (!list.length) {
      s.list.replaceChildren(h("p", { class: "muted" }, "No reports yet."));
      return;
    }
    s.list.replaceChildren(h("table", { class: "plain" },
      h("thead", {}, h("tr", {}, ["Created", "Name", "Covers", "Top verdict", "Privacy", ""].map((t) => h("th", {}, t)))),
      h("tbody", {}, list.map((r) => h("tr", {},
        h("td", { class: "num" }, fmtTime(r.created_at)),
        h("td", {}, r.name),
        h("td", {}, r.scope + (r.incident_id ? " " + r.incident_id : ""), h("div", { class: "muted" },
          fmtTime(r.from) + " – " + fmtTime(r.to, false))),
        h("td", { class: r.top_verdict.startsWith("No ") ? "muted" : "state-bad" }, r.top_verdict),
        h("td", { class: "muted" }, "sql " + r.sql_detail + (r.anonymized ? ", PC-n" : "")),
        h("td", { class: "actions" },
          h("a", { href: "api/reports/" + r.id + "/html", target: "_blank", rel: "noopener" }, "Open"), " ",
          h("a", { href: "api/reports/" + r.id + "/zip" }, "ZIP"), " ",
          h("button", { type: "button", onclick: async () => {
            if (!confirm("Delete report \"" + r.name + "\" and its files?")) return;
            try { await api("DELETE", "reports/" + r.id); toast("Report deleted"); loadList(); } catch (err) { toast(err.message, true); }
          } }, "Delete")))))));
  }

  async function fillChoices(params) {
    const s = state;
    try {
      const [runs, incidents] = await Promise.all([api("GET", "runs?limit=50"),
        api("GET", "incidents?" + new URLSearchParams({ from: Date.now() - 30 * 86400e3, to: Date.now() }))]);
      if (state !== s) return;
      s.run.replaceChildren(...runs.map((r) => h("option", { value: r.id }, r.name + " (" + fmtTime(r.started_at) + ")")));
      if (!runs.length) s.run.append(h("option", { value: "" }, "no runs"));
      s.incident.replaceChildren(...incidents.map((i) => h("option", { value: i.id },
        "#" + i.id + " " + fmtTime(i.opened_at) + ": " + i.summary.slice(0, 80))));
      if (!incidents.length) s.incident.append(h("option", { value: "" }, "no incidents"));
      if (params.get("incident_id")) s.incident.value = params.get("incident_id");
      if (params.get("run_id")) s.run.value = params.get("run_id");
    } catch (err) { toast("Reports: " + err.message, true); }
  }

  function showScope() {
    const k = state.scope.value;
    state.run.hidden = k !== "run";
    state.incident.hidden = k !== "incident";
    state.rangeBox.hidden = k !== "range";
  }

  async function generate(e) {
    e.preventDefault();
    const s = state;
    const body = { scope: s.scope.value, name: s.name.value, anonymize: s.anon.checked };
    if (body.scope === "run") body.run_id = Number(s.run.value);
    if (body.scope === "incident") body.incident_id = Number(s.incident.value);
    if (body.scope === "range") { body.from = new Date(s.from.value).getTime(); body.to = new Date(s.to.value).getTime(); }
    s.button.disabled = true;
    s.button.textContent = "Generating…";
    try {
      const r = await api("POST", "reports", body);
      toast("Report ready: " + r.top_verdict);
      s.name.value = "";
      loadList();
    } catch (err) {
      toast(err.message, true);
    } finally {
      if (state === s) { s.button.disabled = false; s.button.textContent = "Generate report"; }
    }
  }

  fbmon.page("reports", {
    mount(root, params) {
      const now = Date.now();
      state = {};
      const s = state;
      s.scope = h("select", { onchange: showScope },
        h("option", { value: "incident" }, "Incident"), h("option", { value: "run" }, "Run"), h("option", { value: "range" }, "Time range"));
      s.scope.value = params.get("scope") || "incident";
      s.run = h("select");
      s.incident = h("select", { style: "max-width: 520px" });
      s.from = h("input", { type: "datetime-local", value: localInput(now - 3600e3) });
      s.to = h("input", { type: "datetime-local", value: localInput(now) });
      s.rangeBox = h("span", { class: "group" }, s.from, h("span", { class: "muted" }, "–"), s.to);
      s.name = h("input", { type: "text", placeholder: "Name (optional)", maxlength: 100 });
      s.anon = h("input", { type: "checkbox" });
      s.button = h("button", { type: "submit", class: "primary" }, "Generate report");
      s.list = h("div");
      root.append(
        h("div", { class: "page-head" }, h("h1", {}, "Reports")),
        h("div", { class: "card" },
          h("form", { class: "inline", onsubmit: generate }, s.scope, s.incident, s.run, s.rangeBox, s.name,
            h("label", { title: "Replace client IP addresses with PC-1, PC-2, … (the mapping stays on this server)" }, s.anon, " anonymize clients"),
            s.button),
          h("p", { class: "muted", style: "margin:8px 0 0" }, "Reports leave out SQL text, plans, parameters, lock dumps and MON$ snapshots (sql_detail: none). The ZIP has report.html (print it to PDF from the browser) and ai/ files for AI analysis.")),
        s.list);
      showScope();
      fillChoices(params);
      loadList();
    },
    unmount() { state = null; },
  });
})();
