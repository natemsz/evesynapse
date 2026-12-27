/* EveSynapse: shared SVG tree-wire overlay for both Reaction Planner (.cmap)
   and Build Planner (.plan-map-cols). Draws orthogonal L-angle connectors
   between each parent card and the child cards it directly feeds, routing
   skip-stage links cleanly below intervening columns (hidden until focused).

   Scroll performance: draw() measures every card once and caches the
   geometry plus one reusable path/dot element per edge. A stage column
   scrolling then only shifts the cached endpoint heights by that
   column's scroll delta (update()), with no layout reads and no DOM
   creation, so the wires stay glued to the cards instead of trailing
   a frame behind them. draw() runs again on render and on resize. */
(function () {
  "use strict";

  var SVG_NS = "http://www.w3.org/2000/svg";
  var states = typeof WeakMap === "function" ? new WeakMap() : null;

  function parseIDs(raw) {
    if (!raw) return [];
    return raw.split(",").map(function (s) { return s.trim(); }).filter(Boolean);
  }

  function roundedPath(rawPts, maxRad) {
    var pts = [];
    for (var i = 0; i < rawPts.length; i++) {
      var p = rawPts[i];
      if (pts.length) {
        var prev = pts[pts.length - 1];
        if (Math.hypot(p[0] - prev[0], p[1] - prev[1]) < 0.8) continue;
      }
      pts.push(p);
    }
    var clean = [];
    for (var k = 0; k < pts.length; k++) {
      if (clean.length >= 2) {
        var a = clean[clean.length - 2];
        var b = clean[clean.length - 1];
        var c = pts[k];
        var sameX = Math.abs(a[0] - b[0]) < 0.8 && Math.abs(b[0] - c[0]) < 0.8;
        var sameY = Math.abs(a[1] - b[1]) < 0.8 && Math.abs(b[1] - c[1]) < 0.8;
        if (sameX || sameY) {
          clean[clean.length - 1] = c;
          continue;
        }
      }
      clean.push(pts[k]);
    }
    if (clean.length < 2) return "";
    var out = "M " + clean[0][0].toFixed(1) + " " + clean[0][1].toFixed(1);
    for (var m = 1; m < clean.length - 1; m++) {
      var p0 = clean[m - 1];
      var p1 = clean[m];
      var p2 = clean[m + 1];
      var d1 = Math.hypot(p1[0] - p0[0], p1[1] - p0[1]);
      var d2 = Math.hypot(p2[0] - p1[0], p2[1] - p1[1]);
      var r = Math.min(maxRad, d1 / 2, d2 / 2);
      var ax = p1[0] - ((p1[0] - p0[0]) / d1) * r;
      var ay = p1[1] - ((p1[1] - p0[1]) / d1) * r;
      var bx = p1[0] + ((p2[0] - p1[0]) / d2) * r;
      var by = p1[1] + ((p2[1] - p1[1]) / d2) * r;
      out += " L " + ax.toFixed(1) + " " + ay.toFixed(1) +
        " Q " + p1[0].toFixed(1) + " " + p1[1].toFixed(1) + " " + bx.toFixed(1) + " " + by.toFixed(1);
    }
    var last = clean[clean.length - 1];
    out += " L " + last[0].toFixed(1) + " " + last[1].toFixed(1);
    return out;
  }

  function ensureSVG(container) {
    var svg = container.querySelector(":scope > svg.cmap-wires");
    if (!svg) {
      svg = document.createElementNS(SVG_NS, "svg");
      svg.setAttribute("class", "cmap-wires");
      svg.setAttribute("aria-hidden", "true");
      container.insertBefore(svg, container.firstChild);
    }
    return svg;
  }

  /* One card's cached geometry, in container content coordinates at
     measure time. Its live center height is cy minus however far its
     stage scroller has moved since. view is that scroller's viewport
     span in the same coordinates, for the visibility rule. */
  function liveY(geom) {
    return geom.scroller
      ? geom.cy - (geom.scroller.scrollTop - geom.baseScroll)
      : geom.cy;
  }

  function geomVisible(geom, cy) {
    if (!geom.view) return true;
    return cy >= geom.view.top + 2 && cy <= geom.view.bottom - 2;
  }

  function draw(container, opts) {
    if (!container) return;
    var o = opts || {};
    var stageSel = o.stageSel || ".cmap-stage";
    var nodeSel = o.nodeSel || "[data-cmap-node]";
    var idAttr = o.idAttr || "data-cmap-node";
    var parentAttr = o.parentAttr || "data-cmap-feeds";
    var scrollSel = o.scrollSel || "";
    var isHi = typeof o.isHi === "function" ? o.isHi : null;

    var svg = ensureSVG(container);
    if (states) states.delete(container);

    var stages = Array.prototype.slice.call(container.querySelectorAll(stageSel));
    if (stages.length < 2) {
      container.classList.remove("cmap-wired", "cmap-has-skip");
      clearSVG(svg);
      return;
    }
    /* Measure pass: one rect read per stage and per card, reused for
       every decision below. No DOM writes happen until it is done,
       so the reads never force a fresh layout. */
    var mr = container.getBoundingClientRect();
    var sx = container.scrollLeft || 0;
    var sy = container.scrollTop || 0;
    var stageRects = stages.map(function (st) { return st.getBoundingClientRect(); });
    if (stageRects[1].left < stageRects[0].right - 2) {
      container.classList.remove("cmap-wired", "cmap-has-skip");
      clearSVG(svg);
      return;
    }
    container.classList.add("cmap-wired");

    // As large as the stages, never as the container scrolls: that size
    // includes the last drawing, and the map could not get narrower.
    var w = container.clientWidth || 1, h = container.clientHeight || 1;
    stageRects.forEach(function (r) {
      w = Math.max(w, Math.floor(r.right - mr.left + sx));
      h = Math.max(h, Math.floor(r.bottom - mr.top + sy));
    });

    var nodes = Array.prototype.slice.call(container.querySelectorAll(nodeSel));
    var byID = {};
    var geomByID = {};
    var scrollerViews = new Map();
    nodes.forEach(function (el) {
      var id = el.getAttribute(idAttr);
      byID[id] = el;
      var r = el.getBoundingClientRect();
      var scroller = scrollSel ? el.closest(scrollSel) : null;
      var view = null;
      if (scroller) {
        view = scrollerViews.get(scroller);
        if (!view) {
          var sr = scroller.getBoundingClientRect();
          view = { top: sr.top - mr.top + sy, bottom: sr.bottom - mr.top + sy };
          scrollerViews.set(scroller, view);
        }
      }
      geomByID[id] = {
        left: r.left - mr.left + sx,
        right: r.right - mr.left + sx,
        top: r.top - mr.top + sy,
        bottom: r.bottom - mr.top + sy,
        cy: r.top - mr.top + sy + r.height / 2,
        scroller: scroller,
        baseScroll: scroller ? scroller.scrollTop || 0 : 0,
        view: view,
      };
    });

    var stageGeom = {};
    stages.forEach(function (st, i) {
      var d = parseInt(st.getAttribute("data-depth"), 10);
      if (isNaN(d)) return;
      var sr = stageRects[i];
      var g = {
        left: sr.left - mr.left + sx,
        right: sr.right - mr.left + sx,
        bottom: sr.bottom - mr.top + sy,
        nodeBottom: -Infinity,
        scroller: null,
        baseScroll: 0,
      };
      Array.prototype.forEach.call(st.querySelectorAll(nodeSel), function (el) {
        var ng = geomByID[el.getAttribute(idAttr)];
        if (!ng) return;
        if (ng.bottom > g.nodeBottom) g.nodeBottom = ng.bottom;
        if (ng.scroller && !g.scroller) {
          g.scroller = ng.scroller;
          g.baseScroll = ng.baseScroll;
        }
      });
      stageGeom[d] = g;
    });

    var outTrunks = {};
    var skipTrunks = {};
    var skipParents = [];
    var edges = [];

    nodes.forEach(function (child) {
      var cid = child.getAttribute(idAttr);
      var cStage = child.closest(stageSel);
      var cDepth = cStage ? parseInt(cStage.getAttribute("data-depth"), 10) : -1;
      parseIDs(child.getAttribute(parentAttr)).forEach(function (pid) {
        var parent = byID[pid];
        if (!parent) return;
        var pStage = parent.closest(stageSel);
        var pDepth = pStage ? parseInt(pStage.getAttribute("data-depth"), 10) : -1;
        if (pDepth < 0 || cDepth <= pDepth) return;
        var skip = cDepth > pDepth + 1;
        edges.push({ pid: pid, cid: cid, parent: parent, child: child, pDepth: pDepth, cDepth: cDepth, skip: skip });

        if (!outTrunks[pDepth]) outTrunks[pDepth] = [];
        if (outTrunks[pDepth].indexOf(pid) === -1) outTrunks[pDepth].push(pid);

        if (skip) {
          var enterGap = cDepth - 1;
          if (!skipTrunks[enterGap]) skipTrunks[enterGap] = [];
          if (skipTrunks[enterGap].indexOf(pid) === -1) skipTrunks[enterGap].push(pid);
          if (skipParents.indexOf(pid) === -1) skipParents.push(pid);
        }
      });
    });

    container.classList.toggle("cmap-has-skip", skipParents.length > 0);

    /* Trunk lanes order by each parent's position in its column's
       content, which does not change as columns scroll, so lanes
       never swap places mid-scroll. */
    function contentTop(id) {
      var g = geomByID[id];
      return g ? g.top + g.baseScroll : 0;
    }
    function sortByTop(list) {
      list.sort(function (a, b) { return contentTop(a) - contentTop(b); });
    }
    Object.keys(outTrunks).forEach(function (g) { sortByTop(outTrunks[g]); });
    Object.keys(skipTrunks).forEach(function (g) { sortByTop(skipTrunks[g]); });
    sortByTop(skipParents);

    function gapTrunkX(gapDepth, kind, pid) {
      var gL = stageGeom[gapDepth];
      var gR = stageGeom[gapDepth + 1];
      if (!gL || !gR) return 0;
      var outs = outTrunks[gapDepth] || [];
      var skips = skipTrunks[gapDepth] || [];
      var total = outs.length + skips.length;
      var idx = kind === "out" ? outs.indexOf(pid) : outs.length + skips.indexOf(pid);
      if (idx < 0) idx = 0;
      var span = gR.left - gL.right;
      if (total <= 1) return gL.right + span * 0.5;
      var pad = Math.min(7, span * 0.2);
      return gL.right + pad + ((span - pad * 2) * idx) / (total - 1);
    }

    /* Build one reusable path and dot per edge, in a fragment, then
       position them through the same update path scrolling uses. */
    var frag = document.createDocumentFragment();
    var hiEls = [];
    var stateEdges = [];
    edges.forEach(function (e) {
      var pg = geomByID[e.pid];
      var cg = geomByID[e.cid];
      if (!pg || !cg || cg.left <= pg.right + 4) return;
      var hi = isHi ? !!isHi(e.pid, e.cid, e.parent, e.child) : false;
      var path = document.createElementNS(SVG_NS, "path");
      path.setAttribute("class", "cmap-wire" + (e.skip ? " cmap-wire-skip" : "") + (hi ? " cmap-wire-hi" : ""));
      path.setAttribute("data-wire-p", e.pid);
      path.setAttribute("data-wire-c", e.cid);
      frag.appendChild(path);
      var dot = document.createElementNS(SVG_NS, "circle");
      dot.setAttribute("class", "cmap-wire-dot" + (e.skip ? " cmap-wire-skip" : "") + (hi ? " cmap-wire-hi" : ""));
      dot.setAttribute("cx", cg.left.toFixed(1));
      dot.setAttribute("r", "2.6");
      dot.setAttribute("data-wire-p", e.pid);
      dot.setAttribute("data-wire-c", e.cid);
      frag.appendChild(dot);
      if (hi) hiEls.push(path, dot);
      stateEdges.push({
        skip: e.skip,
        pDepth: e.pDepth,
        cDepth: e.cDepth,
        pg: pg,
        cg: cg,
        x1: pg.right,
        x2: cg.left,
        midX: e.skip ? 0 : gapTrunkX(e.pDepth, "out", e.pid),
        xA: e.skip ? gapTrunkX(e.pDepth, "out", e.pid) : 0,
        xB: e.skip ? gapTrunkX(e.cDepth - 1, "skip", e.pid) : 0,
        lane: e.skip ? skipParents.indexOf(e.pid) : 0,
        path: path,
        dot: dot,
        shown: null,
        lastD: "",
        lastCY: "",
      });
    });
    for (var j = 0; j < hiEls.length; j++) {
      frag.appendChild(hiEls[j]);
    }
    clearSVG(svg);
    if (svg.getAttribute("width") !== String(w)) svg.setAttribute("width", String(w));
    if (svg.getAttribute("height") !== String(h)) svg.setAttribute("height", String(h));
    var viewBox = "0 0 " + w + " " + h;
    if (svg.getAttribute("viewBox") !== viewBox) svg.setAttribute("viewBox", viewBox);
    svg.appendChild(frag);

    var state = { stageGeom: stageGeom, edges: stateEdges };
    if (states) states.set(container, state);
    positionEdges(state);
  }

  function clearSVG(svg) {
    while (svg.firstChild) svg.removeChild(svg.firstChild);
  }

  /* Position every wire from cached geometry and the columns'
     current scroll offsets. This is the whole scroll-frame cost:
     arithmetic per edge, and an attribute write only where a wire
     actually moved or crossed its column's edge. */
  function positionEdges(state) {
    var stageBottom = {};
    Object.keys(state.stageGeom).forEach(function (d) {
      var g = state.stageGeom[d];
      var bottom = g.bottom;
      if (g.nodeBottom > -Infinity) {
        var nb = g.scroller
          ? g.nodeBottom - (g.scroller.scrollTop - g.baseScroll)
          : g.nodeBottom;
        if (nb > bottom) bottom = nb;
      }
      stageBottom[d] = bottom;
    });

    state.edges.forEach(function (e) {
      var y1 = liveY(e.pg);
      var y2 = liveY(e.cg);
      var shown = geomVisible(e.pg, y1) && geomVisible(e.cg, y2);
      if (!shown) {
        if (e.shown !== false) {
          e.shown = false;
          e.path.style.display = "none";
          e.dot.style.display = "none";
        }
        return;
      }
      var pts;
      if (!e.skip) {
        pts = [[e.x1, y1], [e.midX, y1], [e.midX, y2], [e.x2, y2]];
      } else {
        var interBottom = 0;
        for (var d = e.pDepth + 1; d < e.cDepth; d++) {
          if (stageBottom[d] > interBottom) interBottom = stageBottom[d];
        }
        var routeY = interBottom + 12 + (e.lane >= 0 ? e.lane * 7 : 0);
        if (y1 > interBottom + 10) {
          pts = [[e.x1, y1], [e.xB, y1], [e.xB, y2], [e.x2, y2]];
        } else {
          pts = [[e.x1, y1], [e.xA, y1], [e.xA, routeY], [e.xB, routeY], [e.xB, y2], [e.x2, y2]];
        }
      }
      var dAttr = roundedPath(pts, 6);
      if (dAttr !== e.lastD) {
        e.lastD = dAttr;
        e.path.setAttribute("d", dAttr);
      }
      var cy = y2.toFixed(1);
      if (cy !== e.lastCY) {
        e.lastCY = cy;
        e.dot.setAttribute("cy", cy);
      }
      if (e.shown !== true) {
        e.shown = true;
        e.path.style.display = "";
        e.dot.style.display = "";
      }
    });
  }

  /* Fast scroll path. Returns false when there is no measured
     geometry for this container yet, so the caller falls back to a
     full draw. */
  function update(container) {
    if (!container || !states) return false;
    var state = states.get(container);
    if (!state) return false;
    positionEdges(state);
    return true;
  }

  function applyHighlight(container, isHi) {
    if (!container) return;
    var svg = container.querySelector(":scope > svg.cmap-wires");
    if (!svg) return;
    var wires = Array.prototype.slice.call(svg.querySelectorAll("[data-wire-p]"));
    var hiEls = [];
    for (var i = 0; i < wires.length; i++) {
      var el = wires[i];
      var hi = !!(isHi && isHi(el.getAttribute("data-wire-p"), el.getAttribute("data-wire-c")));
      el.classList.toggle("cmap-wire-hi", hi);
      if (hi) hiEls.push(el);
    }
    for (var j = 0; j < hiEls.length; j++) {
      svg.appendChild(hiEls[j]);
    }
  }

  function bindAutoRedraw(container, drawFn, scrollSel) {
    if (!container || container.dataset.cmapScrollBound) return;
    container.dataset.cmapScrollBound = "1";
    var raf = 0;
    var pendingFull = false;
    function sched(full) {
      if (full) pendingFull = true;
      if (raf) return;
      raf = requestAnimationFrame(function () {
        raf = 0;
        var doFull = pendingFull;
        pendingFull = false;
        if (doFull || !update(container)) drawFn();
      });
    }
    function schedScroll() { sched(false); }
    function schedFull() { sched(true); }
    container.addEventListener("scroll", schedScroll, { passive: true });
    if (scrollSel) {
      container.querySelectorAll(scrollSel).forEach(function (sc) {
        sc.addEventListener("scroll", schedScroll, { passive: true });
      });
    }
    if (window.ResizeObserver) {
      var ro = new ResizeObserver(schedFull);
      ro.observe(container);
    }
    window.EveSynapseContent.whileHere(window, "resize", schedFull);
    if (document.fonts && document.fonts.ready && document.fonts.ready.then) {
      document.fonts.ready.then(schedFull);
    }
    schedFull();
  }

  window.EveSynapseChainMap = {
    draw: draw,
    update: update,
    applyHighlight: applyHighlight,
    bindAutoRedraw: bindAutoRedraw,
  };
})();
