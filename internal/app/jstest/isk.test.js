// Tests for EveSynapseContent.iskCompact in ../static/app.js, the
// browser's copy of Go's humanize.ISKCompact: the same cases as
// internal/humanize/isk_test.go give the same strings. Only the
// helper is exercised.
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const loadApp = require("./load_app.js");

test("iskCompact matches Go's humanize.ISKCompact", function () {
  const isk = loadApp().iskCompact;
  const cases = [
    [0, "0"], [940.4, "940"], [999.4, "999"],
    [1000, "1.00\u00a0K"], [940000, "940.00\u00a0K"], [999996, "1.00\u00a0M"],
    [312400000, "312.40\u00a0M"], [1274000000, "1.27\u00a0B"], [4210000000000, "4.21\u00a0T"],
    [-1740000000, "-1.74\u00a0B"], [-0.2, "0"],
  ];
  for (const [v, want] of cases) assert.equal(isk(v), want, "iskCompact(" + v + ")");
});
