"use strict";
// Landing entrance transition: while the WebGL map intro is turned off,
// the hero rise-in class still runs on load when motion is allowed, the
// intro dialog stays closed, and Replay stays hidden.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const motion = fs.readFileSync(
  path.join(__dirname, "..", "static", "landing-motion.js"), "utf8");
const src = fs.readFileSync(
  path.join(__dirname, "..", "static", "landing-intro.js"), "utf8");

function runIntro(opts = {}) {
  const classes = new Set();
  let showModalCalls = 0;
  let fetchCalls = 0;
  const replay = { hidden: true, addEventListener() {} };
  const dialog = {
    open: false,
    dataset: { renderer: "/static/landing-map.js" },
    showModal() { showModalCalls++; this.open = true; },
    close() { this.open = false; },
    querySelector() { return { addEventListener() {} }; },
    addEventListener() {},
    dispatchEvent() {},
    classList: { add() {}, remove() {}, contains() { return false; } },
  };
  const domReady = [];
  const doc = {
    cookie: opts.cookie || "",
    hidden: !!opts.hidden,
    body: {
      classList: {
        add(c) { classes.add(c); },
        remove(c) { classes.delete(c); },
        contains(c) { return classes.has(c); },
      },
    },
    querySelector(sel) {
      if (sel === ".ld-intro") return dialog;
      if (sel === ".ld-replay") return replay;
      return null;
    },
    addEventListener(type, fn) {
      if (type === "DOMContentLoaded") domReady.push(fn);
    },
  };
  const store = opts.motionPref ? { "landing-motion": opts.motionPref } : {};
  const matchMedia = () => ({ matches: !opts.reduced, addEventListener() {} });
  const sandbox = {
    document: doc,
    window: {
      matchMedia,
      WebGL2RenderingContext: function () {},
      scrollTo() {},
    },
    matchMedia,
    location: { hash: opts.hash || "", href: "https://evesynapse.app/" },
    navigator: { connection: opts.connection || null },
    localStorage: { getItem(k) { return Object.prototype.hasOwnProperty.call(store, k) ? store[k] : null; } },
    sessionStorage: { getItem() { return null; }, setItem() {} },
    fetch() { fetchCalls++; return Promise.reject(new Error("unexpected fetch")); },
    URL,
    Event: function (name) { this.type = name; },
  };
  vm.runInNewContext(motion, sandbox, { filename: "landing-motion.js" });
  vm.runInNewContext(src, sandbox, { filename: "landing-intro.js" });
  for (const fn of domReady) fn();
  return { classes, showModalCalls, fetchCalls, replayHidden: replay.hidden };
}

test("landing arrival runs on load without opening the map intro or Replay button", function () {
  const res = runIntro();
  assert.equal(res.classes.has("ld-arrival"), true);
  assert.equal(res.classes.has("ld-departure"), false);
  assert.equal(res.showModalCalls, 0);
  assert.equal(res.fetchCalls, 0);
  assert.equal(res.replayHidden, true);
});

test("landing arrival respects reduced motion, deep links, hidden tabs, and motion off", function () {
  assert.equal(runIntro({ reduced: true }).classes.has("ld-arrival"), false);
  assert.equal(runIntro({ hash: "#tools" }).classes.has("ld-arrival"), false);
  assert.equal(runIntro({ hidden: true }).classes.has("ld-arrival"), false);
  assert.equal(runIntro({ motionPref: "off" }).classes.has("ld-arrival"), false);
  assert.equal(runIntro({ cookie: "landing-motion=off", motionPref: "on" }).classes.has("ld-arrival"), false);
  assert.equal(runIntro({ cookie: "landing-motion=on", motionPref: "off" }).classes.has("ld-arrival"), true);
});
