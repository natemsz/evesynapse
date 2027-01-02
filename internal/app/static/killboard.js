// Killboard live feed: opens an EventSource to /intel/kills/stream
// (carrying the page's scope and filters, if any) and slots each kill that
// arrives after load into the list by kill time, as the row the
// server rendered for it. The list never grows past the page size: rows
// past 40 drop off the bottom. A kill that lands unpriced shows
// "pricing…" until its price event fills the value in. Only the
// first page is live; an older page (?before=) or a date jump stays
// as it is.
//
// New kills stay highlighted until they are seen: a row fades back
// to normal a few seconds after it is on screen in a visible tab.
// The newest kill seen is remembered per scope in localStorage, so
// coming back to the page highlights the kills that arrived while
// you were away. Only the newest few are highlighted at once, so a
// long absence or a busy hour never paints the whole list. The
// "Live" pill says whether the stream is open.
// The headline figures and the leaders rail refresh from the
// stream's stats events, about once a minute.
// The server-rendered first paint is untouched; without script the
// page is the list it always was.
(function () {
  "use strict";
  if (window.esKillboardLive) return;
  window.esKillboardLive = true;

  var PAGE_SIZE = 40; // killPageSize in killboard.go
  var SEEN_PREFIX = "kb-seen:";

  // --- Seen tracking ---------------------------------------------

  function rowID(row) {
    return +row.getAttribute("data-kill-id") || 0;
  }
  // One record of the newest kill seen per scope.
  var feed = window.esLive.seen(function () { return SEEN_PREFIX + streamURLFor(); }, rowID, 5);

  // --- Rows --------------------------------------------------------

  function killTime(row) {
    var t = row.querySelector("time[datetime]");
    return t ? Date.parse(t.getAttribute("datetime")) || 0 : 0;
  }

  // addKill slots a streamed kill into the list by kill time, newest
  // first, the order the server renders. A kill older than every
  // row on a full page is not news here and is skipped.
  function addKill(ev) {
    var list = document.querySelector(".kb-list");
    if (!list || !ev || !ev.id) return;
    if (list.querySelector('[data-kill-id="' + ev.id + '"]')) return;
    var at = Date.parse(ev.time) || 0;
    var rows = list.querySelectorAll("li.kb-kill");
    var before = null;
    for (var i = 0; i < rows.length; i++) {
      var t = killTime(rows[i]);
      if (at > t || (at === t && ev.id > rowID(rows[i]))) {
        before = rows[i];
        break;
      }
    }
    if (!before && rows.length >= PAGE_SIZE) return;
    var empty = list.querySelector("li.prose");
    if (empty) empty.remove();
    var holder = document.createElement("div");
    holder.innerHTML = ev.html;
    var row = holder.firstElementChild;
    if (before) before.before(row);
    else list.append(row);
    rows = list.querySelectorAll("li.kb-kill");
    feed.arrived(row, rows);
    for (var j = PAGE_SIZE; j < rows.length; j++) {
      window.esLive.drop(rows[j]);
      rows[j].remove();
    }
  }

  function setKillPrice(ev) {
    var row = document.querySelector('[data-kill-id="' + ev.id + '"]');
    if (!row) return;
    var cell = row.querySelector(".kb-kill-value");
    if (!cell) return;
    if (ev.value) {
      cell.textContent = ev.value;
      if (ev.big) row.classList.add("big");
    } else {
      cell.innerHTML = '<span class="muted">pricing…</span>';
    }
  }

  // setStats swaps in the board's headline band and leaders rail
  // from a stats event, rendered by the server through the page's
  // own defines. A figure that changed flashes once.
  function setStats(ev) {
    [["kb-stats", ev.stats], ["kb-side", ev.side]].forEach(function (pair) {
      var old = document.querySelector("." + pair[0]);
      if (!old || !pair[1]) return;
      var holder = document.createElement("div");
      holder.innerHTML = pair[1];
      var next = holder.firstElementChild;
      if (!next || next.outerHTML === old.outerHTML) return;
      var was = old.querySelectorAll(".l-stat-value");
      next.querySelectorAll(".l-stat-value").forEach(function (v, i) {
        if (!was[i] || was[i].textContent !== v.textContent) window.esLive.flash(v);
      });
      old.replaceWith(next);
    });
  }

  function streamURLFor() {
    var params = new URLSearchParams(location.search);
    var out = new URLSearchParams();
    ["fight", "system", "region", "ship", "character", "corporation", "alliance"].forEach(function (k) {
      var v = params.get(k);
      if (v) out.set(k, v);
    });
    ["big", "solo"].forEach(function (k) {
      if (params.get(k) === "1") out.set(k, "1");
    });
    // The filters (killboard_filter.go) narrow the stream the same
    // way they narrow the page.
    ["sec", "class", "fleet", "value", "side"].forEach(function (k) {
      var v = params.get(k);
      if (v) out.set(k, v);
    });
    var q = out.toString();
    return "/intel/kills/stream" + (q ? "?" + q : "");
  }

  window.esLive.page(function () {
    var list = document.querySelector(".kb-list");
    if (!list || /[?&](before|date)=/.test(location.search)) return null;
    feed.opened(list, list.querySelectorAll("li.kb-kill"));
    return {
      url: streamURLFor(),
      pill: document.querySelectorAll("[data-live-pill]"),
      on: { kill: addKill, "kill-price": setKillPrice, stats: setStats }
    };
  });
})();
