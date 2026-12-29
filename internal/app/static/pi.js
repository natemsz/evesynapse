// pi.js: the PI Planner's goal form, chain and production map. Server
// renders the plan; this file moves the highlight and recalculates in
// place. Amounts, factories and taxes always come from the server render:
// a pick or a Recalculate fetches the page for the new settings and swaps
// the planner region (#pi-wrap), so nothing on the page ever reloads. The
// swap re-fires content-ready on that region, so the shell's widgets
// inside it re-arm and the reader keeps their tab. The colonies of a plan
// are pi_colony.js's.
// One formula is mirrored, on purpose: the coverage verdict and
// tinting recompute piplan.CoverageFor (internal/piplan/piplan.go)
// live, so ticking planets never leaves the page arguing with
// itself. A change to either side must change both.
(function () {
  "use strict";

  // Fetches the planner for these settings and swaps its region in
  // place. Only a failed fetch navigates, so the page still works.
  function recalc(params) {
    var url = "/industry/pi/?" + params.toString();
    window.fetch(url, { credentials: "same-origin", headers: { Accept: "text/html" } }).then(function (r) {
      if (!r.ok) throw new Error("recalc unavailable");
      return r.text();
    }).then(function (html) {
      var doc = new DOMParser().parseFromString(html, "text/html");
      var fresh = doc.getElementById("pi-wrap");
      var host = document.getElementById("pi-wrap");
      if (!fresh || !host) throw new Error("recalc unavailable");
      // The view the reader is on and the field they are in survive the
      // swap. The view rides the address, so a reload keeps it.
      var tab = host.querySelector('[role="tab"][aria-selected="true"]');
      var view = tab ? tab.getAttribute("aria-controls") : "";
      var field = document.activeElement && host.contains(document.activeElement) ? document.activeElement.id : "";
      // The address keeps the planets the server ticked, not the one-off
      // "cover" request: a reload shows the same.
      if (params.has("cover")) {
        params.delete("cover");
        fresh.querySelectorAll('input[name="planets"]:checked').forEach(function (b) { params.append("planets", b.value); });
      }
      var at = "/industry/pi/?" + params.toString() + (view && view !== "pi-colonies" ? "#" + view : "");
      // Leaving an open plan is a step, so Back returns to it.
      if (host.querySelector("[data-plan]") && !params.has("plan")) window.EveSynapseContent.stepTo(at);
      else window.EveSynapseContent.keepScroll(at);
      // The shell lifted the settings window out of the old region.
      var rules = document.getElementById("pi-rules");
      if (rules && !host.contains(rules)) rules.remove();
      var reopenSheet = !!document.querySelector("#pi-goal-sheet.open");
      if (reopenSheet && window.EveSynapseSheets && window.EveSynapseSheets.close) {
        window.EveSynapseSheets.close(false, true);
      }
      host.innerHTML = fresh.innerHTML;
      // The shell's widgets (tabs, the settings sheet, table cards)
      // arm on the fresh region the way they do after a swap; this
      // file's own boot listens for the same event.
      document.dispatchEvent(new CustomEvent("evesynapse:content-ready", { detail: { root: host } }));
      if (reopenSheet && window.EveSynapseSheets && window.EveSynapseSheets.open) {
        var nextSheet = document.getElementById("pi-goal-sheet");
        if (nextSheet) window.EveSynapseSheets.open(nextSheet, document.querySelector('[data-sheet-open="pi-goal-sheet"]'));
      }
      var again = view ? host.querySelector('[role="tab"][aria-controls="' + view + '"]') : null;
      if (again && again.getAttribute("aria-selected") !== "true") again.click();
      if (field && document.getElementById(field)) document.getElementById(field).focus();
    }).catch(function () {
      window.location.href = url;
    });
  }

  // The goal form as an address: what the next plan would be made with.
  // What the page starts from by itself stays out: an open plan's own
  // settings, and without one the fields left empty.
  function goalParams(plan) {
    var params = new URLSearchParams();
    var form = document.getElementById("pi-goal"), changed = document.getElementById("pi-changed");
    if (form && !(plan && changed && changed.hidden)) new FormData(form).forEach(function (v, k) {
      if (k !== "source" && (plan || v !== "")) params.set(k, v);
    });
    if (plan) params.set("plan", plan);
    return params;
  }

  // The settings on the page, planets and amount as ticked and typed.
  function formParams() {
    var form = document.getElementById("pi-form"), own = {};
    if (form) new FormData(form).forEach(function (v, k) { own[k] = v; });
    var params = goalParams(own.plan);
    ["product", "amount"].forEach(function (k) { if (own[k]) params.set(k, own[k]); });
    var any = false;
    if (form) form.querySelectorAll('input[name="planets"]:checked').forEach(function (b) {
      params.append("planets", b.value);
      any = true;
    });
    // Present but empty means "none ticked" to the server.
    if (!any) params.set("planets", "");
    return params;
  }

  // Picking a product drives the planet selection: the server ticks
  // the smallest set of planet types that supplies its chain. An open
  // plan is for the product it was made for, so it closes.
  function pickProduct(name) {
    var params = goalParams("");
    params.set("product", name);
    params.set("cover", "1");
    recalc(params);
  }

  // The goal form: the product shows its chain at once, the reach waits
  // for a system, and what is set in the Settings is said under them.
  var goalBooted = null; // the #pi-goal last wired
  function bootGoal() {
    var form = document.getElementById("pi-goal");
    if (!form || form === goalBooted) return;
    goalBooted = form;
    var home = document.getElementById("pi-home"), jumps = document.getElementById("pi-jumps");
    var changed = document.getElementById("pi-changed"), servedChanged = changed && !changed.hidden;
    function differs(el) {
      if (el.type === "checkbox" || el.type === "radio") return el.checked !== el.defaultChecked;
      if (el.tagName === "SELECT") return Array.prototype.some.call(el.options, function (o) { return o.selected !== o.defaultSelected; });
      return el.tagName === "INPUT" && el.type !== "hidden" && el.value !== el.defaultValue;
    }
    function follow() {
      jumps.disabled = home.value.trim() === "";
      form.querySelectorAll("[data-says]").forEach(function (out) {
        var el = form.elements[out.getAttribute("data-says")];
        if (!el) return;
        if (el.options) out.textContent = el.options[el.selectedIndex].text;
        else if (el.length) out.textContent = form.querySelector('input[name="' + el[0].name + '"]:checked').parentNode.textContent.trim();
        else out.textContent = el.value || "typical";
      });
      if (changed) changed.hidden = !servedChanged && !Array.prototype.some.call(form.elements, differs);
      // Another pick of characters keeps what is typed here.
      var typed = goalParams((new URLSearchParams(window.location.search)).get("plan"));
      document.querySelectorAll("#pi-wrap .l-head-pick a[href]").forEach(function (a) {
        var to = new URLSearchParams(typed);
        to.set("scope", new URL(a.href).searchParams.get("scope") || "all");
        a.setAttribute("href", "/industry/pi/?" + to.toString());
      });
    }
    form.addEventListener("input", follow);
    // The settings window stands outside the form.
    var rules = document.getElementById("pi-rules");
    ["input", "change"].forEach(function (type) { rules.addEventListener(type, follow); });
    // The tax is asked for beside the costs too: one answer in both places.
    document.querySelectorAll('#pi-wrap input[name="tax"], #pi-rules input[name="tax"]').forEach(function (tax, i, both) {
      tax.addEventListener("input", function () {
        both.forEach(function (other) { if (other !== tax) other.value = tax.value; });
        follow();
      });
    });
    form.addEventListener("change", function (ev) {
      if (ev.target.name === "product") pickProduct(ev.target.value);
      else follow();
    });
    // The search can take a few seconds: say it is working.
    form.addEventListener("submit", function () {
      form.querySelectorAll('button[type="submit"]').forEach(function (b) {
        b.textContent = "Planning...";
        b.setAttribute("aria-busy", "true");
      });
    });
    follow();
  }

  var booted = null; // the #pi-graph last wired
  function boot() {
    var graphEl = document.getElementById("pi-graph-data");
    var graphRoot = document.getElementById("pi-graph");
    if (!graphRoot || graphRoot === booted) return;
    booted = graphRoot;
    var graph = {};
    try { graph = JSON.parse(graphEl.dataset.graph || "{}"); } catch (e) { graph = {}; }

    function chainOf(target) {
      var seen = {};
      (function walk(name) {
        if (seen[name]) return;
        seen[name] = true;
        (graph[name] && graph[name].inputs || []).forEach(walk);
      })(target);
      return seen;
    }
    function downstreamOf(target) {
      var out = {};
      Object.keys(graph).forEach(function (name) {
        if (name === target) return;
        if (chainOf(name)[target]) out[name] = true;
      });
      return out;
    }

    function highlight(target) {
      var chain = chainOf(target);
      var down = downstreamOf(target);
      graphRoot.querySelectorAll("[data-pi-node]").forEach(function (el) {
        var name = el.getAttribute("data-pi-node");
        var tier = el.getAttribute("data-pi-tier");
        el.classList.remove("selected", "input", "output", "dimmed");
        if (tier === "Planet") return; // planet tint is checkbox-driven
        if (name === target) el.classList.add("selected");
        else if (chain[name]) el.classList.add("input");
        else if (down[name]) el.classList.add("output");
        else el.classList.add("dimmed");
      });
    }

    graphRoot.addEventListener("click", function (ev) {
      var btn = ev.target.closest("[data-pi-node]");
      if (!btn) return;
      var name = btn.getAttribute("data-pi-node");
      var tier = btn.getAttribute("data-pi-tier");
      if (tier === "Planet") {
        // Toggle the matching checkbox and let the form state lead.
        var box = document.querySelector('input[name="planets"][value="' + name + '"]');
        if (box) { box.checked = !box.checked; box.dispatchEvent(new Event("change", { bubbles: true })); }
        return;
      }
      if (tier === "R0") { highlight(name); return; } // raws highlight only
      // P1-P4: plan it here, simulator settings kept.
      highlight(name);
      pickProduct(name);
    });

    var form = document.getElementById("pi-form");
    if (form) form.addEventListener("submit", function (ev) {
      ev.preventDefault();
      recalc(formParams());
    });

    // Live coverage: selected planets glow, chain tiles your
    // planets cannot supply flag, and the verdict line recomputes,
    // all without a round trip, mirroring the server's check.
    var tierOf = {};
    var rawPlanets = {};
    graphRoot.querySelectorAll("[data-pi-node]").forEach(function (el) {
      var name = el.getAttribute("data-pi-node");
      tierOf[name] = el.getAttribute("data-pi-tier");
      if (tierOf[name] === "R0") {
        var ps = {};
        (el.getAttribute("data-pi-planets") || "").split(",").forEach(function (s) {
          if (s.trim()) ps[s.trim()] = true;
        });
        rawPlanets[name] = ps;
      }
    });

    function currentTarget() {
      var sel = graphRoot.querySelector(".pi-node.selected");
      if (sel) return sel.getAttribute("data-pi-node");
      return "";
    }

    function retintCoverage() {
      var checked = {};
      document.querySelectorAll('input[name="planets"]:checked').forEach(function (b) { checked[b.value] = true; });
      var nChecked = Object.keys(checked).length;
      graphRoot.querySelectorAll('[data-pi-tier="Planet"]').forEach(function (el) {
        var on = !!checked[el.getAttribute("data-pi-node")];
        el.classList.toggle("covered", on);
        el.classList.toggle("dimmed", !on);
        // A planet that could supply the chain stays marked whether
        // or not it is ticked (the server sets can-supply).
        el.classList.toggle("source", !on && el.classList.contains("can-supply"));
      });
      var target = currentTarget();
      if (!target) return;
      var chain = chainOf(target);
      var raws = Object.keys(chain).filter(function (n) { return tierOf[n] === "R0"; });
      var rawCovered = {};
      var missing = [];
      raws.forEach(function (r) {
        var ok = nChecked > 0 && Object.keys(rawPlanets[r] || {}).some(function (p) { return checked[p]; });
        rawCovered[r] = ok;
        if (nChecked > 0 && !ok) missing.push(r);
      });
      // Each chain raw and P1 names the planet types it comes from:
      // the ticked ones that supply it, else every source. Mirrors
      // piProducedOn (piplanner.go); a change to either side must
      // change both. Factory products keep the server's line.
      graphRoot.querySelectorAll("[data-pi-node]").forEach(function (el) {
        var name = el.getAttribute("data-pi-node");
        if (!chain[name] || !el.querySelector) return;
        var raw = tierOf[name] === "R0" ? name :
          tierOf[name] === "P1" ? ((graph[name] && graph[name].inputs) || [])[0] : null;
        var on = raw ? el.querySelector(".pi-on") : null;
        if (!on) return;
        var srcs = Object.keys(rawPlanets[raw] || {});
        var hit = srcs.filter(function (p) { return checked[p]; });
        on.textContent = "on " + (hit.length ? hit : srcs).join(", ");
      });
      // Tint: raws flag when unsupplied; a P1 flags when its raw is.
      graphRoot.querySelectorAll("[data-pi-node]").forEach(function (el) {
        var name = el.getAttribute("data-pi-node");
        if (!chain[name]) return;
        if (tierOf[name] === "R0") {
          el.classList.toggle("missing", nChecked > 0 && !rawCovered[name]);
        } else if (tierOf[name] === "P1") {
          var ins = (graph[name] && graph[name].inputs) || [];
          el.classList.toggle("missing", nChecked > 0 && ins.length > 0 && !rawCovered[ins[0]]);
        }
      });
      // The verdict line itself, in the server's own wording.
      var box = document.getElementById("pi-coverage");
      if (!box) return;
      if (nChecked === 0) {
        box.textContent = "No planet types ticked. Tick some to check what they supply.";
        box.className = "pi-coverage";
      } else if (missing.length === 0) {
        box.textContent = "Covered: your " + nChecked + " selected planet type(s) supply all " +
          raws.length + " raw resources.";
        box.className = "pi-coverage pos";
      } else {
        missing.sort();
        box.textContent = "Not covered: " + (raws.length - missing.length) + " of " + raws.length +
          " raw resources available. Missing: " + missing.join(", ");
        box.className = "pi-coverage neg";
      }
    }
    document.querySelectorAll('input[name="planets"]').forEach(function (b) {
      b.addEventListener("change", retintCoverage);
    });
    retintCoverage();
  }

  function all() { boot(); bootGoal(); }
  all();
  // An in-page swap onto the planner does not re-run this script.
  document.addEventListener("evesynapse:content-ready", all);
  // A page restored from the back-forward cache keeps the busy label.
  window.addEventListener("pageshow", function () {
    document.querySelectorAll("#pi-goal [aria-busy]").forEach(function (b) {
      b.textContent = "Plan colonies";
      b.removeAttribute("aria-busy");
    });
  });
})();
