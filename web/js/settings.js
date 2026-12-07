// Settings page. M3: the Firebird connection test (the rest arrives with M9).
"use strict";

(function () {
  const { h, api, toast } = fbmon;
  let state = null;

  function row(label, value, cls) {
    return h("tr", {}, h("th", {}, label), h("td", cls ? { class: cls } : {}, value));
  }

  async function runTest() {
    const s = state;
    if (!s) return;
    s.button.disabled = true;
    s.result.replaceChildren(h("p", { class: "muted" }, "Connecting…"));
    let r;
    try {
      r = await api("POST", "firebird/test");
    } catch (err) {
      toast("Firebird test: " + err.message, true);
      r = { ok: false, error: err.message };
    }
    if (state !== s) return;
    s.button.disabled = false;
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
    s.result.replaceChildren(h("table", { class: "plain kv" }, h("tbody", {}, rows)));
  }

  fbmon.page("settings", {
    mount(root) {
      state = {
        button: h("button", { type: "button" }, "Test connection"),
        result: h("div", {}),
      };
      state.button.addEventListener("click", runTest);
      root.append(
        h("div", { class: "page-head" }, h("h1", {}, "Settings"),
          h("span", { class: "muted" }, "Thresholds and retention arrive with milestone M9.")),
        h("div", { class: "card" },
          h("h2", {}, "Firebird connection"),
          h("p", { class: "muted" }, "Opens a new read-only attachment with the firebird section of fbmon.yaml. The password is never shown."),
          state.button, state.result));
    },
    unmount() { state = null; },
  });
})();
