// The intel workbench's list pane (intel_workbench.html): the threads'
// live poll, a thread's report opened in place beside them, and the map
// that follows. The page works without this file: every entry is a plain
// link to the same page with that report open.
(function () {
  "use strict";

  // --- Seen threads ---
  // Which report of each thread this browser has opened: a thread
  // whose newest report was viewed stops pinging. A per-browser
  // convenience; without storage every recent thread pings.
  var SEEN_KEY = "evesynapse.intel.seen";
  function readSeen() {
    try { return JSON.parse(window.localStorage.getItem(SEEN_KEY) || "{}") || {}; } catch (e) { return {}; }
  }
  function markSeen(thread, report) {
    var s = readSeen();
    s[thread] = report;
    var keys = Object.keys(s);
    // Bounded: the oldest threads leave first (ids grow).
    if (keys.length > 300) keys.sort(function (a, b) { return a - b; }).slice(0, keys.length - 300).forEach(function (k) { delete s[k]; });
    try { window.localStorage.setItem(SEEN_KEY, JSON.stringify(s)); } catch (e) { /* private mode */ }
  }

  // shouldPing is whether a thread's newest report still pings: it
  // is recent and this browser has not opened it.
  function shouldPing(row, seen, nowSec, recentSec) {
    return nowSec - row.at < recentSec && seen[row.id] !== row.report;
  }

  function rowOf(a) {
    return { id: +a.getAttribute("data-thread"), report: +a.getAttribute("data-report"),
      sys: +a.getAttribute("data-sys"), at: +a.getAttribute("data-at") };
  }

  // --- The dashboard ---
  function bind(root, wbd) {
    var doc = root.ownerDocument || root;
    var list = wbd.querySelector("[data-wbd-list]");
    function entries() { return list ? Array.from(list.querySelectorAll("a[data-thread]")) : []; }
    var mapEl = wbd.querySelector("[data-map]");
    var url = wbd.getAttribute("data-wbd-threads-url");
    var recent = +wbd.getAttribute("data-wbd-recent") || 1800;

    // The tab keeps the view, and a link followed in it carries it on
    // (app.js). The server's own links name it for a page without scripts;
    // here they need not, so one opened in a new tab starts on everything.
    var kept = false;
    try {
      window.sessionStorage.setItem("evesynapse-workbench-view", wbd.getAttribute("data-wbd-view") || "");
      kept = true;
    } catch (e) { /* no storage: the links keep it */ }
    function unscope(el) {
      // A row's data-sel is its link's address, and stays so.
      if (kept) ["href", "data-sel"].forEach(function (attr) {
        el.querySelectorAll("[" + attr + '^="/intel/workbench/"]').forEach(function (to) {
          var bare = new URL(to.getAttribute(attr), location.href);
          bare.searchParams.delete("channel");
          bare.searchParams.delete("system");
          to.setAttribute(attr, bare.pathname + bare.search + bare.hash);
        });
      });
    }
    unscope(wbd);

    // The map takes events once it has mounted; until then they wait.
    var queued = [];
    function toMap(name, detailObj) {
      if (!mapEl) return;
      if (mapEl.getAttribute("data-map-ready")) {
        mapEl.dispatchEvent(new CustomEvent(name, { detail: detailObj }));
      } else {
        queued.push([name, detailObj]);
      }
    }
    if (mapEl) {
      mapEl.addEventListener("evesynapse:map-ready", function () {
        queued.splice(0).forEach(function (q) { mapEl.dispatchEvent(new CustomEvent(q[0], { detail: q[1] })); });
      });
    }
    // Every thread on the list marks its system on the map.
    function markAll() {
      toMap("evesynapse:map-marks", { systems: entries().map(function (a) { return rowOf(a).sys; }) });
    }
    function ping(r, fresh) {
      toMap("evesynapse:map-ping", { system: r.sys, id: r.id, at: r.at, recent: recent, fresh: fresh });
    }

    // First paint: the recent, unopened threads breathe on the map, and
    // the map opens on the open report's thread, else the newest.
    var seen = readSeen(), nowSec = Date.now() / 1000;
    entries().forEach(function (a) {
      var r = rowOf(a);
      if (shouldPing(r, seen, nowSec, recent)) ping(r, false);
    });
    var openThread = 0;
    var first = entries().find(function (a) { return a.classList.contains("on"); });
    if (first) openThread = rowOf(first).id;
    if (first || entries()[0]) toMap("evesynapse:map-focus", { system: rowOf(first || entries()[0]).sys });
    markAll();

    // --- A thread, in place ---
    // Beside the list only the thread's report and its inspector are
    // loaded: the list, the map and the log stay put. The address
    // follows (it is the report's own page), replaced rather than pushed,
    // so Back leaves the workbench as it came. On a phone the report is a
    // screen of its own, and the link goes there (swap.js).
    var opening = 0;
    function markOpen() {
      entries().forEach(function (a) { a.classList.toggle("on", rowOf(a).id === openThread); });
    }
    function viewed(r) {
      markSeen(r.id, r.report);
      toMap("evesynapse:map-viewed", { id: r.id });
      toMap("evesynapse:map-focus", { system: r.sys });
    }
    function open(href, r) {
      var n = ++opening, panes = wbd.querySelector(".l-panes"), main = panes.querySelector("[data-wbd-main]");
      main.setAttribute("aria-busy", "true");
      openThread = r.id;
      markOpen();
      viewed(r);
      window.EveSynapseContent.keepScroll(href);
      var report = new URL(href, location.href);
      report.pathname += "report";
      fetch(report, { credentials: "same-origin" }).then(function (resp) {
        return resp.ok ? resp.text() : Promise.reject(resp.status);
      }).then(function (html) {
        if (n !== opening || !main.isConnected) return;
        panes.querySelectorAll("[data-wbd-main], [data-wbd-insp], .l-scrim").forEach(function (old) { old.remove(); });
        panes.insertAdjacentHTML("beforeend", html);
        unscope(panes);
        wbd.setAttribute("data-depth", "1");
        var clear = root.querySelector('.wbd-only [name="report"]'); // Clear stays on the open report
        if (clear) clear.value = r.report;
        panes.querySelectorAll("[data-wbd-main], [data-wbd-insp]").forEach(function (pane) {
          doc.dispatchEvent(new CustomEvent("evesynapse:content-ready", { detail: { root: pane } }));
        });
        if (wbd.getBoundingClientRect().top < 0) wbd.scrollIntoView({ block: "start" });
      }).catch(function () {
        // A failed fetch falls back to the plain page load.
        if (n === opening) location.href = href;
      });
    }
    wbd.addEventListener("click", function (e) {
      var a = e.target.closest && e.target.closest("a[data-thread]");
      if (!a || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return; // a new tab is a plain link
      if (window.EveSynapseContent.panes(wbd) === 1) return;
      e.preventDefault();
      open(a.getAttribute("href"), rowOf(a));
    }, true);
    // Such a click loads the report alone, so hovering an entry need not
    // fetch its page ahead (swap.js).
    function hush(e) {
      if (e.target.closest && e.target.closest("a[data-thread]") && window.EveSynapseContent.panes(wbd) > 1) e.stopPropagation();
    }
    wbd.addEventListener("mouseover", hush, true);
    wbd.addEventListener("focusin", hush, true);
    // The report open on arrival counts as viewed, where it shows.
    if (first && (wbd.getAttribute("data-depth") !== "0" || window.EveSynapseContent.panes(wbd) > 1)) viewed(rowOf(first));

    // --- The live poll ---
    var polling = false;
    function poll() {
      if (polling || document.visibilityState !== "visible" || !wbd.isConnected || !url) return;
      polling = true;
      fetch(url, { credentials: "same-origin" }).then(function (r) {
        return r.ok ? r.text() : Promise.reject(r.status);
      }).then(function (html) {
        if (!list) return;
        var had = {}, seenNow = readSeen(), now = Date.now() / 1000;
        entries().forEach(function (a) { var r = rowOf(a); had[r.id] = r.report; });
        var focused = list.contains(doc.activeElement) && rowOf(doc.activeElement.closest("a[data-thread]") || doc.activeElement).id;
        list.innerHTML = html;
        unscope(list);
        entries().forEach(function (a) {
          var r = rowOf(a);
          if (r.id === focused) a.focus({ preventScroll: true });
          if (had[r.id] === r.report) return;
          a.classList.add("new");
          if (shouldPing(r, seenNow, now, recent)) ping(r, true);
        });
        markOpen();
        markAll();
      }).catch(function () { /* the next poll tries again */ })
        .then(function () { polling = false; });
    }
    var timer = setInterval(poll, 10000);
    function onVisible() { if (document.visibilityState === "visible") poll(); }
    doc.addEventListener("visibilitychange", onVisible);
    doc.addEventListener("evesynapse:content-will-swap", function stop() {
      clearInterval(timer);
      doc.removeEventListener("visibilitychange", onVisible);
      doc.removeEventListener("evesynapse:content-will-swap", stop);
    });
  }

  function init(root) {
    var wbd = root.querySelector && root.querySelector("[data-wbd]");
    if (!wbd || wbd.getAttribute("data-bound")) return;
    wbd.setAttribute("data-bound", "1");
    bind(root, wbd);
  }

  if (typeof window !== "undefined" && typeof document !== "undefined") {
    init(document);
    window.EveSynapseContent.onReady(init);
  }

  // Exposed for the node tests only (jstest/dashboard.test.js).
  if (typeof module !== "undefined" && module.exports) {
    module.exports = { shouldPing: shouldPing };
  }
})();
