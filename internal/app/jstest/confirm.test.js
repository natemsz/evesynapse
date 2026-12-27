"use strict";
// A form with data-confirm must not submit before the reader says yes.
const test = require("node:test");
const assert = require("node:assert/strict");
const loadApp = require("./load_app.js");

test("a form with data-confirm submits only after yes", function () {
  const content = loadApp();
  const asked = [];
  content.ask = function (q, go) { asked.push({ q: q, go: go }); };
  const button = { textContent: "", title: "Delete fit" };
  let sent = 0;
  const form = {
    getAttribute(name) { return name === "data-confirm" ? 'Delete "Brawler"? It cannot be undone.' : null; },
    requestSubmit(by) { assert.equal(by, button); submit(); },
  };
  function submit() {
    let held = false;
    const ev = { target: form, submitter: button, preventDefault() { held = true; }, stopImmediatePropagation() {} };
    for (const fn of global.document.heard.submit) { fn(ev); if (held) return; }
    sent++;
  }

  submit();
  assert.equal(sent, 0, "nothing is sent while the question is open");
  assert.deepEqual(asked[0].q, { title: 'Delete "Brawler"?', text: "It cannot be undone.", yes: "Delete fit" });
  asked[0].go();
  assert.equal(sent, 1, "yes sends the form once");
  submit();
  assert.equal(asked.length, 2, "the next time it asks again");
  assert.equal(sent, 1);
});
