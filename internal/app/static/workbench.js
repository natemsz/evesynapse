// The intel workbench's open report (intel_workbench.html): the choices over
// its ships and pilots, and the inspector a ship, a pilot or the paste box
// opens in. The server renders every part; this shows, hides and posts.
// Loaded only on the workbench page (base.html).
(function () {
  "use strict";

  // --- The choices over a list --------------------------------------------
  // One picks how the ships or the pilots are grouped, which is the panel
  // that shows. The others keep the rows whose data-<key> names the picked
  // value.
  function sift(list) {
    var view = list.querySelector("[data-wb-view]");
    var on = Array.from(list.querySelectorAll("[data-wb-filter]")).filter(function (pick) { return pick.value; });
    function kept(row) {
      return on.every(function (pick) {
        return (row.getAttribute("data-" + pick.getAttribute("data-wb-filter")) || "").split(" ").indexOf(pick.value) >= 0;
      });
    }
    list.querySelectorAll("[data-wb-panel]").forEach(function (panel) {
      var rows = Array.from(panel.querySelectorAll("[data-role], [data-standing]"));
      rows.forEach(function (row) { row.hidden = !kept(row); });
      panel.querySelectorAll("[data-wb-group]").forEach(function (head) {
        head.hidden = !head.parentElement.querySelector("[data-standing]:not([hidden])");
      });
      panel.querySelector("[data-wb-none]").hidden = rows.some(function (row) { return !row.hidden; });
      panel.hidden = !!view && panel.id !== view.value;
    });
  }
  document.addEventListener("change", function (e) {
    var picks = e.target.closest && e.target.closest("[data-wb-picks]");
    if (picks) sift(picks.closest("[data-wb-list]"));
  });

  // --- The inspector ----------------------------------------------------
  // The address names the open part (?open=hull-587), as the server reads
  // it; the console goes in and out as with any other page's.
  var listScroll = 0;
  function show(con, href, part) {
    var phone = window.EveSynapseContent.panes(con) === 1;
    if (part && con.getAttribute("data-depth") !== "2") listScroll = window.scrollY;
    window.EveSynapseContent.stepTo(href);
    con.querySelectorAll("[data-wb-part]").forEach(function (el) {
      el.hidden = el.getAttribute("data-wb-part") !== part;
      if (!el.hidden) record(el);
    });
    con.querySelectorAll("[data-row-sel]").forEach(function (row) { row.classList.toggle("yours", !!part && row.getAttribute("data-sel").endsWith("open=" + part)); });
    con.setAttribute("data-depth", part ? "2" : "1");
    var insp = con.querySelector("[data-wbd-insp]");
    if (part) {
      insp.scrollTop = 0;
      if (phone) con.scrollIntoView();
      var to = part === "paste" ? insp.querySelector("textarea") : insp.querySelector(phone ? ".l-back" : ".l-close");
      if (to) to.focus({ preventScroll: true });
    } else if (phone) {
      window.scrollTo(0, listScroll);
    }
  }

  // A pilot's record comes when they are first opened, and stays.
  function record(part) {
    var box = part.querySelector("[data-wb-record]");
    if (!box) return;
    var from = box.getAttribute("data-wb-record");
    box.removeAttribute("data-wb-record");
    box.innerHTML = '<p class="l-note" role="status"><span class="loading-pulse"></span> Loading their record…</p>';
    fetch(from, { credentials: "same-origin" }).then(function (r) {
      return r.ok ? r.text() : Promise.reject(r.status);
    }).then(function (html) { box.innerHTML = html; }).catch(function () {
      box.setAttribute("data-wb-record", from);
      box.innerHTML = '<p class="l-note">Their record did not load. It is on the full pilot page.</p>';
    });
  }

  document.addEventListener("click", function (e) {
    if (e.defaultPrevented || !e.target.closest) return;
    var a = e.target.closest(".wbd a[href]");
    if (!a || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return; // a new tab is a plain link
    var con = a.closest(".wbd"), href = a.getAttribute("href");
    if (a.hasAttribute("data-wb-shut")) {
      e.preventDefault();
      show(con, href, "");
      return;
    }
    var part = new URL(a.href).searchParams.get("open");
    if (!part || !con.querySelector('[data-wb-part="' + CSS.escape(part) + '"]')) return;
    e.preventDefault();
    show(con, href, part);
  }, true);

  // The page already holds every part, so hovering a link to one fetches
  // nothing ahead (swap.js).
  function hush(e) {
    if (e.target.closest && e.target.closest('.wbd a[href*="open="]')) e.stopPropagation();
  }
  document.addEventListener("mouseover", hush, true);
  document.addEventListener("focusin", hush, true);

  // --- The paste box ----------------------------------------------------
  // One box, unsorted: the server tells a d-scan, a local list, probe
  // results or a mix apart. The report it makes opens; without this file
  // the form posts and lands in the channel.
  document.addEventListener("submit", function (e) {
    var form = e.target.closest && e.target.closest("[data-wb-paste]");
    if (!form) return;
    e.preventDefault();
    var send = form.querySelector('[type="submit"]'), msg = form.querySelector("[data-wb-paste-msg]");
    function say(text) { msg.textContent = text; msg.hidden = !text; }
    send.disabled = true;
    say("Posting…");
    fetch(form.action, {
      method: "POST",
      credentials: "same-origin",
      headers: { "X-Requested-With": "XMLHttpRequest" },
      body: new URLSearchParams(new FormData(form))
    }).then(function (r) { return r.json(); }).then(function (j) {
      if (j.reportId) { window.location.assign("/intel/workbench/" + j.reportId + "/" + (form.closest(".wbd").getAttribute("data-wbd-view") || "")); return; }
      if (j.ok) { window.location.reload(); return; }
      send.disabled = false;
      say(j.message || "That did not go through.");
    }).catch(function () {
      send.disabled = false;
      say("That did not go through. Please try again.");
    });
  });

  // Without this file every grouping shows under its own heading.
  function wake(root) {
    root.querySelectorAll("[data-wb-list]").forEach(function (list) {
      var picks = list.querySelector("[data-wb-picks]");
      if (!picks) return;
      picks.hidden = false;
      list.querySelectorAll("[data-wb-panel] > h4").forEach(function (h) { h.hidden = true; });
      sift(list);
    });
  }
  window.EveSynapseContent.onReady(wake);
  wake(document);
})();
