// Shared tooltip: the builder every item tooltip in the app
// renders through (FitTipUI below: the fitting workbench, the
// read-only fit pages, requirement icons), loaded before
// fit.js on fitting pages and on its own by pages that only
// need the tooltips. The requirement icon wiring at the end is
// delegated from the document, so content swaps cannot detach
// it; its tooltip is appended to the body, clear of any
// scrolling pane.

// --- item sheets and the info drawer -----------------------------
// FitSheet fetches a type's static sheet (/items/sheet/{id}.json:
// the tooltip's rows and the full sheet's HTML) once per page and
// keeps it. FitSheet.open shows the full sheet in the info drawer, a
// manual popover in the top layer: a side panel, the whole screen
// on a phone, with its close control on top. Any element carrying
// data-fit-info="<type id>" opens it.
//
// A type with variations, implant levels or booster strengths (the
// sheet's compare flag) gets a second tab, Compare: the priced table
// from /items/compare/{id}.json, each figure marked against the
// opened type. A page that edits a fit registers a swapper
// (FitSheet.setSwapper): given the element the drawer was opened
// from, it answers whether that is a fitted item it can replace, and
// then each other row offers to fit that one in its place. After a
// swap the drawer follows the new type, so variants can be tried in
// turn.
var FitSheet = (function () {
  var cache = {};
  function get(id) {
    id = String(id || "");
    var url = "";
    if (/^[0-9]+$/.test(id)) {
      url = "/items/sheet/" + id + ".json";
    } else if (/^abyssal:[0-9]+$/.test(id)) {
      url = "/items/sheet/abyssal/" + id.slice(8) + ".json";
    } else {
      return Promise.resolve(null);
    }
    if (!cache[id]) {
      cache[id] = fetch(url, { headers: { "Accept": "application/json" } })
        .then(function (r) { return r.ok ? r.json() : null; })
        .catch(function () { return null; })
        .then(function (d) { if (!d) delete cache[id]; return d; });
    }
    return cache[id];
  }
  // The compare table carries prices, so it is fetched on each open
  // (the browser keeps it a few minutes).
  function getCompare(id) {
    return fetch("/items/compare/" + id + ".json", { headers: { "Accept": "application/json" } })
      .then(function (r) { return r.ok ? r.json() : null; })
      .catch(function () { return null; });
  }
  var drawer = null, title = null, sub = null, link = null, tabs = null, body = null, cmp = null;
  var opener = null, want = "", swapper = null, swap = null, tab = "details", cmpFor = "";
  function tabButton(key, label) {
    var b = document.createElement("button");
    b.type = "button";
    b.setAttribute("role", "tab");
    b.setAttribute("data-fit-info-tab", key);
    b.textContent = label;
    b.addEventListener("click", function () { showTab(key); });
    return b;
  }
  function build() {
    drawer = document.createElement("aside");
    drawer.className = "fit-info";
    drawer.setAttribute("popover", "manual");
    drawer.setAttribute("aria-labelledby", "fit-info-title");
    var head = document.createElement("div");
    head.className = "fit-info-head";
    var close = document.createElement("button");
    close.type = "button";
    close.className = "modal-close";
    close.textContent = "\u00d7";
    close.setAttribute("aria-label", "Close");
    close.addEventListener("click", function () { hide(true); });
    var names = document.createElement("div");
    names.className = "fit-info-names";
    title = document.createElement("h2");
    title.id = "fit-info-title";
    sub = document.createElement("span");
    sub.className = "fit-info-sub";
    names.appendChild(title);
    names.appendChild(sub);
    link = document.createElement("a");
    link.className = "fit-info-link";
    link.textContent = "Item page";
    head.appendChild(names);
    head.appendChild(link);
    head.appendChild(close);
    tabs = document.createElement("div");
    tabs.className = "l-tabbar fit-info-tabs";
    tabs.setAttribute("role", "tablist");
    tabs.setAttribute("aria-label", "Item details");
    tabs.appendChild(tabButton("details", "Details"));
    tabs.appendChild(tabButton("compare", "Compare"));
    tabs.hidden = true;
    var bar = document.createElement("div");
    bar.className = "fit-info-bar";
    bar.appendChild(head);
    bar.appendChild(tabs);
    body = document.createElement("div");
    body.className = "fit-info-body";
    body.setAttribute("role", "tabpanel");
    cmp = document.createElement("div");
    cmp.className = "fit-info-body fit-info-cmp";
    cmp.setAttribute("role", "tabpanel");
    cmp.hidden = true;
    drawer.appendChild(bar);
    drawer.appendChild(body);
    drawer.appendChild(cmp);
    document.body.appendChild(drawer);
  }
  function isOpen() { return !!drawer && drawer.matches(":popover-open"); }
  function hide(refocus) {
    if (!isOpen()) return;
    want = "";
    drawer.hidePopover();
    if (refocus !== false && opener && opener.isConnected && opener.focus) {
      try { opener.focus({ preventScroll: true }); } catch (e) {}
    }
    opener = null;
    swap = null;
  }
  function outside(el, ev) {
    var t = ev.target;
    if (!t || !el) return false;
    if (t === el) {
      if (typeof ev.clientX !== "number" || typeof ev.clientY !== "number" || !el.getBoundingClientRect) return false;
      var r = el.getBoundingClientRect();
      if (!r.width && !r.height) return false;
      return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
    }
    if (el.contains) return !el.contains(t);
    return !(t.closest && t.closest(".fit-info"));
  }
  function showTab(key) {
    tab = key === "compare" && !tabs.hidden ? "compare" : "details";
    var bs = tabs.querySelectorAll("[data-fit-info-tab]");
    for (var i = 0; i < bs.length; i++) {
      var on = bs[i].getAttribute("data-fit-info-tab") === tab;
      bs[i].classList.toggle("on", on);
      bs[i].setAttribute("aria-selected", on ? "true" : "false");
    }
    drawer.classList.toggle("is-wide", tab === "compare");
    body.hidden = tab !== "details";
    cmp.hidden = tab !== "compare";
    drawer.scrollTop = 0;
    if (tab === "compare" && cmpFor !== want) loadCompare(want);
  }
  function note(msg) {
    var p = cmp.querySelector(".fit-info-msg");
    if (!p) {
      p = document.createElement("p");
      p.className = "fit-info-msg";
      p.setAttribute("role", "status");
      cmp.insertBefore(p, cmp.firstChild);
    }
    p.textContent = msg;
  }
  function loadCompare(id) {
    cmpFor = id;
    cmp.textContent = "";
    var wait = document.createElement("p");
    wait.className = "fit-info-wait";
    wait.textContent = "Loading the comparison";
    cmp.appendChild(wait);
    getCompare(id).then(function (d) {
      if (cmpFor !== id || want !== id) return; // a later open won
      cmp.textContent = "";
      if (!d) {
        cmpFor = "";
        var p = document.createElement("p");
        p.className = "fit-info-wait";
        p.textContent = "The comparison couldn't be loaded. Try again in a moment.";
        cmp.appendChild(p);
        return;
      }
      var panel = document.createElement("section");
      panel.className = "l-panel is-vars";
      var h = document.createElement("h3");
      h.textContent = (swap ? "Swap or compare" : "Compare") + " ";
      var n = document.createElement("small");
      n.textContent = String(d.rows);
      h.appendChild(n);
      panel.appendChild(h);
      var wrap = document.createElement("div");
      // The server's own escaped template output (itemsheet.html).
      wrap.innerHTML = d.html;
      while (wrap.firstChild) panel.appendChild(wrap.firstChild);
      if (swap) addSwaps(panel);
      cmp.appendChild(panel);
    });
  }
  // addSwaps puts a fit control on every row but the opened type's.
  function addSwaps(panel) {
    var rows = panel.querySelectorAll("tr[data-type-id]");
    for (var i = 0; i < rows.length; i++) {
      var tr = rows[i];
      if (tr.classList.contains("is-cur")) continue;
      var cell = tr.querySelector("th");
      var a = cell && cell.querySelector("a");
      if (!a) continue;
      var b = document.createElement("button");
      b.type = "button";
      b.className = "fit-info-swap";
      b.textContent = swap.label;
      b.setAttribute("aria-label", swap.label + " " + a.textContent + " instead");
      (function (to, name) {
        b.addEventListener("click", function () {
          if (!swap) return;
          var refused = swap.apply(swap.from, to, name);
          if (refused) { note(refused); return; }
          swap.from = to;
          open(to, null, true);
        });
      })(tr.getAttribute("data-type-id"), a.textContent);
      cell.appendChild(b);
    }
  }
  // open shows a type's sheet. keepSwap carries the swap in progress
  // over to the type just fitted, on the Compare tab.
  function open(id, from, keepSwap) {
    if (!drawer) build();
    if (!drawer.showPopover) return;
    want = String(id);
    cmpFor = "";
    if (!keepSwap) {
      opener = from || document.activeElement;
      swap = null;
      tab = "details";
      if (swapper && opener) {
        var s = null;
        try { s = swapper(opener); } catch (e) { s = null; }
        if (s && s.apply) swap = { from: want, label: s.label || "Fit", apply: s.apply };
      }
    }
    title.textContent = "Loading";
    sub.textContent = "";
    link.removeAttribute("href");
    link.hidden = true;
    tabs.hidden = true;
    body.textContent = "";
    cmp.textContent = "";
    showTab("details");
    if (!isOpen()) drawer.showPopover();
    drawer.scrollTop = 0;
    get(id).then(function (d) {
      if (want !== String(id)) return; // a later open won
      if (!d) {
        title.textContent = "Details unavailable";
        body.textContent = "This item's details couldn't be loaded. Try again in a moment.";
        return;
      }
      title.textContent = d.name;
      sub.textContent = d.group || "";
      link.href = d.url;
      link.hidden = false;
      // The server's own escaped template output (itemsheet.html).
      body.innerHTML = d.html;
      tabs.hidden = !d.compare;
      showTab(keepSwap && d.compare ? "compare" : "details");
      try { drawer.querySelector(keepSwap && d.compare ? '[data-fit-info-tab="compare"]' : ".modal-close").focus({ preventScroll: true }); } catch (e) {}
    });
  }
  // setSwapper registers the page's swapper: fn(opener) returns null,
  // or { label, apply(fromID, toID, name) } where apply fits toID in
  // fromID's place and returns "" or the reason it could not.
  function setSwapper(fn) { swapper = typeof fn === "function" ? fn : null; }
  document.addEventListener("click", function (ev) {
    if (!isOpen()) return;
    if (ev.target && ev.target.closest && ev.target.closest("[data-fit-info], .fit-tip-info")) return;
    if (outside(drawer, ev)) hide(false);
  }, true);
  document.addEventListener("click", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest("[data-fit-info]") : null;
    if (!t) return;
    ev.preventDefault();
    open(t.getAttribute("data-fit-info"), t);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && isOpen()) hide(true);
  });
  // Close the top-layer drawer when swap.js navigates to another page
  // (e.g. clicking "Item page" or a linked item inside the sheet) before
  // fitting.css is pruned and leaves the popover unstyled over <main>.
  document.addEventListener("evesynapse:content-will-swap", function () {
    hide(false);
  });
  return { get: get, open: function (id, from) { open(id, from, false); }, close: hide, setSwapper: setSwapper };
})();

// --- shared module tooltip ------------------------------------
// One tooltip builder for every surface that shows a fitted
// module: the workbench editor and the read-only workbenches
// (a public fit's page). The content is identical everywhere,
// name, group, meta, the server's computed stat rows
// (data-tip-lines: "label|value|class" rows, the class good or
// bad when the effective value beats or trails the module's
// base value), and the loaded charge. State buttons render
// only when the caller passes a state handler AND the element
// carries states; read-only surfaces do neither, so their
// tooltips are information-only by construction.
var FitTipUI = (function () {
  // Rows carry the shared attribute classes (attr-row, attr-g,
  // attr-k, attr-v, attr-res, attr-rc: item_primitives.css) beside
  // the fit-tip-* ones the workbench's rules and scripts still use.
  // Glyphs: one small line drawing per kind of figure, colored by
  // the kind. The drawings are the shared fg-* symbols in base.html,
  // the same ones the workbench's templates use; the kind of each
  // row comes from the server (itemsheet.KindForLabel / RowKind).
  var SVGNS = "http://www.w3.org/2000/svg";
  function glyph(kind) {
    var svg = document.createElementNS(SVGNS, "svg");
    svg.setAttribute("viewBox", "0 0 16 16");
    svg.setAttribute("aria-hidden", "true");
    svg.setAttribute("class", "fit-tip-g attr-g");
    if (kind) {
      var use = document.createElementNS(SVGNS, "use");
      use.setAttribute("href", "#fg-" + kind);
      svg.appendChild(use);
    }
    return svg;
  }
  // One label/figure row; kind picks its glyph and color.
  function lineRow(label, value, kind, cls) {
    var r = document.createElement("div");
    r.className = "fit-tip-line attr-row" + (kind ? " k-" + kind : "");
    r.appendChild(glyph(kind));
    var k = document.createElement("span");
    k.className = "fit-tip-k attr-k";
    k.textContent = label;
    var v = document.createElement("span");
    v.className = "fit-tip-v attr-v" + (cls ? " " + cls : "");
    v.textContent = value;
    r.appendChild(k);
    r.appendChild(v);
    return r;
  }
  // A layer's resists: glyph, layer name, then four damage-type
  // cells, each filled to its figure.
  var RES_KINDS = ["em", "th", "kin", "exp"];
  var LAYER_NAMES = { shield: "Shield", armor: "Armor", structure: "Hull", bonus: "Resist bonus" };
  function resistRow(layer, figs) {
    var r = document.createElement("div");
    r.className = "fit-tip-res attr-res k-" + layer;
    r.appendChild(glyph(layer));
    var k = document.createElement("span");
    k.className = "fit-tip-k attr-k";
    k.textContent = LAYER_NAMES[layer] || layer;
    r.appendChild(k);
    for (var i = 0; i < 4; i++) {
      var raw = String(figs[i] || "0");
      var n = Math.abs(parseFloat(raw)) || 0;
      var c = document.createElement("span");
      c.className = "fit-tip-rc attr-rc res-" + RES_KINDS[i];
      c.title = RES_KINDS[i].toUpperCase() + " " + raw + "%";
      var bar = document.createElement("span");
      bar.className = "fit-tip-rbar attr-rbar";
      bar.style.width = Math.min(100, n) + "%";
      var t = document.createElement("span");
      t.textContent = raw.charAt(0) === "+" ? raw : String(Math.round(n * 10) / 10);
      c.appendChild(bar);
      c.appendChild(t);
      r.appendChild(c);
    }
    return r;
  }
  function build(slot, opts) {
    opts = opts || {};
    var name = slot.getAttribute("data-tip-name") || "";
    if (!name) return null;
    var sub = slot.getAttribute("data-tip-sub") || "";
    var tipEl = document.createElement("div");
    tipEl.className = "fit-tip";
    tipEl.setAttribute("role", "tooltip");
    var h = document.createElement("div");
    h.className = "fit-tip-name";
    h.textContent = name;
    tipEl.appendChild(h);
    if (sub) {
      var s = document.createElement("div");
      s.className = "fit-tip-sub";
      s.textContent = sub;
      tipEl.appendChild(s);
    }
    var linesAttr = slot.getAttribute("data-tip-lines") || "";
    if (linesAttr) {
      var rows = document.createElement("div");
      rows.className = "fit-tip-lines";
      var kinds = false;
      linesAttr.split(";").forEach(function (row) {
        var f = row.split("|");
        if (f.length < 2 || !f[0]) return;
        if (f[3]) kinds = true;
        rows.appendChild(lineRow(f[0], f[1], f[3] || "", f[2]));
      });
      // Rows without a kind of figure (market figures) drop the
      // glyph column instead of leaving it empty.
      if (!kinds) rows.className += " fit-tip-lines--plain";
      tipEl.appendChild(rows);
    } else {
      var lines = [];
      var meta = slot.getAttribute("data-tip-meta") || "";
      var cpu = slot.getAttribute("data-tip-cpu") || "";
      var pg = slot.getAttribute("data-tip-pg") || "";
      var stat = slot.getAttribute("data-tip-stat") || "";
      if (meta) lines.push(meta);
      if (cpu) lines.push(cpu);
      if (pg) lines.push(pg);
      if (stat) lines.push(stat);
      if (lines.length) {
        var d = document.createElement("div");
        d.className = "fit-tip-stats";
        d.textContent = lines.join(" · ");
        tipEl.appendChild(d);
      }
    }
    // The type's own sheet: its top rows when the curated rows say
    // only what the module costs (CPU, powergrid, capacitor) or there
    // are none (rigs, damage controls, implants, charges), and an
    // Info control that opens the full sheet. Curated rows that say
    // what the module does are the fitted, skill-adjusted figures,
    // so the sheet's base figures are not repeated under them.
    var typeID = slot.getAttribute("data-tip-type") || "";
    var costOnly = !linesAttr || linesAttr.split(";").every(function (row) {
      var label = row.split("|")[0];
      return !label || label === "CPU" || label === "PG" || label === "Cap";
    });
    if (typeID && costOnly) {
      var sheetRows = document.createElement("div");
      sheetRows.className = "fit-tip-lines";
      tipEl.appendChild(sheetRows);
      FitSheet.get(typeID).then(function (d) {
        if (!d || !d.top || !d.top.length || !tipEl.isConnected) return;
        d.top.forEach(function (row) {
          if (row.r && row.l) sheetRows.appendChild(resistRow(row.l, row.r));
          else sheetRows.appendChild(lineRow(row.k, row.v, row.s || "", ""));
        });
        if (tipEl._replace) tipEl._replace();
      });
    }
    var charge = slot.getAttribute("data-tip-charge") || "";
    if (charge) {
      var c = document.createElement("div");
      c.className = "fit-tip-stats";
      c.textContent = charge;
      tipEl.appendChild(c);
    }
    // A note under the figures (data-tip-note): why the item is
    // flagged, as the Sector HMAP's shock border.
    var tipNote = slot.getAttribute("data-tip-note") || "";
    if (tipNote) {
      var nt = document.createElement("div");
      nt.className = "fit-tip-note";
      nt.textContent = tipNote;
      tipEl.appendChild(nt);
    }
    // Module states: the server lists only the states this
    // module can take; the current one is highlighted. Tapping
    // a state applies it through the caller's handler and
    // re-simulates; the tooltip re-opens on the new state
    // once the workbench re-renders.
    var tipStates = slot.getAttribute("data-tip-states") || "";
    var tipState = slot.getAttribute("data-tip-state") || "";
    var tipKey = slot.getAttribute("data-tip-key") || "";
    if (opts.onState && tipStates && tipKey) {
      var labels = { offline: "Offline", online: "Online", active: "Active", overheated: "Overheat" };
      var row = document.createElement("div");
      row.className = "l-seg fit-tip-states";
      row.setAttribute("role", "group");
      row.setAttribute("aria-label", "Module state");
      tipStates.split(",").forEach(function (s) {
        if (!labels[s]) return;
        var b = document.createElement("button");
        b.type = "button";
        b.className = "fit-tip-state" + (s === tipState ? " on" : "");
        b.textContent = labels[s];
        b.setAttribute("aria-pressed", s === tipState ? "true" : "false");
        (function (st, btn) {
          btn.addEventListener("click", function (ev) {
            ev.stopPropagation();
            // Optimistic highlight; the re-render confirms it.
            var sibs = row.querySelectorAll(".fit-tip-state");
            for (var k = 0; k < sibs.length; k++) {
              sibs[k].classList.remove("on");
              sibs[k].setAttribute("aria-pressed", "false");
            }
            btn.classList.add("on");
            btn.setAttribute("aria-pressed", "true");
            opts.onState(tipKey, st);
          });
        })(s, b);
        row.appendChild(b);
      });
      tipEl.appendChild(row);
    }
    var acts = document.createElement("div");
    acts.className = "fit-tip-acts";
    if (typeID) {
      var info = document.createElement("button");
      info.type = "button";
      info.className = "fit-tip-info";
      info.textContent = "Info";
      info.setAttribute("aria-label", "Details of " + name);
      info.addEventListener("click", function (ev) {
        ev.stopPropagation();
        ev.preventDefault();
        if (opts.onClose) opts.onClose();
        var abID = slot && slot.getAttribute ? slot.getAttribute("data-fit-abyssal") : "";
        FitSheet.open(abID ? ("abyssal:" + abID) : typeID, slot);
      });
      acts.appendChild(info);
    }
    if (opts.onRemove) {
      var rm = document.createElement("button");
      rm.type = "button";
      rm.className = "fit-tip-remove";
      rm.textContent = "Remove";
      rm.title = "Remove (Alt click)";
      rm.setAttribute("aria-label", "Remove " + name);
      rm.addEventListener("click", function (ev) {
        ev.stopPropagation();
        opts.onRemove(slot);
      });
      acts.appendChild(rm);
    }
    if (acts.firstChild) tipEl.appendChild(acts);
    var x = document.createElement("button");
    x.className = "fit-tip-x";
    x.setAttribute("aria-label", "Close");
    x.textContent = "×";
    x.addEventListener("click", function (ev) { ev.stopPropagation(); if (opts.onClose) opts.onClose(); });
    tipEl.appendChild(x);
    return tipEl;
  }
  // Anchors the (already appended) tooltip. A ring slot's tooltip
  // sits beside the slot, offset outward by where the slot is on the
  // ring, right of a slot on the right, above one at the top,
  // diagonally out from one in between, the way the game places
  // it: never over the neighboring slots, never in the middle. It
  // may run past the workbench over the panels beside it, as in
  // game; it is only kept inside the window's width. A module list
  // row's (.modrow) sits beside the whole list section, aligned
  // with its row, so it never covers the rows below it. A list
  // chip's opens at the pointer (at: the event's clientX and
  // clientY), just below and right of it, or beside its row when
  // no pointer opened it (the keyboard), inside the workbench.
  // Positions are relative to the workbench, the offset parent
  // (position: relative).
  function place(tipEl, slot, wb, at) {
    // Rows that arrive later (the sheet) re-place the tooltip.
    tipEl._replace = function () { if (tipEl.isConnected && slot.isConnected) place(tipEl, slot, wb, at); };
    var wr = wb.getBoundingClientRect();
    var sr = slot.getBoundingClientRect();
    var ring = slot.closest ? slot.closest(".fit-visual") : null;
    var tx, ty, tw, th;
    var gap = 8, edge = 8;
    function clamp() {
      if (tx + tw > wr.width - edge) tx = wr.width - tw - edge;
      if (tx < edge) tx = edge;
      if (ty + th > wr.height - edge) ty = wr.height - th - edge;
      if (ty < edge) ty = edge;
    }
    if (ring) {
      var vr = ring.getBoundingClientRect();
      var cx = vr.left + vr.width / 2, cy = vr.top + vr.height / 2;
      var sx = sr.left + sr.width / 2, sy = sr.top + sr.height / 2;
      var dx = sx - cx, dy = sy - cy;
      var len = Math.sqrt(dx * dx + dy * dy) || 1;
      var ux = dx / len, uy = dy / len;
      tw = tipEl.offsetWidth || 190;
      th = tipEl.offsetHeight || 110;
      // Outward on each axis that points outward; centered on the
      // slot along an axis that barely does.
      var lean = 0.38;
      var left, top;
      if (ux > lean) left = sr.right + gap;
      else if (ux < -lean) left = sr.left - gap - tw;
      else left = sx - tw / 2;
      if (uy > lean) top = sr.bottom + gap;
      else if (uy < -lean) top = sr.top - gap - th;
      else top = sy - th / 2;
      // Where the outward side runs past the window (or under the
      // site's header) it flips to the slot's other side, toward the
      // ring's hole; then it is kept inside the window.
      var docEl = document.documentElement;
      var vw = (docEl && docEl.clientWidth) || window.innerWidth || Infinity;
      var vh = (docEl && docEl.clientHeight) || window.innerHeight || Infinity;
      // The site header and the section tabs stay stuck at the top.
      var topEdge = 0;
      var bars = document.querySelectorAll("body > header, nav.section-tabs");
      for (var b = 0; b < bars.length; b++) {
        var br = bars[b].getBoundingClientRect();
        if (br.top <= 1) topEdge = Math.max(topEdge, br.bottom);
      }
      topEdge += edge;
      if (ux > lean && left + tw > vw - edge) left = sr.left - gap - tw;
      else if (ux < -lean && left < edge) left = sr.right + gap;
      if (uy < -lean && top < topEdge) top = sr.bottom + gap;
      else if (uy > lean && top + th > vh - edge) top = sr.top - gap - th;
      left = Math.max(edge, Math.min(left, vw - tw - edge));
      if (th < vh - topEdge - edge) top = Math.max(topEdge, Math.min(top, vh - th - edge));
      tipEl.style.left = Math.round(left - wr.left) + "px";
      tipEl.style.top = Math.round(top - wr.top) + "px";
      return;
    }
    tw = tipEl.offsetWidth || 190;
    th = tipEl.offsetHeight || 110;
    if (slot.classList && slot.classList.contains("modrow")) {
      // Beside the list, not at the pointer over the rows under
      // it: outside the list section on the side with room (the
      // side toward the window's middle when both fit), aligned
      // with the hovered row and kept inside the window. Only a
      // window too narrow for either side falls back to under
      // (or over) the row.
      var list = slot.closest ? (slot.closest(".slotsec") || slot) : slot;
      var lr = list.getBoundingClientRect();
      var docEl2 = document.documentElement;
      var vw2 = (docEl2 && docEl2.clientWidth) || window.innerWidth || Infinity;
      var vh2 = (docEl2 && docEl2.clientHeight) || window.innerHeight || Infinity;
      var topEdge2 = edge;
      var bars2 = document.querySelectorAll("body > header, nav.section-tabs");
      for (var b2 = 0; b2 < bars2.length; b2++) {
        var br2 = bars2[b2].getBoundingClientRect();
        if (br2.top <= 1) topEdge2 = Math.max(topEdge2, br2.bottom + edge);
      }
      var listLeft = lr.left - gap - tw;
      var listRight = lr.right + gap;
      var fitsLeft = listLeft >= edge;
      var fitsRight = listRight + tw <= vw2 - edge;
      var left2, top2 = sr.top;
      if (fitsLeft && fitsRight) left2 = lr.left + lr.width / 2 > vw2 / 2 ? listLeft : listRight;
      else if (fitsLeft) left2 = listLeft;
      else if (fitsRight) left2 = listRight;
      else {
        left2 = Math.max(edge, Math.min(sr.left, vw2 - tw - edge));
        top2 = sr.bottom + gap;
        if (top2 + th > vh2 - edge && sr.top - gap - th >= topEdge2) top2 = sr.top - gap - th;
      }
      if (th < vh2 - topEdge2 - edge) top2 = Math.max(topEdge2, Math.min(top2, vh2 - th - edge));
      tipEl.style.left = Math.round(left2 - wr.left) + "px";
      tipEl.style.top = Math.round(top2 - wr.top) + "px";
      return;
    }
    if (at && at.x >= 0) {
      // Clear of the pointer, so the row under it stays in view;
      // flipped to the pointer's left or above it near an edge.
      var off = 12;
      tx = at.x - wr.left + off;
      ty = at.y - wr.top + off;
      if (tx + tw > wr.width - edge) tx = at.x - wr.left - off - tw;
      if (ty + th > wr.height - edge && at.y - wr.top - off - th >= edge) ty = at.y - wr.top - off - th;
      clamp();
    } else {
      var right = sr.right - wr.left + 10;
      var left = sr.left - wr.left - tw - 10;
      if (right + tw <= wr.width - edge) tx = right;
      else if (left >= edge) tx = left;
      else tx = sr.left - wr.left;
      ty = sr.top - wr.top;
      if (tx === sr.left - wr.left) {
        // No room on either side: under the row, the last resort.
        ty = sr.bottom - wr.top + 10;
      }
      clamp();
    }
    tipEl.style.left = Math.round(tx) + "px";
    tipEl.style.top = Math.round(ty) + "px";
  }
  return { build: build, place: place, glyph: glyph };
})();

// --- requirement icon and hover card tooltips ----------------
// Surfaces that render item requirements as icons (.req-icon,
// from the shared reqicons template partial) get the shared
// tooltip on hover or tap: the item's name, the quantity
// needed, and its average sell and buy. Mirrors the read-only
// workbench wiring's timing and close rules.
//
// Any other element carrying data-tip-hover and the data-tip-*
// fields gets the same tooltip on mouse hover only, opened at the
// pointer: a tap still follows its link. Its title stays the fallback
// without JS and is held back while the tooltip shows, so the
// browser's own tip does not stack on it.
//
// A module list row (.modrow) waits for the pointer to rest on it
// for 500ms first, the rack rows' delay in the fitting editor, so
// scanning down the list does not pop a tooltip on every row it
// crosses. FitTipUI.place puts that one beside the list.
(function () {
  var tipEl = null;
  var hoverEl = null;
  var closeTimer = null;
  var openTimer = null;
  var pendingEl = null;
  var hoverTitleNode = null;
  function cancelOpen() {
    if (openTimer) clearTimeout(openTimer);
    openTimer = null;
    pendingEl = null;
  }
  function closeTip() {
    cancelOpen();
    if (tipEl && tipEl.parentNode) tipEl.parentNode.removeChild(tipEl);
    if (hoverEl && hoverEl.classList) hoverEl.classList.remove("is-tip");
    if (hoverEl && hoverEl.hasAttribute("data-tip-title")) {
      hoverEl.setAttribute("title", hoverEl.getAttribute("data-tip-title"));
      hoverEl.removeAttribute("data-tip-title");
    }
    if (hoverEl && hoverTitleNode) {
      hoverEl.appendChild(hoverTitleNode);
      hoverTitleNode = null;
    }
    tipEl = null;
    hoverEl = null;
  }
  function showTip(el, at) {
    closeTip();
    tipEl = FitTipUI.build(el, { onClose: closeTip });
    if (!tipEl) return;
    hoverEl = el;
    if (el.classList) el.classList.add("is-tip");
    if (el.hasAttribute("data-tip-hover")) {
      if (el.hasAttribute("title")) {
        el.setAttribute("data-tip-title", el.getAttribute("title"));
        el.removeAttribute("title");
      }
      var svgTitle = el.querySelector && el.querySelector(":scope > title");
      if (svgTitle) {
        hoverTitleNode = svgTitle;
        svgTitle.remove();
      }
    }
    tipEl.style.visibility = "hidden";
    document.body.appendChild(tipEl);
    FitTipUI.place(tipEl, el, document.body, at);
    // A hover card at the pointer stays inside the window: above the
    // pointer when it would run past the bottom edge.
    if (at) {
      var r = tipEl.getBoundingClientRect(), vh = window.innerHeight || 0;
      if (vh && r.bottom > vh - 8) {
        var up = at.y - 12 - r.height >= 8 ? r.top - (at.y - 12 - r.height) : r.bottom - (vh - 8);
        tipEl.style.top = Math.round(parseFloat(tipEl.style.top) - up) + "px";
      }
    }
    tipEl.style.visibility = "";
  }
  function scheduleClose() {
    if (closeTimer) clearTimeout(closeTimer);
    closeTimer = setTimeout(function () {
      closeTimer = null;
      if (tipEl && !tipEl.matches(":hover")) closeTip();
    }, 150);
  }
  function iconOf(ev) {
    return ev.target && ev.target.closest ? ev.target.closest(".req-icon, [data-tip-hover]") : null;
  }
  var lastTouch = 0;
  var handledTouchTip = 0;
  function coarsePointer() {
    return !!(window.matchMedia && window.matchMedia("(hover: none)").matches);
  }
  function isTouchInput(ev) {
    return ev && (ev.pointerType === "touch" || ev.pointerType === "pen");
  }
  document.addEventListener("pointerdown", function (ev) {
    if (isTouchInput(ev)) lastTouch = Date.now();
  }, true);
  document.addEventListener("pointerup", function (ev) {
    if (!isTouchInput(ev)) return;
    lastTouch = Date.now();
    var el = iconOf(ev);
    if (el && el.hasAttribute("data-tip-hover") && !(el.closest && el.closest("a[href]"))) {
      handledTouchTip = Date.now();
      if (hoverEl === el && tipEl) { closeTip(); return; }
      showTip(el, { x: ev.clientX, y: ev.clientY });
    }
  });
  document.addEventListener("mouseover", function (ev) {
    // A touch tap synthesizes a mouseover first; on coarse or recent
    // touch pointers, pointerup/click is the opener instead, so the
    // first tap pins the tooltip rather than opening and closing it.
    if (coarsePointer() || Date.now() - lastTouch < 700) return;
    var el = iconOf(ev);
    if (el) {
      if (closeTimer) { clearTimeout(closeTimer); closeTimer = null; }
      if (el === hoverEl || el === pendingEl) return;
      cancelOpen();
      if (el.classList && el.classList.contains("modrow")) {
        pendingEl = el;
        openTimer = setTimeout(function () {
          openTimer = null;
          pendingEl = null;
          if (el.isConnected === false) return;
          showTip(el, { x: ev.clientX, y: ev.clientY });
        }, 500);
      } else {
        showTip(el, el.hasAttribute("data-tip-hover") ? { x: ev.clientX, y: ev.clientY } : null);
      }
      return;
    }
    if (tipEl && ev.target && ev.target.closest && ev.target.closest(".fit-tip")) {
      if (closeTimer) { clearTimeout(closeTimer); closeTimer = null; }
    }
  });
  document.addEventListener("mouseout", function (ev) {
    var el = iconOf(ev);
    if (el && el === pendingEl) {
      var intoPending = ev.relatedTarget;
      if (!(intoPending && el.contains && el.contains(intoPending))) {
        cancelOpen();
        // The previous row's tooltip stayed up while this one was
        // pending; leaving the list entirely still closes it.
        if (tipEl) scheduleClose();
      }
      return;
    }
    if (el && el === hoverEl) { scheduleClose(); return; }
    if (tipEl && ev.target && ev.target.closest && ev.target.closest(".fit-tip")) {
      var to = ev.relatedTarget;
      if (!to || !to.closest || !to.closest(".fit-tip")) scheduleClose();
    }
  });
  document.addEventListener("click", function (ev) {
    if (Date.now() - handledTouchTip < 500) return;
    var el = iconOf(ev);
    if (el && el.hasAttribute("data-tip-hover")) {
      if (el.closest && el.closest("a[href]")) { closeTip(); return; }
      if (hoverEl === el && tipEl) { closeTip(); return; }
      ev.preventDefault();
      showTip(el, { x: ev.clientX, y: ev.clientY });
      return;
    }
    if (el) {
      if (hoverEl === el && tipEl) { closeTip(); return; }
      if (coarsePointer()) {
        ev.preventDefault();
        showTip(el);
      }
      return;
    }
    if (tipEl && !(ev.target && ev.target.closest && ev.target.closest(".fit-tip"))) closeTip();
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape") closeTip();
  });
  document.addEventListener("evesynapse:content-will-swap", closeTip);
})();
