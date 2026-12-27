"use strict";
// Full screen ordering on the fitting editor and the map: the
// Fullscreen API is asked first and the manual popover is only the
// fallback for a request that is missing, refused, or silently
// never lands. Entering full screen hides every open popover that
// is not an ancestor of the full screen element, so showing the
// popover first leaves a closed popover wearing the full screen
// class, which paints as a blank panel where the surface was.
// The full screen box also carries its own fixed positioning in
// the author sheet, never borrowed from the popover or full
// screen UA styles that vanish with the mechanism granting them.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

function readStatic(name) {
  return fs.readFileSync(path.join(__dirname, "..", "static", name), "utf8");
}

// The toggleFull body, from its declaration to the next function
// at the same level.
function toggleBody(src) {
  const start = src.indexOf("function toggleFull(force)");
  assert.notEqual(start, -1, "toggleFull exists");
  const rest = src.slice(start);
  const end = rest.indexOf("\n  function ", 10);
  return end === -1 ? rest : rest.slice(0, end);
}

for (const [file, popoverCall] of [
  ["fit.js", "fullTopLayer(true)"],
  ["map.js", "topLayer(true)"],
]) {
  test(file + " asks for full screen before showing the popover", () => {
    const body = toggleBody(readStatic(file));
    const ask = body.indexOf("req.call(");
    assert.notEqual(ask, -1, "the Fullscreen API is asked");
    // Every popover showing sits in a fallback path: the missing
    // API branch before the ask is the one exception, and it
    // returns, so it can never combine with the ask.
    const missingApi = body.indexOf("if (!req)");
    assert.notEqual(missingApi, -1, "the missing API branch exists");
    assert.ok(missingApi < ask, "the missing API branch precedes the ask");
    let at = body.indexOf(popoverCall);
    assert.notEqual(at, -1, "the popover fallback exists");
    while (at !== -1) {
      if (at < ask) {
        const branch = body.slice(missingApi, ask);
        assert.ok(
          branch.includes(popoverCall) && branch.includes("return"),
          "a popover shown before the ask only happens when the API is missing, and returns",
        );
      }
      at = body.indexOf(popoverCall, at + 1);
    }
    // A refused request falls back to the popover.
    assert.match(body, /catch\(function \(\) \{ (?:full)?[Tt]opLayer\(true\); \}\)|pr\.then\(lockEscape, function \(\) \{ fullTopLayer\(true\); \}\)/);
  });
}

// The fixed box lives in style.css, not the framework page sheets
// (fitting.css, map.css), which never position anything fixed.
for (const selector of ["#fit-editor.fit-full", ".map.map-full"]) {
  test(selector + " full screen box is fixed in style.css", () => {
    const src = readStatic("style.css");
    const start = src.indexOf(selector);
    assert.notEqual(start, -1, selector + " exists in style.css");
    const block = src.slice(start, src.indexOf("}", start));
    assert.match(block, /position:\s*fixed;/);
    assert.match(block, /inset:\s*0;/);
    assert.match(block, /z-index:\s*var\(--z-full\);/);
  });
}
