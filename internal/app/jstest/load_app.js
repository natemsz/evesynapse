"use strict";
// Loads ../static/app.js under a do-nothing DOM stub and returns the
// shared helpers it puts on the page (window.EveSynapseContent). A test
// that needs its own document sets it afterwards.

function stubEl() {
  return {
    addEventListener() {}, removeEventListener() {}, setAttribute() {}, getAttribute() { return null; },
    hasAttribute() { return false; }, removeAttribute() {}, appendChild(c) { return c; },
    querySelector() { return null; }, querySelectorAll() { return []; }, closest() { return null; },
    classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
    style: {}, dataset: {}, children: [],
  };
}

module.exports = function loadApp() {
  const doc = stubEl();
  doc.heard = {}; // what app.js listens for on the document, by event
  doc.addEventListener = function (name, fn) { (doc.heard[name] = doc.heard[name] || []).push(fn); };
  doc.documentElement = stubEl();
  doc.body = stubEl();
  doc.head = stubEl();
  doc.readyState = "complete";
  doc.createElement = stubEl;
  doc.createTextNode = function (t) { return { textContent: t }; };
  doc.getElementById = function () { return null; };
  global.document = doc;
  global.window = global;
  global.location = { origin: "https://example.test", pathname: "/", href: "https://example.test/", search: "" };
  Object.defineProperty(global, "navigator", { value: { userAgent: "node", platform: "node" }, configurable: true });
  global.localStorage = { getItem() { return null; }, setItem() {}, removeItem() {} };
  global.sessionStorage = global.localStorage;
  global.matchMedia = function () { return { matches: false, addEventListener() {}, addListener() {} }; };
  global.requestAnimationFrame = function () { return 0; };
  global.addEventListener = function () {};
  global.removeEventListener = function () {};
  const path = require.resolve("../static/app.js");
  delete require.cache[path];
  require(path);
  return global.window.EveSynapseContent;
};
