// Timeline page: one uPlot chart per metric name (one series per label set),
// shared cursor, marks drawn as vertical lines, incidents as shaded bands.
// Chart set and range are remembered in localStorage. fbmon.charts lets
// other pages (the incident detail) draw the same charts.
"use strict";

(function () {
  const { h, api, toast, fmtTime } = fbmon;
  const SYNC_KEY = "fbmon-timeline";
  const STORE_KEY = "fbmon.timeline.charts";
  const RANGE_KEY = "fbmon.timeline.range";
  const MAX_DEFAULT_CHARTS = 12;
  // Shown first when the user has not picked charts: the bottleneck signals.
  const DEFAULT_CHARTS = [
    "net.resp_max_ms", "fbprobe.commit_ms", "fblock.pending_owners", "fbtrace.lock_conflicts", "fbtrace.max_commit_ms",
    "tcp.retrans_s", "ping.worst_rtt_ms", "zfs.txg_sync_max_ms",
    "fb.gap", "fb.tps", "fsync.max_ms", "disk.f_await_ms", "disk.w_await_ms", "disk.util_pct", "psi.some_pct",
    "cpu.iowait_pct", "disk.w_s", "disk.aqu_sz", "cpu.user_pct", "mem.used_pct", "demo.sine",
  ];
  // Sections group the charts by what they are about; a metric goes to the
  // first section whose prefix it has.
  const SECTIONS = [
    { id: "firebird", title: "Firebird", prefixes: ["fb.", "fbprobe.", "fbtrace.", "fblock."] },
    { id: "storage", title: "Storage / ZFS", prefixes: ["fsync.", "disk.", "zfs.", "smart.", "truenas."] },
    { id: "network", title: "Network", prefixes: ["net.", "tcp.", "ping.", "nic."] },
    { id: "host", title: "Host", prefixes: ["cpu.", "load.", "mem.", "swap.", "psi."] },
    { id: "containers", title: "Containers", prefixes: ["cg."] },
    { id: "other", title: "Other", prefixes: [""] },
  ];
  const OPEN_KEY = "fbmon.timeline.closed"; // sections the user closed
  // A chart with more lines than this shows the busiest TOP_SERIES and one
  // "others" line (the highest of the rest at each time).
  const MAX_SERIES = 6;
  const TOP_SERIES = 5;
  const PALETTE = ["#2f6fd6", "#e8590c", "#2b8a3e", "#ae3ec9", "#f08c00", "#0c8599", "#c2255c", "#5c940d"];

  let state = null; // per mount

  const css = (name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim();

  function sectionOf(name) {
    return SECTIONS.find((sec) => sec.prefixes.some((p) => name.startsWith(p)));
  }

  function closedSections() {
    // until the user opens or closes one: the many per-container charts start closed
    try { return new Set(JSON.parse(localStorage.getItem(OPEN_KEY) || '["containers","other"]')); } catch (_) { return new Set(); }
  }

  function setClosed(id, closed) {
    const set = closedSections();
    if (closed) set.add(id); else set.delete(id);
    localStorage.setItem(OPEN_KEY, JSON.stringify([...set]));
  }

  function labelText(labels) {
    const parts = Object.entries(labels || {}).map(([k, v]) => (k ? k + "=" + v : v));
    return parts.length ? parts.join(", ") : "";
  }

  function loadChoice(names) {
    try {
      const saved = JSON.parse(localStorage.getItem(STORE_KEY) || "null");
      if (Array.isArray(saved)) return new Set(saved.filter((n) => names.includes(n)));
    } catch (_) { /* ignore */ }
    const preferred = DEFAULT_CHARTS.filter((n) => names.includes(n));
    const rest = names.filter((n) => !preferred.includes(n));
    return new Set([...preferred, ...rest].slice(0, MAX_DEFAULT_CHARTS));
  }

  function saveChoice(set) { localStorage.setItem(STORE_KEY, JSON.stringify([...set])); }

  function loadRange() {
    try {
      const r = JSON.parse(localStorage.getItem(RANGE_KEY) || "null");
      if (r && (r.kind === "last" || r.kind === "run")) return r;
    } catch (_) { /* ignore */ }
    return { kind: "last", ms: 3600e3 };
  }

  // overlayPlugin shades each incident (from opened_at to closed_at, or
  // now while open) and draws each mark as a dashed vertical line with its
  // note.
  function overlayPlugin(getMarks, getIncidents) {
    return {
      hooks: {
        drawClear: (u) => {
          const incs = getIncidents();
          if (!incs.length) return;
          const ctx = u.ctx;
          const { left, top, width, height } = u.bbox;
          ctx.save();
          ctx.fillStyle = css("--incident");
          for (const i of incs) {
            const x0 = Math.max(left, u.valToPos(i.opened_at / 1000, "x", true));
            const x1 = Math.min(left + width, u.valToPos((i.closed_at || Date.now()) / 1000, "x", true));
            if (x1 >= x0) ctx.fillRect(x0, top, Math.max(2, x1 - x0), height);
          }
          ctx.restore();
        },
        draw: (u) => {
          const marks = getMarks();
          if (!marks.length) return;
          const ctx = u.ctx;
          const { left, top, width, height } = u.bbox;
          const dpr = devicePixelRatio || 1;
          ctx.save();
          ctx.beginPath();
          ctx.rect(left, top, width, height);
          ctx.clip();
          ctx.strokeStyle = css("--mark");
          ctx.fillStyle = css("--mark");
          ctx.lineWidth = 1.5 * dpr;
          ctx.setLineDash([5 * dpr, 4 * dpr]);
          ctx.font = (11 * dpr) + "px system-ui, sans-serif";
          ctx.textBaseline = "top";
          for (const m of marks) {
            const x = Math.round(u.valToPos(m.ts / 1000, "x", true));
            if (x < left || x > left + width) continue;
            ctx.beginPath();
            ctx.moveTo(x, top);
            ctx.lineTo(x, top + height);
            ctx.stroke();
            if (m.note) ctx.fillText(m.note.slice(0, 40), x + 4 * dpr, top + 2 * dpr);
          }
          ctx.restore();
        },
      },
    };
  }

  function chartWidth(container) {
    return Math.max(300, container.clientWidth - 18);
  }

  // fit sizes each chart to its own box (the grid has one or two columns).
  function fit(plots) {
    for (const p of plots) {
      const box = p.root.parentElement; // null once a reload replaced the chart
      if (box) p.setSize({ width: chartWidth(box), height: 180 });
    }
  }

  // view: {marks(), incidents(), onSelect(from, to)}.
  function makeChart(container, name, unit, series, xs, ys, view) {
    const muted = css("--muted");
    const grid = css("--grid");
    const opts = {
      width: chartWidth(container),
      height: 180,
      cursor: { sync: { key: SYNC_KEY, setSeries: true }, drag: { x: true, y: false, setScale: false } },
      scales: { x: { time: true } },
      series: [
        { value: (u, v) => (v == null ? "–" : fmtTime(v * 1000)) },
        ...series.map((s, i) => ({
          label: labelText(s.labels) || name,
          stroke: PALETTE[i % PALETTE.length],
          width: 1.5,
          spanGaps: false,
          points: { show: xs.length < 120 },
          value: (u, v) => (v == null ? "–" : (Math.abs(v) >= 100 ? v.toFixed(0) : v.toFixed(2)) + (unit ? " " + unit : "")),
        })),
      ],
      axes: [
        { stroke: muted, grid: { stroke: grid, width: 1 }, ticks: { stroke: grid } },
        { stroke: muted, grid: { stroke: grid, width: 1 }, ticks: { stroke: grid }, size: 56 },
      ],
      plugins: [overlayPlugin(view.marks, view.incidents)],
      hooks: {
        // Drag-select zooms all charts by switching to an absolute range.
        setSelect: [(u) => {
          if (u.select.width < 5) return;
          const from = Math.round(u.posToVal(u.select.left, "x") * 1000);
          const to = Math.round(u.posToVal(u.select.left + u.select.width, "x") * 1000);
          u.setSelect({ width: 0, height: 0 }, false);
          if (view.onSelect) view.onSelect(from, to);
        }],
      },
    };
    return new uPlot(opts, [xs, ...ys], container);
  }

  async function load() {
    const s = state;
    if (!s) return;
    let rng;
    try {
      rng = await fbmon.resolveRange(s.picker.get());
    } catch (err) {
      s.charts.replaceChildren(h("div", { class: "empty" }, h("p", {}, err.message)));
      return;
    }
    s.live = rng.live;
    const names = [...s.chosen];
    const width = chartWidth(s.charts);
    const step = Math.max(1000, Math.ceil((rng.to - rng.from) / width));
    try {
      const [set, marks, incidents] = await Promise.all([
        names.length ? queryAll(names, rng, step) : null, // the API takes 50 names a call
        api("GET", "marks?" + new URLSearchParams({ from: rng.from, to: rng.to })),
        api("GET", "incidents?" + new URLSearchParams({ from: rng.from, to: rng.to })),
      ]);
      if (state !== s) return; // page left meanwhile
      s.marks = marks;
      s.incidents = incidents;
      render(set, rng);
      const plural = (n, w) => n + " " + w + (n === 1 ? "" : "s");
      s.info.replaceChildren(fmtTime(rng.from) + " – " + fmtTime(rng.to) +
        (set ? " · step " + Math.round(set.step / 1000) + " s" : "") +
        " · " + plural(marks.length, "mark") + " · ",
      incidents.length ? h("a", { href: "#incidents?" + new URLSearchParams({ from: rng.from, to: rng.to }) },
        plural(incidents.length, "incident")) : "0 incidents");
    } catch (err) {
      toast("Timeline: " + err.message, true);
    }
  }

  function render(set, rng) {
    const s = state;
    for (const p of s.plots) p.destroy();
    s.plots = [];
    s.charts.replaceChildren();
    if (!set || !set.series.length) {
      s.charts.append(h("div", { class: "empty" }, h("h2", {}, "No data in this range"),
        h("p", {}, s.catalog.length
          ? "Pick charts above, or choose a longer range."
          : "No module has written a metric yet. Enable the demo module on the Modules page to try the timeline.")));
      return;
    }
    s.plots = drawCharts(s.charts, set, rng, {
      marks: () => (state ? state.marks : []),
      incidents: () => (state ? state.incidents : []),
      onSelect: (from, to) => { if (state) state.picker.set({ kind: "abs", from, to }); },
    });
  }

  // drawCharts appends one chart per metric name in set to container,
  // grouped in collapsible sections, and returns the uPlot instances.
  function drawCharts(container, set, rng, view) {
    const plots = [];
    const byName = new Map();
    set.series.forEach((m, i) => {
      if (!byName.has(m.name)) byName.set(m.name, { unit: m.unit, idx: [] });
      byName.get(m.name).idx.push(i);
    });
    const closed = closedSections();
    const bySection = new Map();
    for (const name of chartOrder([...byName.keys()])) {
      const sec = sectionOf(name);
      if (!bySection.has(sec)) bySection.set(sec, []);
      bySection.get(sec).push(name);
    }
    for (const sec of SECTIONS) {
      const names = bySection.get(sec);
      if (!names) continue;
      const body = h("div", { class: "chart-grid" });
      const det = h("details", { class: "chart-section", open: !closed.has(sec.id) },
        h("summary", {}, sec.title, h("span", { class: "muted" }, " · " + names.length + " chart" + (names.length === 1 ? "" : "s"))),
        body);
      container.append(det);
      const secPlots = [];
      for (const name of names) {
        const g = byName.get(name);
        const { series, idx, values, others } = capSeries(set, g.idx);
        const [xs, ys] = chartData({ ts: set.ts, values }, idx.map((_, k) => k));
        const box = h("div", { class: "chart" },
          h("h3", {}, name, g.unit ? h("span", { class: "unit" }, " (" + g.unit + ")") : null,
            others ? h("span", { class: "muted", title: "the " + TOP_SERIES + " busiest lines, and the highest of the other " + others + " at each time" },
              " · top " + TOP_SERIES + " of " + (TOP_SERIES + others)) : null));
        body.append(box);
        const plot = makeChart(box, name, g.unit, series, xs, ys, view);
        plot.setScale("x", { min: rng.from / 1000, max: rng.to / 1000 });
        plots.push(plot);
        secPlots.push(plot);
      }
      // charts drawn while closed got a fallback width: fit them on opening
      det.addEventListener("toggle", () => {
        setClosed(sec.id, !det.open);
        if (det.open) fit(secPlots);
      });
    }
    return plots;
  }

  // capSeries keeps a chart readable: with more than MAX_SERIES lines it
  // keeps the TOP_SERIES with the highest peak and folds the rest into one
  // "others" line, the highest of them at each time (a sum would be wrong
  // for percentages).
  function capSeries(set, idx) {
    const pick = (list) => ({ series: list.map((i) => set.series[i]), idx: list, values: list.map((i) => set.values[i]), others: 0 });
    // a label set with no value in the range (a pool that is gone) is left out
    const withData = idx.filter((i) => set.values[i].some((v) => v != null));
    if (withData.length) idx = withData;
    if (idx.length <= MAX_SERIES) return pick(idx);
    const peak = (i) => set.values[i].reduce((m, v) => (v != null && v > m ? v : m), -Infinity);
    const ranked = [...idx].sort((a, b) => peak(b) - peak(a));
    const top = ranked.slice(0, TOP_SERIES);
    const rest = ranked.slice(TOP_SERIES);
    const out = pick(top);
    const other = set.ts.map((_, j) => {
      let m = null;
      for (const i of rest) { const v = set.values[i][j]; if (v != null && (m == null || v > m)) m = v; }
      return m;
    });
    out.series.push({ name: set.series[idx[0]].name, unit: set.series[idx[0]].unit, labels: { "": "others (" + rest.length + ")" } });
    out.values.push(other);
    out.idx = [...top, -1];
    out.others = rest.length;
    return out;
  }

  // queryAll fetches names in chunks the API accepts and merges the sets
  // on their bucket times (each set lists only buckets that have data).
  async function queryAll(names, rng, step) {
    const CHUNK = 50;
    const parts = [];
    for (let i = 0; i < names.length; i += CHUNK) {
      parts.push(api("GET", "metrics/query?" + new URLSearchParams({
        names: names.slice(i, i + CHUNK).join(","), from: rng.from, to: rng.to, step })));
    }
    const sets = await Promise.all(parts);
    if (!sets.length) return null;
    const ts = [...new Set(sets.flatMap((st) => st.ts))].sort((a, b) => a - b);
    const at = new Map(ts.map((t, j) => [t, j]));
    const out = { ...sets[0], ts, series: [], values: [] };
    for (const st of sets) {
      out.series.push(...st.series);
      for (const vals of st.values) {
        const col = new Array(ts.length).fill(null);
        st.ts.forEach((t, j) => { col[at.get(t)] = vals[j]; });
        out.values.push(col);
      }
    }
    return out;
  }

  fbmon.charts = { draw: drawCharts, queryAll, width: chartWidth, order: chartOrder, fit };

  // chartOrder puts the bottleneck signals first, then the rest by name.
  function chartOrder(names) {
    const rank = (n) => { const i = DEFAULT_CHARTS.indexOf(n); return i < 0 ? DEFAULT_CHARTS.length : i; };
    return names.sort((a, b) => rank(a) - rank(b) || a.localeCompare(b));
  }

  // chartData picks the buckets where any series of one chart has a value
  // (x in seconds), so metrics with different intervals do not break each
  // other's lines, then marks gaps.
  function chartData(set, idx) {
    const xs = [];
    const cols = idx.map(() => []);
    for (let j = 0; j < set.ts.length; j++) {
      if (!idx.some((i) => set.values[i][j] != null)) continue;
      xs.push(set.ts[j] / 1000);
      idx.forEach((i, k) => cols[k].push(set.values[i][j]));
    }
    return withGaps(xs, cols);
  }

  // withGaps inserts a null point where the spacing is much longer than on
  // both sides (an outage, or a module switched off), so the line breaks
  // there instead of bridging the hole. A change of profile (5 s -> 30 s)
  // is not a gap: the spacing after it is just as long.
  const GAP_FACTOR = 2.5;
  function withGaps(xs, cols) {
    if (xs.length < 3) return [xs, cols];
    const d = xs.slice(1).map((x, i) => x - xs[i]);
    const outX = [xs[0]];
    const outC = cols.map((c) => [c[0]]);
    for (let i = 1; i < xs.length; i++) {
      const neighbours = [d[i - 2], d[i]].filter((v) => v !== undefined);
      if (d[i - 1] > GAP_FACTOR * Math.max(...neighbours)) {
        outX.push((xs[i - 1] + xs[i]) / 2);
        outC.forEach((c) => c.push(null));
      }
      outX.push(xs[i]);
      outC.forEach((c, k) => c.push(cols[k][i]));
    }
    return [outX, outC];
  }

  // renderPicker lists the metrics by section, each section folded, with
  // how many of its charts are shown and all / none buttons.
  function renderPicker() {
    const s = state;
    s.pickerEl.replaceChildren();
    if (!s.catalog.length) return;
    const desc = new Map(s.catalog.map((m) => [m.name, m.description || ""]));
    const change = () => { saveChoice(s.chosen); renderPicker(); load(); };
    const head = h("summary", {}, "Charts", h("span", { class: "muted" }, " · " + s.chosen.size + " of " + s.names.length + " shown"));
    const wrap = h("details", { class: "picker-wrap", open: s.pickerOpen }, head);
    wrap.addEventListener("toggle", () => { s.pickerOpen = wrap.open; });
    for (const sec of SECTIONS) {
      const names = s.names.filter((n) => sectionOf(n) === sec);
      if (!names.length) continue;
      const on = names.filter((n) => s.chosen.has(n)).length;
      const boxes = names.map((name) => h("label", { title: desc.get(name) || "" },
        h("input", { type: "checkbox", checked: s.chosen.has(name), onchange: (e) => {
          if (e.target.checked) s.chosen.add(name); else s.chosen.delete(name);
          change();
        } }), name));
      const all = (yes) => (e) => { e.preventDefault(); for (const n of names) { if (yes) s.chosen.add(n); else s.chosen.delete(n); } change(); };
      wrap.append(h("div", { class: "picker-section" },
        h("div", { class: "picker-head" }, h("strong", {}, sec.title), h("span", { class: "muted" }, " " + on + "/" + names.length),
          h("button", { type: "button", class: "link", onclick: all(true) }, "all"),
          h("button", { type: "button", class: "link", onclick: all(false) }, "none")),
        h("div", { class: "chart-picker" }, ...boxes)));
    }
    s.pickerEl.append(wrap);
  }

  async function loadCatalog() {
    const s = state;
    s.catalog = await api("GET", "metrics");
    s.names = [...new Set(s.catalog.map((m) => m.name))].sort();
    s.chosen = loadChoice(s.names);
    renderPicker();
  }

  fbmon.page("timeline", {
    async mount(root, params) {
      const initial = fbmon.rangeFromParams(params, loadRange());
      const info = h("span", { class: "muted" });
      state = { plots: [], marks: [], incidents: [], catalog: [], names: [], chosen: new Set(), info, live: false };
      const picker = fbmon.rangePicker(initial, (r) => {
        if (r.kind !== "abs") localStorage.setItem(RANGE_KEY, JSON.stringify(r));
        load();
      }, { run: true });
      state.picker = picker;
      const auto = h("input", { type: "checkbox", checked: true });
      state.auto = auto;
      root.append(
        h("div", { class: "page-head" }, h("h1", {}, "Timeline"), picker.el, h("span", { class: "spacer" }),
          h("label", { class: "muted", title: "Refresh every 10 s while the range ends now" }, auto, " auto-refresh"),
          h("button", { type: "button", onclick: async () => { await loadCatalog(); load(); } }, "Refresh")),
        h("div", { class: "muted", style: "margin:-4px 0 10px" }, info),
      );
      state.pickerEl = h("div");
      state.charts = h("div");
      root.append(state.pickerEl, state.charts);

      state.timer = setInterval(() => { if (state && state.live && auto.checked) load(); }, 10000);
      state.onResize = () => {
        if (!state) return;
        fit(state.plots);
      };
      window.addEventListener("resize", state.onResize);
      // A new mark, or an incident opening, shows at once.
      let incID = fbmon.status().incident ? fbmon.status().incident.id : 0;
      state.offStatus = fbmon.onStatus((st, ev) => {
        const id = st.incident ? st.incident.id : 0;
        if ((ev && ev.mark) || id !== incID) { incID = id; load(); }
      });

      try {
        await loadCatalog();
      } catch (err) {
        toast("Timeline: " + err.message, true);
      }
      load();
    },
    unmount() {
      if (!state) return;
      clearInterval(state.timer);
      window.removeEventListener("resize", state.onResize);
      state.offStatus();
      for (const p of state.plots) p.destroy();
      state = null;
    },
  });
})();
