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
  return src.slice(0, end);
}

function fakeGL() {
  const gl = { NO_ERROR: 0 };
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
    "texParameteri", "generateMipmap", "viewport", "uniform4f",
    "uniform1f", "drawArrays",
  ]) gl[name] = () => ({});
  gl.getProgramParameter = () => true;
  gl.getError = () => gl.NO_ERROR;
  gl.getUniformLocation = () => ({});
  return gl;
}

// Runs the sky section against stubbed browser surfaces. The
// hero observer reports visible at once, so the texture load
// starts during evaluation and the recorded Image instances
// show exactly what the loader requested.
function runSky(resourceNames) {
  const images = [];
  const canvas = {
    hidden: true, clientWidth: 800, clientHeight: 600,
    addEventListener() {}, getContext: () => fakeGL(),
  };
  const control = {
    hidden: true, title: "",
    addEventListener() {}, setAttribute() {},
  };
  const motion = { matches: true, addEventListener() {} };
  class FakeImage {
    constructor() { images.push(this); }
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
      hidden: false, readyState: "complete",
      body: { clientWidth: 1425 },
      querySelector(sel) {
        if (sel === ".ld-sky") return canvas;
        if (sel === ".ld-motion") return control;
        return {};
      },
      addEventListener() {},
    },
    window: {
      IntersectionObserver: FakeIntersectionObserver,
      ResizeObserver: FakeResizeObserver,
      WebGL2RenderingContext: function () {},
      matchMedia: () => motion,
      addEventListener() {},
    },
    navigator: { hardwareConcurrency: 8, deviceMemory: 8, connection: {} },
    performance: {
      getEntriesByType: () => resourceNames.map((name) => ({ name })),
      now: () => 1000,
    },
    location: { origin: "https://evesynapse.app" },
    Image: FakeImage,
    URL,
    setInterval: () => 1,
    clearInterval() {},
  };
  sandbox.window.IntersectionObserver = FakeIntersectionObserver;
  sandbox.IntersectionObserver = FakeIntersectionObserver;
  sandbox.ResizeObserver = FakeResizeObserver;
  vm.runInNewContext(skySource(), sandbox);
  return { images, canvas, control };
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
