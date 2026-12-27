"use strict";
// Scroll-path harness for chainmap.js: after draw() measures the
// cards once, a stage column scrolling must reposition the wires
// from cached geometry alone, with no layout reads and no new SVG
// elements, and wires must follow their cards in and out of the
// column's viewport. That is what keeps the wires glued to the
// cards instead of trailing behind them while scrolling.
const assert = require("node:assert");
const test = require("node:test");

let rectCalls = 0;
let created = 0;

function matches(el, sel) {
  if (sel.startsWith(":scope > ")) {
    return el.parent && matches(el, sel.slice(9));
  }
  const parts = sel.match(/(\.[\w-]+|\[[\w-]+\]|^[\w-]+)/g) || [];
  return parts.every(function (p) {
    if (p[0] === ".") return el.classes.has(p.slice(1));
    if (p[0] === "[") return el.getAttribute(p.slice(1, -1)) !== null;
    return el.tag === p;
  });
}

class El {
  constructor(tag) {
    this.tag = tag;
    this.attrs = {};
    this.children = [];
    this.parent = null;
    this.classes = new Set();
    this.style = {};
    this.dataset = {};
    this.rect = { left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0 };
    this.scrollTop = 0;
    this.scrollLeft = 0;
    this.listeners = {};
    const self = this;
    this.classList = {
      add: function () { for (const c of arguments) self.classes.add(c); },
      remove: function () { for (const c of arguments) self.classes.delete(c); },
      toggle: function (c, on) { if (on) self.classes.add(c); else self.classes.delete(c); },
      contains: function (c) { return self.classes.has(c); },
    };
  }
  get firstChild() { return this.children[0] || null; }
  getAttribute(name) { return name in this.attrs ? this.attrs[name] : null; }
  setAttribute(name, value) {
    this.attrs[name] = String(value);
    if (name === "class") this.classes = new Set(String(value).split(/\s+/).filter(Boolean));
  }
  appendChild(child) {
    if (child.tag === "#fragment") {
      while (child.children.length) this.appendChild(child.children[0]);
      return child;
    }
    if (child.parent) child.parent.removeChild(child);
    child.parent = this;
    this.children.push(child);
    return child;
  }
  insertBefore(child, ref) {
    child.parent = this;
    const i = ref ? this.children.indexOf(ref) : -1;
    if (i < 0) this.children.push(child); else this.children.splice(i, 0, child);
    return child;
  }
  removeChild(child) {
    const i = this.children.indexOf(child);
    if (i >= 0) this.children.splice(i, 1);
    child.parent = null;
    return child;
  }
  descendants(out) {
    for (const c of this.children) { out.push(c); c.descendants(out); }
    return out;
  }
  querySelectorAll(sel) {
    return this.descendants([]).filter(function (el) { return matches(el, sel); });
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  closest(sel) {
    let el = this;
    while (el) { if (matches(el, sel)) return el; el = el.parent; }
    return null;
  }
  getBoundingClientRect() { rectCalls++; return this.rect; }
  addEventListener(type, fn) { (this.listeners[type] = this.listeners[type] || []).push(fn); }
}

function el(tag, cls, rect, attrs) {
  const e = new El(tag);
  if (cls) e.setAttribute("class", cls);
  if (rect) e.rect = rect;
  for (const k in attrs || {}) e.setAttribute(k, attrs[k]);
  return e;
}

function rect(x, y, w, h) {
  return { left: x, right: x + w, top: y, bottom: y + h, width: w, height: h };
}

function buildTree() {
  const cols = el("div", "plan-map-cols", rect(0, 0, 1000, 600));
  cols.scrollWidth = 1000;
  cols.scrollHeight = 600;
  const scrollers = [];
  const defs = [
    [{ id: "0-0", parent: "", y: 10 }],
    [{ id: "1-0", parent: "0-0", y: 10 }, { id: "1-1", parent: "0-0", y: 300 }],
    [{ id: "2-0", parent: "1-0,0-0", y: 10 }],
  ];
  defs.forEach(function (cards, depth) {
    const stage = el("section", "plan-stage", rect(depth * 300, 0, 200, 200),
      { "data-depth": String(depth) });
    const scroller = el("div", "plan-stage-cards", rect(depth * 300, 0, 200, 200));
    scrollers.push(scroller);
    stage.appendChild(scroller);
    cards.forEach(function (c) {
      scroller.appendChild(el("div", "plan-node", rect(depth * 300 + 10, c.y, 180, 60),
        { "data-path": c.id, "data-parent": c.parent }));
    });
    cols.appendChild(stage);
  });
  return { cols, scrollers };
}

function loadChainMap() {
  global.window = global;
  global.document = {
    createElementNS: function (ns, tag) { created++; return new El(tag); },
    createDocumentFragment: function () { return new El("#fragment"); },
  };
  global.__rafQueue = [];
  global.requestAnimationFrame = function (fn) { global.__rafQueue.push(fn); return 1; };
  global.EveSynapseContent = { whileHere() {} };
  delete global.ResizeObserver;
  const path = require.resolve("../static/chainmap.js");
  delete require.cache[path];
  require(path);
  return global.window.EveSynapseChainMap;
}

const OPTS = {
  stageSel: ".plan-stage",
  nodeSel: ".plan-node[data-path]",
  idAttr: "data-path",
  parentAttr: "data-parent",
  scrollSel: ".plan-stage-cards",
};

function wire(cols, p, c) {
  return cols.querySelectorAll("[data-wire-p]").filter(function (e) {
    return e.tag === "path" &&
      e.getAttribute("data-wire-p") === p && e.getAttribute("data-wire-c") === c;
  })[0];
}

test("scroll update repositions wires with no layout reads or new elements", function () {
  const cm = loadChainMap();
  const { cols, scrollers } = buildTree();
  cm.draw(cols, OPTS);

  // 1-1 sits below its column's viewport, so its wire starts hidden.
  assert.equal(wire(cols, "0-0", "1-1").style.display, "none");
  assert.notEqual(wire(cols, "0-0", "1-0").style.display, "none");
  const pathBefore = wire(cols, "0-0", "1-1");

  // Scroll the middle column: 1-1 moves into view, 1-0 out of it.
  scrollers[1].scrollTop = 250;
  rectCalls = 0;
  created = 0;
  assert.equal(cm.update(cols), true);
  assert.equal(rectCalls, 0, "scroll update must not read layout");
  assert.equal(created, 0, "scroll update must not create elements");
  assert.equal(wire(cols, "0-0", "1-1"), pathBefore, "wire element is reused");
  assert.notEqual(pathBefore.style.display, "none");
  // Endpoint follows the card: center 330 at measure, minus 250 scrolled.
  assert.match(pathBefore.getAttribute("d"), / 80\.0$/);
  assert.equal(wire(cols, "0-0", "1-0").style.display, "none");
});

test("bindAutoRedraw routes column scrolls through the fast update", function () {
  const cm = loadChainMap();
  const { cols, scrollers } = buildTree();
  let fullDraws = 0;
  cm.bindAutoRedraw(cols, function () { fullDraws++; cm.draw(cols, OPTS); },
    ".plan-stage-cards");
  while (global.__rafQueue.length) global.__rafQueue.shift()();
  assert.equal(fullDraws, 1, "initial full draw");

  scrollers[1].scrollTop = 250;
  rectCalls = 0;
  created = 0;
  for (const fn of scrollers[1].listeners.scroll) fn();
  while (global.__rafQueue.length) global.__rafQueue.shift()();
  assert.equal(fullDraws, 1, "scroll does not trigger a full draw");
  assert.equal(rectCalls, 0);
  assert.equal(created, 0);
  assert.match(wire(cols, "0-0", "1-1").getAttribute("d"), / 80\.0$/);
});
