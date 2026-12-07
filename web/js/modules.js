// Modules page: each module's enabled switch (saved to fbmon.yaml and
// applied live), availability and reason, last collect, last error, intervals.
"use strict";

(function () {
  const { h, api, toast, fmtAgo } = fbmon;
  let state = null;

  function stateCell(m) {
    if (!m.enabled) return h("span", { class: "state-off" }, "off");
    if (m.running) return h("span", { class: "state-ok" }, "running");
    if (!m.available) return h("span", { class: "state-bad" }, "not available: " + (m.reason || "unknown"));
    return h("span", { class: "state-off" }, "stopped");
  }

  async function toggle(m, enabled, input) {
    input.disabled = true;
    try {
      await api("PUT", "modules/" + encodeURIComponent(m.name), { enabled });
      toast(m.name + (enabled ? " enabled" : " disabled"));
    } catch (err) {
      toast(m.name + ": " + err.message, true);
    }
    load();
  }

  async function load() {
    const s = state;
    if (!s) return;
    let mods;
    try {
      mods = await api("GET", "modules");
    } catch (err) {
      toast("Modules: " + err.message, true);
      return;
    }
    if (state !== s) return;
    if (!mods.length) {
      s.body.replaceChildren(h("p", { class: "muted" }, "No modules in this build."));
      return;
    }
    s.body.replaceChildren(h("table", { class: "plain" },
      h("thead", {}, h("tr", {}, ["On", "Module", "State", "Last collect", "Last error", "Intervals"].map((t) => h("th", {}, t)))),
      h("tbody", {}, mods.map((m) => {
        const cb = h("input", { type: "checkbox", checked: m.enabled, title: "Saved to fbmon.yaml" });
        cb.addEventListener("change", () => toggle(m, cb.checked, cb));
        return h("tr", {},
          h("td", {}, cb),
          h("td", {}, h("strong", {}, m.name), h("span", { class: "muted" }, " · " + m.group),
            h("div", { class: "muted" }, m.info.title + (m.info.description ? ": " + m.info.description : ""))),
          h("td", {}, stateCell(m)),
          h("td", { class: "num" }, m.info.streaming ? "streaming" : fmtAgo(m.last_ok)),
          h("td", { class: "state-bad" }, m.last_error || ""),
          h("td", { class: "num muted" }, m.info.streaming ? "–" : "light " + m.light + " · detailed " + m.detailed),
        );
      })),
    ));
  }

  fbmon.page("modules", {
    mount(root) {
      state = { body: h("div", { class: "card" }) };
      root.append(h("div", { class: "page-head" }, h("h1", {}, "Modules"),
        h("span", { class: "muted" }, "Switches are saved to fbmon.yaml and applied at once.")), state.body);
      load();
      state.timer = setInterval(load, 10000);
    },
    unmount() {
      if (state) clearInterval(state.timer);
      state = null;
    },
  });
})();
