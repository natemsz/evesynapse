// Contract search page behavior: the specialized-specs
// drawer slot, region chips, buyout cap chips, slider pairs,
// ISK input hints and the results inspector (copy buttons are
// app.js's [data-copy]). Plain form semantics underneath throughout:
// every control is a real form field, and everything the JS
// arranges still submits through the one search form.
(function () {
  "use strict";
  // fetchRollCatalog reads a catalog file once per address for the
  // page's life (swaps reuse it); a failed read resolves empty.
  var rollCatalogFetches = {};
  function fetchRollCatalog(src) {
    if (!src) return Promise.resolve([]);
    if (!rollCatalogFetches[src]) {
      rollCatalogFetches[src] = fetch(src, { credentials: "same-origin" }).then(function (r) {
        return r.ok ? r.json() : [];
      }).catch(function () { delete rollCatalogFetches[src]; return []; });
    }
    return rollCatalogFetches[src];
  }


  // ---- page wiring ---------------------------------------------------
  // Everything below binds to the search page's DOM. An
  // in-page swap replaces that DOM without re-running this
  // script, so the wiring re-runs when the shell announces
  // swapped-in content; the form-identity guard (the same
  // pattern pi.js boots with) keeps a repeat call for the
  // same DOM a no-op, and a page without the search form
  // (the contract detail page loads this script too) wires
  // nothing.
  // ---- abyssal telemetry picker ----------------------------------
  // A contract with several abyssal lines carries one telemetry
  // card per line (all shown without JS). With JS one shows at a
  // time: the first, until a line's roll tag picks another. The
  // drawer and the contract page share it (data-ab-scope).
  function showAbTel(scope, id) {
    scope.querySelectorAll("[data-ab-tel]").forEach(function (c) {
      c.hidden = c.getAttribute("data-ab-tel") !== id;
    });
    scope.querySelectorAll("[data-ab-pick]").forEach(function (b) {
      var on = b.getAttribute("data-ab-pick") === id;
      b.setAttribute("aria-pressed", on ? "true" : "false");
      var line = b.closest(".cs-aline");
      if (line) line.classList.toggle("ab-on", on);
    });
  }
  function initAbPick(root) {
    var cards = root ? root.querySelectorAll("[data-ab-tel]") : [];
    if (cards.length < 2) return;
    showAbTel(root, cards[0].getAttribute("data-ab-tel"));
  }
  document.addEventListener("click", function (e) {
    var b = e.target.closest ? e.target.closest("[data-ab-pick]") : null;
    if (!b) return;
    var scope = b.closest(".cs-insp, [data-ab-scope]");
    if (!scope) return;
    e.preventDefault();
    showAbTel(scope, b.getAttribute("data-ab-pick"));
  });
  document.querySelectorAll("[data-ab-scope]").forEach(initAbPick);
  // A swapped-in page (swap.js) never re-runs this script, so
  // its cards arrive visible all at once; collapse them to the
  // first when the shell announces the new content, the same
  // moment init() re-wires the search form below. An inspector
  // pane fetched for a pick collapses its own cards on insert.
  document.addEventListener("evesynapse:content-ready", function () {
    document.querySelectorAll("[data-ab-scope]").forEach(initAbPick);
  });

  // ---- abyssal market inspector -------------------------------------
  // A row pick fetches the inspector pane alone
  // (/market/abyssal/{id}/panel) and swaps it into the console;
  // the results list, its count, and its scroll place never
  // rebuild for a pick. The name link still carries the full
  // ?pick= page for no-JS and modified clicks. Capture phase:
  // swap.js hears plain clicks first otherwise and would fetch
  // the whole page, and its hover prefetch would pay for that
  // whole page too, so picks and pick hovers stop here.
  var abmFragCache = {};
  var abmFragOrder = [];
  var abmPickSeq = 0;
  var abmInflight = null;
  var abmListScroll = 0;
  function abmConsole(el) {
    return el && el.closest ? el.closest(".l-console.abm") : null;
  }
  function abmPickID(href) {
    try {
      var u = new URL(href, window.location.href);
      if (u.pathname !== "/market/abyssal/") return "";
      var id = u.searchParams.get("pick") || "";
      return /^[0-9]+$/.test(id) ? id : "";
    } catch (e) { return ""; }
  }
  function abmFetchFrag(id, ctrl) {
    var key = id + window.location.search;
    var entry = abmFragCache[key];
    // An entry fetched under a controller that has since been
    // aborted (a newer pick, or a close) is already doomed;
    // evict it so re-picking the same row fetches afresh
    // instead of inheriting the abort.
    if (entry && entry.ctrl && entry.ctrl.signal.aborted) {
      delete abmFragCache[key];
      entry = null;
    }
    if (!entry) {
      var opts = { headers: { "X-Requested-With": "fetch" } };
      if (ctrl) opts.signal = ctrl.signal;
      entry = { ctrl: ctrl || null, p: null };
      entry.p = fetch("/market/abyssal/" + id + "/panel" + window.location.search, opts)
        .then(function (resp) {
          if (!resp.ok) throw new Error("panel failed");
          return resp.text();
        }).catch(function (err) {
          if (abmFragCache[key] === entry) delete abmFragCache[key];
          throw err;
        });
      abmFragCache[key] = entry;
      abmFragOrder.push(key);
      while (abmFragOrder.length > 24) delete abmFragCache[abmFragOrder.shift()];
    }
    return entry.p;
  }
  function abmAbortInflight() {
    if (abmInflight) {
      abmInflight.abort();
      abmInflight = null;
    }
  }
  function abmSetPane(con, html) {
    var panes = con.querySelector(".l-panes");
    if (!panes) return;
    panes.querySelectorAll(".l-pane--insp, .l-scrim").forEach(function (n) { n.remove(); });
    if (html) panes.insertAdjacentHTML("beforeend", html);
  }
  function abmMarkPicked(con, id) {
    con.querySelectorAll(".abm-row").forEach(function (row) {
      var link = row.querySelector("a.abm-name");
      row.classList.toggle("yours", !!link && abmPickID(link.getAttribute("href")) === id);
    });
  }
  function abmOpen(con, id, href) {
    var seq = ++abmPickSeq;
    // A newer pick cancels the pick still in flight; the
    // sequence guard below also drops any response that
    // lands anyway (a prefetched fragment carries no
    // controller to abort).
    abmAbortInflight();
    abmInflight = window.AbortController ? new AbortController() : null;
    var ctrl = abmInflight;
    abmListScroll = window.scrollY;
    // Asked for first: the panel's address takes this page's filters.
    var panel = abmFetchFrag(id, ctrl);
    window.EveSynapseContent.stepTo(href);
    abmMarkPicked(con, id);
    con.setAttribute("data-depth", "2");
    abmSetPane(con, '<aside class="l-pane l-pane--insp insp abm-insp" aria-label="Selected rolled item"><p class="muted cs-panel-loading">Loading\u2026</p></aside>');
    if (window.EveSynapseContent.panes(con) === 1) con.scrollIntoView();
    panel.then(function (html) {
      if (abmInflight === ctrl) abmInflight = null;
      if (seq !== abmPickSeq || !document.contains(con)) return;
      abmSetPane(con, html);
    }).catch(function (err) {
      if (abmInflight === ctrl) abmInflight = null;
      if (seq !== abmPickSeq) return;
      // An abort is our own doing (a newer pick or a
      // close), never a reason to fall back to the full
      // page.
      if (err && err.name === "AbortError") return;
      window.location.href = href;
    });
  }
  function abmClose(con, href) {
    abmPickSeq++;
    abmAbortInflight();
    window.EveSynapseContent.stepTo(href);
    abmSetPane(con, "");
    con.setAttribute("data-depth", "1");
    abmMarkPicked(con, "");
    if (window.EveSynapseContent.panes(con) === 1) window.scrollTo(0, abmListScroll);
  }
  function abmPlainClick(e) {
    return e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey;
  }
  document.addEventListener("click", function (e) {
    if (!abmPlainClick(e) || !e.target.closest) return;
    var close = e.target.closest(".abm .l-pane--insp .l-close, .abm .l-pane--insp .l-back, .abm .l-scrim");
    if (close) {
      var con = abmConsole(close);
      if (!con) return;
      e.preventDefault();
      e.stopPropagation();
      abmClose(con, close.getAttribute("href"));
      return;
    }
    var link = e.target.closest("a.abm-name");
    if (!link) return;
    var con2 = abmConsole(link);
    var id = abmPickID(link.getAttribute("href"));
    if (!con2 || !id) return;
    e.preventDefault();
    e.stopPropagation();
    abmOpen(con2, id, link.getAttribute("href"));
  }, true);
  // Escape on an open inspector is app.js's: it clicks the close
  // link, and the click handler above closes the pane. A pane that
  // is still loading has no close link yet, so Escape is heard here
  // for that state alone.
  document.addEventListener("keydown", function (e) {
    if (e.key !== "Escape" || e.defaultPrevented) return;
    var t = e.target;
    if (t && t.closest && t.closest("input, textarea, select, [contenteditable], dialog")) return;
    if (document.querySelector("dialog[open], :popover-open")) return;
    var con = document.querySelector('.l-console.abm[data-depth="2"]');
    if (!con || window.EveSynapseContent.panes(con) === 3) return;
    var close = con.querySelector(".l-pane--insp .l-close");
    if (close && close.checkVisibility()) return;
    if (!con.querySelector(".l-pane--insp .cs-panel-loading")) return;
    e.preventDefault();
    var u = new URL(window.location.href);
    u.searchParams.delete("pick");
    abmClose(con, u.pathname + u.search);
  });
  // Hovering or focusing a row prefetches its pane fragment (a
  // few stored reads), never the whole page. A short dwell keeps
  // a pointer sweeping the list from fetching every row it
  // crosses, and slow or metered connections skip prefetch.
  var abmPrefetchTimer = null;
  function abmPrefetch(e) {
    if (!e.target.closest) return;
    var row = e.target.closest(".abm-row");
    if (!row || !abmConsole(row)) return;
    if (e.target.closest("a.abm-name")) e.stopPropagation();
    var conn = window.navigator && window.navigator.connection;
    if (conn && (conn.saveData || conn.effectiveType === "slow-2g" || conn.effectiveType === "2g")) return;
    var link = row.querySelector("a.abm-name");
    var id = link && abmPickID(link.getAttribute("href"));
    if (!id || abmFragCache[id + window.location.search]) return;
    window.clearTimeout(abmPrefetchTimer);
    abmPrefetchTimer = window.setTimeout(function () {
      abmFetchFrag(id).catch(function () {});
    }, 120);
  }
  document.addEventListener("mouseover", abmPrefetch, true);
  document.addEventListener("focusin", abmPrefetch, true);

  // ---- contract search inspector -------------------------------------
  // A row pick fetches the inspector pane alone
  // (/contracts/search/{id}/panel) and swaps it into the
  // console; the results list, its count, and its scroll
  // place never rebuild for a pick. The name link still
  // carries the full ?pick= page for no-JS and modified
  // clicks. Capture phase, for the same reason as the
  // abyssal market's picks above: swap.js would otherwise
  // fetch the whole page, on the click and on hover.
  var csFragCache = {};
  var csFragOrder = [];
  var csPickSeq = 0;
  var csInflight = null;
  var csListScroll = 0;
  function csConsole(el) {
    return el && el.closest ? el.closest(".l-console.cs-form") : null;
  }
  function csPickID(href) {
    try {
      var u = new URL(href, window.location.href);
      if (u.pathname !== "/contracts/search/") return "";
      var id = u.searchParams.get("pick") || "";
      return /^[0-9]+$/.test(id) ? id : "";
    } catch (e) { return ""; }
  }
  function csFetchFrag(id, ctrl) {
    var key = id + window.location.search;
    var entry = csFragCache[key];
    // An entry fetched under a controller that has since been
    // aborted (a newer pick, or a close) is already doomed;
    // evict it so re-picking the same row fetches afresh
    // instead of inheriting the abort.
    if (entry && entry.ctrl && entry.ctrl.signal.aborted) {
      delete csFragCache[key];
      entry = null;
    }
    if (!entry) {
      var opts = { headers: { "X-Requested-With": "fetch" } };
      if (ctrl) opts.signal = ctrl.signal;
      entry = { ctrl: ctrl || null, p: null };
      // The search's own query rides along so the pane can
      // pin the line the search matched and its close link
      // returns to this filtered view.
      entry.p = fetch("/contracts/search/" + id + "/panel" + window.location.search, opts)
        .then(function (resp) {
          if (!resp.ok) throw new Error("panel failed");
          return resp.text();
        }).catch(function (err) {
          if (csFragCache[key] === entry) delete csFragCache[key];
          throw err;
        });
      csFragCache[key] = entry;
      csFragOrder.push(key);
      while (csFragOrder.length > 24) delete csFragCache[csFragOrder.shift()];
    }
    return entry.p;
  }
  function csAbortInflight() {
    if (csInflight) {
      csInflight.abort();
      csInflight = null;
    }
  }
  function csSetPane(con, html) {
    var panes = con.querySelector(".l-panes");
    if (!panes) return;
    panes.querySelectorAll(".l-pane--insp, .l-scrim").forEach(function (n) { n.remove(); });
    if (html) {
      panes.insertAdjacentHTML("beforeend", html);
      var insp = panes.querySelector(".cs-insp");
      if (insp) initAbPick(insp);
    }
  }
  function csMarkPicked(con, id) {
    con.querySelectorAll(".cs-row").forEach(function (row) {
      var picked = !!id && row.getAttribute("data-contract") === id;
      row.classList.toggle("yours", picked);
      var btn = row.querySelector("[data-more-toggle]");
      if (btn) btn.setAttribute("aria-expanded", picked ? "true" : "false");
    });
  }
  function csOpen(con, id, href) {
    var seq = ++csPickSeq;
    // A newer pick cancels the pick still in flight; the
    // sequence guard below also drops any response that
    // lands anyway (a prefetched fragment carries no
    // controller to abort).
    csAbortInflight();
    csInflight = window.AbortController ? new AbortController() : null;
    var ctrl = csInflight;
    csListScroll = window.scrollY;
    // Asked for first: the panel's address takes this page's filters.
    var panel = csFetchFrag(id, ctrl);
    window.EveSynapseContent.stepTo(href);
    csMarkPicked(con, id);
    con.setAttribute("data-depth", "2");
    csSetPane(con, '<aside class="l-pane l-pane--insp insp cs-insp" aria-label="Selected contract"><p class="muted cs-panel-loading">Loading appraisal…</p></aside>');
    if (window.EveSynapseContent.panes(con) === 1) con.scrollIntoView();
    panel.then(function (html) {
      if (csInflight === ctrl) csInflight = null;
      if (seq !== csPickSeq || !document.contains(con)) return;
      csSetPane(con, html);
    }).catch(function (err) {
      if (csInflight === ctrl) csInflight = null;
      if (seq !== csPickSeq) return;
      // An abort is our own doing (a newer pick or a
      // close), never a reason to fall back to the full
      // page.
      if (err && err.name === "AbortError") return;
      window.location.href = href;
    });
  }
  function csClose(con, href) {
    csPickSeq++;
    csAbortInflight();
    window.EveSynapseContent.stepTo(href);
    csSetPane(con, "");
    con.setAttribute("data-depth", "1");
    csMarkPicked(con, "");
    if (window.EveSynapseContent.panes(con) === 1) window.scrollTo(0, csListScroll);
  }
  function csCloseHref() {
    var u = new URL(window.location.href);
    u.searchParams.delete("pick");
    return u.pathname + u.search;
  }
  document.addEventListener("click", function (e) {
    if (!abmPlainClick(e) || !e.target.closest) return;
    var close = e.target.closest(".cs-form .l-pane--insp .l-close, .cs-form .l-pane--insp .l-back, .cs-form .l-scrim");
    if (close) {
      var con = csConsole(close);
      if (!con) return;
      e.preventDefault();
      e.stopPropagation();
      csClose(con, close.getAttribute("href"));
      return;
    }
    var link = e.target.closest("a.cs-pick");
    if (link) {
      var con2 = csConsole(link);
      var id = csPickID(link.getAttribute("href"));
      if (!con2 || !id) return;
      e.preventDefault();
      e.stopPropagation();
      csOpen(con2, id, link.getAttribute("href"));
      return;
    }
    // The row itself picks its contract, the way its name
    // link does; clicking the picked row again, or its
    // "and N more" line, closes the inspector. Real
    // controls inside the row (issuer, place, copy) keep
    // their own clicks, and a text selection is not a pick.
    var row = e.target.closest(".cs-row");
    if (!row) return;
    var con3 = csConsole(row);
    if (!con3) return;
    var more = e.target.closest("[data-more-toggle]");
    if (!more && e.target.closest("a, button, input, select, textarea, label, details, summary")) return;
    var sel = window.getSelection && window.getSelection();
    if (!more && sel && sel.type === "Range" && String(sel).length > 0) return;
    var rowLink = row.querySelector("a.cs-pick");
    var rowID = rowLink && csPickID(rowLink.getAttribute("href"));
    if (!rowID) return;
    e.preventDefault();
    e.stopPropagation();
    if (con3.getAttribute("data-depth") === "2" && row.classList.contains("yours")) {
      csClose(con3, csCloseHref());
    } else {
      csOpen(con3, rowID, rowLink.getAttribute("href"));
    }
  }, true);
  // Escape on an open inspector is app.js's: it clicks the close
  // link, and the click handler above closes the pane. A pane that
  // is still loading has no close link yet, so Escape is heard here
  // for that state alone.
  document.addEventListener("keydown", function (e) {
    if (e.key !== "Escape" || e.defaultPrevented) return;
    var t = e.target;
    if (t && t.closest && t.closest("input, textarea, select, [contenteditable], dialog")) return;
    if (document.querySelector("dialog[open], :popover-open")) return;
    var con = document.querySelector('.l-console.cs-form[data-depth="2"]');
    if (!con || window.EveSynapseContent.panes(con) === 3) return;
    var close = con.querySelector(".l-pane--insp .l-close");
    if (close && close.checkVisibility()) return;
    if (!con.querySelector(".l-pane--insp .cs-panel-loading")) return;
    e.preventDefault();
    csClose(con, csCloseHref());
  });
  // Hovering or focusing a row prefetches its pane fragment (a
  // few stored reads), never the whole page. A short dwell keeps
  // a pointer sweeping the list from fetching every row it
  // crosses, and slow or metered connections skip prefetch.
  var csPrefetchTimer = null;
  function csPrefetch(e) {
    if (!e.target.closest) return;
    var row = e.target.closest(".cs-row");
    if (!row || !csConsole(row)) return;
    if (e.target.closest("a.cs-pick")) e.stopPropagation();
    var conn = window.navigator && window.navigator.connection;
    if (conn && (conn.saveData || conn.effectiveType === "slow-2g" || conn.effectiveType === "2g")) return;
    var link = row.querySelector("a.cs-pick");
    var id = link && csPickID(link.getAttribute("href"));
    if (!id || csFragCache[id + window.location.search]) return;
    window.clearTimeout(csPrefetchTimer);
    csPrefetchTimer = window.setTimeout(function () {
      csFetchFrag(id).catch(function () {});
    }, 120);
  }
  document.addEventListener("mouseover", csPrefetch, true);
  document.addEventListener("focusin", csPrefetch, true);

  var wiredForm = null, drawerFit = null;
  // Measure the row itself, not the window: a directory collapse,
  // side pane or font change can change how many tabs fit.
  function fitDrawerTabs(row, tabs, select) {
    var label = row.querySelector(".l-label");
    var phone = window.matchMedia("(max-width: 45rem)");
    var lastWidth = 0, running = false;
    var observer = window.ResizeObserver ? new ResizeObserver(function () { fit(false); }) : null;
    function fit(force) {
      if (!running || !row.isConnected) return;
      var width = row.getBoundingClientRect().width;
      if (!width) { lastWidth = 0; return; }
      if (!force && width === lastWidth) return;
      lastWidth = width;
      var compact = row.hasAttribute("data-drawer-compact");
      // With the native select visible the original buttons have no
      // layout box. Measure those same buttons briefly and invisibly.
      if (compact) row.setAttribute("data-drawer-measuring", "");
      var gap = parseFloat(getComputedStyle(row).columnGap) || 0;
      var needed = (label ? label.getBoundingClientRect().width : 0) + tabs.length * gap;
      tabs.forEach(function (t) { needed += t.getBoundingClientRect().width; });
      row.removeAttribute("data-drawer-measuring");
      var next = phone.matches || needed > width + 0.5;
      var focused = document.activeElement;
      row.toggleAttribute("data-drawer-compact", next);
      if (next !== compact) {
        if (next && tabs.indexOf(focused) !== -1) select.focus({ preventScroll: true });
        if (!next && focused === select) {
          var active = tabs.filter(function (t) { return t.classList.contains("on"); })[0] || tabs[0];
          active.focus({ preventScroll: true });
        }
      }
    }
    function refresh() { fit(true); }
    return {
      refresh: refresh,
      start: function () {
        if (running) return;
        running = true;
        if (observer) observer.observe(row);
        else window.addEventListener("resize", refresh);
        phone.addEventListener("change", refresh);
        if (document.fonts) {
          document.fonts.addEventListener("loadingdone", refresh);
          document.fonts.ready.then(refresh);
        }
        refresh();
      },
      stop: function () {
        if (!running) return;
        running = false;
        lastWidth = 0;
        if (observer) observer.disconnect();
        else window.removeEventListener("resize", refresh);
        phone.removeEventListener("change", refresh);
        if (document.fonts) document.fonts.removeEventListener("loadingdone", refresh);
      }
    };
  }
  function init() {
  var form = document.getElementById("cs-form") || document.querySelector("[data-ab-roll-form]");
  if (form === wiredForm) {
    if (drawerFit) drawerFit.start();
    return;
  }
  if (drawerFit) drawerFit.stop();
  drawerFit = null;
  wiredForm = form;
  if (!form) return;

  // ---- drawer slot -------------------------------------------------
  // One slot, three spec sets. The tabs control visibility
  // only: hidden drawers keep their values and still apply
  // on submit. Clicking the open tab closes the slot. A
  // hidden spec field carries the open drawer across the
  // submit.
  var specField = null;
  if (form && form.id === "cs-form") {
    specField = document.createElement("input");
    specField.type = "hidden";
    specField.name = "spec";
    form.appendChild(specField);
  }
  var tabs = Array.prototype.slice.call(form.querySelectorAll("[data-drawer-tab]"));
  var panels = {};
  form.querySelectorAll("[data-drawer-panel]").forEach(function (p) {
    panels[p.getAttribute("data-drawer-panel")] = p;
  });
  // The compact select uses the same choices and drawer state.
  // It has no form name; only specField carries the open drawer on submit.
  var drawerSelect = null;
  if (tabs.length && tabs[0].parentElement.classList.contains("cs-spectabs")) {
    drawerSelect = document.createElement("select");
    drawerSelect.setAttribute("data-drawer-select", "");
    drawerSelect.setAttribute("aria-labelledby", "cs-spec-l");
    drawerSelect.add(new Option("Choose type", ""));
    tabs.forEach(function (t) {
      drawerSelect.add(new Option(t.textContent.trim().replace(/\s+/g, " "), t.getAttribute("data-drawer-tab")));
    });
    tabs[0].parentElement.appendChild(drawerSelect);
    drawerSelect.addEventListener("change", function () { openDrawer(drawerSelect.value); });
    drawerFit = fitDrawerTabs(tabs[0].parentElement, tabs, drawerSelect);
    drawerFit.start();
  }
  function openDrawer(name) {
    if (drawerSelect) drawerSelect.value = name;
    tabs.forEach(function (t) {
      var on = t.getAttribute("data-drawer-tab") === name;
      t.classList.toggle("on", on);
      t.setAttribute("aria-expanded", on ? "true" : "false");
    });
    Object.keys(panels).forEach(function (k) {
      panels[k].hidden = k !== name;
    });
    if (specField) {
      if (name) {
        specField.value = name;
      } else {
        specField.removeAttribute("value");
        specField.value = "";
      }
    }
    if (drawerFit) drawerFit.refresh();
  }
  tabs.forEach(function (t) {
    t.addEventListener("click", function (e) {
      // The tabs submit the form when scripts are off.
      e.preventDefault();
      var name = t.getAttribute("data-drawer-tab");
      var isOpen = panels[name] && !panels[name].hidden;
      openDrawer(isOpen ? "" : name);
    });
  });
  // A button that opens the phone's filter sheet at one drawer.
  document.querySelectorAll("[data-drawer-go]").forEach(function (b) {
    b.addEventListener("click", function () {
      var name = b.getAttribute("data-drawer-go");
      openDrawer(name);
      // With the module picked, the rolls are what is being adjusted.
      var family = form.querySelector('select[name="family"]');
      var rolls = form.querySelector("[data-ab-sliders]:not([hidden])");
      var at = name === "abyssal" && rolls && family && family.value ? rolls : panels[name];
      if (at) requestAnimationFrame(function () { requestAnimationFrame(function () { at.scrollIntoView({ block: "start" }); }); });
    });
  });
  // Seed the spec field from the server-rendered open drawer.
  (function () {
    var open = tabs.filter(function (t) { return t.classList.contains("on"); })[0];
    if (open) openDrawer(open.getAttribute("data-drawer-tab"));
  })();

  // A search made with a panel open comes back to that panel, with the
  // results right under it, so one more change needs no scrolling. On a
  // phone the panel is in the sheet, so it comes back to the row of
  // buttons that opens it.
  if (document.getElementById("cs-specs")) {
    form.addEventListener("submit", function () {
      form.action = "/contracts/search/" + (!specField || !specField.value ? "" : form.querySelector(".cs-fields.as-sheet") ? "#cs-go" : "#cs-specs");
    });
  }

  // Where the filter groups sit above the results, not beside them, the
  // ones not in use start folded, so the results stay on the screen.
  var rail = form.querySelector(".cs-rail");
  if (rail && rail.offsetWidth > 480) {
    rail.querySelectorAll("details.l-group[open]").forEach(function (group) {
      var used = Array.prototype.some.call(group.querySelectorAll("input[name], select[name]"), function (el) {
        if (el.type === "hidden") return false;
        if (el.type === "checkbox") return el.checked;
        if (el.type === "range") return el.value !== el.min;
        return el.value !== "";
      });
      if (!used) group.open = false;
    });
  }

  // Per-drawer resets clear only their own set.
  document.querySelectorAll("[data-reset-drawer]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var panel = panels[btn.getAttribute("data-reset-drawer")];
      if (!panel) return;
      panel.querySelectorAll("input, select, textarea").forEach(function (el) {
        if (el.type === "checkbox" || el.type === "radio") {
          el.checked = false;
        } else if (el.tagName === "SELECT") {
          el.selectedIndex = 0;
        } else if (el.type === "range") {
          el.value = el.getAttribute("data-slider-rest") || "0";
        } else {
          el.value = "";
        }
      });
      // A cleared abyssal drawer has no family pick and no
      // bands left: re-derive which roll sliders show.
      if (btn.getAttribute("data-reset-drawer") === "abyssal") {
        if (familySelect) familySelect.value = "";
        if (sizeSelect) sizeSelect.value = "";
        if (metaGroupSelect) metaGroupSelect.value = "";
        if (metaLevelSelect) metaLevelSelect.value = "";
        if (sourceSelect) sourceSelect.value = "";
        syncAbyssalState(false);
      }
    });
  });

  // ---- item family / type -------------------------------------------
  var itemFamily = form.querySelector("[data-item-family]");
  var itemGroup = form.querySelector("[data-item-group]");
  if (itemFamily && itemGroup) {
    itemFamily.addEventListener("change", function () {
      itemGroup.value = "";
    });
  }

  // ---- auto-submit toggles -----------------------------------------
  // Type pills and the deals switch filter the moment they
  // flip.
  if (form) {
    form.querySelectorAll(".cs-auto").forEach(function (el) {
      el.addEventListener("change", function () {
        // Inside the phone filters sheet the reader is still
        // choosing; the sheet's own submit applies them together.
        if (el.closest(".as-sheet")) return;
        form.requestSubmit();
      });
    });
  }

  // ---- regions -------------------------------------------------------
  var regionBoxes = Array.prototype.slice.call(document.querySelectorAll(".cs-region-cb"));
  var chipsBox = document.getElementById("cs-region-chips");
  function renderRegionChips() {
    if (!chipsBox) return;
    chipsBox.innerHTML = "";
    var selected = regionBoxes.filter(function (b) { return b.checked; });
    selected.forEach(function (b) {
      var chip = document.createElement("span");
      chip.className = "fchip on";
      chip.textContent = b.getAttribute("data-region-name") + " ";
      var x = document.createElement("button");
      x.type = "button";
      x.className = "cs-chip-x";
      x.setAttribute("aria-label", "Remove region " + b.getAttribute("data-region-name"));
      x.textContent = "×";
      x.addEventListener("click", function () {
        b.checked = false;
        renderRegionChips();
      });
      chip.appendChild(x);
      chipsBox.appendChild(chip);
    });
  }
  regionBoxes.forEach(function (b) {
    b.addEventListener("change", renderRegionChips);
  });
  renderRegionChips();

  // The region dropdown is a search as well: typing in its
  // search field narrows the checkbox rows by name.
  var regionSearch = document.querySelector(".cs-region-search");
  if (regionSearch) {
    regionSearch.addEventListener("input", function () {
      var q = regionSearch.value.trim().toLowerCase();
      regionBoxes.forEach(function (b) {
        var row = b.closest(".cs-region-row");
        if (!row) return;
        var name = (b.getAttribute("data-region-name") || "").toLowerCase();
        row.style.display = !q || name.indexOf(q) >= 0 ? "" : "none";
      });
    });
  }

  var hubNames = ["The Forge", "Domain", "Sinq Laison", "Heimatar"];
  document.querySelectorAll("[data-region-quick]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var mode = btn.getAttribute("data-region-quick");
      regionBoxes.forEach(function (b) {
        var name = b.getAttribute("data-region-name");
        if (mode === "jita") b.checked = name === "The Forge";
        else if (mode === "hubs") b.checked = hubNames.indexOf(name) >= 0;
        else b.checked = false;
      });
      renderRegionChips();
    });
  });

  // ---- buyout cap chips ----------------------------------------------
  document.querySelectorAll("[data-buyout-cap]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var input = form && form.querySelector('input[name="buyout_max"]');
      if (!input) return;
      var v = parseInt(btn.getAttribute("data-buyout-cap"), 10);
      input.value = v >= 1e9 ? v / 1e9 + "b" : v / 1e6 + "m";
      input.dispatchEvent(new Event("input", { bubbles: true }));
      input.focus();
    });
  });

  // ---- ISK input hints -------------------------------------------------
  function parseISK(raw) {
    if (!raw) return null;
    var s = String(raw).replace(/[,\s]/g, "").toLowerCase();
    var mult = 1;
    if (s.endsWith("k")) { mult = 1e3; s = s.slice(0, -1); }
    else if (s.endsWith("m")) { mult = 1e6; s = s.slice(0, -1); }
    else if (s.endsWith("b")) { mult = 1e9; s = s.slice(0, -1); }
    if (!s || isNaN(Number(s))) return null;
    return Number(s) * mult;
  }
  document.querySelectorAll("input[data-isk]").forEach(function (input) {
    var hint = document.createElement("span");
    hint.className = "cs-isk-hint";
    input.insertAdjacentElement("afterend", hint);
    function update() {
      var v = parseISK(input.value);
      hint.textContent = v === null ? "" : "= " + Math.round(v).toLocaleString("en-US") + " ISK";
    }
    input.addEventListener("input", update);
    update();
  });

  // ---- roll band catalog and dynamic sliders -----------------------------
  // The drawer carries roll sliders per rollable attribute.
  // The catalog carries every family's rollable attributes,
  // value ranges, and meta variant marks as JSON, read from the
  // versioned file #cs-roll-catalog links (browsers keep it). Until
  // it arrives, or if it never does, the server-drawn drawer stays
  // as it is.
  // Track gradients fill dynamically between min and max handles,
  // readouts show actual rolled values with units, and clicking
  // a meta variant mark sets the min bound to that variant.
  var catalogByFamily = {};
  var rollCatalog = {};
  var rollMetaByFamily = {};
  var rollCatalogReady = false;
  var rollCatalogEl = document.getElementById("cs-roll-catalog");
  var rollCatalogLoad = null;
  if (rollCatalogEl && window.fetch) {
    rollCatalogLoad = fetchRollCatalog(rollCatalogEl.getAttribute("data-src")).then(function (list) {
      (list || []).forEach(function (g) {
        catalogByFamily[g.family] = g;
        rollCatalog[g.family] = g.attrs || [];
        if (g.meta && g.meta.length) {
          var mMap = {};
          g.meta.forEach(function (m) { mMap[m.id] = m; });
          rollMetaByFamily[g.family] = mMap;
        }
      });
      rollCatalogReady = true;
    });
  }

  function formatRollStat(v, unit) {
    var s;
    if (v === Math.round(v)) {
      s = String(v);
    } else if (Math.abs(v) < 10) {
      s = (Math.round(v * 100) / 100).toFixed(2).replace(/\.?0+$/, "");
    } else {
      s = (Math.round(v * 10) / 10).toFixed(1).replace(/\.?0+$/, "");
    }
    if (unit === "x") return s + "x";
    if (!unit) return s;
    if (unit === "%") return s + "%";
    return s + " " + unit;
  }

  var familySelect = form.querySelector('select[name="family"]');
  var sizeSelect = form.querySelector('select[name="module_size"]');
  var metaGroupSelect = form.querySelector('select[name="meta_group"]');
  var metaLevelSelect = form.querySelector('select[name="meta_level"]');
  var sourceSelect = form.querySelector('select[name="source_q"]');
  var sizeWrap = form.querySelector("[data-ab-size-wrap]");
  var metaGroupWrap = form.querySelector("[data-ab-meta-group-wrap]");
  var metaLevelWrap = form.querySelector("[data-ab-meta-level-wrap]");
  var sourceWrap = form.querySelector("[data-ab-source-wrap]");
  var valuationWrap = form.querySelector("[data-ab-valuation]");
  var slidersWrap = form.querySelector("[data-ab-sliders]");
  var derivedBar = form.querySelector("[data-ab-derived-bar]");
  var derivedKeySelect = derivedBar ? derivedBar.querySelector('select[name="derived_key"]') : null;
  var derivedMinInput = derivedBar ? derivedBar.querySelector('input[name="derived_min"]') : null;
  var derivedMap = {};
  if (derivedBar && derivedBar.getAttribute("data-derived-map")) {
    try { derivedMap = JSON.parse(derivedBar.getAttribute("data-derived-map")) || {}; } catch (_) { derivedMap = {}; }
  }
  function syncDerivedBar(fam) {
    if (!derivedBar || !derivedKeySelect) return;
    var opts = (fam && Array.isArray(derivedMap[fam])) ? derivedMap[fam] : [];
    var prev = derivedKeySelect.value;
    var keepPrev = false;
    derivedKeySelect.innerHTML = "";
    var anyOpt = document.createElement("option");
    anyOpt.value = "";
    anyOpt.textContent = "Any derived stat";
    derivedKeySelect.appendChild(anyOpt);
    opts.forEach(function (o) {
      var el = document.createElement("option");
      el.value = o.key;
      el.textContent = o.label;
      if (o.key === prev) {
        el.selected = true;
        keepPrev = true;
      }
      derivedKeySelect.appendChild(el);
    });
    if (!keepPrev) {
      derivedKeySelect.value = "";
      if (derivedMinInput) derivedMinInput.value = "";
    }
    var show = opts.length > 0;
    derivedBar.hidden = !show;
    derivedKeySelect.disabled = !show;
    if (derivedMinInput) derivedMinInput.disabled = !show;
  }
  var rollGrid = form.querySelector(".cs-rollgrid");
  var metaGroupOrder = [
    { slug: "t1", label: "Tech I" },
    { slug: "t2", label: "Tech II" },
    { slug: "storyline", label: "Storyline" },
    { slug: "faction", label: "Faction" },
    { slug: "deadspace", label: "Deadspace" },
    { slug: "officer", label: "Officer" }
  ];

  // If styled tooltips are able to be shown, suppress native browser title tooltips
  // so dual tooltips do not appear. Use title as a fallback only when styled tips are absent.
  function auditMarkTooltips(container) {
    var root = container || form;
    if (!root) return;
    root.querySelectorAll(".cs-roll-mark").forEach(function (mark) {
      if (mark.querySelector(".cs-roll-mark-tip")) {
        if (mark.hasAttribute("title")) {
          mark.setAttribute("data-tooltip", mark.getAttribute("title"));
          mark.removeAttribute("title");
        }
      } else if (mark.hasAttribute("data-tooltip") && !mark.hasAttribute("title")) {
        mark.setAttribute("title", mark.getAttribute("data-tooltip"));
      }
    });
  }
  auditMarkTooltips(form);

  function currentAttrMeta(attrId) {
    var fam = familySelect ? familySelect.value : "";
    var g = catalogByFamily[fam];
    if (g) {
      var sz = sizeSelect ? sizeSelect.value : "";
      if (sz && g.meta_by_size && g.meta_by_size[sz]) {
        for (var i = 0; i < g.meta_by_size[sz].length; i++) {
          if (g.meta_by_size[sz][i].id === attrId) return g.meta_by_size[sz][i];
        }
      }
      if (g.meta) {
        for (var j = 0; j < g.meta.length; j++) {
          if (g.meta[j].id === attrId) return g.meta[j];
        }
      }
    }
    for (var f in rollMetaByFamily) {
      if (rollMetaByFamily[f] && rollMetaByFamily[f][attrId]) {
        return rollMetaByFamily[f][attrId];
      }
    }
    return null;
  }

  function updateTrackContainer(container) {
    if (!container) return;
    var field = container.closest("[data-roll-field]");
    if (!field) return;
    var attrId = Number(field.getAttribute("data-roll-field"));
    var minInput = container.querySelector(".l-range-thumb-min");
    var maxInput = container.querySelector(".l-range-thumb-max");
    var minNum = document.getElementById("cs-rollmin-" + attrId);
    var maxNum = document.getElementById("cs-rollmax-" + attrId);
    var minReadout = field.querySelector('[data-readout-for="cs-rollmin-' + attrId + '"]');
    var maxReadout = field.querySelector('[data-readout-for="cs-rollmax-' + attrId + '"]');

    var mn = minNum && minNum.value !== "" ? Number(minNum.value) : (minInput ? Number(minInput.value) : 0);
    var mx = maxNum && maxNum.value !== "" ? Number(maxNum.value) : (maxInput ? Number(maxInput.value) : 100);
    if (isNaN(mn)) mn = 0;
    if (isNaN(mx)) mx = 100;
    mn = Math.max(0, Math.min(100, mn));
    mx = Math.max(0, Math.min(100, mx));
    var lo = Math.min(mn, mx);
    var hi = Math.max(mn, mx);

    container.style.setProperty("--min", lo + "%");
    container.style.setProperty("--max", hi + "%");
    if (minInput && maxInput) {
      minInput.classList.toggle("is-front", mn >= 95);
    }

    var meta = currentAttrMeta(attrId);
    if (minReadout) {
      if (minNum && minNum.value === "") {
        minReadout.textContent = "";
      } else if (meta && meta.worst !== undefined && meta.best !== undefined) {
        var vMin = meta.worst + (meta.best - meta.worst) * (mn / 100);
        minReadout.textContent = formatRollStat(vMin, meta.unit);
      } else {
        minReadout.textContent = mn + "%";
      }
    }
    if (maxReadout) {
      if (maxNum && maxNum.value === "") {
        maxReadout.textContent = "";
      } else if (meta && meta.worst !== undefined && meta.best !== undefined) {
        var vMax = meta.worst + (meta.best - meta.worst) * (mx / 100);
        maxReadout.textContent = formatRollStat(vMax, meta.unit);
      } else {
        maxReadout.textContent = mx + "%";
      }
    }

    container.querySelectorAll(".cs-roll-mark").forEach(function (mark) {
      var pct = Number(mark.getAttribute("data-pct"));
      mark.classList.toggle("is-in", pct >= lo && pct <= hi);
    });
  }

  function bindTrackMarkClicks(container) {
    if (!container) return;
    var field = container.closest("[data-roll-field]");
    if (!field) return;
    var attrId = Number(field.getAttribute("data-roll-field"));
    var minInput = container.querySelector(".l-range-thumb-min");
    var minNum = document.getElementById("cs-rollmin-" + attrId);

    container.querySelectorAll(".cs-roll-mark").forEach(function (mark) {
      if (mark._bound) return;
      mark._bound = true;
      mark.addEventListener("click", function (e) {
        e.preventDefault();
        var pct = mark.getAttribute("data-pct");
        if (minInput) minInput.value = pct;
        if (minNum) minNum.value = pct;
        updateTrackContainer(container);
      });
    });
  }

  // Bind slider pairs with dynamic gradient & readout updates.
  document.querySelectorAll("input[data-slider-for]").forEach(function (slider) {
    var num = document.getElementById(slider.getAttribute("data-slider-for"));
    var container = slider.closest(".cs-roll-track-container");
    if (num) {
      slider.addEventListener("input", function () {
        num.value = slider.value;
        if (container) updateTrackContainer(container);
      });
      num.addEventListener("input", function () {
        slider.value = num.value === "" ? (slider.getAttribute("data-slider-rest") || "0") : num.value;
        if (container) updateTrackContainer(container);
      });
    }
    if (container) {
      bindTrackMarkClicks(container);
      updateTrackContainer(container);
    }
  });

  function rollFieldBanded(field) {
    var set = false;
    field.querySelectorAll('input[type="number"]').forEach(function (n) {
      if (n.value !== "") set = true;
    });
    return set;
  }

  function applyRollFamily() {
    if (!rollGrid || !familySelect) return;
    var fam = familySelect.value;
    var order = rollCatalog[fam] || [];
    var inFamily = {};
    order.forEach(function (id) { inFamily[id] = true; });
    var lead = [], extra = [], rest = [];
    rollGrid.querySelectorAll("[data-roll-field]").forEach(function (field) {
      var id = Number(field.getAttribute("data-roll-field"));
      if (inFamily[id]) lead.push(field);
      else if (rollFieldBanded(field)) extra.push(field);
      else rest.push(field);
    });
    lead.sort(function (a, b) {
      return order.indexOf(Number(a.getAttribute("data-roll-field"))) -
        order.indexOf(Number(b.getAttribute("data-roll-field")));
    });
    extra.sort(function (a, b) {
      return Number(a.getAttribute("data-roll-field")) - Number(b.getAttribute("data-roll-field"));
    });
    lead.concat(extra).forEach(function (field) {
      field.hidden = false;
      field.querySelectorAll("input").forEach(function (i) { i.disabled = false; });
      rollGrid.appendChild(field);
    });
    rest.forEach(function (field) {
      field.hidden = true;
      field.querySelectorAll("input").forEach(function (i) { i.disabled = true; });
      rollGrid.appendChild(field);
    });

    // Refresh range badges, marks, and track readouts for the active family and size.
    rollGrid.querySelectorAll("[data-roll-field]").forEach(function (field) {
      var id = Number(field.getAttribute("data-roll-field"));
      var meta = currentAttrMeta(id);
      var rangeBadge = field.querySelector('[data-roll-range="' + id + '"]');
      if (rangeBadge && meta) {
        rangeBadge.textContent = meta.range_text || "";
      }
      var marksContainer = field.querySelector('[data-marks-for="' + id + '"]');
      if (marksContainer && meta && meta.marks) {
        marksContainer.innerHTML = "";
        meta.marks.forEach(function (m) {
          var btn = document.createElement("button");
          btn.type = "button";
          btn.className = "cs-roll-mark";
          btn.style.left = m.pct + "%";
          btn.setAttribute("data-pct", m.pct);
          btn.setAttribute("data-val", m.val);
          btn.setAttribute("data-fmt", m.fmt);
          btn.setAttribute("data-tooltip", m.label + ": " + m.fmt);
          btn.setAttribute("aria-label", m.label + ": " + m.fmt);

          var pip = document.createElement("span");
          pip.className = "cs-roll-mark-pip";
          var tip = document.createElement("span");
          tip.className = "cs-roll-mark-tip";
          tip.textContent = m.label + ": " + m.fmt;

          btn.appendChild(pip);
          btn.appendChild(tip);
          marksContainer.appendChild(btn);
        });
        auditMarkTooltips(marksContainer);
      }
      var ticksContainer = field.querySelector('[data-ticks-for="' + id + '"]');
      if (ticksContainer && meta && meta.ticks) {
        ticksContainer.innerHTML = "";
        meta.ticks.forEach(function (t) {
          var sp = document.createElement("span");
          sp.className = "cs-roll-tick" + (t.tone ? " is-" + t.tone : "");
          sp.textContent = t.label;
          ticksContainer.appendChild(sp);
        });
      }
      var container = field.querySelector(".cs-roll-track-container");
      if (container) {
        bindTrackMarkClicks(container);
        updateTrackContainer(container);
      }
    });
  }

  function syncAbyssalState(sourceChange) {
    if (!rollCatalogReady) return;
    var fam = familySelect ? familySelect.value : "";
    var g = catalogByFamily[fam];
    var hasFamily = Boolean(fam && g);
    var hasSizes = Boolean(hasFamily && g.sizes && g.sizes.length > 0);

    // 1. Size dropdown
    if (sizeWrap && sizeSelect) {
      if (hasSizes) {
        sizeWrap.hidden = false;
        var prevSize = sizeSelect.value;
        var optionsValues = Array.prototype.map.call(sizeSelect.options, function (o) { return o.value; });
        var neededValues = [""].concat(g.sizes);
        if (optionsValues.join("|") !== neededValues.join("|")) {
          sizeSelect.innerHTML = '<option value="">Select size...</option>';
          g.sizes.forEach(function (sz) {
            var opt = document.createElement("option");
            opt.value = sz;
            opt.textContent = sz;
            if (sz === prevSize) opt.selected = true;
            sizeSelect.appendChild(opt);
          });
        }
      } else {
        sizeWrap.hidden = true;
        sizeSelect.value = "";
      }
    }

    // 2. Meta group, Meta level, and Original module dropdowns
    var sz = sizeSelect ? sizeSelect.value : "";
    var modEntries = [];
    if (hasFamily && g.module_meta) {
      if (sz && g.module_meta[sz]) {
        modEntries = g.module_meta[sz].slice();
      } else if (!hasSizes && g.module_meta[""]) {
        modEntries = g.module_meta[""].slice();
      } else {
        for (var mk in g.module_meta) {
          modEntries = modEntries.concat(g.module_meta[mk]);
        }
      }
    } else if (hasFamily && g.modules) {
      var rawNames = [];
      if (sz && g.modules[sz]) rawNames = g.modules[sz];
      else if (!hasSizes && g.modules[""]) rawNames = g.modules[""];
      else {
        for (var k in g.modules) rawNames = rawNames.concat(g.modules[k]);
      }
      rawNames.forEach(function (n) { modEntries.push({ name: n, mg: "", ml: -1 }); });
    }

    if (metaGroupWrap && metaGroupSelect) {
      var mgPresent = {};
      modEntries.forEach(function (m) { if (m.mg) mgPresent[m.mg] = true; });
      var availMG = metaGroupOrder.filter(function (o) { return mgPresent[o.slug]; });
      if (hasFamily && availMG.length > 0) {
        metaGroupWrap.hidden = false;
        var prevMG = metaGroupSelect.value;
        var curMGVals = Array.prototype.map.call(metaGroupSelect.options, function (o) { return o.value; });
        var targetMGVals = [""].concat(availMG.map(function (o) { return o.slug; }));
        if (curMGVals.join("|") !== targetMGVals.join("|")) {
          metaGroupSelect.innerHTML = '<option value="">All meta groups</option>';
          availMG.forEach(function (o) {
            var opt = document.createElement("option");
            opt.value = o.slug;
            opt.textContent = o.label;
            if (o.slug === prevMG) opt.selected = true;
            metaGroupSelect.appendChild(opt);
          });
        }
      } else {
        metaGroupWrap.hidden = true;
        metaGroupSelect.value = "";
      }
    }

    var chosenMG = metaGroupSelect ? metaGroupSelect.value : "";
    if (metaLevelWrap && metaLevelSelect) {
      var mlPresent = {};
      modEntries.forEach(function (m) {
        if (chosenMG && m.mg !== chosenMG) return;
        if (typeof m.ml === "number" && m.ml >= 0) mlPresent[m.ml] = true;
      });
      var availML = Object.keys(mlPresent).map(Number).sort(function (a, b) { return a - b; });
      if (hasFamily && availML.length > 0) {
        metaLevelWrap.hidden = false;
        var prevML = metaLevelSelect.value;
        var curMLVals = Array.prototype.map.call(metaLevelSelect.options, function (o) { return o.value; });
        var targetMLVals = [""].concat(availML.map(String));
        if (curMLVals.join("|") !== targetMLVals.join("|")) {
          metaLevelSelect.innerHTML = '<option value="">Any meta level</option>';
          availML.forEach(function (lvl) {
            var opt = document.createElement("option");
            opt.value = String(lvl);
            opt.textContent = "Meta " + lvl;
            if (String(lvl) === prevML) opt.selected = true;
            metaLevelSelect.appendChild(opt);
          });
        }
      } else {
        metaLevelWrap.hidden = true;
        metaLevelSelect.value = "";
      }
    }

    var chosenML = metaLevelSelect && metaLevelSelect.value !== "" ? Number(metaLevelSelect.value) : -1;
    if (sourceWrap && sourceSelect) {
      if (hasFamily) {
        sourceWrap.hidden = false;
        sourceSelect.disabled = false;
        var prevSource = sourceSelect.value;
        var seenName = {};
        var list = [];
        modEntries.forEach(function (m) {
          if (chosenMG && m.mg !== chosenMG) return;
          if (chosenML >= 0 && m.ml !== chosenML) return;
          if (!seenName[m.name]) {
            seenName[m.name] = true;
            list.push(m.name);
          }
        });
        list.sort();
        var curSrcVals = Array.prototype.map.call(sourceSelect.options, function (o) { return o.value; });
        var targetSrcVals = [""].concat(list);
        if (curSrcVals.join("|") !== targetSrcVals.join("|")) {
          sourceSelect.innerHTML = '<option value="">Any original module</option>';
          list.forEach(function (mName) {
            var opt = document.createElement("option");
            opt.value = mName;
            opt.textContent = mName;
            if (mName === prevSource) opt.selected = true;
            sourceSelect.appendChild(opt);
          });
        }
      } else {
        sourceWrap.hidden = true;
        sourceSelect.disabled = true;
        sourceSelect.value = "";
      }
    }

    // 3. Unlock criteria (shared by Contract Search and Abyssal Market):
    // Single-size categories (e.g. Gyrostabilizer, Heavy Warp Scrambler)
    // unlock sliders immediately; multi-size categories unlock once Size
    // or Original module is chosen so unrelated size scales never mix.
    var chosenSize = sizeSelect ? sizeSelect.value : "";
    var chosenSource = sourceSelect ? sourceSelect.value : "";
    var unlocked = Boolean(chosenSize || chosenSource || (hasFamily && !hasSizes));

    if (valuationWrap) valuationWrap.hidden = !unlocked;
    if (slidersWrap) slidersWrap.hidden = !unlocked;
    // The line that names the next step toward the sliders.
    form.querySelectorAll("[data-roll-hint]").forEach(function (p) {
      p.hidden = unlocked || (p.getAttribute("data-roll-hint") === "family") === Boolean(fam);
    });
    syncDerivedBar(fam);

    applyRollFamily();
  }

  function detectModuleSize(name) {
    if (!name) return "";
    var lower = name.toLowerCase();
    if (lower.indexOf("x-large") !== -1 || lower.indexOf("xlarge") !== -1 || lower.indexOf("xl ") !== -1) return "X-Large";
    if (lower.indexOf("capital") !== -1 || lower.indexOf("10000mn") !== -1 || lower.indexOf("50000mn") !== -1) return "Capital";
    if (lower.indexOf("large") !== -1 || lower.indexOf("heavy") !== -1 ||
        lower.indexOf("100mn") !== -1 || lower.indexOf("500mn") !== -1 ||
        lower.indexOf("800mm") !== -1 || lower.indexOf("1600mm") !== -1 ||
        lower.indexOf("corpus ") === 0 || lower.indexOf("gist ") === 0 ||
        lower.indexOf("core x-type") !== -1 || lower.indexOf("core a-type") !== -1 ||
        lower.indexOf("core b-type") !== -1 || lower.indexOf("core c-type") !== -1) return "Large";
    if (lower.indexOf("medium") !== -1 || lower.indexOf("10mn") !== -1 ||
        lower.indexOf("50mn") !== -1 || lower.indexOf("200mm") !== -1 ||
        lower.indexOf("400mm") !== -1 || lower.indexOf("corpum ") === 0 ||
        lower.indexOf("gistum ") === 0 || lower.indexOf("corelum ") === 0) return "Medium";
    if (lower.indexOf("small") !== -1 || lower.indexOf("micro") !== -1 ||
        lower.indexOf("1mn") !== -1 || lower.indexOf("5mn") !== -1 ||
        lower.indexOf("50mm") !== -1 || lower.indexOf("100mm") !== -1 ||
        lower.indexOf("corpii ") === 0 || lower.indexOf("gistii ") === 0 ||
        lower.indexOf("coreli ") === 0) return "Small";
    return "";
  }

  if (familySelect) {
    familySelect.addEventListener("change", function () {
      if (sizeSelect) sizeSelect.value = "";
      if (metaGroupSelect) metaGroupSelect.value = "";
      if (metaLevelSelect) metaLevelSelect.value = "";
      if (sourceSelect) sourceSelect.value = "";
      syncAbyssalState(false);
    });
  }
  if (sizeSelect) {
    sizeSelect.addEventListener("change", function () {
      if (metaGroupSelect) metaGroupSelect.value = "";
      if (metaLevelSelect) metaLevelSelect.value = "";
      if (sourceSelect) sourceSelect.value = "";
      syncAbyssalState(false);
    });
  }
  if (metaGroupSelect) {
    metaGroupSelect.addEventListener("change", function () {
      if (metaLevelSelect) metaLevelSelect.value = "";
      if (sourceSelect) sourceSelect.value = "";
      syncAbyssalState(false);
    });
  }
  if (metaLevelSelect) {
    metaLevelSelect.addEventListener("change", function () {
      if (sourceSelect) sourceSelect.value = "";
      syncAbyssalState(false);
    });
  }
  if (sourceSelect) {
    sourceSelect.addEventListener("change", function () {
      var chosenSource = sourceSelect.value;
      if (chosenSource && sizeSelect) {
        var detectedSize = "";
        var fam = familySelect ? familySelect.value : "";
        var g = catalogByFamily[fam];
        if (g && g.modules) {
          for (var sz in g.modules) {
            if (g.modules[sz] && g.modules[sz].indexOf(chosenSource) !== -1) {
              detectedSize = sz;
              break;
            }
          }
        }
        if (!detectedSize) {
          detectedSize = detectModuleSize(chosenSource);
        }
        if (detectedSize && sizeSelect.value !== detectedSize) {
          sizeSelect.value = detectedSize;
        }
      }
      syncAbyssalState(true);
    });
  }
  if (familySelect && rollCatalogLoad) {
    rollCatalogLoad.then(function () { syncAbyssalState(false); });
  }

  // ---- security floor readout -------------------------------------------
  // The floor prints beside its slider with one decimal;
  // the slider itself is the submitted value, so the
  // readout is display only.
  document.querySelectorAll(".cs-secslider").forEach(function (slider) {
    var pair = slider.closest(".cs-secpair");
    var out = pair ? pair.querySelector("[data-sec-val]") : null;
    if (!out) return;
    slider.addEventListener("input", function () {
      out.textContent = Number(slider.value).toFixed(1);
    });
  });

  }

  // ---- live feed (the unfiltered listing) ---------------------------------
  // The default listing, newest first, streams the contracts a
  // sweep adds (/contracts/search/stream). Each new contract slots
  // in at its place in the server's order and stays highlighted
  // until it has been seen; the page keeps its page size, so the
  // oldest rows drop off the bottom. The newest contract seen is
  // remembered, so coming back highlights what arrived meanwhile.
  function contractID(row) {
    return +row.getAttribute("data-contract") || 0;
  }
  var feed = window.esLive.seen("cs-seen", contractID, 5);

  function applyLiveRows(ev) {
    var body = document.querySelector("[data-cs-live-rows]");
    if (!body || !ev || !ev.rows) return;
    var have = {};
    body.querySelectorAll("tr.cs-row").forEach(function (row) { have[contractID(row)] = row; });
    var size = body.querySelectorAll("tr.cs-row").length;
    // Walk the server's order from the bottom up, so each new
    // contract goes in just above the next one the page has.
    var anchor = null;
    for (var i = ev.rows.length - 1; i >= 0; i--) {
      var r = ev.rows[i];
      if (have[r.id]) {
        anchor = have[r.id];
        continue;
      }
      if (!anchor) continue; // older than everything shown here
      var holder = document.createElement("tbody");
      holder.innerHTML = r.html;
      var row = holder.querySelector("tr.cs-row");
      if (!row) continue;
      var nodes = Array.prototype.slice.call(holder.children);
      nodes.forEach(function (n) { body.insertBefore(n, anchor); });
      feed.arrived(row, body.querySelectorAll("tr.cs-row"));
      anchor = row;
    }
    var rows = body.querySelectorAll("tr.cs-row");
    for (var j = size; j < rows.length; j++) {
      var gone = rows[j];
      window.esLive.drop(gone);
      gone.remove();
    }
    // The pick survives the feed: the inspector stays open
    // and its row, while it is still listed, stays marked.
    var con = csConsole(body);
    if (con) {
      var pick = new URLSearchParams(window.location.search).get("pick") || "";
      csMarkPicked(con, /^[0-9]+$/.test(pick) ? pick : "");
    }
  }

  init();
  document.addEventListener("evesynapse:content-will-swap", function () {
    if (drawerFit) drawerFit.stop();
  });
  document.addEventListener("evesynapse:content-ready", init);
  window.esLive.page(function () {
    var body = document.querySelector("[data-cs-live-rows]");
    if (!body) return null;
    feed.opened(body, body.querySelectorAll("tr.cs-row"));
    return { url: "/contracts/search/stream", pill: document.querySelector("[data-live-pill]"), on: { contracts: applyLiveRows } };
  });
})();
