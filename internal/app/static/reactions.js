/* EveSynapse: helpers of the Reactions pages.
   Wired through EveSynapseContent.onReady so soft swaps stay idempotent.
   1. Chain map wires (via shared EveSynapseChainMap) + card click highlighting.
   2. Plan view tabs (Reaction chain | Schedule | Shopping list | Running jobs).
   3. Job schedule List | Timeline switch toggles without reloading.
   4. Settings modal Mode select toggles Runs vs Window (days) inputs.
   5. The page head's button to every pilot, shown when a row cannot hold them. */
(function () {
  "use strict";

  function parseIDs(raw) {
    if (!raw) return [];
    return raw.split(",").map(function (s) { return s.trim(); }).filter(Boolean);
  }

  function wireMap(root) {
    var map = root.querySelector("[data-cmap-interactive]");
    if (!map || map.dataset.rxBound) return;
    map.dataset.rxBound = "1";

    var nodes = Array.prototype.slice.call(map.querySelectorAll("[data-cmap-node]"));
    var byID = {};
    nodes.forEach(function (el) { byID[el.getAttribute("data-cmap-node")] = el; });
    var activeRel = null;

    function isHi(pid, cid) {
      return !!(activeRel && activeRel[pid] && activeRel[cid]);
    }

    function draw() {
      if (!window.EveSynapseChainMap) return;
      window.EveSynapseChainMap.draw(map, { isHi: isHi });
    }

    function applyWireHighlight() {
      if (!window.EveSynapseChainMap) return;
      window.EveSynapseChainMap.applyHighlight(map, isHi);
    }

    function clear() {
      activeRel = null;
      map.classList.remove("cmap-focus");
      nodes.forEach(function (el) {
        el.classList.remove("cmap-active", "cmap-rel");
      });
      applyWireHighlight();
    }

    function walk(startID, attr, out) {
      var queue = [startID];
      while (queue.length) {
        var cur = queue.shift();
        var el = byID[cur];
        if (!el) continue;
        parseIDs(el.getAttribute(attr)).forEach(function (nxt) {
          if (!out[nxt]) {
            out[nxt] = true;
            queue.push(nxt);
          }
        });
      }
    }

    map.addEventListener("click", function (ev) {
      if (ev.target.closest("a, button, input, select")) return;
      var card = ev.target.closest("[data-cmap-node]");
      if (!card) {
        clear();
        return;
      }
      if (card.classList.contains("cmap-active")) {
        clear();
        return;
      }
      var id = card.getAttribute("data-cmap-node");
      var rel = {};
      rel[id] = true;
      walk(id, "data-cmap-feeds", rel);
      walk(id, "data-cmap-uses", rel);
      activeRel = rel;
      map.classList.add("cmap-focus");
      nodes.forEach(function (el) {
        var nid = el.getAttribute("data-cmap-node");
        el.classList.toggle("cmap-active", nid === id);
        el.classList.toggle("cmap-rel", nid !== id && !!rel[nid]);
      });
      applyWireHighlight();
    });

    function onKey(ev) {
      if (ev.key === "Escape" && map.classList.contains("cmap-focus")) {
        clear();
      }
    }
    document.addEventListener("keydown", onKey);

    if (window.EveSynapseChainMap) {
      window.EveSynapseChainMap.bindAutoRedraw(map, draw, "");
    }

    document.addEventListener("evesynapse:content-will-swap", function teardown() {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("evesynapse:content-will-swap", teardown);
    });
  }

  // The settings form sends the open tab and schedule view back: the tab
  // bars keep both in the address.
  function wireForm(root) {
    var form = root.querySelector("#rx-plan-form");
    if (!form || form.dataset.rxBound) return;
    form.dataset.rxBound = "1";
    form.addEventListener("formdata", function (ev) {
      var open = new URLSearchParams(window.location.search);
      ["tab", "sched"].forEach(function (name) {
        if (open.get(name)) ev.formData.set(name, open.get(name));
        else ev.formData.delete(name);
      });
    });
  }

  function wireMode(root) {
    var sels = root.querySelectorAll("[data-rx-mode]");
    sels.forEach(function (sel) {
      if (sel.dataset.rxBound) return;
      sel.dataset.rxBound = "1";
      var wrap = sel.closest(".rx-setgrid");
      if (!wrap) return;
      function sync() {
        var m = sel.value === "runs" ? "runs" : "fill";
        wrap.querySelectorAll("[data-rx-mode-for]").forEach(function (el) {
          el.hidden = el.getAttribute("data-rx-mode-for") !== m;
        });
      }
      sel.addEventListener("change", sync);
      sync();
    });
  }

  function wireSlots(root) {
    var strip = root.querySelector(".rx-slots");
    var chips = strip && strip.querySelector(".rx-chips");
    var all = strip && strip.querySelector(".rx-all");
    if (!all || strip.dataset.rxBound) return;
    strip.dataset.rxBound = "1";
    // Measured without the button, which takes room from the row.
    function fit() {
      all.hidden = true;
      all.hidden = chips.scrollHeight <= chips.clientHeight;
    }
    var watch = new ResizeObserver(fit);
    watch.observe(strip);
    watch.observe(chips.firstElementChild);
  }

  function init(root) {
    if (!root) return;
    wireSlots(root);
    wireMap(root);
    wireForm(root);
    wireMode(root);
  }

  window.EveSynapseContent.onReady(init);
  init(document);
})();
