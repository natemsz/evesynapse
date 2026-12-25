// plan.js, the build planner's client side. It reads the plan
// data the page carries (#plan-data; ?format=json when absent)
// and renders the four tabs.
//
// Every figure is the server's (buildplanner/payload.go): each
// scenario arrives with its own tree, totals and timeline, and a
// make/buy toggle asks the server for the plan with that choice in
// it. This file only words and draws them. iskC and dur write a
// figure the way iskCompactCents and humanize.Duration do, and
// renderHeader follows planHeaderLines, which writes the same lines
// before the script runs.
//
// Markup rules (CSP): no inline styles or handlers anywhere.
// Geometry rides geo classes (geo.css); all listeners attach here.

(function () {
"use strict";

// geo: the classes that size or place an element (geo.css), the
// same as the server's geo template function (ui_geometry.go): prop
// is w or h (percent, held to 0 to 100 by the sheet), l or t
// (percent), or r (degrees); v is kept to a tenth.
function geo(prop, v) {
  var n = Number(v);
  if (!isFinite(n) || prop.length !== 1 || "whltr".indexOf(prop) < 0) return "";
  var t = Math.min(Math.round(Math.abs(n) * 10), 9999);
  var b = "g" + prop, out = b;
  if (n < 0 && t > 0) out += " " + b + "-n";
  [["h", 1000], ["t", 100], ["u", 10], ["d", 1]].forEach(function (p) {
    var d = Math.floor(t / p[1]) % 10;
    if (d) out += " " + b + "-" + p[0] + d;
  });
  return out;
}

// The plan section is looked up on every init, never kept from the
// first run: the script loads with any planner page, including the
// search page that has no plan, and an in-page swap replaces #plan.
var section = null;

function $(id) { return document.getElementById(id); }

// --- formatting (mirrors Go: iskCompactCents, humanDuration) ---
function iskC(cents) {
  var v = cents / 100;
  if (window.EveSynapseContent && window.EveSynapseContent.iskCompact) {
    return window.EveSynapseContent.iskCompact(v) + " ISK";
  }
  return (v < 0 ? "-" : "") + Math.abs(v).toFixed(2) + " ISK";
}

function intF(n) { return n.toLocaleString("en-US"); }

function dur(sec) {
  if (sec < 60) return "<1m";
  var days = Math.floor(sec / 86400);
  var hours = Math.floor((sec % 86400) / 3600);
  var mins = Math.floor((sec % 3600) / 60);
  if (days > 0) return days + "d " + hours + "h";
  if (hours > 0) return hours + "h " + mins + "m";
  return mins + "m";
}

function esc(s) {
  return String(s == null ? "" : s).replace(/&/g, "&amp;").replace(/</g, "&lt;")
    .replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;");
}

// A gain or a loss as a class (Go: signClass).
function signClass(v) { return v > 0 ? "pos" : v < 0 ? "neg" : ""; }

// An item's name, linked to its page.
function itemLink(n, cls) {
  return '<a' + (cls ? ' class="' + cls + '"' : "") + ' href="/items/type/' + n.id + '/">' + esc(n.name) + "</a>";
}

// --- state ---
var P = null;             // payload
var preset = "optimized";  // optimized | full | buycomp
var overrides = {};       // path -> true (buy) | false (build)
var expanded = {};        // path -> true: the branches the reader opened
var pathAnc = {};         // paths on the selected node's ancestor chain
var pathDesc = {};        // paths under the selected node
var revealPath = null;    // a card to scroll into view after this render
// The columnar map needs width; in a narrow plan the tree keeps the
// classic indented card stack instead. The measure is the plan's
// own box, not the window (the layout framework's first rule): the
// sidebar opening or closing changes the room the map has.
var LIST_BELOW_REM = 60;
function remPx() {
  try {
    return parseFloat(window.getComputedStyle(document.documentElement).fontSize) || 16;
  } catch (e) { return 16; }
}
function listMode() {
  var box = section || (typeof document !== "undefined" && document.getElementById ? document.getElementById("plan") : null);
  var w = box ? box.clientWidth : 0;
  if (typeof w === "number" && w > 0) return w < LIST_BELOW_REM * remPx();
  // Not laid out (a test, a hidden tab): fall back to the window.
  return !!(typeof window !== "undefined" && window.matchMedia &&
    window.matchMedia("(max-width: " + LIST_BELOW_REM + "rem)").matches);
}
var selected = "0";       // path
var following = false;    // the reader picked a card: the rest steps back
var custom = null;        // the server's totals for the current overrides
var customSeq = 0;        // drops a stale answer when overrides change fast

function planURL() {
  var sp = new URLSearchParams(window.location.search);
  sp.set("format", "json");
  return window.location.pathname + "?" + sp.toString();
}

// Assign stable index paths (root "0", kids "0.0"...) for masks.
function assignPaths(node, path) {
  node.path = path;
  (node.kids || []).forEach(function (k, i) { assignPaths(k, path + "." + i); });
}

function findNode(path, root) {
  var n = root || tree();
  path.split(".").slice(1).forEach(function (i) { n = n && kidsOf(n)[i]; });
  return n || null;
}

// A bought part comes without its inputs. The full build still knows
// them, so the reader can open the branch and see what building it takes.
function kidsOf(n) {
  if (n.kids || !n.bought) return n.kids || [];
  var full = findNode(n.path, P.root);
  return full && full.kids || [];
}

// Open means its parts are on screen. The columns follow the pick, so
// there only the pick and the parts it feeds can be open.
function isOpen(n) {
  if (n.path === "0") return true;
  return !!expanded[n.path] && (listMode() || (selected + ".").indexOf(n.path + ".") === 0);
}

// Which way a node goes in the scenario on screen.
function decide(n) {
  if (n.short <= 0) return "have";
  return n.build && !n.bought ? "build" : "buy";
}

// --- current view: the server's preset, or its answer to the reader's
// overrides (refreshCustom) ---
function serverTotals(name) {
  return name === "full" ? P.full : name === "buycomp" ? P.buyComp : P.optimized;
}

function hasOverrides() {
  for (var k in overrides) if (overrides.hasOwnProperty(k)) return true;
  return false;
}

function currentTotals() {
  if (!hasOverrides()) return serverTotals(preset);
  return custom || serverTotals(preset);
}

// The scenario's own tree; the full build's is the payload's root.
function tree() { return currentTotals().root || P.root; }

// refreshCustom asks the server for the plan under the reader's
// overrides (?pmask=&ov=, buildplanner planMaskFromQuery) and renders
// it. Until the answer lands the page keeps showing what it had.
function refreshCustom() {
  var seq = ++customSeq;
  if (!hasOverrides()) { custom = null; renderAll(); return; }
  var ov = [];
  for (var k in overrides) if (overrides.hasOwnProperty(k)) ov.push(k + ":" + (overrides[k] ? "b" : "m"));
  var url = planURL() + "&pmask=" + encodeURIComponent(preset) + "&ov=" + encodeURIComponent(ov.join(","));
  var flag = $("plan-serverflag");
  if (flag) flag.hidden = false;
  fetch(url, { headers: { Accept: "application/json" } }).then(function (r) {
    if (!r.ok) throw new Error("plan data unavailable");
    return r.json();
  }).then(function (payload) {
    if (seq !== customSeq || !payload || !payload.custom) return;
    custom = normalizeTotals(payload.custom);
    if (flag) flag.hidden = true;
    renderAll();
  }).catch(function () {
    if (seq === customSeq && flag) flag.hidden = true;
  });
}

// Server structs name it valueKnown; the renderers read known.
function normalizeTotals(t) {
  if (t.root) assignPaths(t.root, "0");
  t.known = !!t.valueKnown;
  if (!t.shopping) t.shopping = [];
  if (!t.jobs) t.jobs = [];
  return t;
}

// --- header ---
function setText(id, s) { var el = $(id); if (el) el.textContent = s; }

// marginNeeds says what a profit that is not known waits for.
function marginNeeds(t) { return t.complete && !t.feesKnown ? "needs the job fees" : "needs full prices"; }

function renderHeader(t) {
  var landedSub = "materials";
  if (t.feesKnown && t.fees > 0) landedSub = "materials + fees";
  else if (!t.feesKnown) landedSub = "materials (fees unknown)";
  if (t.usesStock) landedSub += " · what you own is free";
  setText("plan-landed", t.complete ? iskC(t.landed) : "partial");
  setText("plan-landed-sub", t.complete ? landedSub : landedSub + " · some prices missing");
  setText("plan-value", t.known ? iskC(t.value) : "—");
  var marginCls = "";
  if (t.profKnown) {
    setText("plan-margin", (t.profit > 0 ? "+" : "") + iskC(t.profit));
    marginCls = signClass(t.profit);
    var sub = "";
    if (t.value > 0) sub = t.marginPct.toFixed(1) + "% of market value";
    if (t.elapsed > 0) {
      sub += (sub ? " · " : "") + iskC(t.perHour) + "/hour";
    }
    setText("plan-margin-sub", sub);
  } else {
    setText("plan-margin", "—");
    setText("plan-margin-sub", marginNeeds(t));
  }
  // The tile keeps its own class; the margin colour rides beside it.
  [["plan-margin", "l-stat-value"], ["plan-margin-sub", "l-stat-sub"]].forEach(function (pair) {
    var el = $(pair[0]);
    if (el) el.className = pair[1] + (marginCls ? " " + marginCls : "");
  });
  var verdict = $("plan-verdict");
  if (verdict) {
    verdict.textContent = t.verdict;
    verdict.className = "plan-verdict " + t.verdictCls;
    verdict.hidden = !t.verdict;
  }
  // The pop-up behind the margin tile, as the server wrote it.
  var lines = $("bd-body");
  if (lines) lines.innerHTML = t.breakdown || "";
  setText("plan-elapsed", dur(t.elapsed));
  setText("plan-elapsed-sub", "critical path · " + countOf(P.slots, "slot"));
}

function drawPlanWires(cols) {
  window.EveSynapseChainMap.draw(cols, {
    stageSel: ".cmap-stage",
    nodeSel: ".plan-node[data-path]",
    idAttr: "data-path",
    parentAttr: "data-parent",
    scrollSel: ".plan-stage-cards",
    isHi: function (pid, cid, pEl, cEl) {
      if (!following) return false;
      return pEl.matches(".cmap-active, .cmap-rel") && cEl.matches(".cmap-active, .cmap-rel");
    },
  });
}

// --- tabs and presets ---
function showTab(name) {
  ["tree", "time", "buy", "cost"].forEach(function (n) {
    var panel = $("plan-tab-" + n);
    if (panel) panel.hidden = n !== name;
  });
  section.querySelectorAll("[data-plan-tab]").forEach(function (btn) {
    var on = btn.getAttribute("data-plan-tab") === name;
    btn.setAttribute("aria-selected", on ? "true" : "false");
    if (on) btn.setAttribute("data-active", "1");
    else btn.removeAttribute("data-active");
  });
  if (name === "tree" && window.EveSynapseChainMap) {
    var cols = document.querySelector("#plan-map .plan-map-cols");
    if (cols) {
      requestAnimationFrame(function () {
        drawPlanWires(cols);
      });
    }
  }
}

function setPreset(name) {
  preset = name;
  overrides = {};
  syncPresetButtons();
  renderAll();
}

// --- decision map ---
// Bottleneck: a built branch whose own job runs long, over six
// hours or over a sixth of the current elapsed time.
function bottleneck(n, elapsed) {
  if (!n.build || n.short <= 0) return false;
  return n.timeSec >= 6 * 3600 || (elapsed > 0 && n.timeSec >= elapsed / 6);
}

function nodeClass(n, elapsed) {
  var d = decide(n);
  var cls = "cmap-node plan-node cmap-" + d;
  if (d === "build" && bottleneck(n, elapsed)) cls += " cmap-risk";
  if (following && n.path === selected) cls += " cmap-active";
  else if (pathAnc[n.path] || pathDesc[n.path]) cls += " cmap-rel";
  return cls;
}

// What covers a part nobody has to make or buy.
function coveredBy(n) {
  if (!n.spare) return "covered by stock";
  return n.have ? "covered by stock and another job's leftovers" : "left over from another job in this plan";
}

function countOf(n, word) { return intF(n) + " " + word + (n === 1 ? "" : "s"); }

// A part's runs and, when they are split, over how many jobs.
function runsOf(n) { return countOf(n.runs, "run") + (n.jobs ? " in " + countOf(n.jobs, "job") : ""); }

// What a split part takes: a blueprint for every one of its jobs.
function splitOf(n) {
  return n.jobs + " jobs of " + (n.runs % n.jobs ? "up to " : "") + countOf(Math.ceil(n.runs / n.jobs), "run") +
    ", each on its own " + (n.reaction ? "formula" : "blueprint") + (n.copies ? " (you own " + intF(n.copies) + ")" : "");
}

// Where a blueprint's ME and TE come from, by the engine's word for it.
var researchFrom = { owned: "owned blueprint", override: "set by you", assumed: "not owned" };
function research(n) {
  var from = " (" + researchFrom[n.meSrc] + ")";
  return "ME " + n.me + "%" + (n.meSrc === n.teSrc ? "" : from) + " · TE " + n.te + "% (" + researchFrom[n.teSrc] + ")";
}

// What building a part costs, in its two shares.
function costOf(n) {
  return { materials: iskC(n.materials), fees: n.jobKnown ? iskC(n.buildCost - n.materials) : "unknown" };
}

// What buying a part takes: how many at what each costs on average, and
// how many of them the market has when that is not enough.
function buyOf(n) {
  return intF(n.short) + (n.known ? " × " + iskC(n.unit) : "") + (n.onSale ? " · " + n.onSale : "");
}

function nodeTitle(n) {
  var parts = [n.name];
  if (n.build && n.short > 0) {
    var cost = costOf(n);
    parts.push("build " + cost.materials + " + " + cost.fees + " fees");
    parts.push(runsOf(n) + " · " + dur(n.timeSec));
    parts.push(n.reaction ? "reaction formula" : research(n));
    if (n.deltaOn) parts.push(n.delta >= 0 ? "building saves " + iskC(n.delta) : "buying saves " + iskC(-n.delta));
    if (n.saveKnown && n.save > 0 && n.me < 10)
      parts.push("research to ME10 saves " + iskC(n.save));
  } else if (n.short > 0) {
    parts.push("buy " + buyOf(n));
  } else {
    parts.push(coveredBy(n));
  }
  return parts.join(" · ");
}

// A card's figure: what this scenario pays to build or to buy it.
function nodeCost(n) {
  var d = decide(n);
  return d === "have" ? 0 : d === "build" ? n.buildCost : n.buy;
}

// Hidden descendants under a collapsed branch: the +N label.
function subtreeSize(n) {
  var c = 0;
  kidsOf(n).forEach(function (k) { c += 1 + subtreeSize(k); });
  return c;
}

// The way to the planner that makes a part (chainmap.css .cmap-link).
function piPlanLink(n) {
  return '<a class="cmap-link cmap-link--pi" href="/industry/pi/?product=' + encodeURIComponent(n.name) + '">PI Planner</a>';
}

function reactionPlanLink(n) {
  if (!P || !P.rxEnabled) return "";
  var href = "/industry/reactions/plan/?target=" + encodeURIComponent(n.id);
  if (n.runs && n.runs > 0) href += "&mode=runs&runs=" + encodeURIComponent(n.runs);
  if (P.rxFac) href += "&fac=" + encodeURIComponent(P.rxFac);
  if (P.market && /^\d+$/.test(String(P.market))) href += "&region=" + encodeURIComponent(P.market);
  var title = "Open chain in Reaction Planner";
  if (P.rxSlotsKnown) {
    title = (P.rxSlotsFree > 0 ? P.rxSlotsFree + " of " + P.rxSlotsTotal + " reaction slots free"
      : "All " + P.rxSlotsTotal + " reaction slots in use") + ": open chain in Reaction Planner";
  }
  return '<a class="cmap-link" href="' + href + '" title="' + esc(title) + '">Reaction Planner</a>';
}

function nodeCard(n, elapsed, maxCost, parentPath) {
  var d = decide(n);
  var buying = d === "buy";
  var label = d === "have" ? "HAVE" : buying ? "BUY" : n.reaction ? "REACT" : "BUILD";
  var cost = nodeCost(n);
  var pct = maxCost > 0 ? Math.round(cost / maxCost * 1000) / 10 : 0;
  var fold = "";
  // The root card is the tree itself, so collapsing it underneath
  // itself is meaningless. A fold button on the root would be dead.
  // The list has room for it beside the chips; a column does not, so
  // there it ends the price line.
  if (n.path !== "0" && n.build && n.short > 0 && kidsOf(n).length) {
    fold = ' <button type="button" class="btn small plan-fold" data-plan-fold="' + esc(n.path) +
      '" aria-label="' + (isOpen(n) ? "collapse" : "expand") + " " + esc(n.name) + '">' +
      (isOpen(n) ? "–" : "+" + subtreeSize(n)) + "</button>";
  }
  // Decision-map card: the face carries the verdict (state chip,
  // bottleneck flag, cost, and the branch's own facts), and the
  // proportional bar runs the card's full width under the text,
  // scaled against the rest of its stage and colored by the
  // decision. Depth reads from the stage column the card sits in.
  var risk = d === "build" && bottleneck(n, elapsed);
  var meta = "";
  if (d === "have") {
    meta = "<small>" + coveredBy(n) + "</small>";
  } else if (n.build && n.short > 0) {
    meta = "<small>" + runsOf(n) + " · " + dur(n.timeSec) +
      (n.deltaOn ? " · " + (n.delta >= 0 ? "building saves " : "buying saves ") + iskC(Math.abs(n.delta)) : "") + "</small>";
  } else if (n.short > 0 && n.known) {
    meta = "<small>" + buyOf(n) + "</small>";
  }
  // In the columns a pick opens the part's branch, so the picked card
  // carries the button that opens and closes its inspector.
  if (following && n.path === selected && !listMode()) meta += '<button type="button" class="btn small plan-details" data-plan-details aria-expanded="' + inspectorOpen() + '">Details</button>';
  // Origin line: where an unbuildable node comes from, or a direct link
  // into the Reaction Planner for reaction nodes.
  var origin = "";
  if (!n.build && n.origin === "pi") {
    origin = '<div class="cmap-note"><span>Planetary interaction' +
      (n.originTier ? " · " + esc(n.originTier) : "") +
      "</span> " + piPlanLink(n) + "</div>";
  } else if (n.reaction) {
    var rxLink = reactionPlanLink(n);
    if (rxLink) origin = '<div class="cmap-note">' + rxLink + "</div>";
  } else if (!n.build && n.origin === "reaction") {
    origin = '<div class="cmap-note"><span>Reaction product</span> ' + reactionPlanLink(n) + "</div>";
  }
  var bar = "";
  if (d !== "have") {
    bar = '<div class="cmap-bar"><div class="cmap-fill' +
      (risk ? " cmap-fill-risk" : buying ? " cmap-fill-buy" : "") +
      " " + geo("w", pct) + '"></div></div>';
  }
  var cls = nodeClass(n, elapsed);
  // Depth reads from the layout, never from padding inside the
  // card: the stage column in map mode, the indented card box
  // (the .plan-kids wrapper) in list mode.
  return '<div class="' + cls + '" data-path="' + esc(n.path) +
    (parentPath != null ? '" data-parent="' + esc(parentPath) : "") +
    '" title="' + esc(nodeTitle(n)) + '" role="button" tabindex="0">' +
    '<div class="cmap-node-main">' +
    '<div class="cmap-node-top"><span class="itm itm--xs itm--trunc"><span class="itm-pic"><img class="itm-icon" src="https://images.evetech.net/types/' +
    n.id + '/icon?size=32" alt="" width="16" height="16" data-fallback-src="/static/img/item.svg"></span>' + itemLink(n, "itm-name") + "</span>" +
    '<span class="cmap-chips">' +
    (n.build && n.short > 0 && n.path !== "0"
      ? '<button type="button" class="cmap-chip cmap-chipbtn" data-plan-toggle="' + esc(n.path) +
        '" aria-label="Toggle ' + esc(n.name) + ' between build and buy">' + esc(label) + "</button>"
      : '<span class="cmap-chip">' + esc(label) + "</span>") +
    (risk ? '<span class="cmap-flag">BOTTLENECK</span>' : "") + (listMode() ? fold : "") + "</span></div>" +
    '<div class="cmap-node-meta"><span class="cmap-cost">' + iskC(cost) + "</span> " + (listMode() ? "" : fold) + meta + "</div>" +
    origin + bar + "</div></div>";
}

// The global buttons flip the whole map. Closing it takes the pick back to
// the root, the one card left.
function setAllCollapsed(on) {
  if (!P) return;
  expanded = {};
  if (!on) (function walk(n) {
    kidsOf(n).forEach(function (k) { expanded[k.path] = true; walk(k); });
  })(tree());
  else {
    selected = "0";
    following = false;
    renderInspector(currentTotals());
  }
  renderMap(currentTotals());
}

// The decision map is columnar, like the approved mockup: one
// stage column per depth, the root stage on the left, inputs on
// the right. Past the components, a column follows the selection:
// it holds the children of the selected node's own branch at that
// depth, never every expanded branch at once, so a deep column
// lists one thing's inputs. A node shows when its parent is open
// (isOpen); bars scale against the most expensive card in their
// stage.

function computePathSets() {
  pathAnc = {};
  pathDesc = {};
  if (!selected || !P) return;
  var parts = selected.split(".");
  for (var i = 1; i < parts.length; i++) pathAnc[parts.slice(0, i).join(".")] = true;
  var sel = findNode(selected);
  if (sel) (function walk(n) {
    kidsOf(n).forEach(function (k) { pathDesc[k.path] = true; walk(k); });
  })(sel);
}

// The narrow-screen renderer: one row per node, children as
// siblings under their parent, depth from the content indent,
// bars scaled against siblings. Same cards, same wiring.
function renderNodeList(n, elapsed, maxCost) {
  var kidsHTML = "";
  var kids = kidsOf(n);
  if (kids.length && isOpen(n)) {
    var m = 0;
    kids.forEach(function (k) { m = Math.max(m, nodeCost(k)); });
    kidsHTML = '<div class="plan-kids">' + kids.map(function (k) {
      return renderNodeList(k, elapsed, m || 1);
    }).join("") + "</div>";
  }
  return nodeCard(n, elapsed, maxCost, null) + kidsHTML;
}

// A re-render rebuilds the map DOM, which would otherwise reset
// every stage's scroll position to the top on each click. The
// scroll offsets are captured before the swap and restored after,
// so selecting a card never moves the map under the reader. A stage
// goes by its first card: another part's inputs start at the top.
function stageKey(cards) {
  var first = cards.querySelector("[data-path]");
  return first ? first.getAttribute("data-path") : "";
}

function captureScroll(host) {
  var s = { x: 0, tops: {} };
  var cols = host.querySelector(".plan-map-cols");
  if (cols) s.x = cols.scrollLeft || 0;
  host.querySelectorAll(".plan-stage-cards").forEach(function (el) {
    s.tops[stageKey(el)] = el.scrollTop || 0;
  });
  return s;
}

function restoreScroll(host, s) {
  var cols = host.querySelector(".plan-map-cols");
  if (cols) cols.scrollLeft = s.x;
  host.querySelectorAll(".plan-stage-cards").forEach(function (el) {
    el.scrollTop = s.tops[stageKey(el)] || 0;
  });
}

function renderMap(t) {
  var host = $("plan-map");
  if (!host || !P) return;
  var root = tree();
  computePathSets();
  var saved = captureScroll(host);
  wireClicks(host);
  // The columns show one branch at a time, so only the list opens them all.
  var openAll = section && section.querySelector("[data-plan-expand-all]");
  if (openAll) openAll.hidden = !listMode();
  if (listMode()) {
    host.innerHTML = renderNodeList(root, t.elapsed, t.landed || 1);
    wireMap(host);
    finishRender(host, saved);
    return;
  }
  var stages = [];
  (function walk(n, parent) {
    var d = n.depth || 0;
    (stages[d] = stages[d] || []).push({ n: n, parent: parent });
    if (isOpen(n)) kidsOf(n).forEach(function (k) { walk(k, n); });
  })(root, null);
  var html = '<div class="cmap plan-map-cols' + (following ? " cmap-focus" : "") + '">';
  stages.forEach(function (list, depth) {
    if (!list || !list.length) return;
    var max = 0;
    list.forEach(function (e) { max = Math.max(max, nodeCost(e.n)); });
    html += '<section class="cmap-stage' + (list.length > 10 ? " cmap-stage-dense" : "") +
      '" data-depth="' + depth + '"><div class="cmap-cards plan-stage-cards">' +
      list.map(function (e) { return nodeCard(e.n, t.elapsed, max || 1, e.parent ? e.parent.path : null); }).join("") +
      "</div></section>";
  });
  html += "</div>";
  host.innerHTML = html;
  wireMap(host);
  finishRender(host, saved);
  var cols = host.querySelector(".plan-map-cols");
  if (cols && window.EveSynapseChainMap) {
    window.EveSynapseChainMap.bindAutoRedraw(cols, function () {
      drawPlanWires(cols);
    }, ".plan-stage-cards");
  }
}

// After either renderer: restore the reader's scroll position,
// then honor a pending reveal (expanding a branch scrolls its
// card into view on purpose).
function finishRender(host, saved) {
  restoreScroll(host, saved);
}

// The columns follow the pick, so a branch opened or closed there becomes
// it. The inspector follows too.
function toggleBranch(path) {
  var closing = isOpen(findNode(path));
  if (closing) delete expanded[path];
  else expanded[path] = true;
  // The columns show the branch that was used. The list keeps its pick,
  // unless the pick closes away with the branch.
  if (path !== selected && (!listMode() || (closing && (selected + ".").indexOf(path + ".") === 0))) {
    selected = path;
    renderInspector(currentTotals());
  }
  revealPath = path;
  renderMap(currentTotals());
}

// A double-click closes the branch its first click picked, or opens it if
// it was closed before that. The pick lays the columns out again, so by the
// second click another card, or none, can be under the pointer; a link or a
// button there keeps its click. Bound once to each page's map.
var firstClick = null;    // the card's path, and whether it was open
var clickHost = null;
function wireClicks(host) {
  if (host === clickHost) return;
  clickHost = host;
  host.addEventListener("click", function (ev) {
    var first = firstClick;
    firstClick = null;
    if (ev.detail !== 2 || !first || ev.target.closest("a, button")) return;
    ev.preventDefault();
    ev.stopPropagation();
    var n = findNode(first.path);
    if (first.path !== "0" && kidsOf(n).length && isOpen(n) === first.open) toggleBranch(first.path);
  }, true);
  host.addEventListener("click", function (ev) {
    if (!ev.target.closest(".plan-node, a, button")) stopFollowing();
  });
}

// Following a pick fades the cards it neither uses nor feeds, as in the
// Reaction Planner (chainmap.css .cmap-focus).
function stopFollowing() {
  if (!following) return;
  following = false;
  renderMap(currentTotals());
}
document.addEventListener("keydown", function (ev) {
  if (ev.key === "Escape" && !ev.defaultPrevented && document.getElementById("plan-map")) stopFollowing();
});

// Event wiring shared by the column map and the narrow-screen
// list: fold buttons, chip toggles, select, fold on double-click.
function wireMap(host) {
  host.querySelectorAll("[data-plan-fold]").forEach(function (btn) {
    btn.addEventListener("click", function (ev) {
      ev.stopPropagation();
      toggleBranch(btn.getAttribute("data-plan-fold"));
    });
  });
  host.querySelectorAll("[data-plan-details]").forEach(function (btn) {
    btn.addEventListener("click", function (ev) {
      ev.stopPropagation();
      showInspector(!inspectorOpen());
    });
  });
  host.querySelectorAll("[data-plan-toggle]").forEach(function (btn) {
    btn.addEventListener("click", function (ev) {
      ev.stopPropagation();
      var path = btn.getAttribute("data-plan-toggle");
      var n = findNode(path);
      if (!n) return;
      overrides[path] = decide(n) !== "buy";
      refreshCustom();
    });
  });
  host.querySelectorAll(".plan-node").forEach(function (el) {
    function pick(ev) {
      if (ev && ev.target && ev.target.closest && ev.target.closest("a")) return;
      // Rows are siblings, so the closest card is always this
      // row's own; the guard below keeps that true if markup
      // ever nests again.
      var t = ev && ev.target && ev.target.closest ? ev.target.closest("[data-path]") : el;
      if (t && t !== el) return;
      var path = el.getAttribute("data-path");
      var open = isOpen(findNode(path));
      var again = following && path === selected && (open || listMode());
      if (ev && ev.detail === 1) firstClick = { path: path, open: open };
      following = !again;
      selected = path;
      // The next column shows what the picked part needs. The narrow list
      // keeps every branch as the reader left it.
      if (!again && !listMode()) expanded[path] = true;
      renderMap(currentTotals());
      renderInspector(currentTotals());
      if (listMode()) showInspector(true);
    }
    el.addEventListener("click", pick);
    el.addEventListener("keydown", function (ev) {
      // A key on a link or a button in the card is that control's own.
      if (ev.target === el && (ev.key === "Enter" || ev.key === " ")) { ev.preventDefault(); pick(ev); }
    });
  });
  if (revealPath) {
    var target = host.querySelector('[data-path="' + revealPath + '"]');
    revealPath = null;
    if (target && target.scrollIntoView) target.scrollIntoView({ block: "nearest", inline: "nearest" });
  }
}

// --- inspector ---
// The console's own (layout.css): a column beside the tree where both
// fit, a drawer over it where they do not, and on a phone a screen of its
// own, which starts at its top and gives the reader's place back.
var treeScroll = 0;
function planConsole() { return section.querySelector(".plan-console"); }
function inspectorOpen() {
  var con = planConsole();
  return !!con && con.getAttribute("data-depth") === "2";
}
function showInspector(open) {
  var con = planConsole();
  // How many panes show side by side: one is the phone's form.
  var panes = parseInt(window.getComputedStyle(con.querySelector(".l-panes")).getPropertyValue("--l-mode"), 10);
  if (open) treeScroll = window.scrollY;
  con.setAttribute("data-depth", open ? "2" : "1");
  if (panes === 1) {
    if (open) con.scrollIntoView();
    else window.scrollTo(0, treeScroll);
  }
  var btn = con.querySelector("[data-plan-details]");
  if (btn) btn.setAttribute("aria-expanded", open ? "true" : "false");
  // Beside the tree the reader stays where they are.
  if (panes === 3) return;
  var to = con.querySelector(open ? (panes === 1 ? ".l-back" : ".l-close") : '[data-path="' + selected + '"]');
  if (to) to.focus({ preventScroll: true });
}

function renderInspector(t) {
  var host = $("plan-inspector");
  if (!host) return;
  var n = findNode(selected) || tree();
  var buying = decide(n) === "buy";
  var html = '<div class="insp-head"><div><h3>' + itemLink(n) + "</h3><small>" +
    (n.path === "0" ? "final assembly" : "for " + esc(findNode(n.path.slice(0, n.path.lastIndexOf("."))).name)) + "</small></div></div>";
  if (n.build && n.short > 0 && n.path !== "0") {
    html += '<div class="l-seg plan-pick" role="group" aria-label="Make or buy">' +
      '<button type="button" data-plan-make="build"' + (buying ? ' aria-pressed="false"' : ' class="on" aria-pressed="true"') + ">Build</button>" +
      '<button type="button" data-plan-make="buy"' + (buying ? ' class="on" aria-pressed="true"' : ' aria-pressed="false"') + ">Buy</button></div>";
  }
  var rows = [];
  if (n.build && n.short > 0) {
    var ifBuilt = buying ? " if built" : "", cost = costOf(n);
    rows.push(["Materials" + ifBuilt, cost.materials]);
    rows.push(["Job fees" + ifBuilt, cost.fees]);
    rows.push(["Duration", dur(n.timeSec)]);
    if (n.jobs) rows.push(["Split", splitOf(n)]);
    if (n.reaction) rows.push(["Formula", "Reaction: runs in the plan's refinery, no ME or TE"]);
    else rows.push(["Blueprint", research(n)]);
    // A reaction formula cannot be researched: no opportunity row.
    if (!n.reaction && n.saveKnown && n.save > 0 && n.me < 10)
      rows.push(["Blueprint opportunity", "Research to ME10 saves " + iskC(n.save) + " on this build."]);
    else if (!n.reaction && n.me >= 10)
      rows.push(["Blueprint opportunity", "Already at ME10: nothing left to research here."]);
    if (n.deltaOn)
      rows.push(["Buy vs build", n.delta >= 0 ? "Building saves " + iskC(n.delta) : "Buying saves " + iskC(-n.delta)]);
  } else if (n.short > 0) {
    rows.push(["To buy", intF(n.short) + (n.known ? " × " + iskC(n.unit) + " = " + iskC(n.buy) : " · no price data")]);
  } else {
    rows.push(["Nothing to do", coveredBy(n)]);
  }
  if (n.onSale) rows.push(["Market", n.onSale]);
  if (n.spare && n.short > 0) rows.push(["Left over from another job", intF(n.spare) + " of the " + intF(n.need) + " needed"]);
  html += '<dl class="insp-facts">' + rows.map(function (r) {
    return "<div><dt>" + esc(r[0]) + "</dt><dd>" + esc(r[1]) + "</dd></div>";
  }).join("") + "</dl>";
  if ((n.reaction || n.origin === "reaction") && P && P.rxEnabled) {
    html += '<p class="plan-rx-insp">' + reactionPlanLink(n) + "</p>";
  }
  host.innerHTML = html;
  host.querySelectorAll("[data-plan-make]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      overrides[n.path] = btn.getAttribute("data-plan-make") === "buy";
      refreshCustom();
    });
  });
}

// --- timeline ---
function renderGantt(t) {
  var host = $("plan-gantt");
  if (!host) return;
  if (!t.jobs.length) {
    host.innerHTML = "<p><small>No build jobs under this scenario: everything is bought or on hand.</small></p>";
    return;
  }
  var span = t.elapsed > 0 ? t.elapsed : 1;
  var weeks = Math.max(1, Math.ceil(t.elapsed / 604800));
  var head = '<div class="plan-weeks">';
  for (var w = 1; w <= Math.min(weeks, 26); w++) head += "<span>Week " + w + "</span>";
  head += "</div>";
  // The jobs of a split part that run side by side share a row.
  var rows = [], beside = {}, busy = {}, rxBusy = {};
  t.jobs.forEach(function (j) {
    // Reaction jobs queue on their own slots: count each pool apart.
    (j.reaction ? rxBusy : busy)[j.slot] = true;
    var key = j.of && [j.id, j.start, j.end, j.pilot].join();
    if (key && beside[key]) { beside[key].jobs++; return; }
    var row = { job: j, jobs: 1 };
    if (key) beside[key] = row;
    rows.push(row);
  });
  var html = rows.map(function (row) {
    var j = row.job;
    var left = Math.round(j.start / span * 1000) / 10;
    var width = Math.max(Math.round((j.end - j.start) / span * 1000) / 10, j.end > j.start ? 0.5 : 0);
    // Who installs what, in a plan that splits its jobs.
    var who = [];
    if (j.of) who.push(countOf(row.jobs, "job") + " of " + countOf(j.runs, "run"));
    if (j.pilot) who.push(j.pilot);
    var title = [j.name].concat(who, dur(j.end - j.start));
    if (j.reaction) title.push("reaction slot");
    if (j.critical) title.push("critical path");
    return '<div class="plan-grow"><span class="plan-gname">' + esc(j.name) +
      (who.length ? "<small>" + esc(who.join(" · ")) + "</small>" : "") + "</span>" +
      '<div class="plan-gtrack"><div class="plan-gbar' + (j.critical ? " plan-crit" : "") +
      " " + geo("l", left) + " " + geo("w", width) + '" title="' + esc(title.join(" · ")) + '">' +
      "<small>" + esc(j.name) + "</small></div></div></div>";
  }).join("");
  var rxLine = Object.keys(rxBusy).length ?
    " · Busy reaction slots " + Object.keys(rxBusy).length + " / " + P.rxSlots : "";
  host.innerHTML = head + html +
    "<p><small>Earliest completion " + esc(dur(t.elapsed)) +
    " · Busy manufacturing slots " + Object.keys(busy).length + " / " + P.slots + rxLine + "</small></p>";
}

// --- buy list and hub split ---
function renderBuy(t) {
  // The list and the hub split are separate elements: a page
  // without one still gets the other.
  var list = $("plan-buylist"), hub = $("plan-hubsplit");
  if (list) renderBuyList(list, t);
  if (hub) renderHubSplit(hub, t);
  var copy = $("plan-copy");
  if (copy) copy.addEventListener("click", copyMultibuy);
}

function renderBuyList(list, t) {
  if (!t.shopping.length) {
    list.innerHTML = "<p><small>Nothing to buy: stock covers the plan.</small></p>";
  } else {
    var total = t.materials;
    var rows = t.shopping.map(function (L) {
      return "<tr><td>" + itemLink(L) + (L.onSale ? "<br><small>" + esc(L.onSale) + "</small>" : "") + "</td>" +
        '<td class="num">' + intF(L.qty) + "</td>" +
        '<td class="num">' + (L.known ? iskC(L.unit) : "—") + "</td>" +
        '<td class="num">' + (L.known ? iskC(L.cost) : "no price data") + "</td></tr>";
    }).join("");
    list.innerHTML = '<table class="plan-buytable"><thead><tr><th>Item</th>' +
      '<th class="num">Qty</th><th class="num">Unit</th><th class="num">Total</th></tr></thead>' +
      "<tbody>" + rows + "</tbody>" +
      '<tfoot><tr><td colspan="3">Total</td><td class="num">' + iskC(total) + "</td></tr></tfoot></table>" +
      (t.complete ? "" : "<p><small>" + t.unpriced + " line(s) have no price data and are not in the total.</small></p>") +
      '<p class="plan-buyact"><button type="button" id="plan-copy" class="btn small">Copy multibuy list</button></p>';
  }
}

function renderHubSplit(hub, t) {
  var html = "<h4>Hub split</h4>";
  if (t.splitKnown) {
    html += "<p><small>" + P.marketName + " buy " + t.buyPctRound + "% · " +
      "Local stock " + t.stockPctRound + "%</small></p>";
    html += '<div class="cmap-bar"><div class="cmap-fill cmap-fill-buy ' +
      geo("w", t.buyPct) + '"></div></div>';
  } else {
    html += "<p><small>No priced value to split yet.</small></p>";
  }
  hub.innerHTML = html;
}

function copyMultibuy() {
  var t = currentTotals();
  var lines = t.shopping.filter(function (L) { return L.known; })
    .map(function (L) { return L.name + " x" + L.qty; });
  var text = lines.join("\n");
  function done(btn, s) {
    if (btn) btn.textContent = s;
  }
  var btn = $("plan-copy");
  if (window.EveSynapseContent && window.EveSynapseContent.copyText) {
    window.EveSynapseContent.copyText(text, function () { done(btn, "Copied"); }, function () { done(btn, "Copy failed"); });
  } else if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(text).then(function () { done(btn, "Copied"); }, function () { done(btn, "Copy failed"); });
  } else {
    done(btn, "Copy failed");
  }
}

// --- waterfall ---
function renderFall(t) {
  var host = $("plan-fall");
  if (!host) return;
  var bought = t.bought;
  var added = t.built;
  var fees = t.feesKnown ? t.fees : 0;
  var segs = [
    { name: "Purchased inputs", value: bought, cls: "plan-buy" },
    { name: "Build materials", value: added, cls: "plan-build" },
    { name: "Installation + logistics", value: fees,
      cls: "plan-fee", unknown: !t.feesKnown }
  ];
  var base = bought + added + fees;
  var scale = (t.known && t.value > base ? t.value : base) || 1;
  var html = "";
  var at = 0;
  segs.forEach(function (s) {
    var left = Math.round(at / scale * 1000) / 10;
    var width = Math.round(s.value / scale * 1000) / 10;
    html += '<div class="plan-frow"><span class="plan-fname">' + esc(s.name) + "</span>" +
      '<div class="plan-ftrack"><div class="plan-fbar ' + s.cls +
      " " + geo("l", left) + " " + geo("w", width) + '"></div></div>' +
      "<span>" + (s.unknown ? "unknown" : iskC(s.value)) + "</span></div>";
    at += s.value;
  });
  if (t.profKnown) {
    var left = Math.round(at / scale * 1000) / 10;
    var width = Math.max(Math.round(t.profit / scale * 1000) / 10, 0);
    html += '<div class="plan-frow"><span class="plan-fname">Market margin</span>' +
      '<div class="plan-ftrack"><div class="plan-fbar plan-crit ' +
      geo("l", left) + " " + geo("w", width) + '"></div></div>' +
      '<span class="' + signClass(t.profit) + '">' + (t.profit > 0 ? "+" : "") + iskC(t.profit) + "</span></div>";
  } else {
    html += "<p><small>Margin " + marginNeeds(t) + ".</small></p>";
  }
  if (!t.complete) html += "<p><small>Partial: " + t.unpriced + " line(s) lack prices.</small></p>";
  host.innerHTML = html;
}

// --- render all and init ---
// One view's failure writes its own panel a note instead of
// blanking the views after it: a capital tree that breaks one
// renderer still shows the rest on first load.
function renderView(id, fn) {
  try {
    fn();
  } catch (e) {
    var el = $(id);
    if (el) el.innerHTML = "<p><small>This view failed to render; the others are current.</small></p>";
  }
}

function renderAll() {
  var t = currentTotals();
  renderHeader(t);
  renderView("plan-map", function () { renderMap(t); });
  renderView("plan-inspector", function () { renderInspector(t); });
  renderView("plan-gantt", function () { renderGantt(t); });
  renderView("plan-buylist", function () { renderBuy(t); });
  renderView("plan-fall", function () { renderFall(t); });
}

function fail(note) {
  ["plan-map", "plan-gantt", "plan-buylist", "plan-fall"].forEach(function (id) {
    var el = $(id);
    if (el) el.innerHTML = "<p><small>" + esc(note) + "</small></p>";
  });
}

function setPayload(payload) {
  P = payload;
  if (!P || !P.root) throw new Error("empty plan");
  assignPaths(P.root, "0");
  // Normalize once so every renderer reads one shape.
  ["full", "optimized", "buyComp"].forEach(function (k) {
    if (P[k]) normalizeTotals(P[k]);
  });
  // A fresh tree invalidates view state; the preset choice
  // survives, its buttons re-synced below.
  overrides = {};
  expanded = {};
  following = false;
  selected = "0";
  custom = null;
  customSeq++;
  // One branch starts open, so the tree shows that its parts open.
  var first = kidsOf(tree()).filter(function (n) { return n.build && n.short > 0 && kidsOf(n).length; })[0];
  if (first) {
    selected = first.path;
    expanded[first.path] = true;
  }
  renderAll();
}

// The page carries its own plan data (#plan-data): the server
// builds it for the header figures anyway, so asking for it again
// would compute the whole plan a second time. The fetch remains
// only for a page that came without the block.
function embeddedPayload() {
  var el = $("plan-data");
  var raw = el && el.textContent;
  if (!raw) return null;
  try { return JSON.parse(raw); } catch (e) { return null; }
}

function loadJSON() {
  var embedded = embeddedPayload();
  if (embedded) {
    return new Promise(function (resolve) { setPayload(embedded); resolve(); });
  }
  return fetch(planURL(), { headers: { Accept: "application/json" } }).then(function (r) {
    if (!r.ok) throw new Error("plan data unavailable");
    return r.json();
  }).then(setPayload);
}

function syncPresetButtons() {
  section.querySelectorAll("[data-plan-preset]").forEach(function (btn) {
    var on = btn.getAttribute("data-plan-preset") === preset;
    btn.setAttribute("aria-pressed", on ? "true" : "false");
    btn.classList.toggle("on", on);
  });
}

// The ME and settings dialogs are shared modals (app.js
// EveSynapseModal): it owns the backdrop click, Escape and giving
// the focus back to the toggle.
function wireModal(tog, modal, closeBtn) {
  if (!tog || !modal) return;
  tog.addEventListener("click", function () {
    window.EveSynapseModal.open(modal, { focus: false });
    if (closeBtn) closeBtn.focus({ preventScroll: true });
  });
  if (closeBtn) closeBtn.addEventListener("click", function () { window.EveSynapseModal.close(modal); });
}

// The figure a box starts from: the one set for them all, or its own.
function ownFigure(el) {
  var all = $(el.getAttribute("data-all"));
  return all && all.value || el.getAttribute("data-own");
}
// Only a figure the reader changed is sent, so the next pilot or
// structure brings its own. A changed one stays until its box is emptied.
function keepChanged(ev) {
  document.querySelectorAll("[data-own]").forEach(function (el) {
    if (Number(el.value) === Number(ownFigure(el))) ev.formData.delete(el.name);
  });
}
function wireME() {
  wireModal($("me-toggle"), $("me-modal"), $("me-close"));
  var setAll = [$("me-all"), $("te-all")].filter(Boolean);
  function fill(all) {
    if (Number(all.value) > Number(all.max)) all.value = all.max;
    document.querySelectorAll('[data-all="' + all.id + '"]').forEach(function (el) { el.value = ownFigure(el); });
  }
  setAll.forEach(function (all) {
    all.addEventListener("change", function () { fill(all); });
  });
  var reset = $("me-reset");
  if (reset) reset.addEventListener("click", function () {
    setAll.forEach(function (all) { all.value = ""; fill(all); });
  });
}

function wirePlanSettings() {
  var modal = $("plan-settings-modal");
  wireModal($("plan-settings-toggle"), modal, $("plan-settings-close"));
  // The Timeline tab's button is the "Long jobs" setting.
  var split = $("plan-split");
  if (split) split.addEventListener("click", function () {
    modal.querySelector('select[name="split"]').value = split.value;
  });
  // A saved structure sets the build system, rigs and tax, so the
  // server renders those fields locked; picking another structure
  // unlocks them at once rather than after a recalculation.
  var pick = modal && modal.querySelector('select[name="structure"]');
  if (pick && !pick.dataset.savedWired) {
    pick.dataset.savedWired = "1";
    pick.addEventListener("change", function () {
      var saved = pick.value.indexOf("s:") === 0 || pick.value.indexOf("c:") === 0;
      ["system", "rig", "ftax"].forEach(function (name) {
        var el = modal.querySelector('[name="' + name + '"]');
        if (el) el.disabled = saved;
      });
      var note = modal.querySelector(".plan-setwide");
      if (note) note.hidden = !saved;
    });
  }
}

// Recalculate without a page reload: the server re-renders the
// whole plan region (header, tabs, static list, verdict) and the
// client reboots its interactive state on top. Anything fails,
// the form submits natively and the server render stands alone.
// That fallback is itself a submission through this listener:
// the flag lets exactly one pass untouched.
var recalcNativePass = false;
function onRecalc(ev) {
  if (recalcNativePass) {
    recalcNativePass = false;
    return;
  }
  ev.preventDefault();
  var form = document.getElementById("plan-form");
  if (!form) return;
  var sp = new URLSearchParams(new FormData(form));
  // A blank box means the plan's own figure, the same as no box at
  // all. A blank pilot (everyone together) and a blank structure (an
  // NPC station) are picks.
  Array.from(sp.keys()).forEach(function (k) {
    if (!sp.get(k) && k !== "judge" && k !== "structure") sp.delete(k);
  });
  document.querySelectorAll('button[type="submit"][form="plan-form"]').forEach(function (b) {
    b.disabled = true;
    b.textContent = "Recalculating…";
  });
  // save=1 keeps the assets choice for the account. It is said once and
  // left out of the address, so a shared link never changes a reader's.
  var asked = window.location.pathname + "?" + sp.toString();
  sp.delete("save");
  var url = window.location.pathname + "?" + sp.toString();
  var cur = "tree";
  section.querySelectorAll("[data-plan-tab]").forEach(function (b) {
    if (b.getAttribute("aria-selected") === "true") cur = b.getAttribute("data-plan-tab");
  });
  fetch(asked, { headers: { Accept: "text/html" } }).then(function (r) {
    if (!r.ok) throw new Error("recalc unavailable");
    return r.text();
  }).then(function (html) {
    var doc = new DOMParser().parseFromString(html, "text/html");
    var fresh = doc.getElementById("plan-wrap");
    var host = document.getElementById("plan-wrap");
    if (!fresh || !host) throw new Error("recalc unavailable");
    // The dialogs go before the swap: the shell parks the first pair
    // at body level, and one still open must leave through the modal's
    // own close or the page stays held behind it.
    ["plan-settings-modal", "me-modal"].forEach(function (id) {
      var old = $(id);
      if (!old) return;
      window.EveSynapseModal.close(old);
      old.remove();
    });
    host.innerHTML = fresh.innerHTML;
    window.history.replaceState(null, "", url);
    var csv = document.getElementById("csv-export");
    if (csv) {
      csv.setAttribute("href", url + (url.indexOf("?") === -1 ? "?" : "&") + "format=csv");
    }
    section = document.getElementById("plan");
    if (!section) throw new Error("recalc unavailable");
    wireStatic();
    return loadJSON();
  }).then(function () {
    showTab(cur);
    var back = $("plan-settings-toggle");
    if (back) back.focus({ preventScroll: true });
  }).catch(function () {
    var f = document.getElementById("plan-form");
    if (!f) return;
    recalcNativePass = true;
    if (f.requestSubmit) f.requestSubmit();
    else f.submit();
  });
}

function wireStatic() {
  section.querySelectorAll("[data-plan-preset]").forEach(function (btn) {
    btn.addEventListener("click", function () { setPreset(btn.getAttribute("data-plan-preset")); });
  });
  syncPresetButtons();
  section.querySelectorAll("[data-plan-tab]").forEach(function (btn) {
    btn.addEventListener("click", function () { showTab(btn.getAttribute("data-plan-tab")); });
  });
  section.querySelectorAll("[data-plan-insp-close]").forEach(function (link) {
    link.addEventListener("click", function (ev) {
      ev.preventDefault();
      showInspector(false);
    });
  });
  section.querySelectorAll("[data-plan-expand-all]").forEach(function (btn) {
    btn.addEventListener("click", function () { setAllCollapsed(false); });
  });
  section.querySelectorAll("[data-plan-collapse-all]").forEach(function (btn) {
    btn.addEventListener("click", function () { setAllCollapsed(true); });
  });
  var form = document.getElementById("plan-form");
  if (form) {
    form.addEventListener("submit", onRecalc);
    form.addEventListener("formdata", keepChanged);
  }
  wireME();
  wirePlanSettings();
  wirePlaces();
}

// Place pickers (build system, market region): fetched
// autocomplete, type to search, click to fill. The system box
// submits the picked NAME (the server resolves names as before);
// the market box fills a hidden field with the region id, "guide"
// for the pinned The Forge row. Focusing a box that still holds the rendered
// value selects it and lists only the pinned row, so typing
// replaces it instead of searching for it.
var placeClosers = [];
var placeOutsideBound = false;

function wirePlaces() {
  placeClosers = [];
  if (!placeOutsideBound) {
    placeOutsideBound = true;
    document.addEventListener("click", function (ev) {
      placeClosers.forEach(function (c) { c(ev.target); });
    });
  }
  wirePlace("system-q", "system-suggest", "system", null, function (item, input) {
    input.value = item.name;
  });
  wirePlace("plan-market-q", "plan-market-suggest", "region",
    { id: "guide", name: "The Forge", label: "The Forge best sell" },
    function (item, input) {
      input.value = item.id === "guide" ? "" : item.name;
      input.placeholder = item.id === "guide" ? "The Forge" : "Search regions";
      var hidden = document.getElementById("market-value");
      if (hidden) hidden.value = item.id;
    });
}

function wirePlace(inputID, listID, kind, pinned, onPick) {
  var input = document.getElementById(inputID), list = document.getElementById(listID);
  if (!input || !list) return;
  var seq = 0, timer = null;
  function close() {
    list.hidden = true;
    input.setAttribute("aria-expanded", "false");
  }
  function render(items) {
    list.textContent = "";
    var any = false;
    if (pinned) {
      any = true;
      list.appendChild(option(pinned));
    }
    (items || []).forEach(function (item) {
      any = true;
      list.appendChild(option(item));
    });
    list.hidden = !any;
    input.setAttribute("aria-expanded", any ? "true" : "false");
  }
  function option(item) {
    var b = document.createElement("button");
    b.type = "button";
    b.className = "charselector-option";
    b.textContent = item.label ? item.name + " · " + item.label : item.name;
    b.addEventListener("click", function () {
      onPick(item, input);
      close();
    });
    return b;
  }
  function search() {
    var q = input.value.trim();
    if (q.length < 2) {
      render([]);
      return;
    }
    var mine = ++seq;
    fetch("/planner/suggest?kind=" + kind + "&q=" + encodeURIComponent(q), { headers: { Accept: "application/json" } })
      .then(function (r) { return r.json(); })
      .then(function (items) { if (mine === seq) render(items); })
      .catch(function () { if (mine === seq) render([]); });
  }
  input.addEventListener("focus", function () {
    if (input.value === input.defaultValue) {
      input.select();
      render([]);
      return;
    }
    render([]);
    search();
  });
  input.addEventListener("input", function () {
    if (timer) clearTimeout(timer);
    timer = setTimeout(search, 150);
  });
  input.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape") { close(); input.blur(); }
  });
  placeClosers.push(function (target) {
    if (!input.parentElement.contains(target)) close();
  });
}

// Re-lay the tree when the plan's box crosses the list threshold.
// One observer per plan section; a swap brings a new section.
var sizeWatched = null;
var lastListMode = null;
function watchSize() {
  if (sizeWatched === section || typeof ResizeObserver === "undefined") return;
  sizeWatched = section;
  lastListMode = listMode();
  new ResizeObserver(function () {
    var now = listMode();
    if (now === lastListMode) return;
    lastListMode = now;
    if (P) renderMap(currentTotals());
  }).observe(section);
}
function init() {
  section = document.getElementById("plan");
  if (!section) return;
  wireStatic();
  watchSize();
  loadJSON().catch(function () {
    fail("The interactive views need the plan data; the figures above are current.");
  });
}

if (document.readyState === "loading") {
  document.addEventListener("DOMContentLoaded", init);
} else {
  init();
}

// After an in-page swap the script is not re-run, so reboot
// against the swapped-in DOM whenever the new page carries a
// plan. This listener is registered whatever the first page was:
// the search page has no plan, and picking a product from it is
// the swap that brings the first one in. Per-plan state resets first: the header figures on the
// fresh page describe the default preset, not the last plan's.
document.addEventListener("evesynapse:content-ready", function () {
  if (!document.getElementById("plan-wrap")) return;
  preset = "optimized";
  overrides = {};
  selected = "0";
  init();
});

})();
