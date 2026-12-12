// fbmon UI shell: API helpers, hash router, top bar (profile, run, mark),
// health. Pages register themselves with fbmon.page(name, {mount, unmount}).
// All times from the API are UTC epoch ms; they are shown in local time.
"use strict";

const fbmon = (function () {
  const pages = {};
  let current = null; // {name, page}
  let status = { profile: "light", run: null };
  const listeners = new Set(); // called with status after each refresh

  // ---- helpers -------------------------------------------------------------

  const $ = (id) => document.getElementById(id);

  function h(tag, attrs, ...children) {
    const el = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) {
      if (v === undefined || v === null || v === false) continue;
      if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
      else if (k === "class") el.className = v;
      else if (v === true) el.setAttribute(k, "");
      else el.setAttribute(k, v);
    }
    for (const c of children.flat()) {
      if (c === null || c === undefined || c === false) continue;
      el.append(c instanceof Node ? c : document.createTextNode(String(c)));
    }
    return el;
  }

  async function api(method, path, body) {
    const opts = { method, headers: {}, cache: "no-store" };
    if (body !== undefined) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    }
    const res = await fetch("api/" + path, opts);
    let data = null;
    try { data = await res.json(); } catch (_) { /* empty body */ }
    if (!res.ok) throw new Error((data && data.error) || res.status + " " + res.statusText);
    return data;
  }

  let toastTimer = null;
  function toast(msg, bad) {
    const t = $("toast");
    t.textContent = msg;
    t.className = "toast" + (bad ? " bad" : "");
    t.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { t.hidden = true; }, bad ? 6000 : 3000);
  }

  const pad = (n) => String(n).padStart(2, "0");

  // fmtNum shows a table number without float noise: integers as they are,
  // others with at most 3 significant decimals (7485.8069 → 7486, 0.0108 → 0.0108).
  function fmtNum(v) {
    if (typeof v !== "number" || Number.isInteger(v)) return String(v);
    const a = Math.abs(v);
    if (a >= 100) return String(Math.round(v));
    return String(Number(v.toPrecision(3)));
  }

  function fmtTime(ms, withDate) {
    if (!ms) return "";
    const d = new Date(ms);
    const t = pad(d.getHours()) + ":" + pad(d.getMinutes()) + ":" + pad(d.getSeconds());
    if (withDate === false) return t;
    return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()) + " " + t;
  }

  function fmtAgo(ms) {
    if (!ms) return "never";
    const s = Math.round((Date.now() - ms) / 1000);
    if (s < 60) return s + " s ago";
    if (s < 3600) return Math.round(s / 60) + " min ago";
    if (s < 86400) return Math.round(s / 3600) + " h ago";
    return fmtTime(ms);
  }

  // datetime-local input value <-> epoch ms (local time)
  function toLocalInput(ms) {
    const d = new Date(ms);
    return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()) +
      "T" + pad(d.getHours()) + ":" + pad(d.getMinutes());
  }
  const fromLocalInput = (v) => new Date(v).getTime();

  // ---- router --------------------------------------------------------------

  function parseHash() {
    const raw = location.hash.replace(/^#/, "");
    const [name, query] = raw.split("?");
    return { name: name || "dashboard", params: new URLSearchParams(query || "") };
  }

  function route() {
    const { name, params } = parseHash();
    const page = pages[name] || pages.dashboard;
    if (current && current.page.unmount) current.page.unmount();
    for (const a of $("nav").querySelectorAll("a")) {
      a.classList.toggle("active", a.getAttribute("href") === "#" + (name === "incident" ? "incidents" : name));
    }
    const root = $("page");
    root.replaceChildren();
    current = { name, page };
    page.mount(root, params);
  }

  function go(name, params) {
    const q = params ? "?" + new URLSearchParams(params).toString() : "";
    location.hash = "#" + name + q;
  }

  // ---- top bar -------------------------------------------------------------

  function renderStatus() {
    $("profile-select").value = status.profile;
    const badge = $("run-badge");
    const btn = $("run-button");
    if (status.run) {
      badge.hidden = false;
      badge.textContent = "● " + status.run.name + " (since " + fmtTime(status.run.started_at, false) + ")";
      badge.title = "Active run, profile " + status.run.profile;
      btn.textContent = "Stop run";
      btn.className = "danger";
    } else {
      badge.hidden = true;
      btn.textContent = "Start run";
      btn.className = "";
    }
    const inc = $("incident-badge");
    if (status.incident) {
      inc.hidden = false;
      inc.href = "#incident?id=" + status.incident.id;
      inc.textContent = "● Incident #" + status.incident.id + " (since " + fmtTime(status.incident.opened_at, false) + ")";
      inc.title = status.incident.summary;
    } else {
      inc.hidden = true;
    }
    for (const f of listeners) f(status);
  }

  async function refreshStatus() {
    try {
      status = await api("GET", "status");
      renderStatus();
    } catch (err) { /* health shows the problem */ }
  }

  async function refreshHealth() {
    const pill = $("health");
    try {
      const res = await fetch("api/health", { cache: "no-store" });
      const hl = await res.json();
      pill.textContent = hl.status === "ok" ? "healthy" : "db: " + hl.db;
      pill.className = "pill " + (hl.status === "ok" ? "ok" : "bad");
      $("version").textContent = "fbmon " + hl.version + " · " + hl.modules.running + "/" +
        hl.modules.registered + " modules running";
    } catch (err) {
      pill.textContent = "offline";
      pill.className = "pill bad";
    }
  }

  async function startRun(name, notes, profile) {
    const run = await api("POST", "runs", { name: name || "", notes: notes || "", profile: profile || "detailed" });
    toast("Run started: " + run.name);
    await refreshStatus();
    return run;
  }

  async function stopRun() {
    const run = await api("POST", "runs/stop");
    toast("Run stopped: " + run.name);
    await refreshStatus();
    return run;
  }

  function wireTopBar() {
    $("profile-select").addEventListener("change", async (e) => {
      try {
        status = await api("PUT", "profile", { profile: e.target.value });
        renderStatus();
        toast("Profile: " + status.profile);
      } catch (err) {
        toast(err.message, true);
        refreshStatus();
      }
    });

    $("run-button").addEventListener("click", async () => {
      try {
        if (status.run) {
          if (!confirm("Stop run \"" + status.run.name + "\"?")) return;
          await stopRun();
        } else {
          const name = prompt("Run name", "");
          if (name === null) return;
          await startRun(name, "", "detailed");
        }
      } catch (err) { toast(err.message, true); }
    });

    $("mark-form").addEventListener("submit", async (e) => {
      e.preventDefault();
      const input = $("mark-note");
      const ts = Date.now();
      try {
        const m = await api("POST", "marks", { note: input.value, ts, source: "ui" });
        input.value = "";
        toast("Mark set at " + fmtTime(m.ts, false));
        for (const f of listeners) f(status, { mark: m });
      } catch (err) { toast(err.message, true); }
    });
  }

  // ---- shared range picker -------------------------------------------------

  // A range is {kind: "last", ms} or {kind: "abs", from, to} or {kind: "run"}.
  const LAST = [["15m", 15 * 60e3], ["1h", 3600e3], ["6h", 6 * 3600e3], ["24h", 24 * 3600e3], ["7d", 7 * 86400e3]];

  // rangePicker renders the picker; onChange(range) fires on every change.
  function rangePicker(initial, onChange, opts) {
    opts = opts || {};
    let range = initial;
    const from = h("input", { type: "datetime-local" });
    const to = h("input", { type: "datetime-local" });
    const btns = [];
    const wrap = h("div", { class: "group" });

    function paint() {
      for (const b of btns) b.classList.toggle("active", b.dataset.key === key(range));
      if (range.kind === "abs") { from.value = toLocalInput(range.from); to.value = toLocalInput(range.to); }
    }
    function key(r) { return r.kind === "last" ? "last" + r.ms : r.kind; }
    function set(r) { range = r; paint(); onChange(r); }

    for (const [label, ms] of LAST) {
      const b = h("button", { type: "button", onclick: () => set({ kind: "last", ms }) }, label);
      b.dataset.key = "last" + ms;
      btns.push(b);
      wrap.append(b);
    }
    if (opts.run) {
      const b = h("button", { type: "button", title: "Active run, or the last run",
        onclick: () => set({ kind: "run" }) }, "Run");
      b.dataset.key = "run";
      btns.push(b);
      wrap.append(b);
    }
    const apply = h("button", { type: "button", onclick: () => {
      const f = fromLocalInput(from.value), t = fromLocalInput(to.value);
      if (!(f < t)) { toast("Custom range: 'from' must be before 'to'", true); return; }
      set({ kind: "abs", from: f, to: t });
    } }, "Apply");
    wrap.append(h("span", { class: "muted" }, " or "), from, h("span", { class: "muted" }, "–"), to, apply);
    paint();
    return { el: wrap, get: () => range, set };
  }

  // resolveRange turns a range into {from, to} epoch ms.
  async function resolveRange(r) {
    const now = Date.now();
    if (r.kind === "last") return { from: now - r.ms, to: now, live: true };
    if (r.kind === "abs") return { from: r.from, to: r.to, live: false };
    const runs = await api("GET", "runs?limit=1");
    if (!runs.length) throw new Error("No runs yet");
    const run = runs[0];
    const end = run.ended_at || now;
    return { from: run.started_at, to: end, live: !run.ended_at, run };
  }

  function rangeFromParams(params, fallback) {
    const f = Number(params.get("from")), t = Number(params.get("to"));
    if (f > 0 && t > f) return { kind: "abs", from: f, to: t };
    if (params.get("range") === "run") return { kind: "run" };
    return fallback;
  }

  // ---- placeholder pages ---------------------------------------------------

  function placeholder(title, text) {
    return {
      mount(root) {
        root.append(h("div", { class: "empty" }, h("h2", {}, title), h("p", {}, text)));
      },
    };
  }

  function page(name, def) { pages[name] = def; }

  page("dashboard", placeholder("Dashboard",
    "Live tiles arrive with the data modules (M2 onward). Use the Timeline for charts and the Mark button when the program hangs."));

  function boot() {
    wireTopBar();
    window.addEventListener("hashchange", route);
    refreshStatus();
    refreshHealth();
    setInterval(refreshStatus, 5000);
    setInterval(refreshHealth, 15000);
    route();
  }

  return {
    $, h, api, toast, fmtTime, fmtNum, fmtAgo, go, page, boot,
    rangePicker, resolveRange, rangeFromParams,
    startRun, stopRun, refreshStatus,
    status: () => status,
    onStatus: (f) => { listeners.add(f); return () => listeners.delete(f); },
  };
})();
