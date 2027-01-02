/* channels.js -- the intel reports of a channel (channel.html), of the
 * feed (feed.html) and of the workbench's activity.
 *
 * Every 10 seconds, while the page is in view, it asks for the reports
 * posted after the newest shown and puts their cards, drawn by the
 * server, where the time they were seen places them. Runs at load and on every page swap that brings a
 * list of reports. The form that gives access shows the name box or the
 * group list for the kind chosen.
 */
(function () {
  "use strict";

  var EVERY = 10000; // ms between two looks
  var MOST = 60;     // reports kept on the page, the server's page of them

  // A card's place in the feed: when it was seen, then its number.
  function placeOf(li) { return li.getAttribute("data-key").split(".").map(Number); }
  function isBefore(a, b) { return a[0] !== b[0] ? a[0] > b[0] : a[1] > b[1]; }

  function bindFeed(doc, feed) {
    var url = new URL(feed.getAttribute("data-ch-feed"), location.href);
    var after = +feed.getAttribute("data-ch-after") || 0;
    var pill = doc.querySelector("[data-live-pill]");
    var request = null;
    var lastCheck = "";
    window.esLive.pill(pill, "pending");

    function put(html) {
      var fresh = doc.createElement("template");
      fresh.innerHTML = html;
      var reports = fresh.content.querySelectorAll("li[data-id]");
      if (!reports.length) throw new Error("Expected intel reports");
      var cards = Array.from(reports).filter(function (li) {
        return !feed.querySelector('li[data-id="' + li.getAttribute("data-id") + '"]');
      });
      if (!cards.length) return;
      var empty = feed.querySelector("[data-ch-empty]");
      if (empty) empty.remove();
      cards.forEach(function (li) {
        var at = placeOf(li);
        feed.insertBefore(li, Array.from(feed.children).find(function (other) { return isBefore(at, placeOf(other)); }) || null);
        after = Math.max(after, +li.getAttribute("data-id"));
        window.esLive.mark(li);
      });
      trim();
    }
    // A full page may have more behind it, as the server's own does, so
    // it links to the next one and nothing is skipped however many came
    // at once.
    function trim() {
      if (feed.children.length < MOST) return;
      Array.from(feed.children).slice(MOST).forEach(function (li) { li.remove(); });
      var nav = doc.querySelector("[data-ch-older]");
      if (!nav) return;
      var link = nav.querySelector("a"), to = new URL(link.href);
      to.searchParams.set("before", feed.lastElementChild.getAttribute("data-key"));
      link.href = to;
      nav.hidden = false;
    }
    function poll() {
      if (request || document.visibilityState !== "visible" || !feed.isConnected) return;
      request = new AbortController();
      var timeout = setTimeout(function () { request.abort(); }, EVERY);
      url.searchParams.set("after", after);
      fetch(url, { credentials: "same-origin", redirect: "error", signal: request.signal })
        .then(function (r) {
          if (r.status === 204) return;
          if (r.status !== 200) throw new Error("Intel refresh failed");
          return r.text().then(put);
        }).then(function () {
          lastCheck = new Date().toLocaleTimeString();
          window.esLive.pill(pill, "live");
          if (pill) pill.removeAttribute("title");
        }).catch(function () {
          window.esLive.pill(pill, "stale");
          if (pill) pill.title = lastCheck ? "Last checked at " + lastCheck : "Could not check for reports";
        }).finally(function () {
          clearTimeout(timeout);
          request = null;
        });
    }
    poll();
    var timer = setInterval(poll, EVERY);
    // Back from another tab: catch up at once.
    doc.addEventListener("visibilitychange", poll);
    doc.addEventListener("evesynapse:content-will-swap", function () {
      clearInterval(timer);
      if (request) request.abort();
      doc.removeEventListener("visibilitychange", poll);
    }, { once: true });
  }

  function init(root) {
    if (!root.querySelector) return;
    var feed = root.querySelector("[data-ch-feed]");
    if (feed && !feed.getAttribute("data-bound")) {
      feed.setAttribute("data-bound", "1");
      bindFeed(root.ownerDocument || root, feed);
    }
    var kind = root.querySelector("[data-ch-kind]");
    if (kind && !kind.getAttribute("data-bound")) {
      kind.setAttribute("data-bound", "1");
      var sync = function () {
        var g = kind.value === "group";
        var name = root.querySelector("[data-ch-name]"), group = root.querySelector("[data-ch-group]");
        if (name) { name.hidden = g; name.querySelector("input").disabled = g; }
        if (group) { group.hidden = !g; group.querySelector("select").disabled = !g; }
      };
      kind.addEventListener("change", sync);
      sync();
    }
  }

  init(document);
  window.EveSynapseContent.onReady(init);
})();
