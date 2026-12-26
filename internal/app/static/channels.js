/* channels.js -- the intel reports of a channel (channel.html), of the
 * feed (feed.html) and of the workbench's activity.
 *
 * Every 10 seconds, while the page is in view, it asks for the reports
 * posted after the newest shown and puts their cards, drawn by the
 * server, on top. Runs at load and on every page swap that brings a
 * list of reports. The form that gives access shows the name box or the
 * group list for the kind chosen.
 */
(function () {
  "use strict";

  var EVERY = 10000; // ms between two looks
  var MOST = 60;     // reports kept on the page, the server's page of them

  function bindFeed(doc, feed) {
    var url = new URL(feed.getAttribute("data-ch-feed"), location.href);
    var after = +feed.getAttribute("data-ch-after") || 0;
    var pill = doc.querySelector("[data-live-pill]");
    var polling = false;
    if (pill) pill.hidden = false;

    function put(html) {
      var fresh = doc.createElement("template");
      fresh.innerHTML = html;
      var cards = Array.from(fresh.content.querySelectorAll("li[data-id]")).filter(function (li) {
        return !feed.querySelector('li[data-id="' + li.getAttribute("data-id") + '"]');
      });
      if (!cards.length) return;
      var empty = feed.querySelector("[data-ch-empty]");
      if (empty) empty.remove();
      feed.prepend.apply(feed, cards);
      cards.forEach(function (li) {
        after = Math.max(after, +li.getAttribute("data-id"));
        window.esLive.mark(li);
      });
      Array.from(feed.children).slice(MOST).forEach(function (li) { li.remove(); });
    }
    function poll() {
      if (polling || document.visibilityState !== "visible" || !feed.isConnected) return;
      polling = true;
      url.searchParams.set("after", after);
      fetch(url, { credentials: "same-origin" }).then(function (r) {
        return r.status === 200 ? r.text() : "";
      }).then(put).catch(function () { /* the next look tries again */ })
        .then(function () { polling = false; });
    }
    var timer = setInterval(poll, EVERY);
    // Back from another tab: catch up at once.
    doc.addEventListener("visibilitychange", poll);
    doc.addEventListener("evesynapse:content-will-swap", function () {
      clearInterval(timer);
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
