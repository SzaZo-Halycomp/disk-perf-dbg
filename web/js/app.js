// fbmon UI shell (M0): polls /api/health and shows the app state.
"use strict";

(function () {
  const el = (id) => document.getElementById(id);

  async function refresh() {
    const pill = el("health");
    try {
      const res = await fetch("api/health", { cache: "no-store" });
      const h = await res.json();
      pill.textContent = h.status === "ok" ? "healthy" : "db: " + h.db;
      pill.className = "pill " + (h.status === "ok" ? "ok" : "bad");
      el("profile").textContent = h.modules.profile;
      el("modules-summary").textContent =
        h.modules.running + " of " + h.modules.registered + " modules running";
      el("version").textContent = "fbmon " + h.version;
    } catch (err) {
      pill.textContent = "offline";
      pill.className = "pill bad";
    }
  }

  refresh();
  setInterval(refresh, 10000);
})();
