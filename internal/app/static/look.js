// The quick look (look.html, look.go): in a console marked data-look, a link
// to a pilot, corporation, alliance, item or killmail opens it in the
// inspector instead of leaving the page. The address names it (?look=), so
// Back closes it again and a copied address opens it.
// Loaded on the pages that have one (base.html).
(function () {
  "use strict";
  var own = [
    [/^\/(?:pilot|character)\/\?character=(\d+)$/, "pilot"],
    [/^\/corporation\/\?corporation=(\d+)$/, "corporation"],
    [/^\/alliance\/\?alliance=(\d+)$/, "alliance"],
    [/^\/items\/type\/(\d+)\/$/, "item"],
    [/^\/intel\/kill\/(\d+)\/$/, "kill"]
  ];
  function keyOf(href) {
    for (var i = 0; i < own.length; i++) {
      var m = own[i][0].exec(href);
      if (m) return own[i][1] + "-" + m[1];
    }
    return "";
  }
  // The link an event is on, when a plain click on it is ours to answer.
  function linkOf(e) {
    var a = e.target.closest && e.target.closest("[data-look] a[href]");
    if (!a || a.target || a.hasAttribute("download") || a.hasAttribute("data-look-page")) return null;
    return a;
  }

  var asked = 0, opener = null, listScroll = 0;
  function named() { return new URL(window.location.href).searchParams.get("look"); }
  function address(key) {
    var u = new URL(window.location.href);
    if (key) u.searchParams.set("look", key);
    else u.searchParams.delete("look");
    return u.pathname + u.search;
  }
  // Every link to what is open is marked, and the row that is about it: a
  // row's own link, or the first one in it.
  function mark(con, key) {
    con.querySelectorAll(".l-pane--main tr.on").forEach(function (row) { row.classList.remove("on"); });
    con.querySelectorAll(".l-pane--main a[href]").forEach(function (a) {
      var href = a.getAttribute("href"), its = keyOf(href), row = a.closest("tr");
      if (!its) return;
      if (its !== key) return a.removeAttribute("aria-current");
      a.setAttribute("aria-current", "true");
      if (row && (row.dataset.sel === href || row.querySelector("a[href]") === a)) row.classList.add("on");
    });
  }
  // The inspector takes its room from the list, so what was clicked may
  // move: the page scrolls with it.
  function keepPlace(el, change) {
    var was = el && el.getBoundingClientRect().top;
    change();
    if (el && el.getClientRects().length) window.scrollBy(0, el.getBoundingClientRect().top - was);
  }

  function open(con, a, key) {
    var now = ++asked, insp = con.querySelector(".l-pane--insp"), bar = insp.querySelector(".l-pane-bar");
    if (!insp.contains(a)) { opener = a; listScroll = window.scrollY; }
    window.EveSynapseContent.stepTo(address(key));
    mark(con, key);
    function put(html) {
      while (bar.nextSibling) bar.nextSibling.remove();
      bar.insertAdjacentHTML("afterend", html);
    }
    keepPlace(insp.contains(a) ? null : a, function () {
      if (!insp.contains(a)) put('<p class="l-note" role="status"><span class="loading-pulse"></span> Loading…</p>');
      con.setAttribute("data-depth", "2");
    });
    if (window.EveSynapseContent.panes(con) === 1) con.scrollIntoView();
    // Closed, gone back from or asked for something else since: no answer counts.
    function wanted() { return now === asked && document.contains(insp) && named() === key; }
    fetch("/look/" + key, { credentials: "same-origin" }).then(function (r) {
      return r.ok ? r.text() : Promise.reject(r.status);
    }).then(function (html) {
      if (!wanted()) return;
      put(html);
      insp.scrollTop = 0;
      var shut = insp.querySelector(window.EveSynapseContent.panes(con) === 1 ? ".l-back" : ".l-close");
      if (shut) shut.focus({ preventScroll: true });
      // At the page's end the footer has pushed the inspector's top away.
      if (window.EveSynapseContent.panes(con) > 1) insp.scrollIntoView({ block: "nearest" });
      document.dispatchEvent(new CustomEvent("evesynapse:content-ready", { detail: { root: insp } }));
    }).catch(function () {
      if (wanted()) window.location.href = a.href;
    });
  }
  function shut(con) {
    asked++;
    var one = window.EveSynapseContent.panes(con) === 1, back = document.contains(opener) ? opener : null;
    window.EveSynapseContent.stepTo(address(""));
    mark(con, "");
    keepPlace(one ? null : back, function () { con.setAttribute("data-depth", "1"); });
    if (one) window.scrollTo(0, listScroll);
    if (back) back.focus({ preventScroll: true });
    opener = null;
  }

  document.addEventListener("click", function (e) {
    if (e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return; // a new tab is a plain link
    var a = linkOf(e);
    if (!a) return;
    var con = a.closest("[data-look]"), key = keyOf(a.getAttribute("href"));
    if (a.matches(".l-pane--insp > .l-pane-bar > a, .l-scrim")) shut(con);
    else if (key) open(con, a, key);
    else return;
    e.preventDefault();
  }, true);

  // A click does not go to the link's own page, so pointing at it fetches
  // nothing ahead (swap.js).
  function hush(e) {
    var a = linkOf(e);
    if (a && keyOf(a.getAttribute("href"))) e.stopPropagation();
  }
  document.addEventListener("mouseover", hush, true);
  document.addEventListener("focusin", hush, true);

  function wire(root) {
    var con = root.querySelector("[data-look]");
    if (con) mark(con, named());
  }
  window.EveSynapseContent.onReady(wire);
  wire(document);
})();
