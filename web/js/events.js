// Events page: one tab per event table (core tables plus each module's),
// shown with Tabulator: global search, column filters, sort, CSV export,
// "show on timeline".
"use strict";

(function () {
  const { h, api, toast, fmtTime, fmtNum } = fbmon;
  const AROUND_MS = 5 * 60e3; // "show on timeline": ± 5 minutes

  let state = null;

  function columnDef(c) {
    const def = { title: c.title, field: c.name, headerFilter: "input", minWidth: 80 };
    if (c.type === "time") {
      def.formatter = (cell) => fmtTime(cell.getValue());
      def.sorter = "number";
      // Filter on what the user sees, not on epoch ms.
      def.headerFilterFunc = (term, value) => fmtTime(value).includes(term);
      def.accessorDownload = (v) => (v ? new Date(v).toISOString() : "");
      def.width = 170;
    } else if (c.type === "number") {
      def.sorter = "number";
      def.hozAlign = "right";
      def.formatter = (cell) => (cell.getValue() == null ? "" : fmtNum(cell.getValue()));
      def.headerFilterFunc = (term, value) => String(value ?? "").includes(term);
      def.width = 90;
    } else {
      def.headerFilterFunc = "like";
      def.formatter = "plaintext";
    }
    return def;
  }

  function displayValue(c, v) {
    if (v === null || v === undefined) return "";
    if (c.type === "time") return fmtTime(v);
    return c.type === "number" ? fmtNum(v) : String(v);
  }

  async function load() {
    const s = state;
    if (!s || !s.tableId) return;
    let rng;
    try {
      rng = await fbmon.resolveRange(s.picker.get());
    } catch (err) {
      toast(err.message, true);
      return;
    }
    let res;
    try {
      res = await api("GET", "events/" + encodeURIComponent(s.tableId) + "?" +
        new URLSearchParams({ from: rng.from, to: rng.to }));
    } catch (err) {
      toast("Events: " + err.message, true);
      return;
    }
    if (state !== s) return;
    const t = res.table;
    s.columns = t.columns;
    s.tsColumn = t.ts_column;
    const columns = t.columns.map(columnDef);
    columns.push({
      title: "", field: "_show", headerSort: false, width: 90, download: false, hozAlign: "center",
      formatter: () => "<button class='row-action' type='button'>timeline</button>",
      cellClick: (e, cell) => {
        const ts = cell.getRow().getData()[s.tsColumn];
        if (ts) fbmon.go("timeline", { from: ts - AROUND_MS, to: ts + AROUND_MS });
      },
    });
    if (s.table) s.table.destroy();
    s.table = new Tabulator(s.tableEl, {
      data: res.rows,
      columns,
      layout: "fitColumns",
      maxHeight: "calc(100vh - 230px)",
      placeholder: "No rows in this range",
      initialSort: [{ column: s.tsColumn, dir: "desc" }],
    });
    s.table.on("tableBuilt", applySearch);
    s.count.textContent = res.rows.length + " rows" + (res.more ? " (limit reached, narrow the range)" : "");
  }

  function applySearch() {
    const s = state;
    if (!s || !s.table) return;
    const q = s.search.value.trim().toLowerCase();
    if (!q) { s.table.clearFilter(); return; }
    s.table.setFilter((row) => s.columns.some((c) => displayValue(c, row[c.name]).toLowerCase().includes(q)));
  }

  function selectTab(id) {
    state.tableId = id;
    for (const b of state.tabsEl.children) b.classList.toggle("active", b.dataset.id === id);
    localStorage.setItem("fbmon.events.tab", id);
    load();
  }

  fbmon.page("events", {
    async mount(root, params) {
      state = { table: null, columns: [], tsColumn: "" };
      const picker = fbmon.rangePicker(fbmon.rangeFromParams(params, { kind: "last", ms: 86400e3 }), load, { run: true });
      state.picker = picker;
      state.search = h("input", { type: "text", placeholder: "Search all columns", oninput: applySearch });
      state.count = h("span", { class: "muted" });
      const csv = h("button", { type: "button", onclick: () => {
        if (state.table) state.table.download("csv", "fbmon-" + state.tableId + ".csv");
      } }, "CSV");
      state.tabsEl = h("div", { class: "tabs" });
      state.tableEl = h("div");
      root.append(
        h("div", { class: "page-head" }, h("h1", {}, "Events"), picker.el),
        state.tabsEl,
        h("div", { class: "page-head" }, state.search, state.count, h("span", { class: "spacer" }), csv),
        state.tableEl,
      );

      let tables;
      try {
        tables = await api("GET", "events");
      } catch (err) {
        toast("Events: " + err.message, true);
        return;
      }
      if (!state) return;
      for (const t of tables) {
        const b = h("button", { type: "button", onclick: () => selectTab(t.id) }, t.title);
        b.dataset.id = t.id;
        state.tabsEl.append(b);
      }
      const wanted = params.get("tab") || localStorage.getItem("fbmon.events.tab");
      const first = tables.find((t) => t.id === wanted) || tables[0];
      if (first) selectTab(first.id);
    },
    unmount() {
      if (state && state.table) state.table.destroy();
      state = null;
    },
  });
})();
