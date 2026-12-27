"use strict";
// Live-coverage harness for pi.js: ticking planet checkboxes must
// recompute the coverage verdict and the missing-tile flags in
// place, the exact behavior whose absence left the server-rendered
// banner contradicting the map.
const assert = require("node:assert");
const test = require("node:test");

function makeTile(name, tier, planets, seedClasses) {
  const classes = new Set(seedClasses || []);
  const on = { textContent: "" };
  return {
    classes,
    on,
    querySelector(sel) { return sel === ".pi-on" ? on : null; },
    getAttribute(k) {
      if (k === "data-pi-node") return name;
      if (k === "data-pi-tier") return tier;
      if (k === "data-pi-planets") return planets || "";
      return null;
    },
    classList: {
      add(c) { classes.add(c); },
      remove(c) { classes.delete(c); },
      toggle(c, force) {
        if (force === undefined) force = !classes.has(c);
        if (force) classes.add(c); else classes.delete(c);
      },
      contains(c) { return classes.has(c); }
    }
  };
}

function makeBox(value, checked) {
  return {
    value, checked, handlers: {},
    addEventListener(ev, fn) { this.handlers[ev] = fn; },
    fire() { if (this.handlers.change) this.handlers.change(); }
  };
}

function install(opts) {
  opts = opts || {};
  const tiles = [
    makeTile("Barren", "Planet"),
    makeTile("Temperate", "Planet"),
    makeTile("Autotrophs", "R0", (opts && opts.autotrophs) || "Temperate"),
    makeTile("Oxygen", "P1"),
    makeTile("Biocells", "P2"),
    makeTile("Broadcast Node", "P4", "", ["selected"])
  ];
  const byName = {};
  tiles.forEach(t => { byName[t.getAttribute("data-pi-node")] = t; });
  const boxes = [makeBox("Barren", true), makeBox("Temperate", false)];
  const verdict = { textContent: "", className: "pi-coverage neg" };
  const graph = {
    "Broadcast Node": { name: "Broadcast Node", inputs: ["Biocells"] },
    "Biocells": { name: "Biocells", inputs: ["Oxygen"] },
    "Oxygen": { name: "Oxygen", inputs: ["Autotrophs"] },
    "Autotrophs": { name: "Autotrophs", inputs: [] }
  };
  const graphData = { dataset: { graph: JSON.stringify(graph) } };
  const handlers = {};
  const graphRoot = {
    addEventListener(type, fn) { handlers["graph:" + type] = fn; },
    querySelectorAll(sel) {
      if (sel === "[data-pi-node]") return tiles;
      if (sel === '[data-pi-tier="Planet"]') return tiles.filter(t => t.getAttribute("data-pi-tier") === "Planet");
      return [];
    },
    querySelector(sel) {
      if (sel === ".pi-node.selected") return tiles.find(t => t.classes.has("selected")) || null;
      return null;
    }
  };
  const form = {
    addEventListener(type, fn) { handlers["form:" + type] = fn; },
    querySelectorAll(sel) {
      if (sel === 'input[name="planets"]:checked') return boxes.filter(b => b.checked);
      return [];
    }
  };
  // The planner region; its tabs say which view the reader is on.
  const mapTab = { selected: opts.mapTab ? "true" : "false", clicks: 0,
    getAttribute(n) { return n === "aria-controls" ? "pi-map" : n === "aria-selected" ? this.selected : null; },
    click() { this.clicks++; this.selected = "true"; } };
  const wrap = {
    innerHTML: "OLD",
    querySelector(sel) {
      if (sel === '[role="tab"][aria-selected="true"]') return opts.mapTab ? mapTab : null;
      if (sel === '[role="tab"][aria-controls="pi-map"]') { mapTab.selected = "false"; return mapTab; }
      return null;
    }
  };
  const net = { fetches: [], replaced: [], navigated: [], ready: [] };
  global.document = {
    addEventListener(type, fn) { handlers["doc:" + type] = fn; },
    getElementById(id) {
      if (id === "pi-graph-data") return graphData;
      if (id === "pi-graph") return graphRoot;
      if (id === "pi-form") return form;
      if (id === "pi-wrap") return wrap;
      if (id === "pi-coverage") return verdict;
      return null;
    },
    querySelectorAll(sel) {
      if (sel === 'input[name="planets"]') return boxes;
      if (sel === 'input[name="planets"]:checked') return boxes.filter(b => b.checked);
      return [];
    },
    querySelector() { return null; },
    dispatchEvent(ev) { net.ready.push(ev); }
  };
  global.CustomEvent = class { constructor(type, init) { this.type = type; this.detail = init && init.detail; } };
  global.window = {
    addEventListener() {},
    location: {
      search: "",
      set href(v) { net.navigated.push(v); }
    },
    EveSynapseContent: { keepScroll(url) { net.replaced.push(url); }, stepTo(url) { net.replaced.push(url); } },
    fetch(url) {
      net.fetches.push(url);
      return Promise.resolve({ ok: true, text() { return Promise.resolve("PAGE"); } });
    }
  };
  // FormData over the stub form: the simulator settings.
  global.FormData = class {
    forEach(fn) { fn("Biocells", "product"); fn("240", "amount"); fn("", "planets"); }
  };
  global.DOMParser = class {
    parseFromString() {
      return { getElementById(id) { return id === "pi-wrap" ? { innerHTML: "NEW", querySelectorAll() { return [{ value: "Gas" }]; } } : null; } };
    }
  };
  global.Event = class { constructor(type, opts) { this.type = type; this.opts = opts; } };
  const resolved = require.resolve("../static/pi.js");
  delete require.cache[resolved];
  require("../static/pi.js");
  return { tiles: byName, boxes, verdict, handlers, wrap, net, mapTab };
}

test("coverage verdict and missing flags follow the checkboxes live", function () {
  const { tiles, boxes, verdict } = install();
  // Boot state: Barren ticked, Temperate not, Autotrophs (Temperate
  // only) is missing, and its P1 child flags with it.
  assert.match(verdict.textContent, /^Not covered: 0 of 1 raw resources available\. Missing: Autotrophs$/);
  assert.strictEqual(verdict.className, "pi-coverage neg");
  assert.ok(tiles["Autotrophs"].classes.has("missing"), "raw flags missing");
  assert.ok(tiles["Oxygen"].classes.has("missing"), "P1 flags with its raw");

  // Tick Temperate: verdict flips to covered, flags clear.
  boxes[1].checked = true;
  boxes[1].fire();
  assert.match(verdict.textContent, /^Covered: your 2 selected planet type\(s\) supply all 1 raw resources\.$/);
  assert.strictEqual(verdict.className, "pi-coverage pos");
  assert.ok(!tiles["Autotrophs"].classes.has("missing"), "raw flag clears");
  assert.ok(!tiles["Oxygen"].classes.has("missing"), "P1 flag clears");

  // Untick everything: neutral verdict, no flags.
  boxes[0].checked = false;
  boxes[1].checked = false;
  boxes[0].fire();
  assert.match(verdict.textContent, /^No planet types ticked/);
  assert.strictEqual(verdict.className, "pi-coverage");
  assert.ok(!tiles["Autotrophs"].classes.has("missing"), "no flags with nothing selected");
});

function flush() {
  return new Promise(function (r) { setImmediate(function () { setImmediate(r); }); });
}

test("clicking a product recalculates in place and lets the product pick the planets", async function () {
  const { tiles, handlers, wrap, net } = install();
  handlers["graph:click"]({ target: { closest() { return tiles["Biocells"]; } } });
  await flush();
  assert.strictEqual(net.fetches.length, 1, "one request for the new plan");
  const url = new URL(net.fetches[0], "https://x.test");
  assert.strictEqual(url.searchParams.get("product"), "Biocells");
  assert.strictEqual(url.searchParams.get("cover"), "1", "the server picks the planets the product needs");
  assert.ok(!url.searchParams.has("planets"), "the old planet ticks are not carried over");
  assert.strictEqual(wrap.innerHTML, "NEW", "the planner region is swapped in place");
  assert.deepStrictEqual(net.navigated, [], "no navigation, no reload");
  assert.ok(net.replaced[0] && net.replaced[0].indexOf("cover") === -1, "the address keeps the settings, not the one-off cover");
  assert.ok(/planets=Gas/.test(net.replaced[0]), "and the planets the server picked");
});

test("Recalculate recalculates in place with the planets as ticked", async function () {
  const { handlers, wrap, net } = install();
  let prevented = false;
  handlers["form:submit"]({ preventDefault() { prevented = true; } });
  await flush();
  assert.ok(prevented, "the form does not submit");
  const url = new URL(net.fetches[0], "https://x.test");
  assert.deepStrictEqual(url.searchParams.getAll("planets"), ["Barren"], "the ticked planets go as they are");
  assert.ok(!url.searchParams.has("cover"));
  assert.strictEqual(wrap.innerHTML, "NEW");
  assert.deepStrictEqual(net.navigated, [], "no navigation, no reload");
});

test("a recalculation re-arms the swapped region and keeps the reader's view", async function () {
  const { handlers, wrap, net, mapTab } = install({ mapTab: true });
  handlers["form:submit"]({ preventDefault() {} });
  await flush();
  assert.strictEqual(net.ready.length, 1, "content-ready fires once for the swapped region");
  assert.strictEqual(net.ready[0].type, "evesynapse:content-ready");
  assert.strictEqual(net.ready[0].detail.root, wrap, "scoped to the planner region");
  assert.strictEqual(mapTab.clicks, 1, "the production map stays open");
  assert.ok(/#pi-map$/.test(net.replaced[0]), "the address names the open view");
});

test("an in-page swap onto the planner rewires the map", function () {
  const { handlers } = install();
  assert.strictEqual(typeof handlers["doc:evesynapse:content-ready"], "function", "the reboot listener is registered");
});

test("each chain input names the planet type it comes from, live", function () {
  const { tiles, boxes } = install({ autotrophs: "Temperate, Barren" });
  // Barren ticked: it supplies Autotrophs, so the raw and its P1 say so.
  assert.strictEqual(tiles["Autotrophs"].on.textContent, "on Barren");
  assert.strictEqual(tiles["Oxygen"].on.textContent, "on Barren");
  // Nothing ticked supplies it: every source is named.
  boxes[0].checked = false;
  boxes[0].fire();
  assert.strictEqual(tiles["Autotrophs"].on.textContent, "on Temperate, Barren");
  // Tick Temperate: it takes over.
  boxes[1].checked = true;
  boxes[1].fire();
  assert.strictEqual(tiles["Oxygen"].on.textContent, "on Temperate");
});
