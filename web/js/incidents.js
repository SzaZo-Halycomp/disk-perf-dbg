// Incidents: the list (#incidents) and the detail page (#incident?id=N),
// which shows the triggers and every module's charts and event rows from
// 2 minutes before the incident opened to 2 minutes after it closed.
"use strict";

(function () {
  const { h, api, toast, fmtTime } = fbmon;
  const SKIP_TABLES = new Set(["incidents", "runs"]); // not module data
  const TABLE_ROWS = 200; // rows shown per event table; the Events page has all

  function fmtDur(ms) {
    if (ms < 1000) return Math.round(ms) + " ms";
    const s = ms / 1000;
    if (s < 60) return s.toFixed(1) + " s";
    const m = Math.floor(s / 60);
    if (m < 60) return m + " min " + Math.round(s % 60) + " s";
    return Math.floor(m / 60) + " h " + (m % 60) + " min";
  }

  function fmtValue(t, v) {
    if (t.unit === "ms") return fmtDur(v);
    if (t.name === "mark") return "";
    return v + (t.unit ? " " + t.unit : "");
  }

  function duration(i) { return fmtDur((i.closed_at || Date.now()) - i.opened_at); }

  function stateCell(i) {
    return i.closed_at
      ? h("span", { class: "state-off" }, "closed " + fmtTime(i.closed_at, false))
      : h("span", { class: "state-bad" }, "● open");
  }

  // ---- list ------------------------------------------------------------------

  let list = null;

  async function loadList() {
    const s = list;
    let rng;
    try { rng = await fbmon.resolveRange(s.picker.get()); } catch (err) { toast(err.message, true); return; }
    let rows;
    try {
      rows = await api("GET", "incidents?" + new URLSearchParams({ from: rng.from, to: rng.to }));
    } catch (err) { toast("Incidents: " + err.message, true); return; }
    if (list !== s) return;
    s.body.replaceChildren();
    if (!rows.length) {
      s.body.append(h("div", { class: "empty" }, h("h2", {}, "No incidents in this range"),
        h("p", {}, "An incident opens by itself when a trigger fires (slow server response, slow probe commit or connect, slow fsync, a long statement, lock waits) or when a mark note contains the hang keyword.")));
      return;
    }
    s.body.append(h("table", { class: "plain" },
      h("thead", {}, h("tr", {}, ["#", "Opened", "State", "Duration", "Summary"].map((t) => h("th", {}, t)))),
      h("tbody", {}, rows.map((i) => h("tr", { class: "clickable", onclick: () => fbmon.go("incident", { id: i.id }) },
        h("td", { class: "num" }, h("a", { href: "#incident?id=" + i.id }, String(i.id))),
        h("td", {}, fmtTime(i.opened_at)),
        h("td", {}, stateCell(i)),
        h("td", { class: "num" }, duration(i)),
        h("td", {}, i.summary))))));
  }

  fbmon.page("incidents", {
    mount(root, params) {
      list = {};
      list.picker = fbmon.rangePicker(fbmon.rangeFromParams(params, { kind: "last", ms: 7 * 86400e3 }), loadList, { run: true });
      list.body = h("div");
      root.append(h("div", { class: "page-head" }, h("h1", {}, "Incidents"), list.picker.el), list.body);
      list.timer = setInterval(loadList, 10000);
      loadList();
    },
    unmount() { clearInterval(list.timer); list = null; },
  });

  // ---- detail ----------------------------------------------------------------

  let det = null;

  function triggersTable(in_) {
    return h("table", { class: "plain" },
      h("thead", {}, h("tr", {}, ["Trigger", "Fired", "First", "Last", "Worst", "Limit", "Worst at", "Last message"].map((t) => h("th", {}, t)))),
      h("tbody", {}, in_.triggers.map((t) => h("tr", {},
        h("td", {}, t.title, t.open_now ? h("span", { class: "state-bad" }, " (still going on)") : null),
        h("td", { class: "num" }, String(t.count)),
        h("td", {}, fmtTime(t.first, false)),
        h("td", {}, fmtTime(t.last, false)),
        h("td", { class: "num" }, fmtValue(t, t.max)),
        h("td", { class: "num" }, t.threshold ? fmtValue(t, t.threshold) : ""),
        h("td", {}, t.detail || ""),
        h("td", {}, t.last_message || "")))));
  }

  function cell(c, v) {
    if (v === null || v === undefined) return h("td", {});
    if (c.type === "time") return h("td", {}, fmtTime(v, false));
    if (c.type === "number") return h("td", { class: "num" }, fbmon.fmtNum(v));
    const text = String(v);
    return h("td", {}, text.includes("\n") ? h("pre", { class: "cell-text" }, text) : text);
  }

  function eventSection(t, res, rng) {
    const rows = res.rows.slice().sort((a, b) => (a[t.ts_column] || 0) - (b[t.ts_column] || 0));
    const shown = rows.slice(0, TABLE_ROWS);
    const cols = res.table.columns;
    const more = rows.length > shown.length || res.more;
    const link = h("a", { href: "#events?" + new URLSearchParams({ tab: t.id, from: rng.from, to: rng.to }) }, "open in Events");
    return h("details", { class: "card event-card", open: rows.length <= 30 },
      h("summary", {}, h("strong", {}, t.title), h("span", { class: "muted" },
        " · " + rows.length + (res.more ? "+" : "") + " rows" + (more ? ", first " + shown.length + " shown" : "") + " · "), link),
      h("div", { class: "scroll-x" }, h("table", { class: "plain compact" },
        h("thead", {}, h("tr", {}, cols.map((c) => h("th", {}, c.title)))),
        h("tbody", {}, shown.map((r) => h("tr", {}, cols.map((c) => cell(c, r[c.name]))))))));
  }

  async function loadDetail() {
    const s = det;
    let in_;
    try { in_ = await api("GET", "incidents/" + encodeURIComponent(s.id)); } catch (err) {
      s.head.replaceChildren(h("div", { class: "empty" }, h("h2", {}, "Incident " + s.id), h("p", {}, err.message)));
      return;
    }
    if (det !== s) return;
    const rng = { from: in_.from, to: in_.to };
    s.open = !in_.closed_at;
    s.head.replaceChildren(
      h("div", { class: "page-head" },
        h("h1", {}, "Incident #" + in_.id), stateCell(in_), h("span", { class: "spacer" }),
        h("a", { href: "#timeline?" + new URLSearchParams(rng) }, "Timeline"),
        h("a", { href: "#events?" + new URLSearchParams(rng) }, "Events"),
        h("a", { href: "#incidents" }, "All incidents"),
        h("button", { type: "button", class: "primary", onclick: (e) => generateReport(e.target, in_.id) }, "Generate report")),
      h("div", { class: "card" },
        h("p", { class: "summary" }, in_.summary),
        h("p", { class: "muted" }, "Opened " + fmtTime(in_.opened_at) +
          (in_.closed_at ? ", closed " + fmtTime(in_.closed_at, false) : ", still open") +
          " · " + duration(in_) + (in_.run_id ? " · run " + in_.run_id : "") +
          " · showing " + fmtTime(rng.from, false) + " – " + fmtTime(rng.to, false) + " (±2 min)"),
        triggersTable(in_)));
    drawVerdicts(s, in_.id);
    // Charts and tables are drawn once, and again while the incident is open.
    if (s.drawnTo && !s.open && s.drawnTo >= rng.to) return;
    s.drawnTo = rng.to;
    await Promise.all([drawCharts(s, in_, rng), drawEvents(s, rng)]);
  }

  async function generateReport(btn, id) {
    btn.disabled = true;
    btn.textContent = "Generating…";
    try {
      const r = await api("POST", "reports", { scope: "incident", incident_id: id });
      toast("Report ready: " + r.top_verdict);
      window.open("api/reports/" + r.id + "/html", "_blank", "noopener");
    } catch (err) {
      toast(err.message, true);
    } finally {
      btn.disabled = false;
      btn.textContent = "Generate report";
    }
  }

  function evidenceList(v) {
    return h("ul", { class: "evidence" }, v.evidence.map((e) =>
      h("li", { class: e.hit ? "hit" : "" }, e.module + ": " + e.text)));
  }

  // drawVerdicts shows the rule engine's answer for this incident (SPEC §9).
  async function drawVerdicts(s, id) {
    let win;
    try { win = await api("GET", "incidents/" + id + "/verdicts"); } catch (err) {
      s.verdicts.replaceChildren(h("p", { class: "muted" }, "Verdicts: " + err.message));
      return;
    }
    if (det !== s) return;
    const fired = win.verdicts.filter((v) => v.status === "fired").sort((a, b) => b.confidence - a.confidence);
    const pct = (c) => Math.round(c * 100) + " %";
    const top = win.top;
    s.verdicts.replaceChildren(h("div", { class: "card" + (top ? " verdict-top" : "") },
      top ? [h("h2", { style: "margin-top:0" }, "Verdict: " + top.rule + " " + top.title + " ", h("span", { class: "state-bad" }, pct(top.confidence))),
        h("p", {}, top.summary), evidenceList(top), top.hint ? h("p", { class: "muted" }, "Next step: " + top.hint) : null]
        : h("p", {}, h("strong", {}, "No clear cause found"), h("span", { class: "muted" }, ": no rule is sure enough yet.")),
      fired.filter((v) => !top || v.rule !== top.rule).length ? h("details", {},
        h("summary", {}, "Other verdicts"),
        fired.filter((v) => !top || v.rule !== top.rule).map((v) => h("div", {},
          h("p", {}, h("strong", {}, v.rule + " " + v.title + " " + pct(v.confidence)), " " + v.summary), evidenceList(v)))) : null,
      h("p", { class: "muted", style: "margin-bottom:0" }, "Not evaluated: " +
        (win.verdicts.filter((v) => v.status === "not evaluated").map((v) => v.rule + " " + v.title).join(", ") || "none") + ".")));
  }

  async function drawCharts(s, in_, rng) {
    try {
      const catalog = await api("GET", "metrics");
      const names = fbmon.charts.order([...new Set(catalog.map((m) => m.name))]);
      const step = Math.max(1000, Math.ceil((rng.to - rng.from) / fbmon.charts.width(s.charts)));
      const [set, marks] = await Promise.all([fbmon.charts.queryAll(names, rng, step),
        api("GET", "marks?" + new URLSearchParams(rng))]);
      if (det !== s) return;
      for (const p of s.plots) p.destroy();
      s.charts.replaceChildren(h("h2", {}, "Metrics"));
      if (!set || !set.series.length) { s.charts.append(h("p", { class: "muted" }, "No metric in this range.")); return; }
      s.plots = fbmon.charts.draw(s.charts, set, rng, {
        marks: () => marks, incidents: () => [in_],
        onSelect: (from, to) => fbmon.go("timeline", { from, to }),
      });
    } catch (err) { toast("Incident charts: " + err.message, true); }
  }

  async function drawEvents(s, rng) {
    try {
      const tables = (await api("GET", "events")).filter((t) => !SKIP_TABLES.has(t.id));
      const results = await Promise.all(tables.map((t) =>
        api("GET", "events/" + encodeURIComponent(t.id) + "?" + new URLSearchParams(rng)).catch((err) => ({ err }))));
      if (det !== s) return;
      s.events.replaceChildren(h("h2", {}, "Events"));
      const empty = [];
      tables.forEach((t, i) => {
        const res = results[i];
        if (res.err) { s.events.append(h("p", { class: "state-bad" }, t.title + ": " + res.err.message)); return; }
        if (!res.rows.length) { empty.push(t.title); return; }
        s.events.append(eventSection({ ...t, ts_column: res.table.ts_column }, res, rng));
      });
      if (empty.length) s.events.append(h("p", { class: "muted" }, "No rows: " + empty.join(", ") + "."));
    } catch (err) { toast("Incident events: " + err.message, true); }
  }

  fbmon.page("incident", {
    mount(root, params) {
      det = { id: params.get("id"), plots: [], head: h("div"), verdicts: h("div"), charts: h("div"), events: h("div") };
      root.append(det.head, det.verdicts, det.events, det.charts);
      det.timer = setInterval(() => { if (det && det.open) loadDetail(); }, 10000);
      det.onResize = () => {
        if (!det) return;
        for (const p of det.plots) p.setSize({ width: fbmon.charts.width(det.charts), height: 180 });
      };
      window.addEventListener("resize", det.onResize);
      loadDetail();
    },
    unmount() {
      clearInterval(det.timer);
      window.removeEventListener("resize", det.onResize);
      for (const p of det.plots) p.destroy();
      det = null;
    },
  });
})();
