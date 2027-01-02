"use strict";
// Landing sky texture loading: the animated sunrise reuses the
// wallpaper image-set already selected, including its CDN host.
// A cross-origin texture load needs CORS permission from that
// host; when it fails, the loader falls back once to the same
// artwork from this origin instead of leaving the canvas and
// the Motion toggle hidden forever.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

function skySource() {
  const src = fs.readFileSync(
    path.join(__dirname, "..", "static", "landing.js"), "utf8");
  const end = src.indexOf("// Public tools modal:");
  assert.notEqual(end, -1, "sky section ends before the modal section");
  const preference = fs.readFileSync(
    path.join(__dirname, "..", "static", "landing-motion.js"), "utf8");
  return preference + "\n" + src.slice(0, end);
}

function fakeGL() {
  const gl = { NO_ERROR: 0, isContextLost: () => false, getExtension: () => null };
  for (const name of [
    "VERTEX_SHADER", "FRAGMENT_SHADER", "LINK_STATUS", "TEXTURE_2D",
    "RGBA", "UNSIGNED_BYTE", "TEXTURE_WRAP_S", "TEXTURE_WRAP_T",
    "CLAMP_TO_EDGE", "TEXTURE_MIN_FILTER", "LINEAR_MIPMAP_LINEAR",
    "TRIANGLES",
  ]) gl[name] = name;
  for (const name of [
    "createProgram", "createShader", "shaderSource", "compileShader",
    "attachShader", "deleteShader", "linkProgram", "deleteProgram",
    "useProgram", "bindTexture", "createTexture", "texImage2D",
    "texParameteri", "generateMipmap", "viewport", "uniform3f", "uniform4f",
    "uniform1f", "uniform1i", "drawArrays", "uniform4fv", "activeTexture",
  ]) gl[name] = () => ({});
  gl.getProgramParameter = () => true;
  gl.getError = () => gl.NO_ERROR;
  gl.getUniformLocation = () => ({});
  return gl;
}

// Runs the sky section against stubbed browser surfaces. The
// hero observer reports visible at once. Advance past first
// paint and record each request through the Image constructor.
function runSky(resourceNames, connection = {}, reduced = false, cookie = "") {
  const events = {};
  let now = 0, next;
  function on(name, fn) { events[name] = fn; }
  function step(dt = 16.67, count = 1) {
    for (let i = 0; i < count; i++) {
      now += dt;
      const tick = next;
      next = null;
      if (tick) tick(now);
    }
  }
  const images = [];
  const canvas = {
    hidden: true, clientWidth: 800, clientHeight: 600,
    addEventListener: on, getContext: () => fakeGL(),
    classList: { toggle() {} },
    dataset: { scene: "data:text/javascript,export const surface='planet',createOrbit=()=>()=>{}" },
  };
  const control = {
    hidden: true, title: "",
    addEventListener: on, setAttribute(_, value) { this.pressed = value; },
  };
  const motion = { matches: !reduced, addEventListener: on };
  class FakeImage {
    constructor() { images.push(this); }
    async decode() {}
  }
  class FakeIntersectionObserver {
    constructor(callback) { this.callback = callback; }
    observe() { this.callback([{ isIntersecting: true }]); }
  }
  class FakeResizeObserver {
    constructor(callback) { this.callback = callback; }
    observe() { this.callback(); }
  }
  const sandbox = {
    document: {
      hidden: false, readyState: "complete", cookie,
      body: { clientWidth: 1425 },
      querySelector(sel) {
        if (sel === ".ld-sky") return canvas;
        if (sel === ".ld-motion") return control;
        return {};
      },
      addEventListener: on,
    },
    window: {
      IntersectionObserver: FakeIntersectionObserver,
      ResizeObserver: FakeResizeObserver,
      WebGL2RenderingContext: function () {},
      matchMedia: () => motion,
      addEventListener() {},
    },
    navigator: { hardwareConcurrency: 8, deviceMemory: 8, connection },
    performance: {
      getEntriesByType: () => resourceNames.map((name) => ({ name })),
      now: () => now,
    },
    location: { origin: "https://evesynapse.app" },
    Image: FakeImage,
    URL,
    requestAnimationFrame(fn) { next = fn; return 1; },
    cancelAnimationFrame() { next = null; },
  };
  sandbox.window.IntersectionObserver = FakeIntersectionObserver;
  sandbox.IntersectionObserver = FakeIntersectionObserver;
  sandbox.ResizeObserver = FakeResizeObserver;
  vm.runInNewContext(skySource(), sandbox, {
    importModuleDynamically: vm.constants.USE_MAIN_CONTEXT_DEFAULT_LOADER,
  });
  step(16.67, 2);
  return { images, canvas, control, events, step, document: sandbox.document };
}

function load(image, width, height) {
  image.width = width;
  image.height = height;
  image.onload();
}

test("CDN texture failure falls back to the same-origin JPEG", () => {
  const { images, canvas, control } = runSky([
    "https://cdn.evesynapse.app/static/bg.jxl?v=ce4a92178264c1b5",
  ]);
  assert.equal(images.length, 1);
  assert.equal(images[0].src,
    "https://cdn.evesynapse.app/static/bg.jxl?v=ce4a92178264c1b5");
  assert.equal(images[0].crossOrigin, "anonymous");
  images[0].onerror();
  assert.equal(images.length, 2, "one fallback attempt");
  assert.equal(images[1].src, "https://evesynapse.app/static/bg.jpg");
  assert.equal(images[1].crossOrigin, undefined);
  load(images[1], 2000, 1600);
  assert.equal(canvas.hidden, false, "canvas shows after fallback");
  assert.equal(control.hidden, false, "Motion toggle shows after fallback");
});

test("CDN texture success requests no second copy", () => {
  const { images, canvas } = runSky([
    "https://cdn.evesynapse.app/static/bg.jpg?v=887a4b499319e152",
  ]);
  assert.equal(images.length, 1);
  load(images[0], 2000, 1600);
  assert.equal(images.length, 1);
  assert.equal(canvas.hidden, false);
});

test("missing resource entry loads the same-origin JPEG directly", () => {
  const { images } = runSky([]);
  assert.equal(images.length, 1);
  assert.equal(images[0].src, "https://evesynapse.app/static/bg.jpg");
  assert.equal(images[0].crossOrigin, undefined);
});

test("wrong-size CDN art falls back, keeping the JPEG token", () => {
  const { images } = runSky([
    "https://cdn.evesynapse.app/static/bg.jpg?v=887a4b499319e152",
  ]);
  load(images[0], 1024, 768);
  assert.equal(images.length, 2);
  assert.equal(images[1].src,
    "https://evesynapse.app/static/bg.jpg?v=887a4b499319e152");
});

test("frame delivery sets quality despite a low bandwidth estimate and recovers after overload", async () => {
  const { images, canvas, step } = runSky([], { downlink: 1.7, effectiveType: "4g" });
  canvas.clientWidth = 1920;
  canvas.clientHeight = 1088;
  load(images[0], 2000, 1600);
  assert.equal(canvas.dataset.tier, "clever");
  step(16.67, 90);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(images[1].src, "planet");
  assert.equal(canvas.dataset.tier, "medium");
  assert.equal(canvas.width, 1920);
  assert.equal(canvas.height, 1088);
  step(16.67, 90);
  assert.equal(canvas.dataset.tier, "high");
  step(16.67, 30);
  step(65);
  step(16.67, 60);
  assert.equal(canvas.dataset.tier, "high");
  step(33.33, 45);
  assert.equal(canvas.dataset.tier, "medium");
  step(16.67, 200);
  assert.equal(canvas.dataset.tier, "medium");
  step(16.67, 480);
  assert.equal(canvas.dataset.tier, "high");
});

test("slow links, metering and weak frame delivery keep the wallpaper budget", () => {
  for (const connection of [{ effectiveType: "3g" }, { saveData: true }, { metered: true }, {}]) {
    const { images, canvas, step } = runSky([], connection);
    load(images[0], 2000, 1600);
    step(Object.keys(connection).length ? 16.67 : 45, 220);
    assert.equal(canvas.dataset.tier, "clever");
    assert.equal(images.length, 1);
  }
});

test("context loss and exhausted texture retries leave the wallpaper and control visible", () => {
  const { images, canvas, control, events } = runSky([]);
  load(images[0], 2000, 1600);
  events.webglcontextlost({ preventDefault() {} });
  assert.equal(canvas.dataset.tier, "static");
  assert.equal(control.hidden, false);
  assert.equal(control.pressed, "false");
  const retry = runSky(["https://cdn.evesynapse.app/static/bg.jpg?v=1"]);
  retry.images[0].onerror();
  retry.images[1].onerror();
  assert.equal(retry.images.length, 2);
  assert.equal(retry.control.hidden, false);
  retry.events.click();
  assert.equal(retry.images.length, 3);
});

test("motion off and reduced motion stop rendering", () => {
  const saved = runSky([], {}, false, "evesynapse-nav=rail; landing-motion=off");
  assert.equal(saved.images.length, 0);
  saved.events.click();
  assert.match(saved.document.cookie, /^landing-motion=on;/);
  assert.equal(saved.images.length, 1);
  const reduced = runSky([], {}, true);
  assert.equal(reduced.canvas.dataset.tier, "static");
  assert.equal(reduced.images.length, 0);
  const { canvas, images, events } = runSky([]);
  load(images[0], 2000, 1600);
  events.click();
  assert.equal(canvas.dataset.tier, "static");
  events.click();
  assert.equal(canvas.dataset.tier, "clever");
});
