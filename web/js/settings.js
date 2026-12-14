// Settings page (SPEC §9): thresholds and retention, the Firebird and Docker
// tests, and the database's size with the Compact button.
"use strict";

(function () {
  const { h, api, toast, fmtTime, fmtAgo } = fbmon;
  let state = null;

  function row(label, value, cls) {
    return h("tr", {}, h("th", {}, label), h("td", cls ? { class: cls } : {}, value));
  }

  function fmtBytes(n) {
    if (n < 0) return "unknown";
    if (n < 1024) return n + " B";
    const units = ["KiB", "MiB", "GiB", "TiB"];
    let v = n / 1024, i = 0;
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    return (v >= 100 ? Math.round(v) : Number(v.toPrecision(3))) + " " + units[i];
  }

  // ---- thresholds and retention ---------------------------------------------

  // The form's fields: [key path in Settings, label, unit, help].
  const FIELDS = {
    incidents: [
      ["incidents.thresholds.net_server_response_ms", "Server response (network)", "ms", "A TCP answer from the Firebird port slower than this"],
      ["incidents.thresholds.probe_commit_ms", "Probe commit", "ms", "fb-probe's write and commit"],
      ["incidents.thresholds.probe_connect_ms", "Probe connect", "ms", "fb-probe's attach"],
      ["incidents.thresholds.fsync_ms", "fsync", "ms", "fsync-probe's write and fsync on the data disk"],
      ["incidents.thresholds.statement_running_s", "Running statement", "s", "A statement that runs longer than this"],
      ["incidents.burst_minutes", "Burst window", "min", "Triggers this close together make one incident"],
    ],
    retention: [
      ["raw_retention_days", "Raw samples", "days", "Full-resolution points and events"],
      ["rollup_retention_days", "Rollups", "days", "1-minute summaries; at least as long as raw"],
    ],
  };

  const getPath = (o, p) => p.split(".").reduce((v, k) => (v == null ? v : v[k]), o);
  function setPath(o, p, v) {
    const ks = p.split(".");
    let cur = o;
    for (const k of ks.slice(0, -1)) cur = cur[k] = cur[k] || {};
    cur[ks[ks.length - 1]] = v;
  }

  function numberInput(s, path, isThreshold) {
    const inp = h("input", { type: "number", min: isThreshold ? 0 : 1, step: 1, class: "num-input",
      oninput: () => markDirty(s) });
    s.inputs[path] = inp;
    return inp;
  }

  function fieldRows(s, list, isThreshold) {
    return list.map(([path, label, unit, help]) =>
      h("tr", {}, h("th", {}, label),
        h("td", {}, numberInput(s, path, isThreshold && path.includes(".thresholds.")), " ", h("span", { class: "muted" }, unit)),
        h("td", { class: "muted" }, help)));
  }

  function markDirty(s) {
    s.dirty = true;
    s.save.disabled = false;
    s.revert.disabled = false;
  }

  function fillForm(s, st) {
    s.loaded = st;
    for (const [path, inp] of Object.entries(s.inputs)) {
      const v = getPath(st, path);
      inp.value = v == null ? "" : String(v);
    }
    s.keyword.value = st.incidents.mark_keyword || "";
    s.dirty = false;
    s.save.disabled = true;
    s.revert.disabled = true;
  }

  function readForm(s) {
    const out = JSON.parse(JSON.stringify(s.loaded));
    for (const [path, inp] of Object.entries(s.inputs)) {
      const v = inp.value.trim();
      if (!/^\d+$/.test(v)) throw new Error(inp.closest("tr").firstChild.textContent + ": a whole number is needed");
      setPath(out, path, Number(v));
    }
    out.incidents.mark_keyword = s.keyword.value.trim();
    return out;
  }

  async function save() {
    const s = state;
    if (!s || !s.loaded) return;
    let body;
    try { body = readForm(s); } catch (err) { toast(err.message, true); return; }
    s.save.disabled = true;
    try {
      const r = await api("PUT", "settings", body);
      if (state !== s) return;
      fillForm(s, r.settings);
      showDB(s, r);
      toast("Settings saved to fbmon.yaml");
    } catch (err) {
      if (state === s) s.save.disabled = false;
      toast("Save: " + err.message, true);
    }
  }

  // ---- Firebird test ----------------------------------------------------------

  async function testFirebird() {
    const s = state;
    if (!s) return;
    s.fbButton.disabled = true;
    s.fbResult.replaceChildren(h("p", { class: "muted" }, "Connecting…"));
    let r;
    try {
      r = await api("POST", "firebird/test");
    } catch (err) {
      toast("Firebird test: " + err.message, true);
      r = { ok: false, error: err.message };
    }
    if (state !== s) return;
    s.fbButton.disabled = false;
    const rows = [];
    if (r.target) rows.push(row("Database", r.target), row("User", r.user));
    rows.push(row("Result", r.ok ? "connected" : "failed: " + r.error, r.ok ? "state-ok" : "state-bad"));
    if (r.server) {
      const v = r.server;
      rows.push(
        row("Server", "Firebird " + v.engine_version + " · ODS " + v.ods + " · dialect " + v.sql_dialect),
        row("Page size", String(v.page_size)),
        row("Forced writes", v.forced_writes ? "on" : "OFF: commits do not wait for the disk",
          v.forced_writes ? "" : "state-bad"),
        row("Authentication", v.auth_method),
        row("Wire encryption", v.wire_encrypted ? "on (" + v.wire_crypt_plugin + ")" : "off"),
        row("Protocol", v.protocol),
        row("Took", v.elapsed_ms + " ms"),
      );
    }
    s.fbResult.replaceChildren(h("table", { class: "plain kv" }, h("tbody", {}, rows)));
  }

  // ---- Docker test ------------------------------------------------------------

  async function testDocker() {
    const s = state;
    if (!s) return;
    s.dkButton.disabled = true;
    s.dkResult.replaceChildren(h("p", { class: "muted" }, "Asking the Docker daemon…"));
    let r;
    try {
      r = await api("POST", "docker/test");
    } catch (err) {
      r = { ok: false, error: err.message };
    }
    if (state !== s) return;
    s.dkButton.disabled = false;
    const rows = [];
    if (r.socket) rows.push(row("Socket", r.socket));
    rows.push(row("Result", r.ok ? "answered: " + r.running + " running containers" : "failed: " + r.error,
      r.ok ? "state-ok" : "state-bad"));
    if (r.firebird_name) {
      const c = r.firebird;
      rows.push(row("Firebird container", c
        ? r.firebird_name + ": " + (c.running ? "running" : "stopped") + " · " + c.image +
          (c.network_mode ? " · network " + c.network_mode : "")
        : r.firebird_name + ": " + r.firebird_error, c && c.running ? "state-ok" : "state-bad"));
    }
    if (r.elapsed_ms !== undefined && r.socket) rows.push(row("Took", r.elapsed_ms + " ms"));
    s.dkResult.replaceChildren(h("table", { class: "plain kv" }, h("tbody", {}, rows)));
  }

  // ---- database ---------------------------------------------------------------

  function showDB(s, r) {
    const db = r.db;
    const rows = [
      row("File", db.path),
      row("Size", fmtBytes(db.size_bytes)),
    ];
    if (!db.compacting) {
      rows.push(row("Free inside the file", fmtBytes(db.free_bytes) +
        (db.size_bytes ? " (" + Math.round(100 * db.free_bytes / db.size_bytes) + "%)" : "")));
      rows.push(row("Auto vacuum", db.auto_vacuum === "incremental"
        ? "incremental: free pages go back to the disk every night"
        : db.auto_vacuum + ": the file never shrinks by itself. Compact once to switch it on.",
      db.auto_vacuum === "incremental" ? "" : "state-warn"));
    }
    rows.push(row("WAL file", fmtBytes(db.wal_bytes)));
    rows.push(row("Disk free", fmtBytes(db.disk_free),
      db.disk_free >= 0 && db.disk_free < db.size_bytes ? "state-bad" : ""));
    if (db.compacting) rows.push(row("Compact", "running… collection and this UI wait until it ends", "state-warn"));
    const lc = r.last_compact;
    if (lc) {
      rows.push(row("Last compact", lc.error
        ? fmtTime(lc.at) + ": failed: " + lc.error
        : fmtTime(lc.at) + " (" + fmtAgo(lc.at) + "): " + fmtBytes(lc.result.before_bytes) + " → " +
          fmtBytes(lc.result.after_bytes) + " in " + (lc.result.took_ms / 1000).toFixed(1) + " s" +
          (lc.result.auto_vacuum_changed ? ", auto vacuum switched on" : ""),
      lc.error ? "state-bad" : "state-ok"));
    }
    s.dbInfo.replaceChildren(h("table", { class: "plain kv" }, h("tbody", {}, rows)));
    s.compact.disabled = db.compacting;
    clearTimeout(s.poll);
    if (db.compacting) s.poll = setTimeout(() => refreshDB(s), 2000);
  }

  async function refreshDB(s) {
    try {
      const r = await api("GET", "settings");
      if (state === s) showDB(s, r);
    } catch (err) {
      if (state !== s) return;
      // While VACUUM holds the database, other calls may time out: try again.
      clearTimeout(s.poll);
      s.poll = setTimeout(() => refreshDB(s), 3000);
    }
  }

  async function compact() {
    const s = state;
    if (!s) return;
    const ok = confirm("Compact the database now?\n\n" +
      "VACUUM rewrites the whole file. Until it ends (seconds to many minutes on a large file) " +
      "fbmon cannot write: collection pauses and this UI stops answering. " +
      "It needs free disk space up to the database's size.\n\n" +
      "Do not run it while you are chasing a hang.");
    if (!ok) return;
    s.compact.disabled = true;
    try {
      await api("POST", "store/compact");
      toast("Compacting started");
    } catch (err) {
      toast("Compact: " + err.message, true);
    }
    if (state === s) refreshDB(s);
  }

  // ---- page -------------------------------------------------------------------

  fbmon.page("settings", {
    async mount(root) {
      const s = {
        inputs: {},
        dirty: false,
        poll: null,
        keyword: h("input", { type: "text", maxlength: 64, size: 16 }),
        save: h("button", { type: "submit", class: "primary", disabled: true }, "Save"),
        revert: h("button", { type: "button", disabled: true }, "Revert"),
        fbButton: h("button", { type: "button" }, "Test connection"),
        fbResult: h("div", {}),
        dkButton: h("button", { type: "button" }, "Test Docker"),
        dkResult: h("div", {}),
        dbInfo: h("div", {}, h("p", { class: "muted" }, "Loading…")),
        compact: h("button", { type: "button", class: "danger" }, "Compact database"),
      };
      state = s;
      s.keyword.addEventListener("input", () => markDirty(s));
      s.revert.addEventListener("click", () => fillForm(s, s.loaded));
      s.fbButton.addEventListener("click", testFirebird);
      s.dkButton.addEventListener("click", testDocker);
      s.compact.addEventListener("click", compact);

      const form = h("form", { class: "settings-form" },
        h("div", { class: "card" },
          h("h2", {}, "Incident thresholds"),
          h("p", { class: "muted" }, "A value over its threshold opens or extends an incident. 0 switches that trigger off. " +
            "New values apply from the next event or probe cycle."),
          h("table", { class: "plain kv" }, h("tbody", {},
            fieldRows(s, FIELDS.incidents, true),
            h("tr", {}, h("th", {}, "Mark keyword"), h("td", {}, s.keyword),
              h("td", { class: "muted" }, "A mark whose text contains it opens an incident; empty = none")))),
        ),
        h("div", { class: "card" },
          h("h2", {}, "Retention"),
          h("p", { class: "muted" }, "Applies at the next nightly cleanup (03:00). Shorter retention frees pages inside the file; " +
            "with incremental auto vacuum they go back to the disk."),
          h("table", { class: "plain kv" }, h("tbody", {}, fieldRows(s, FIELDS.retention, false))),
          h("div", { class: "group settings-actions" }, s.save, s.revert,
            h("span", { class: "muted" }, "Saved to fbmon.yaml; its comments are kept."))),
      );
      form.addEventListener("submit", (ev) => { ev.preventDefault(); save(); });

      root.append(
        h("div", { class: "page-head" }, h("h1", {}, "Settings")),
        form,
        h("div", { class: "card" },
          h("h2", {}, "Firebird connection"),
          h("p", { class: "muted" }, "Opens a new read-only attachment with the firebird section of fbmon.yaml. The password is never shown."),
          s.fbButton, s.fbResult),
        h("div", { class: "card" },
          h("h2", {}, "Docker"),
          h("p", { class: "muted" }, "Asks the Docker daemon through docker.socket and looks up firebird.container."),
          s.dkButton, s.dkResult),
        h("div", { class: "card" },
          h("h2", {}, "Database"),
          s.dbInfo,
          h("p", { class: "state-warn" }, "Compact runs VACUUM: collection and the UI pause until it ends. " +
            "Use it once after an upgrade from before 1.0, or after shortening retention."),
          s.compact),
      );

      try {
        const r = await api("GET", "settings");
        if (state !== s) return;
        fillForm(s, r.settings);
        showDB(s, r);
      } catch (err) {
        if (state !== s) return;
        s.dbInfo.replaceChildren(h("p", { class: "state-bad" }, "Could not load the settings: " + err.message));
        s.save.disabled = true;
      }
    },
    unmount() {
      if (state) clearTimeout(state.poll);
      state = null;
    },
  });
})();
