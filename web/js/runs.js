// Runs page: start a run (name, notes, profile), stop the active run, list
// past runs with a link to their time range on the timeline; rename a run,
// edit its notes, keep it (its raw data is never deleted), and compare two
// runs side by side (SPEC §9 Runs).
"use strict";

(function () {
  const { h, api, toast, fmtTime, fmtNum } = fbmon;
  let state = null;

  function duration(ms) {
    const s = Math.round(ms / 1000);
    if (s < 60) return s + " s";
    if (s < 3600) return Math.round(s / 60) + " min";
    return (s / 3600).toFixed(1) + " h";
  }

  async function patch(id, change) {
    try {
      await api("PATCH", "runs/" + id, change);
      return true;
    } catch (err) {
      toast("Run: " + err.message, true);
      return false;
    }
  }

  async function load() {
    const s = state;
    if (!s) return;
    let runs;
    try {
      runs = await api("GET", "runs");
    } catch (err) {
      toast("Runs: " + err.message, true);
      return;
    }
    if (state !== s) return;
    s.runs = runs;
    s.picked = s.picked.filter((id) => runs.some((r) => r.id === id));
    renderForm();
    renderList();
  }

  function renderList() {
    const s = state;
    if (!s.runs.length) {
      s.list.replaceChildren(h("p", { class: "muted" }, "No runs yet."));
      return;
    }
    const now = Date.now();
    const compare = h("button", { type: "button", class: "primary", disabled: s.picked.length !== 2,
      onclick: () => runCompare(s.picked[0], s.picked[1]) }, "Compare");
    s.list.replaceChildren(
      h("div", { class: "page-head" }, h("h2", {}, "Runs"),
        h("span", { class: "muted" }, "Tick two runs to compare them. Kept runs keep their raw data forever."),
        compare),
      h("table", { class: "plain" },
        h("thead", {}, h("tr", {}, ["", "Name", "Started", "Duration", "Profile", "Notes", "Keep", ""].map((t) => h("th", {}, t)))),
        h("tbody", {}, s.runs.map((r) => s.editing === r.id ? editRow(r) : viewRow(r, now)))));
  }

  function viewRow(r, now) {
    const s = state;
    return h("tr", {},
      h("td", {}, h("input", { type: "checkbox", title: "compare", checked: s.picked.includes(r.id),
        onchange: (e) => {
          s.picked = s.picked.filter((id) => id !== r.id);
          if (e.target.checked) s.picked = [...s.picked, r.id].slice(-2); // the last two ticked
          renderList();
        } })),
      h("td", {}, r.name, r.ended_at ? null : h("span", { class: "pill warn", style: "margin-left:8px" }, "active")),
      h("td", { class: "num" }, fmtTime(r.started_at)),
      h("td", { class: "num" }, duration((r.ended_at || now) - r.started_at)),
      h("td", {}, r.profile),
      h("td", { class: "muted" }, r.notes || ""),
      h("td", {}, h("input", { type: "checkbox", title: "keep this run's raw data forever", checked: r.keep,
        onchange: async (e) => {
          if (!(await patch(r.id, { keep: e.target.checked }))) e.target.checked = !e.target.checked;
          else load();
        } })),
      h("td", {},
        h("button", { type: "button", onclick: () =>
          fbmon.go("timeline", { from: r.started_at, to: r.ended_at || now }) }, "timeline"),
        " ",
        h("button", { type: "button", onclick: () => { s.editing = r.id; renderList(); } }, "edit")));
  }

  function editRow(r) {
    const s = state;
    const name = h("input", { type: "text", value: r.name, maxlength: 200, size: 30 });
    const notes = h("input", { type: "text", value: r.notes || "", maxlength: 2000, size: 40, placeholder: "Notes" });
    const save = async () => {
      if (await patch(r.id, { name: name.value, notes: notes.value })) {
        s.editing = null;
        load();
      }
    };
    const keys = (e) => {
      if (e.key === "Enter") save();
      if (e.key === "Escape") { s.editing = null; renderList(); }
    };
    name.addEventListener("keydown", keys);
    notes.addEventListener("keydown", keys);
    setTimeout(() => name.focus(), 0);
    return h("tr", {},
      h("td", {}),
      h("td", {}, name),
      h("td", { colspan: 3, class: "muted" }, fmtTime(r.started_at)),
      h("td", { colspan: 2 }, notes),
      h("td", {},
        h("button", { type: "button", class: "primary", onclick: save }, "save"), " ",
        h("button", { type: "button", onclick: () => { s.editing = null; renderList(); } }, "cancel")));
  }

  function labelText(labels) {
    return Object.entries(labels || {}).map(([k, v]) => k + "=" + v).join(" ");
  }

  // change is B's p95 against A's in percent, or null.
  function change(m) {
    const a = m.a && (m.a.p95 ?? m.a.avg);
    const b = m.b && (m.b.p95 ?? m.b.avg);
    if (a == null || b == null) return null;
    if (a === 0) return b === 0 ? 0 : null;
    return ((b - a) / Math.abs(a)) * 100;
  }

  async function runCompare(a, b) {
    const s = state;
    s.result.replaceChildren(h("p", { class: "muted" }, "Comparing…"));
    s.result.hidden = false;
    let res;
    try {
      res = await api("GET", "runs/compare?a=" + a + "&b=" + b);
    } catch (err) {
      s.result.replaceChildren(h("p", { class: "state-bad" }, "Compare: " + err.message));
      return;
    }
    if (state !== s) return;
    // Older run first, so "change" reads as "since then".
    if (res.a.started_at > res.b.started_at) {
      [res.a, res.b] = [res.b, res.a];
      res.metrics.forEach((m) => { [m.a, m.b] = [m.b, m.a]; });
    }
    s.compare = res;
    renderCompare();
  }

  function renderCompare() {
    const s = state;
    const res = s.compare;
    const q = (s.filter || "").toLowerCase();
    const rows = res.metrics
      .filter((m) => !q || (m.module + " " + m.name + " " + labelText(m.labels)).toLowerCase().includes(q))
      .map((m) => ({ m, c: change(m) }))
      .sort((x, y) => (x.c == null) - (y.c == null) || Math.abs(y.c ?? 0) - Math.abs(x.c ?? 0) ||
        x.m.name.localeCompare(y.m.name));
    const cell = (st, k) => {
      if (!st) return h("td", { class: "num muted" }, "–");
      if (st[k] == null) return h("td", { class: "num muted", title: "raw data past retention: 1-minute rollups only" }, "·");
      return h("td", { class: "num" }, fmtNum(st[k]));
    };
    const pct = (c) => {
      if (c == null) return h("td", { class: "num muted" }, "");
      const cls = Math.abs(c) < 10 ? "num muted" : "num";
      return h("td", { class: cls }, (c > 0 ? "+" : "") + fmtNum(c) + " %");
    };
    const title = (r) => r.name + " (" + fmtTime(r.started_at) + ", " +
      duration((r.ended_at || Date.now()) - r.started_at) + ")";
    const filter = h("input", { type: "search", placeholder: "Filter metrics", value: s.filter || "",
      oninput: (e) => { s.filter = e.target.value; renderCompare(); } });
    s.result.replaceChildren(
      h("div", { class: "page-head" }, h("h2", {}, "Compare"),
        h("span", {}, h("strong", {}, "A: "), title(res.a), "  ", h("strong", {}, "B: "), title(res.b)),
        filter,
        h("button", { type: "button", onclick: () => { s.result.hidden = true; s.compare = null; } }, "close")),
      h("p", { class: "muted" }, "Change is B's p95 against A's (the average when the percentiles are gone); biggest changes first. "
        + "A dot means the raw data is past retention, so only the average and maximum are left."),
      h("div", { class: "scroll-x" }, h("table", { class: "plain" },
        h("thead", {},
          h("tr", {}, h("th", { colspan: 3 }), h("th", { colspan: 4 }, "A"), h("th", { colspan: 4 }, "B"), h("th")),
          h("tr", {}, ["Metric", "Labels", "Unit", "avg", "p50", "p95", "max", "avg", "p50", "p95", "max", "Change"].map((t) => h("th", {}, t)))),
        h("tbody", {}, rows.map(({ m, c }) => h("tr", {},
          h("td", {}, m.name), h("td", { class: "muted" }, labelText(m.labels)), h("td", { class: "muted" }, m.unit || ""),
          cell(m.a, "avg"), cell(m.a, "p50"), cell(m.a, "p95"), cell(m.a, "max"),
          cell(m.b, "avg"), cell(m.b, "p50"), cell(m.b, "p95"), cell(m.b, "max"),
          pct(c)))))));
    filter.focus();
    filter.setSelectionRange(filter.value.length, filter.value.length);
  }

  function renderForm() {
    const s = state;
    const st = fbmon.status();
    if (st.run) {
      s.form.replaceChildren(
        h("p", {}, "Active run: ", h("strong", {}, st.run.name), " since " + fmtTime(st.run.started_at) +
          ", profile " + st.run.profile + "."),
        h("button", { type: "button", class: "danger", onclick: async () => {
          try { await fbmon.stopRun(); load(); } catch (err) { toast(err.message, true); }
        } }, "Stop run"));
      return;
    }
    const name = h("input", { type: "text", placeholder: "Name, e.g. PTS save test after NVMe", maxlength: 200 });
    const notes = h("input", { type: "text", placeholder: "Notes (optional)", maxlength: 2000 });
    const profile = h("select", {}, h("option", { value: "detailed" }, "detailed"), h("option", { value: "light" }, "light"));
    s.form.replaceChildren(h("form", { class: "inline", onsubmit: async (e) => {
      e.preventDefault();
      try { await fbmon.startRun(name.value, notes.value, profile.value); load(); } catch (err) { toast(err.message, true); }
    } }, name, notes, h("label", { class: "muted" }, "Profile ", profile), h("button", { type: "submit", class: "primary" }, "Start run")));
  }

  fbmon.page("runs", {
    mount(root) {
      state = { form: h("div", { class: "card" }), list: h("div", { class: "card" }),
        result: h("div", { class: "card", hidden: true }), runs: [], picked: [], editing: null };
      root.append(h("div", { class: "page-head" }, h("h1", {}, "Runs")), state.form, state.list, state.result);
      state.off = fbmon.onStatus(() => renderForm());
      load();
    },
    unmount() {
      if (state) state.off();
      state = null;
    },
  });
})();
