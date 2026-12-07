// Runs page: start a run (name, notes, profile), stop the active run, list
// past runs with a link to their time range on the timeline.
"use strict";

(function () {
  const { h, api, toast, fmtTime } = fbmon;
  let state = null;

  function duration(ms) {
    const s = Math.round(ms / 1000);
    if (s < 60) return s + " s";
    if (s < 3600) return Math.round(s / 60) + " min";
    return (s / 3600).toFixed(1) + " h";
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
    renderForm();
    if (!runs.length) {
      s.list.replaceChildren(h("p", { class: "muted" }, "No runs yet."));
      return;
    }
    const now = Date.now();
    s.list.replaceChildren(h("table", { class: "plain" },
      h("thead", {}, h("tr", {}, ["Name", "Started", "Duration", "Profile", "Notes", ""].map((t) => h("th", {}, t)))),
      h("tbody", {}, runs.map((r) => h("tr", {},
        h("td", {}, r.name, r.ended_at ? null : h("span", { class: "pill warn", style: "margin-left:8px" }, "active")),
        h("td", { class: "num" }, fmtTime(r.started_at)),
        h("td", { class: "num" }, duration((r.ended_at || now) - r.started_at)),
        h("td", {}, r.profile),
        h("td", { class: "muted" }, r.notes || ""),
        h("td", {}, h("button", { type: "button", onclick: () =>
          fbmon.go("timeline", { from: r.started_at, to: r.ended_at || now }) }, "timeline")),
      ))),
    ));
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
      state = { form: h("div", { class: "card" }), list: h("div", { class: "card" }) };
      root.append(h("div", { class: "page-head" }, h("h1", {}, "Runs")), state.form, state.list);
      state.off = fbmon.onStatus(() => renderForm());
      load();
    },
    unmount() {
      if (state) state.off();
      state = null;
    },
  });
})();
