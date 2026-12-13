// Disks page (ADR 005): which disks fbmon watches, by stable ID. A disk
// keeps its name, and its history, when its sdX changes; a watched disk
// that is gone is shown as missing; a new disk waits here until ticked.
"use strict";

(function () {
  const { h, api, toast } = fbmon;
  let state = null;

  function size(gb) {
    if (!gb) return "–";
    return gb >= 1000 ? (gb / 1000).toFixed(1) + " TB" : gb.toFixed(0) + " GB";
  }

  function status(d) {
    if (d.watched && !d.present) return h("span", { class: "state-bad", title: "watched, but not on the host now (unplugged, or failed)" }, "missing");
    if (!d.watched) return h("span", { class: "muted", title: "on the host, not watched: tick it to watch it" }, "not watched");
    return h("span", { class: "state-ok" }, "watched");
  }

  function render(ans) {
    const s = state;
    s.rows = ans.disks.map((d) => ({
      d,
      tick: h("input", { type: "checkbox", checked: d.watched, onchange: () => { s.dirty = true; s.save.disabled = false; } }),
      name: h("input", { type: "text", class: "disk-name", value: d.name, maxlength: 64, size: 36,
        oninput: () => { s.dirty = true; s.save.disabled = false; } }),
    }));
    const kind = (d) => (d.rotational === 1 ? "HDD" : d.rotational === 0 ? "SSD" : "");
    s.table.replaceChildren(
      h("thead", {}, h("tr", {}, h("th", {}, "Watch"), h("th", {}, "Name"), h("th", {}, "Status"), h("th", {}, "Device now"),
        h("th", {}, "Model"), h("th", {}, "Serial"), h("th", { class: "n" }, "Size"), h("th", {}, "Type"), h("th", {}, "Pool"),
        h("th", {}, "ID"))),
      h("tbody", {}, s.rows.map(({ d, tick, name }) => h("tr", { class: d.present ? "" : "muted" },
        h("td", {}, tick), h("td", {}, name), h("td", {}, status(d)), h("td", {}, d.dev || "–"), h("td", {}, d.model || ""),
        h("td", {}, d.serial || ""), h("td", { class: "n nowrap" }, size(d.size_gb)), h("td", {}, kind(d)), h("td", {}, d.pool || ""),
        h("td", { class: "muted", title: (d.ids || []).join("\n") }, d.id)))));
    s.info.replaceChildren(ans.saved
      ? "Device nodes from " + ans.dev_dir + ". The choice is saved in fbmon.yaml (disks.watch)."
      : "No choice saved yet: the first collection saves every disk found.");
    s.dirty = false;
    s.save.disabled = true;
  }

  async function load() {
    try {
      const ans = await api("GET", "disks");
      if (state) render(ans);
    } catch (err) {
      toast("Disks: " + err.message, true);
    }
  }

  async function save() {
    const s = state;
    const watch = s.rows.filter((r) => r.tick.checked).map((r) => ({ id: r.d.id, name: r.name.value.trim() }));
    s.save.disabled = true;
    try {
      const ans = await api("PUT", "disks", { watch });
      toast("Saved: " + watch.length + " disk" + (watch.length === 1 ? "" : "s") + " watched");
      if (state === s) render(ans);
    } catch (err) {
      toast("Save: " + err.message, true);
      s.save.disabled = false;
    }
  }

  fbmon.page("disks", {
    mount(root) {
      state = { rows: [], table: h("table", { class: "plain" }), info: h("p", { class: "muted" }),
        save: h("button", { type: "button", disabled: true }, "Save") };
      state.save.addEventListener("click", save);
      root.append(
        h("div", { class: "page-head" }, h("h1", {}, "Disks"), h("span", { class: "spacer" }),
          h("button", { type: "button", onclick: load }, "Refresh"), state.save),
        h("div", { class: "card" },
          h("p", {}, "fbmon watches disks by their ID (model and serial), not by sda, sdb…: those names move when a disk " +
            "is added or removed. Charts and reports use the name you give. The disks and SMART modules read only the " +
            "ticked disks; SMART does not wake a disk in standby."),
          state.info, state.table));
      load();
    },
    unmount() { state = null; },
  });
})();
