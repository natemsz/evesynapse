// Tests for the "Modules and cargo" preview of a fit card in
// ../static/fitlist.js. The browser owns opening and closing (it is a
// popover); the script adds hover, pinning and a place on screen, and
// leaves a phone's sheet to app.js.
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");

function load(finePointer) {
  const on = {};
  const listen = (type, fn) => { (on[type] = on[type] || []).push(fn); };
  const byId = {};
  function card(id, left) {
    const button = {
      nodeType: 1, isConnected: true,
      closest: (sel) => (sel.split(", ").includes(".fit-peek-btn") ? button : null),
      contains: (n) => n === button,
      getAttribute: () => id,
      getBoundingClientRect: () => ({ left: left, right: left + 100, top: 500, bottom: 530 }),
    };
    const panel = {
      nodeType: 1, open: false, sheet: false, style: {}, offsetWidth: 600, offsetHeight: 300,
      closest: (sel) => (sel.split(", ").includes(".fit-peek") ? panel : null),
      contains: (n) => n === panel,
      matches: () => panel.open,
      classList: { contains: () => panel.sheet },
      showPopover() { panel.open = true; },
      hidePopover() { panel.open = false; fire("toggle", panel, { newState: "closed" }); },
    };
    byId[id] = panel;
    return { button, panel };
  }
  function fire(type, target, extra) {
    const ev = Object.assign({ target, relatedTarget: null, prevented: false, preventDefault() { this.prevented = true; } }, extra);
    (on[type] || []).forEach((fn) => fn(ev));
    return ev;
  }
  const a = card("a", 40), b = card("b", 900);
  global.window = global;
  delete global.EveSynapseFitPeek;
  global.matchMedia = () => ({ matches: finePointer });
  global.addEventListener = listen;
  global.document = {
    addEventListener: listen,
    getElementById: (id) => byId[id] || null,
    querySelector: () => [a, b].map((c) => c.panel).find((p) => p.open) || null,
    documentElement: { clientWidth: 1024, clientHeight: 768 },
  };
  const path = require.resolve("../static/fitlist.js");
  delete require.cache[path];
  require(path);
  return { a, b, fire, elsewhere: { nodeType: 1, closest: () => null } };
}
const delay = (ms) => new Promise((done) => setTimeout(done, ms));

test("a press opens the preview inside the window and the next one closes it", () => {
  const { b, fire } = load(false);
  fire("click", b.button);
  assert.equal(b.panel.open, true);
  assert.equal(b.panel.style.left, "416px", "shifted left so its right edge stays on screen");
  assert.equal(b.panel.style.top, "194px", "over the button, where there is more room");
  fire("click", b.button);
  assert.equal(b.panel.open, false);
});

test("hover opens it, leaving closes it, and a press pins it", async () => {
  const { a, fire, elsewhere } = load(true);
  fire("pointerover", a.button);
  assert.equal(a.panel.open, false, "not before the delay");
  await delay(230);
  assert.equal(a.panel.open, true);
  fire("pointerout", a.button, { relatedTarget: elsewhere });
  await delay(280);
  assert.equal(a.panel.open, false);

  fire("pointerover", a.button);
  await delay(230);
  fire("click", a.button);
  fire("pointerout", a.button, { relatedTarget: elsewhere });
  await delay(280);
  assert.equal(a.panel.open, true, "a press keeps it open");
});

test("a phone's sheet is left to app.js, and touch never hovers", async () => {
  const { a, fire } = load(false);
  fire("pointerover", a.button, { pointerType: "touch" });
  await delay(230);
  assert.equal(a.panel.open, false);
  a.panel.sheet = true;
  assert.equal(fire("click", a.button).prevented, false);
  assert.equal(a.panel.open, false);
});
