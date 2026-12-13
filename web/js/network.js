// Network page (ADR 007): what network watch pings, and where each target
// sits on the path out (lan → router → isp → internet). Saved targets on
// top, suggestions (router, traceroute ISP hop, public addresses, devices
// from the neighbour table) below. Nothing is scanned: suggestions come from
// tables the host already has, and the traceroute runs only on request.
"use strict";

(function () {
  const { h, api, toast, fmtTime } = fbmon;
  let state = null;

  const LAYER_HELP = {
    lan: "a device in the network: access point, switch, TV, printer",
    router: "the router (default gateway)",
    isp: "the internet provider's side of the line",
    internet: "a public address on the internet",
  };

  function dirty() {
    state.dirty = true;
    state.save.disabled = false;
  }

  function status(t) {
    if (t.down_since) {
      return h("span", { class: "state-bad", title: "outage (lost rounds in a row); see Events → Network outages" },
        "down since " + fmtTime(t.down_since));
    }
    if (t.loss_pct == null) return h("span", { class: "muted", title: "no ping round in the last 2 minutes (new, or the ping module is off)" }, "no data");
    if (t.loss_pct >= 100) return h("span", { class: "state-bad" }, "not answering");
    const rtt = t.rtt_ms == null ? "" : " · " + (t.rtt_ms < 10 ? t.rtt_ms.toFixed(1) : Math.round(t.rtt_ms)) + " ms";
    if (t.loss_pct > 0) return h("span", { class: "state-warn" }, Math.round(t.loss_pct) + " % lost" + rtt);
    return h("span", { class: "state-ok" }, "answering" + rtt);
  }

  function layerSelect(value) {
    return h("select", { onchange: dirty },
      h("option", { value: "", selected: !value }, "—"),
      state.layers.map((l) => h("option", { value: l, selected: l === value, title: LAYER_HELP[l] || "" }, l)));
  }

  // via lists the names of the other rows; refreshed when a name changes.
  function fillVia(row) {
    const names = state.rows.filter((r) => r !== row).map((r) => r.name.value.trim()).filter(Boolean);
    const cur = row.via.value || row.t.via || "";
    row.via.replaceChildren(h("option", { value: "" }, "—"),
      ...names.map((n) => h("option", { value: n, selected: n === cur }, n)));
    if (cur && !names.includes(cur)) row.via.value = "";
  }

  function makeRow(t) {
    const row = { t };
    row.name = h("input", { type: "text", value: t.name || "", maxlength: 64, size: 22, placeholder: t.addr,
      oninput: () => { dirty(); state.rows.forEach(fillVia); } });
    row.layer = layerSelect(t.layer);
    row.via = h("select", { onchange: dirty, title: "the device this one hangs behind (a TV behind an access point)" });
    row.remove = h("button", { type: "button", class: "link", onclick: () => {
      state.rows = state.rows.filter((r) => r !== row);
      dirty();
      drawTargets();
    } }, "remove");
    return row;
  }

  function drawTargets() {
    const s = state;
    s.rows.forEach(fillVia);
    s.targets.replaceChildren(
      h("thead", {}, h("tr", {}, h("th", {}, "Name"), h("th", {}, "Address"), h("th", {}, "Layer"),
        h("th", {}, "Behind"), h("th", {}, "Now"), h("th", {}, ""))),
      h("tbody", {}, s.rows.length ? s.rows.map((r) => h("tr", {},
        h("td", {}, r.name), h("td", {}, r.t.addr), h("td", {}, r.layer), h("td", {}, r.via),
        h("td", {}, r.t.added ? h("span", { class: "muted" }, "new: save") : status(r.t)), h("td", {}, r.remove)))
        : h("tr", {}, h("td", { colspan: 6, class: "muted" }, "Nothing is pinged yet: add the router and a public address below."))));
  }

  function add(t) {
    const s = state;
    if (s.rows.some((r) => r.t.addr === t.addr)) return toast(t.addr + " is already in the list", true);
    s.rows.push(makeRow({ ...t, added: true }));
    s.offered = s.offered.filter((x) => x.addr !== t.addr);
    dirty();
    drawTargets();
    drawSuggestions();
  }

  function drawSuggestions() {
    const s = state;
    const src = { route: "default route", trace: "traceroute", neighbour: "seen on the network", default: "public" };
    s.suggestions.replaceChildren(
      h("thead", {}, h("tr", {}, h("th", {}, "Address"), h("th", {}, "Layer"), h("th", {}, "Found by"),
        h("th", {}, "MAC"), h("th", {}, ""))),
      h("tbody", {}, s.offered.map((x) => h("tr", {},
        h("td", {}, x.addr + (x.name ? " (" + x.name + ")" : "")), h("td", {}, x.layer || ""), h("td", { class: "muted" }, src[x.source] || x.source),
        h("td", { class: "muted" }, x.mac || ""),
        h("td", {}, h("button", { type: "button", onclick: () => add({ addr: x.addr, name: x.name || "", layer: x.layer || "" }) }, "Add"))))));
  }

  function drawPath(ans) {
    const parts = [];
    if (ans.route) parts.push("This machine (" + ans.route.iface + ") → router " + ans.route.gateway);
    else if (ans.route_err) parts.push("No default route: " + ans.route_err);
    if (ans.hops && ans.hops.length) {
      parts.push("Traceroute to 1.1.1.1: " + ans.hops.map((x) => x || "*").join(" → "));
    } else if (ans.trace_err) {
      parts.push("Traceroute: " + ans.trace_err);
    } else {
      parts.push("Press “Find ISP hop” to trace the path to the internet (a few seconds).");
    }
    state.path.replaceChildren(...parts.map((p) => h("div", {}, p)));
  }

  function render(ans) {
    const s = state;
    s.layers = ans.layers;
    s.rows = ans.targets.map(makeRow);
    s.offered = ans.suggestions;
    drawTargets();
    drawSuggestions();
    drawPath(ans);
    s.dirty = false;
    s.save.disabled = true;
  }

  async function load() {
    if (state && state.dirty && !confirm("Drop the unsaved changes?")) return;
    try {
      const ans = await api("GET", "network");
      if (state) render(ans);
    } catch (err) {
      toast("Network: " + err.message, true);
    }
  }

  async function discover() {
    const s = state;
    s.find.disabled = true;
    s.find.textContent = "Tracing…";
    try {
      const ans = await api("POST", "network/discover");
      if (state !== s) return;
      // keep unsaved edits: only the path and the suggestions change
      const have = new Set(s.rows.map((r) => r.t.addr));
      s.offered = ans.suggestions.filter((x) => !have.has(x.addr));
      drawSuggestions();
      drawPath(ans);
      toast(ans.suggestions.some((x) => x.source === "trace") ? "ISP hop found" : "No ISP hop answered", !ans.suggestions.some((x) => x.source === "trace"));
    } catch (err) {
      toast("Traceroute: " + err.message, true);
    } finally {
      s.find.disabled = false;
      s.find.textContent = "Find ISP hop";
    }
  }

  async function save() {
    const s = state;
    const targets = s.rows.map((r) => {
      const t = { addr: r.t.addr };
      const name = r.name.value.trim();
      if (name) t.name = name;
      if (r.layer.value) t.layer = r.layer.value;
      if (r.via.value) t.via = r.via.value;
      return t;
    });
    s.save.disabled = true;
    try {
      const ans = await api("PUT", "network", { targets });
      toast("Saved: " + targets.length + " target" + (targets.length === 1 ? "" : "s"));
      if (state === s) render(ans);
    } catch (err) {
      toast("Save: " + err.message, true);
      s.save.disabled = false;
    }
  }

  function addTyped() {
    const v = state.addr.value.trim();
    if (!v) return;
    add({ addr: v, name: "", layer: "" });
    state.addr.value = "";
  }

  fbmon.page("network", {
    mount(root) {
      state = { rows: [], offered: [], layers: [], dirty: false,
        targets: h("table", { class: "plain" }), suggestions: h("table", { class: "plain" }),
        path: h("div", { class: "muted" }),
        addr: h("input", { type: "text", size: 24, placeholder: "address or host name",
          onkeydown: (e) => { if (e.key === "Enter") addTyped(); } }),
        save: h("button", { type: "button", disabled: true }, "Save"),
        find: h("button", { type: "button" }, "Find ISP hop") };
      state.save.addEventListener("click", save);
      state.find.addEventListener("click", discover);
      root.append(
        h("div", { class: "page-head" }, h("h1", {}, "Network"), h("span", { class: "spacer" }),
          h("button", { type: "button", onclick: load }, "Refresh"), state.save),
        h("div", { class: "card" },
          h("p", {}, "Network watch pings these targets every round. Give each one a layer, where it sits on the way " +
            "out: a device in the network (lan), the router, the internet provider (isp), the internet. When something " +
            "breaks, the targets that stop answering show which part failed. “Behind” ties a device to the box it " +
            "hangs behind (a TV behind an access point). Pick devices that are always on: phones and laptops " +
            "sleep and skip pings."),
          h("p", { class: "muted" }, "Saved in fbmon.yaml (modules.ping.targets). The ping module uses the list from its next round."),
          state.targets),
        h("div", { class: "card" },
          h("div", { class: "page-head" }, h("h2", {}, "Add"), h("span", { class: "spacer" }), state.find),
          state.path,
          h("p", {}, state.addr, " ", h("button", { type: "button", onclick: addTyped }, "Add")),
          state.suggestions));
      load();
    },
    unmount() { state = null; },
  });
})();
