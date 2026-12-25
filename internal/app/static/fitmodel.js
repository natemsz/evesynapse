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

  // chart is one chart window: a dialog in the top layer with the
  // standard head, opened by [data-fit-<name>-open] and fed by the stats
  // block's data-fit-<name>. The close button, Escape, a click outside
  // and a simulation that leaves nothing to draw close it.
  //   title, subtitle  its head
  //   usable(data)     false when there is nothing to draw
  //   build(win)       once, before the first open
  //   open(data)       on every open
  //   refresh(data)    after a re-simulate while it is open
  //   focus            what takes the focus on open
  function chart(name, opts) {
    var trigger = "[data-fit-" + name + "-open]", dlg = null, body = null, opener = null;

    function read() {
      var data = readData("data-fit-" + name);
      return data && (!opts.usable || opts.usable(data)) ? data : null;
    }
    function build() {
      dlg = el("dialog", "fit-range");
      dlg.classList.add("fit-" + name);
      dlg.setAttribute("popover", "manual");
      dlg.setAttribute("aria-labelledby", "fit-" + name + "-title");
      var head = el("div", "fit-info-head"), names = el("div", "fit-info-names");
      var title = el("h2", null, opts.title), sub = el("span", "fit-info-sub", opts.subtitle);
      title.id = "fit-" + name + "-title";
      names.appendChild(title);
      names.appendChild(sub);
      var x = el("button", "modal-close", "\u00d7");
      x.type = "button";
      x.setAttribute("aria-label", "Close");
      x.addEventListener("click", function () { close(true); });
      head.appendChild(names);
      head.appendChild(x);
      body = el("div", "fit-range-body");
      dlg.appendChild(head);
      dlg.appendChild(body);
      document.body.appendChild(dlg);
      opts.build({ title: title, sub: sub, body: body, onResize: onResize });
    }
    // onResize redraws while the window is open and box changes size. A
    // redraw can replace what holds the focus, so the focus goes back.
    function onResize(box, draw) {
      if (!window.ResizeObserver) return;
      new ResizeObserver(function () {
        if (!isOpen()) return;
        var inside = dlg.contains(document.activeElement);
        draw();
        if (inside && !dlg.contains(document.activeElement)) focusFirst();
      }).observe(box);
    }
    function isOpen() { return !!dlg && dlg.matches(":popover-open"); }
    function focus(to) {
      if (to && to.isConnected) try { to.focus({ preventScroll: true }); } catch (e) {}
    }
    function focusFirst() { focus(body.querySelector(opts.focus)); }
    function open(from) {
      var data = read();
      if (!data) return;
      if (!dlg) build();
      if (!dlg.showPopover) return;
      opener = from || document.activeElement;
      if (!isOpen()) dlg.showPopover();
      opts.open(data);
      focusFirst();
    }
    function close(refocus) {
      if (!isOpen()) return;
      dlg.hidePopover();
      if (refocus !== false) focus(opener);
      opener = null;
    }
    function refresh() {
      if (!isOpen()) return;
      var data = read();
      if (data) opts.refresh(data);
      else close();
    }

    document.addEventListener("click", function (ev) {
      if (!isOpen()) return;
      if (ev.target && ev.target.closest && ev.target.closest(trigger)) return;
      // A tap outside only closes the window: it never also presses
      // what lies behind it (a missed close on a touch screen).
      if (outside(dlg, ev)) {
        close(false);
        ev.preventDefault();
        ev.stopPropagation();
      }
    }, true);
    document.addEventListener("click", function (ev) {
      var t = ev.target && ev.target.closest ? ev.target.closest(trigger) : null;
      if (!t) return;
      ev.preventDefault();
      open(t);
    });
    document.addEventListener("keydown", function (ev) {
      if (ev.key === "Escape") close(true);
    });
    return { open: open, refresh: refresh, close: close, isOpen: isOpen };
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
    el: el,
    svg: svg,
    fmt: fmt,
    secs: secs,
    niceStep: niceStep,
    timeStep: timeStep,
    chart: chart,
    drawTimeAxis: drawTimeAxis,
    bindScrubber: bindScrubber
  };
})();
if (typeof window !== "undefined") window.FitChart = FitChart;
