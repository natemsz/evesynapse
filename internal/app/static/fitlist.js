// Lists of fits (fitbrowser.html). The "Modules and cargo" preview is a
// popover, so the browser opens it from its button, closes it on Escape
// or a press outside, and keeps it above the page; on a phone app.js
// makes it a sheet. This adds what neither does: a place beside the
// button, and opening on hover where there is a mouse. Everything
// listens on the document, so a content swap loses nothing.
(function () {
  "use strict";
  if (window.EveSynapseFitPeek) return;
  window.EveSynapseFitPeek = true;

  var OPEN_AFTER = 200, CLOSE_AFTER = 250;
  var mouse = window.matchMedia("(hover: hover) and (pointer: fine)");
  var open = null;    // { button, panel, pinned }
  var timer = null;

  function wait(fn, ms) {
    clearTimeout(timer);
    timer = fn ? setTimeout(fn, ms) : null;
  }
  function near(target, selector) {
    return target && target.closest ? target.closest(selector) : null;
  }
  // The preview a button opens, or null where it is a phone's sheet.
  function panelOf(button) {
    var panel = button && document.getElementById(button.getAttribute("popovertarget"));
    return panel && panel.showPopover && !panel.classList.contains("as-sheet") ? panel : null;
  }

  // Below the button, or above it when there is more room, and always
  // inside the window.
  function place() {
    var panel = open.panel, edge = 8, gap = 6;
    panel.style.inset = "auto";
    panel.style.margin = "0";
    var b = open.button.getBoundingClientRect(), page = document.documentElement;
    var w = panel.offsetWidth, h = panel.offsetHeight;
    var below = page.clientHeight - b.bottom - gap - edge, above = b.top - gap - edge;
    var top = h <= below || below >= above ? b.bottom + gap : b.top - gap - h;
    panel.style.left = Math.max(edge, Math.min(b.left, page.clientWidth - w - edge)) + "px";
    panel.style.top = Math.max(edge, Math.min(top, page.clientHeight - h - edge)) + "px";
  }
  function forget() {
    wait(null);
    // The sheet takes its place from the stylesheet.
    if (open) ["inset", "margin", "left", "top"].forEach(function (p) { open.panel.style[p] = ""; });
    open = null;
  }
  function show(button, pinned) {
    var panel = panelOf(button);
    if (!panel) return;
    wait(null);
    if (!panel.matches(":popover-open")) panel.showPopover();
    open = { button: button, panel: panel, pinned: pinned };
    place();
  }
  function hide() {
    if (open && open.panel.matches(":popover-open")) open.panel.hidePopover();
    forget();
  }

  // A press on the button pins a preview the pointer had opened; the
  // next press closes it.
  document.addEventListener("click", function (ev) {
    var button = near(ev.target, ".fit-peek-btn");
    if (!panelOf(button)) return;
    ev.preventDefault();
    if (open && open.button === button && open.pinned) hide();
    else show(button, true);
  });
  // However it closed, it is closed. The event does not bubble.
  document.addEventListener("toggle", function (ev) {
    if (open && ev.target === open.panel && ev.newState === "closed") forget();
  }, true);

  document.addEventListener("pointerover", function (ev) {
    if (!mouse.matches || ev.pointerType === "touch") return;
    var button = near(ev.target, ".fit-peek-btn");
    if (open && (button === open.button || open.panel.contains(ev.target))) { wait(null); return; }
    // Never over another menu, list or sheet the reader has open.
    if (button && !(open ? open.pinned : document.querySelector(":popover-open"))) {
      wait(function () { show(button, false); }, OPEN_AFTER);
    }
  });
  document.addEventListener("pointerout", function (ev) {
    var left = near(ev.target, ".fit-peek-btn, .fit-peek");
    if (!left || left.contains(ev.relatedTarget)) return;
    if (open && !open.pinned) wait(hide, CLOSE_AFTER);
    else if (!open) wait(null);
  });

  // It keeps to its button while the page moves under it.
  function follow(ev) {
    if (!open || (ev.target && ev.target.nodeType === 1 && open.panel.contains(ev.target))) return;
    if (open.button.isConnected && panelOf(open.button)) place();
    else hide();
  }
  window.addEventListener("scroll", follow, { passive: true, capture: true });
  window.addEventListener("resize", follow);
  document.addEventListener("evesynapse:content-will-swap", hide);

  // The filters leave out what was not chosen, so an address says only
  // what it filters by.
  document.addEventListener("formdata", function (ev) {
    if (!near(ev.target, ".fit-filters")) return;
    Array.from(ev.formData.entries()).forEach(function (field) {
      if (field[1] === "") ev.formData.delete(field[0]);
    });
  });
})();
