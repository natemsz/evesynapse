// Shared popover, DOM, SVG, and chart-axis helpers for the fitting
// workbench charts (fitrange.js, fitramp.js, fitcap.js, fittank.js,
// fitlock.js). Loaded before them on fitting pages.
var FitChart = (function () {
  var SVGNS = "http://www.w3.org/2000/svg";
  var TIME_STEPS = [5, 10, 15, 30, 60, 120, 300, 600, 1800, 3600, 7200, 21600, 43200, 86400, 259200];

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  function svg(tag, attrs) {
    var e = document.createElementNS(SVGNS, tag);
    for (var k in attrs) e.setAttribute(k, attrs[k]);
    return e;
  }

  function fmt(v) {
    return v >= 100 ? Math.round(v).toLocaleString() : (Math.round(v * 10) / 10).toLocaleString();
  }

  function secs(v) {
    v = Math.round(v);
    if (v < 60) return v + "s";
    if (v >= 7200) return Math.floor(v / 3600) + "h " + Math.floor(v % 3600 / 60) + "m";
    var s = v % 60;
    return Math.floor(v / 60) + "m " + (s < 10 ? "0" : "") + s + "s";
  }

  // niceStep rounds a quarter of a span up to 1, 2, 2.5 or 5 times a
  // power of ten, for gridlines.
  function niceStep(span) {
    if (span <= 0) return 1;
    var raw = span / 4;
    var p = Math.pow(10, Math.floor(Math.log10(raw)));
    var n = raw / p;
    return (n <= 1 ? 1 : n <= 2 ? 2 : n <= 2.5 ? 2.5 : n <= 5 ? 5 : 10) * p;
  }

  function timeStep(span) {
    for (var i = 0; i < TIME_STEPS.length; i++) {
      if (span / 4 <= TIME_STEPS[i]) return TIME_STEPS[i];
    }
    return TIME_STEPS[TIME_STEPS.length - 1];
  }

  function outside(box, ev) {
    var t = ev.target;
    if (!t || !box) return false;
    if (t === box) {
      if (typeof ev.clientX !== "number" || !box.getBoundingClientRect) return false;
      var r = box.getBoundingClientRect();
      if (!r.width && !r.height) return false;
      return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
    }
    return !box.contains(t);
  }

  function readData(attr) {
    var stats = document.querySelector(".fit-stats[" + attr + "]");
    if (!stats) return null;
    try { return JSON.parse(stats.getAttribute(attr)); } catch (e) { return null; }
  }

  // createPopover constructs a manual top-layer popover dialog with the
  // standard fitting chart header and close button, and returns its DOM
  // handles alongside isOpen / show / hide helpers.
  function createPopover(opts) {
    var dlg = el("dialog", opts.className || "fit-range");
    dlg.setAttribute("popover", "manual");
    dlg.setAttribute("aria-labelledby", opts.titleId);
    var head = el("div", "fit-info-head");
    var close = el("button", "modal-close", "\u00d7");
    close.type = "button";
    close.setAttribute("aria-label", "Close");
    var names = el("div", "fit-info-names");
    var h = el("h2", null, opts.title);
    h.id = opts.titleId;
    names.appendChild(h);
    var sub = el("span", opts.subClass || "fit-info-sub", opts.subtitle);
    names.appendChild(sub);
    head.appendChild(names);
    head.appendChild(close);
    var body = el("div", "fit-range-body");
    dlg.appendChild(head);
    dlg.appendChild(body);
    document.body.appendChild(dlg);

    var opener = null;
    function isOpen() { return !!dlg && dlg.matches(":popover-open"); }
    function hide(refocus) {
      if (!isOpen()) return;
      dlg.hidePopover();
      if (refocus !== false && opener && opener.isConnected && opener.focus) {
        try { opener.focus({ preventScroll: true }); } catch (e) {}
      }
      opener = null;
    }
    function show(from) {
      if (!dlg.showPopover) return false;
      opener = from || document.activeElement;
      if (!isOpen()) dlg.showPopover();
      return true;
    }
    close.addEventListener("click", function () { hide(true); });
    if (opts.onResize && window.ResizeObserver) {
      new ResizeObserver(function () { if (isOpen()) opts.onResize(); }).observe(opts.observeEl || body);
    }
    return { dlg: dlg, head: head, body: body, sub: sub, isOpen: isOpen, show: show, hide: hide };
  }

  // bindTriggers wires the shared open-trigger click, outside-click
  // capture close, and Escape close listeners for a chart popover.
  function bindTriggers(triggerSelector, getDlg, isOpen, openFn, hideFn) {
    document.addEventListener("click", function (ev) {
      if (!isOpen()) return;
      if (ev.target && ev.target.closest && ev.target.closest(triggerSelector)) return;
      // A tap outside only closes the window: it never also presses
      // what lies behind it (a missed close on a touch screen).
      if (outside(getDlg(), ev)) {
        hideFn(false);
        ev.preventDefault();
        ev.stopPropagation();
      }
    }, true);
    document.addEventListener("click", function (ev) {
      var t = ev.target && ev.target.closest ? ev.target.closest(triggerSelector) : null;
      if (!t) return;
      ev.preventDefault();
      openFn(t);
    });
    document.addEventListener("keydown", function (ev) {
      if (ev.key === "Escape" && isOpen()) hideFn(true);
    });
  }

  // drawTimeAxis appends evenly spaced time ticks along the bottom of
  // an SVG plot using timeStep and secs.
  function drawTimeAxis(root, end, X, H) {
    var xStep = timeStep(end);
    for (var s = 0; s <= end + 1e-9; s += xStep) {
      var last = s + xStep > end + 1e-9;
      var tx = svg("text", { x: X(s), y: H - 10, "class": "fit-range-tick", "text-anchor": s === 0 ? "start" : (last ? "end" : "middle") });
      tx.textContent = s === 0 ? "0 s" : secs(s);
      root.appendChild(tx);
    }
  }

  // bindScrubber appends the vertical crosshair and pointer hit rect
  // to an SVG plot and wires pointer scrubbing plus Left/Right arrow
  // navigation. Returns the crosshair line element.
  function bindScrubber(root, opts) {
    var cross = svg("line", { y1: opts.T, y2: opts.H - opts.B, "class": "fit-range-cross" });
    root.appendChild(cross);
    var hit = svg("rect", { x: opts.L, y: opts.T, width: opts.W - opts.L - opts.R, height: opts.H - opts.T - opts.B, "class": "fit-range-hit" });
    root.appendChild(hit);
    hit.addEventListener("pointermove", function (ev) {
      var box = root.getBoundingClientRect();
      var px = (ev.clientX - box.left) / box.width * opts.W;
      var xVal = (px - opts.L) / (opts.W - opts.L - opts.R) * opts.end;
      opts.onMove(opts.indexFor(xVal));
    });
    root.addEventListener("keydown", function (ev) {
      if (ev.key === "ArrowRight" || ev.key === "ArrowLeft") {
        ev.preventDefault();
        var delta = ev.key === "ArrowRight" ? 1 : -1;
        opts.onMove(Math.max(0, Math.min(opts.count - 1, opts.getAt() + delta)));
      }
    });
    return cross;
  }

  return {
    SVGNS: SVGNS,
    el: el,
    svg: svg,
    fmt: fmt,
    secs: secs,
    niceStep: niceStep,
    timeStep: timeStep,
    outside: outside,
    readData: readData,
    createPopover: createPopover,
    bindTriggers: bindTriggers,
    drawTimeAxis: drawTimeAxis,
    bindScrubber: bindScrubber
  };
})();
if (typeof window !== "undefined") window.FitChart = FitChart;
