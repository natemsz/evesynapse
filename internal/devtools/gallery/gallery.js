// The gallery of the interface kit: sizes the frames on a piece's page,
// and runs the width check.
(function () {
  "use strict";

  var WIDTHS = [];
  for (var w = 320; w <= 1600; w += 20) WIDTHS.push(w);

  // --- Frames -----------------------------------------------------
  // Each frame is as wide as the screen it stands for and as tall as
  // what it draws. One wider than the page is scaled down to fit.

  function fitFrame(frame) {
    var hold = frame.parentNode, width = +frame.getAttribute("data-kit-width");
    var doc = frame.contentDocument;
    if (!doc || !doc.body) return;
    frame.style.width = width + "px";
    var room = hold.closest(".l-page").clientWidth - 2;
    var scale = Math.min(1, room / width);
    var tall = frame.hasAttribute("data-kit-press") ? 700 : Math.max(120, Math.ceil(doc.getElementById("main-content").getBoundingClientRect().bottom) + 24);
    frame.style.height = tall + "px";
    frame.style.transform = scale < 1 ? "scale(" + scale + ")" : "";
    hold.style.width = Math.round(width * scale) + "px";
    hold.style.height = Math.round(tall * scale) + "px";
  }

  // A dialog or a sheet is drawn open by pressing its own button.
  function press(frame, selector) {
    var button = selector && frame.contentDocument.querySelector(selector);
    if (button) button.click();
  }

  var frames = document.querySelectorAll("iframe[data-kit-width]");
  Array.prototype.forEach.call(frames, function (frame) {
    function start() {
      fitFrame(frame);
      press(frame, frame.getAttribute("data-kit-press"));
      new ResizeObserver(function () { fitFrame(frame); }).observe(frame.contentDocument.getElementById("main-content"));
    }
    if (frame.contentDocument && frame.contentDocument.readyState === "complete" && frame.contentWindow.location.href !== "about:blank") start();
    frame.addEventListener("load", start);
    window.addEventListener("resize", function () { fitFrame(frame); });
  });

  // --- The width check --------------------------------------------

  var lab = document.getElementById("kit-lab");
  if (!lab) return;
  var list = document.getElementById("kit-results"), status = document.getElementById("kit-status");

  function name(el) {
    var cls = typeof el.className === "string" ? el.className.trim().split(/\s+/)[0] : "";
    return el.tagName.toLowerCase() + (el.id ? "#" + el.id : cls ? "." + cls : "");
  }

  // The first thing in the page that ends past the right edge of the
  // frame, unless a box around it scrolls or clips it.
  function runsOut(doc, width) {
    if (doc.documentElement.scrollWidth <= width + 1) return "";
    var all = doc.querySelectorAll("body *");
    for (var i = 0; i < all.length; i++) {
      var el = all[i];
      if (el.getBoundingClientRect().right <= width + 1 || !el.checkVisibility()) continue;
      for (var up = el.parentElement; up && up !== doc.body; up = up.parentElement) {
        if (doc.defaultView.getComputedStyle(up).overflowX !== "visible") break;
      }
      if (!up || up === doc.body) return name(el);
    }
    return "the page";
  }

  // Two frames: one for the new width, one for what a script does with it.
  function drawn(win) {
    return new Promise(function (done) {
      win.requestAnimationFrame(function () { win.requestAnimationFrame(done); });
    });
  }

  async function sweep(load) {
    var frame = document.createElement("iframe");
    frame.style.width = WIDTHS[0] + "px";
    lab.appendChild(frame);
    try {
      await load(frame);
      var bad = [];
      for (var i = 0; i < WIDTHS.length; i++) {
        frame.style.width = WIDTHS[i] + "px";
        await drawn(window);
        var what = runsOut(frame.contentDocument, WIDTHS[i]);
        // A script may still be rearranging the page: look again once it settled.
        if (what) {
          await new Promise(function (done) { setTimeout(done, 400); });
          what = runsOut(frame.contentDocument, WIDTHS[i]);
        }
        if (what) bad.push([WIDTHS[i], what]);
      }
      return bad;
    } finally {
      frame.remove();
    }
  }

  function loaded(frame, start) {
    return new Promise(function (done, fail) {
      frame.addEventListener("load", function () { setTimeout(done, 50); }, { once: true });
      setTimeout(function () { fail(new Error("it did not load in 20 seconds")); }, 20000);
      start();
    });
  }

  function loadPiece(href, button) {
    return async function (frame) {
      await loaded(frame, function () { frame.src = href; });
      press(frame, button);
    };
  }

  // A page of the site refuses to be framed, so its markup is read and
  // drawn in a frame of our own.
  function loadPage(path) {
    return async function (frame) {
      var res = await fetch(path);
      if (!res.ok) throw new Error("the server answered " + res.status);
      var html = await res.text();
      await loaded(frame, function () { frame.srcdoc = html; });
    };
  }

  async function check(row, load) {
    var out = row.querySelector("span");
    out.textContent = "Checking";
    try {
      var bad = await sweep(load);
      row.className = bad.length ? "bad" : "good";
      out.textContent = bad.length
        ? bad[0][1] + " runs out of its box at " + bad.length + " widths, from " + bad[0][0] + " to " + bad[bad.length - 1][0] + " pixels"
        : "Fits at every width";
    } catch (err) {
      row.className = "bad";
      out.textContent = "Could not be checked: " + err.message;
    }
  }

  // A few at a time, so the browser stays quick enough to measure.
  async function checkAll(jobs) {
    var left = jobs.slice(), total = jobs.length;
    status.textContent = "Checking";
    async function lane() {
      for (var job; (job = left.shift());) await check(job[0], job[1]);
    }
    await Promise.all(Array.from({ length: 8 }, lane));
    var bad = list.querySelectorAll("li.bad").length;
    status.textContent = bad ? bad + " of " + total + " have a problem" : "All " + total + " fit at every width";
    if (/^#report/.test(location.hash)) report();
  }

  // The width tests (package uikittest) open this page with #report for
  // the pieces or #report-menu-<part>-<parts> for a share of the pages,
  // and wait for the outcome.
  function report() {
    fetch("/dev/kit/report", {
      method: "POST",
      credentials: "omit", // the demo turns away a signed-in write
      body: JSON.stringify(Array.prototype.map.call(list.children, function (row) {
        return { Name: row.querySelector("b").textContent, Says: row.querySelector("span").textContent, Good: row.className === "good" };
      }))
    });
  }

  function pageRow(path) {
    var row = document.createElement("li"), label = document.createElement("b");
    label.textContent = path;
    row.append(label, " ", document.createElement("span"));
    list.appendChild(row);
    return [row, loadPage(path)];
  }

  document.getElementById("kit-page").addEventListener("submit", function (e) {
    e.preventDefault();
    var path = e.target.elements.page.value.trim();
    if (path[0] !== "/" || path[1] === "/") return;
    list.replaceChildren();
    checkAll([pageRow(path)]);
  });

  document.getElementById("kit-every").addEventListener("click", async function () {
    var home = new DOMParser().parseFromString(await (await fetch("/")).text(), "text/html");
    var paths = new Set();
    Array.prototype.forEach.call(home.querySelectorAll('.sidenav a[href^="/"]'), function (a) {
      var path = a.getAttribute("href").split("#")[0];
      if (!/^\/(auth|logout)/.test(path)) paths.add(path);
    });
    list.replaceChildren();
    var share = /^#report-menu-(\d+)-(\d+)$/.exec(location.hash);
    checkAll(Array.from(paths).filter(function (_, i) { return !share || i % share[2] === +share[1]; }).map(pageRow));
  });

  if (/^#report-menu/.test(location.hash)) document.getElementById("kit-every").click();
  else checkAll(Array.prototype.map.call(list.querySelectorAll("li[data-kit-frame]"), function (row) {
    return [row, loadPiece(row.getAttribute("data-kit-frame"), row.getAttribute("data-kit-press"))];
  }));
})();
