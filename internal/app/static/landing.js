// The landing is a standalone document. The CSS wallpaper is always
// present, including while this optional WebGL layer starts or stops.
(function () {
  var canvas = document.querySelector(".ld-sky");
  var control = document.querySelector(".ld-motion");
  if (!canvas || !control || !window.IntersectionObserver || !window.ResizeObserver ||
      !window.matchMedia || !window.WebGL2RenderingContext) return;

  // Project only the visible crop into the original image coordinates.
  var vertex = `#version 300 es
    uniform vec4 crop;
    out vec2 pixel;
    void main() {
      vec2 v = vec2(gl_VertexID == 1 ? 2. : 0., gl_VertexID == 2 ? 2. : 0.);
      pixel = crop.xy + vec2(v.x, 1. - v.y) * crop.zw;
      gl_Position = vec4(2. * v - 1., 0., 1.);
    }`;
  var fragment = `#version 300 es
    precision highp float;
    uniform sampler2D sky, relief;
    uniform vec3 sun;
    uniform float phase, skyPhase, detailMix, dawn;
    in vec2 pixel;
    out vec4 color;
    const vec2 size = vec2(2000., 1600.);
    const vec2 rSize = vec2(650., 1600.);
    const float turn = 6.2831853;

    vec3 toLinear(vec3 c) {
      return mix(c / 12.92, pow((c + .055) / 1.055, vec3(2.4)), step(.04045, c));
    }
    vec3 toSRGB(vec3 c) {
      return mix(c * 12.92, 1.055 * pow(max(c, vec3(1e-6)), vec3(1. / 2.4)) - .055, step(.0031308, c));
    }

    // 7-tap 1D Gaussian along the horizontal spin axis in linear light.
    // Because the surface only moves horizontally, band-limiting along X
    // eliminates subpixel city-light pulsing without blurring vertically.
    vec3 sampleBandX(sampler2D tex, vec2 uv, vec2 dx, vec2 dy) {
      const float stepX = .70;
      const float w0 = .3116, w1 = .2295, w2 = .0936, w3 = .0211;
      vec2 gdx = dx * stepX;
      vec3 acc = toLinear(textureGrad(tex, uv, gdx, dy).rgb) * w0;
      acc += (toLinear(textureGrad(tex, uv + dx * stepX, gdx, dy).rgb)
            + toLinear(textureGrad(tex, uv - dx * stepX, gdx, dy).rgb)) * w1;
      acc += (toLinear(textureGrad(tex, uv + dx * (2. * stepX), gdx, dy).rgb)
            + toLinear(textureGrad(tex, uv - dx * (2. * stepX), gdx, dy).rgb)) * w2;
      acc += (toLinear(textureGrad(tex, uv + dx * (3. * stepX), gdx, dy).rgb)
            + toLinear(textureGrad(tex, uv - dx * (3. * stepX), gdx, dy).rgb)) * w3;
      return toSRGB(acc);
    }

    // Sample surface albedo and fine detail separately from the broad
    // daylight gradient. Analytical gradients keep mipmap LOD accurate
    // across the longitude wrap seam and blend branch.
    void terrain(float longitude, float radius, float lon, float dyOverR, vec2 dpx, vec2 dpy,
                 out vec3 albedo, out vec3 detail) {
      vec2 uv = vec2(2276. - radius * cos(longitude), pixel.y) / size;
      float invSin = 1. / max(sin(lon), .05);
      vec2 dx = vec2(sin(longitude) * invSin, 0.) * dpx.x;
      vec2 dy = vec2(dyOverR * sin(longitude - lon) * invSin, 1.) * dpy.y;
      albedo = sampleBandX(sky, uv, dx / size, dy / size);
      vec3 local = textureLod(sky, uv, 4.).rgb;
      // The native crop covers x = 1350..2000 in wallpaper pixels (3.2x scale, log2 = 1.68).
      if (detailMix > 0.) {
        vec2 fine = vec2((uv.x * size.x - 1350.) / 650., uv.y);
        vec3 fineAlbedo = sampleBandX(relief, fine, dx / rSize, dy / rSize);
        vec3 fineLocal = textureLod(relief, fine, 5.68).rgb;
        albedo = mix(albedo, fineAlbedo, detailMix);
        local = mix(local, fineLocal, detailMix);
      }
      detail = albedo - local;
    }

    void main() {
      vec2 dpx = dFdx(pixel);
      vec2 dpy = dFdy(pixel);
      vec2 delta = vec2(2276., 812.) - pixel;
      float edge = 907. - length(delta);
      vec2 uv = pixel / size;
      vec3 light = textureLod(sky, uv, 0.).rgb;
      if (edge > 25.) {
        // Orthographic projection. The visible patch supplies a band of
        // longitude with overlapping ends so the spin never reverses.
        float radius = sqrt(907. * 907. - delta.y * delta.y);
        float lon = acos(clamp(delta.x / radius, 0., 1.));
        float dyOverR = delta.y / radius;
        // At phase zero the main band maps back to the still image.
        const float span = turn / 8.;
        const float start = .28;
        float band = mod(lon - start - phase * span, span);
        vec3 albedo, detail;
        terrain(start + band, radius, lon, dyOverR, dpx, dpy, albedo, detail);
        if (band < .08) {
          vec3 albedo2, detail2;
          terrain(start + span + band, radius, lon, dyOverR, dpx, dpy, albedo2, detail2);
          float w = smoothstep(0., .08, band);
          albedo = mix(albedo2, albedo, w);
          detail = mix(detail2, detail, w);
        }
        vec3 base = textureLod(sky, uv, 4.).rgb;
        vec3 surface = base + detail * 1.18;
        if (detailMix > 0.) {
          vec2 nxy = -delta / 907.;
          vec3 normal = vec3(nxy, sqrt(max(0., 1. - dot(nxy, nxy))));
          float altitude = dot(normal, sun);
          float day = smoothstep(-.18, .13, altitude);
          float night = 1. - smoothstep(-.24, .02, altitude);
          float cities = smoothstep(.03, .22, detail.g) * smoothstep(.06, .24, albedo.r);
          vec3 diffuse = base * (.90 + .16 * day) + detail * 1.18 * (1. - cities);
          diffuse += vec3(.19, .054, .014) * day * (1. + .35 * dawn);
          vec3 emission = cities * night * (max(detail, vec3(0.)) * 1.25 + vec3(.18, .10, .038));
          surface = mix(surface, diffuse + emission, detailMix);
        }
        light = mix(light, surface, smoothstep(25., 85., edge) * smoothstep(675., 750., radius));
      } else if (edge > -180. && edge <= 25.) {
        float t = turn * skyPhase;
        // Carry the warm upper plumes along the curve at idle speed.
        // Feather to zero at the rim, the sun and the distant nebula.
        if (edge < -8. && edge > -158. && pixel.y < 680.) {
          float plume = smoothstep(8., 38., -edge) * (1. - smoothstep(80., 158., -edge));
          plume *= (1. - smoothstep(490., 680., pixel.y)) * smoothstep(.04, .25, light.r - light.b);
          vec2 inward = delta / (907. - edge);
          vec2 along = vec2(inward.y, -inward.x);
          float curl = 5. * t + pixel.y * .017 + edge * .022;
          vec2 drift = along * (12. * sin(6. * t) + 4. * sin(curl)) + inward * (4. * cos(curl));
          light = mix(light, textureLod(sky, uv - drift / size, 0.).rgb, plume);
        }
        float glow = smoothstep(-180., 0., edge) * (1. - smoothstep(0., 25., edge));
        float current = .045 * sin(5. * t + pixel.y * .013)
                      + .020 * cos(3. * t - pixel.y * .008 + edge * .016);
        light *= 1. + (current + .16 * dawn) * glow;
      }
      color = vec4(light, 1.);
    }`;

  var motion = window.matchMedia("(prefers-reduced-motion: no-preference)");
  var connection = navigator.connection;
  var key = "landing-motion";
  var paused = false;
  try { paused = localStorage.getItem(key) === "off"; } catch (_) {}

  var names = ["static", "clever", "medium", "high"];
  var budgets = [0, 50, 1000 / 30, 1000 / 60];
  var caps = [0, 520000, 1152000, 5760000];
  var tier = 0, locked = false, cautious = false;
  var visible = false, lost = false, failed = false, loading = false, painted = false;
  var mipVertex = `#version 300 es
    void main() {
      vec2 v = vec2(gl_VertexID == 1 ? 2. : 0., gl_VertexID == 2 ? 2. : 0.);
      gl_Position = vec4(2. * v - 1., 0., 1.);
    }`;
  var mipFragment = `#version 300 es
    precision highp float;
    uniform sampler2D src;
    out vec4 color;
    vec3 toLinear(vec3 c) {
      return mix(c / 12.92, pow((c + .055) / 1.055, vec3(2.4)), step(.04045, c));
    }
    vec3 toSRGB(vec3 c) {
      return mix(c * 12.92, 1.055 * pow(max(c, vec3(1e-6)), vec3(1. / 2.4)) - .055, step(.0031308, c));
    }
    void main() {
      ivec2 p = ivec2(gl_FragCoord.xy) * 2;
      ivec2 lim = textureSize(src, 0) - 1;
      vec3 sum = toLinear(texelFetch(src, min(p, lim), 0).rgb)
               + toLinear(texelFetch(src, min(p + ivec2(1, 0), lim), 0).rgb)
               + toLinear(texelFetch(src, min(p + ivec2(0, 1), lim), 0).rgb)
               + toLinear(texelFetch(src, min(p + ivec2(1, 1), lim), 0).rgb);
      color = vec4(toSRGB(sum * .25), 1.);
    }`;

  var battery, gl, sky, orbit, mip, preparing = false;
  var frame = 0, start = 0, held = 0, last = 0, due = 0;
  var samples = 0, duration = 0, warm = 0;
  var crop = new Float32Array(4), density = 1, dirty = true;
  var transition = 0, fromDetail = 0, fromHigh = 0, detailMix = 0, high = 0;

  function constrained() {
    return (connection && (connection.saveData || connection.metered ||
      /^(slow-2g|2g|3g)$/.test(connection.effectiveType) ||
      (connection.downlink != null && connection.downlink < 2))) ||
      (battery && battery.level <= (battery.charging ? .10 : .25));
  }

  function program(vs, fs, uniforms) {
    var handle = gl.createProgram();
    function attach(type, source) {
      var shader = gl.createShader(type);
      gl.shaderSource(shader, source);
      gl.compileShader(shader);
      gl.attachShader(handle, shader);
      gl.deleteShader(shader);
    }
    attach(gl.VERTEX_SHADER, vs);
    attach(gl.FRAGMENT_SHADER, fs);
    gl.linkProgram(handle);
    if (!gl.getProgramParameter(handle, gl.LINK_STATUS)) {
      gl.deleteProgram(handle);
      throw new Error("Sky program unavailable");
    }
    var p = { handle: handle };
    uniforms.forEach(function (name) { p[name] = gl.getUniformLocation(handle, name); });
    return p;
  }

  // Rebuild mip levels in linear light via a separate scratch texture so
  // tex is never both sampled and attached to the active FBO (no ANGLE
  // feedback loop) while preserving city-light energy during minification.
  function linearMipmap(tex, unit, width, height) {
    if (!gl.createFramebuffer || !gl.copyTexSubImage2D || !width || !height) return;
    if (!mip) mip = program(mipVertex, mipFragment, ["src"]);
    var sw = Math.max(1, width >> 1), sh = Math.max(1, height >> 1);
    var scratch = gl.createTexture();
    gl.activeTexture(gl.TEXTURE0 + 2);
    gl.bindTexture(gl.TEXTURE_2D, scratch);
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, sw, sh, 0, gl.RGBA, gl.UNSIGNED_BYTE, null);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.NEAREST);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.NEAREST);
    var fb = gl.createFramebuffer();
    gl.bindFramebuffer(gl.FRAMEBUFFER, fb);
    gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, scratch, 0);
    gl.activeTexture(gl.TEXTURE0 + unit);
    gl.bindTexture(gl.TEXTURE_2D, tex);
    if (gl.checkFramebufferStatus(gl.FRAMEBUFFER) === gl.FRAMEBUFFER_COMPLETE) {
      gl.useProgram(mip.handle);
      gl.uniform1i(mip.src, unit);
      var w = width, h = height;
      for (var level = 1; w > 1 || h > 1; level++) {
        w = Math.max(1, w >> 1);
        h = Math.max(1, h >> 1);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_BASE_LEVEL, level - 1);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAX_LEVEL, level - 1);
        gl.viewport(0, 0, w, h);
        gl.drawArrays(gl.TRIANGLES, 0, 3);
        gl.copyTexSubImage2D(gl.TEXTURE_2D, level, 0, 0, 0, 0, w, h);
      }
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_BASE_LEVEL, 0);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAX_LEVEL, 1000);
    }
    gl.bindFramebuffer(gl.FRAMEBUFFER, null);
    gl.deleteFramebuffer(fb);
    gl.deleteTexture(scratch);
    dirty = true;
  }

  function texture(image, unit) {
    var tex = gl.createTexture();
    gl.activeTexture(gl.TEXTURE0 + unit);
    gl.bindTexture(gl.TEXTURE_2D, tex);
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, image);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR_MIPMAP_LINEAR);
    var aniso = gl.getExtension("EXT_texture_filter_anisotropic");
    if (aniso) {
      gl.texParameterf(gl.TEXTURE_2D, aniso.TEXTURE_MAX_ANISOTROPY_EXT,
        Math.min(8, gl.getParameter(aniso.MAX_TEXTURE_MAX_ANISOTROPY_EXT) || 1));
    }
    gl.generateMipmap(gl.TEXTURE_2D);
    linearMipmap(tex, unit, image.width, image.height);
    if (gl.getError() !== gl.NO_ERROR) throw new Error("Sky texture unavailable");
  }

  function resize() {
    var w = canvas.clientWidth, h = canvas.clientHeight;
    if (!w || !h) return;
    var scale = Math.max(w / 2000, h / 1600);
    var limit = tier === 1 && cautious ? 280000 : caps[tier];
    density = Math.min(window.devicePixelRatio || 1, tier === 1 ? 1 : 2, Math.sqrt(limit / (w * h)));
    canvas.width = Math.round(w * density);
    canvas.height = Math.round(h * density);
    gl.viewport(0, 0, canvas.width, canvas.height);
    crop[0] = (2000 - w / scale) * 2 / 3;
    crop[1] = (1600 - h / scale) / 2;
    crop[2] = w / scale;
    crop[3] = h / scale;
    dirty = false;
  }

  function loopPhase(time) {
    return ((time % 120000) + 120000) % 120000 / 120000;
  }

  function draw(time) {
    if (dirty) resize();
    // Integrate a linear speed boost analytically. The offset and its
    // derivative reach zero at the first idle frame, six seconds in.
    var entry = Math.max(0, 1 - time / 6000);
    var idle = time - 6000;
    var phase = loopPhase(idle - 17500 * entry * entry);
    var dawn = 4 * entry * (1 - entry);
    var fade = Math.max(0, Math.min(1, (time - transition) / 750));
    fade *= fade * (3 - 2 * fade);
    detailMix = fromDetail * (1 - fade) + (tier >= 2 ? fade : 0);
    high = fromHigh * (1 - fade) + (tier === 3 ? fade : 0);
    var angle = 2 * Math.PI * phase;
    var elevation = .49 + .13 * Math.sin(2 * angle) + .045 * dawn;
    gl.useProgram(sky.handle);
    gl.uniform4fv(sky.crop, crop);
    gl.uniform3f(sky.sun, -Math.sin(elevation), .13 * Math.cos(angle), -Math.cos(elevation));
    gl.uniform1f(sky.phase, loopPhase(time));
    gl.uniform1f(sky.skyPhase, loopPhase(idle));
    gl.uniform1f(sky.detailMix, detailMix);
    gl.uniform1f(sky.dawn, dawn);
    gl.drawArrays(gl.TRIANGLES, 0, 3);
    if (detailMix > 0) orbit(crop, phase, detailMix, high, dawn, density);
  }

  function status() {
    canvas.dataset.tier = names[tier];
    control.hidden = false;
    control.disabled = !motion.matches || lost || loading;
    control.setAttribute("aria-pressed", String(tier > 0));
    control.title = !motion.matches ? "Reduced motion is on" :
      lost ? "Graphics unavailable" : tier ? "Pause background motion" : "Resume background motion";
    canvas.classList.toggle("is-live", tier > 0);
  }

  function resetSamples() {
    duration = samples = 0;
  }

  function select(next, time) {
    fromDetail = detailMix;
    fromHigh = high;
    transition = time;
    tier = next;
    dirty = true;
    due = 0;
    warm = time + 350;
    resetSamples();
    status();
  }

  function demote(next, time) {
    locked = true;
    select(next, time);
    if (!next) {
      held = time;
      detailMix = high = 0;
    }
  }

  function eligible() {
    return tier === 1 && !locked && !constrained() && visible && !document.hidden;
  }

  async function prepare() {
    preparing = true;
    var context = sky;
    try {
      var module = await import(canvas.dataset.scene);
      if (!eligible() || context !== sky) return;
      var image = new Image();
      image.src = module.surface;
      await image.decode();
      var bitmap = window.createImageBitmap ? await createImageBitmap(image) : image;
      try {
        if (!eligible() || context !== sky) return;
        texture(bitmap, 1);
      } finally {
        if (bitmap !== image) bitmap.close();
      }
      // Give the compositor a turn before linking the scene programs.
      if (window.scheduler && scheduler.yield) await scheduler.yield();
      if (!eligible() || context !== sky) return;
      orbit = module.createOrbit(gl, program);
      gl.useProgram(sky.handle);
      gl.uniform1i(sky.relief, 1);
      select(2, performance.now() - start);
    } catch (_) {
      if (context === sky) locked = true;
    } finally {
      preparing = false;
    }
  }

  // Sample display callbacks, including the ones between capped draws.
  // A long stall costs a tier immediately. The short window also catches
  // steady pressure that never produces one conspicuously late frame.
  function measure(dt, time) {
    if (time < warm || dt <= 0) return;
    var budget = budgets[tier];
    if (dt > budget * 2.5) return demote(tier - 1, time);
    duration += dt;
    samples++;
    if (duration < (cautious && tier === 1 ? 2600 : 950)) return;
    var mean = duration / samples;
    resetSamples();
    if (mean > budget * 1.14) return demote(tier - 1, time);
    if (locked || constrained() || preparing || tier === 3 || mean > budgets[tier + 1] * 1.06) return;
    if (tier === 1 && !orbit) prepare();
    else select(tier + 1, time);
  }

  function tick(now) {
    frame = 0;
    var time = Math.max(held, now - start);
    if (last) measure(now - last, time);
    if (!tier) return;
    last = now;
    if (time >= due - 1) {
      draw(time);
      due = !due || time - due >= budgets[tier] ? time + budgets[tier] : due + budgets[tier];
    }
    frame = requestAnimationFrame(tick);
  }

  function limit() {
    if (tier > 1 && constrained()) demote(1, frame ? performance.now() - start : held);
  }

  function setup(image) {
    gl = canvas.getContext("webgl2", {
      antialias: false, depth: false, alpha: false, powerPreference: "low-power"
    });
    if (!gl || gl.isContextLost()) throw new Error("WebGL unavailable");
    var debug = gl.getExtension("WEBGL_debug_renderer_info");
    var renderer = debug && gl.getParameter(debug.UNMASKED_RENDERER_WEBGL);
    cautious = navigator.hardwareConcurrency <= 2 || navigator.deviceMemory <= 2 ||
      /swiftshader|llvmpipe|software/i.test(renderer);
    texture(image, 0);
    sky = program(vertex, fragment, ["relief", "sun", "phase", "skyPhase", "crop", "detailMix", "dawn"]);
    canvas.hidden = false;
  }

  // Reuse the exact selected artwork. Only the JPEG's version token
  // also identifies the same-origin JPEG.
  function loadSky() {
    loading = true;
    var asset = performance.getEntriesByType("resource").find(function (entry) {
      return /\/static\/bg\.(jpg|jxl)(\?|$)/.test(entry.name);
    });
    var fallback = location.origin + "/static/bg.jpg";
    if (asset && /\.jpg\?/.test(asset.name)) fallback += new URL(asset.name).search;
    function attempt(src) {
      var image = new Image();
      if (new URL(src).origin !== location.origin) image.crossOrigin = "anonymous";
      image.onerror = function () {
        if (src !== fallback && !lost) return attempt(fallback);
        loading = false;
        failed = true;
        sync();
      };
      image.onload = async function () {
        if (image.width !== 2000 || image.height !== 1600) return image.onerror();
        if (!lost && motion.matches && !paused) {
          var bitmap;
          try {
            bitmap = window.createImageBitmap ? await createImageBitmap(image) : image;
            if (!lost && motion.matches && !paused) setup(bitmap);
          } catch (_) {
            return image.onerror();
          } finally {
            if (bitmap && bitmap !== image) bitmap.close();
          }
        }
        loading = false;
        sync();
      };
      image.src = src;
    }
    attempt(asset ? asset.name : fallback);
  }

  function sync() {
    var allowed = motion.matches && !paused && !lost && !failed;
    var active = allowed && visible && !document.hidden;
    if (!active && frame) {
      cancelAnimationFrame(frame);
      frame = 0;
      held = performance.now() - start;
    }
    if (!allowed && tier) {
      select(0, held);
      detailMix = high = 0;
    }
    if (active && painted && !sky && !loading) loadSky();
    if (active && sky && !frame && (tier || !locked)) {
      if (!tier) select(1, held);
      start = performance.now() - held;
      last = due = 0;
      frame = requestAnimationFrame(tick);
    }
    status();
  }

  control.addEventListener("click", function () {
    paused = tier > 0;
    try { localStorage.setItem(key, paused ? "off" : "on"); } catch (_) {}
    if (!paused) {
      failed = false;
      if (sky) select(1, held);
    }
    sync();
  });
  canvas.addEventListener("webglcontextlost", function (event) {
    event.preventDefault();
    lost = true;
    sky = orbit = mip = null;
    detailMix = high = 0;
    canvas.hidden = true;
    sync();
  });
  canvas.addEventListener("webglcontextrestored", function () {
    lost = false;
    failed = false;
    sync();
  });
  new ResizeObserver(function () { dirty = true; }).observe(canvas);
  new IntersectionObserver(function (entries) {
    visible = entries[entries.length - 1].isIntersecting;
    sync();
  }, { rootMargin: "-57px 0px 0px" }).observe(document.querySelector(".ld-hero"));
  document.addEventListener("visibilitychange", sync);
  motion.addEventListener("change", sync);
  // Give the document a paint before any synchronous context creation,
  // including on warm navigations where the wallpaper is already decoded.
  function afterLoad() {
    requestAnimationFrame(function () {
      requestAnimationFrame(function () { painted = true; sync(); });
    });
  }
  if (document.readyState === "complete") afterLoad();
  else window.addEventListener("load", afterLoad, { once: true });
  if (connection && connection.addEventListener) connection.addEventListener("change", limit);
  if (navigator.getBattery) navigator.getBattery().then(function (value) {
    battery = value;
    battery.addEventListener("levelchange", limit);
    battery.addEventListener("chargingchange", limit);
    limit();
  }).catch(function () {});
})();

// Public tools modal: open from any data-open-tools hook, close
// on the backdrop, the x, or Escape; the page behind stays put.
(function () {
  var modal = document.getElementById("ldToolsModal");
  if (!modal) return;
  function open(e) {
    if (e) e.preventDefault();
    modal.hidden = false;
    document.body.style.overflow = "hidden";
  }
  function close() {
    modal.hidden = true;
    document.body.style.overflow = "";
  }
  document.querySelectorAll("[data-open-tools]").forEach(function (el) {
    el.addEventListener("click", open);
  });
  modal.querySelectorAll("[data-close-tools]").forEach(function (el) {
    el.addEventListener("click", close);
  });
  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape" && !modal.hidden) close();
  });
})();

// Tools drop-down: opens on hover where a hover exists, on
// click or tap everywhere, and stays open while focus is
// inside it, so its links are reachable by keyboard alone.
// A click pins it open until a second click, an outside
// click, or Escape puts it away.
//
// The panel is hoisted out of the bar to the end of the body
// at init: a backdrop-filter surface nested inside the bar,
// which carries its own backdrop-filter, gets no backdrop in
// some engines, so the panel stands as a top-level surface
// and is placed under the Tools button from the button's own
// rect each time it opens. For hover, the button, the bridge
// over the gap beneath it, and the panel are one region: the
// panel closes only once the pointer has left all three, and
// a short grace covers the travel between them.
(function () {
  var wrap = document.querySelector("[data-tools-menu]");
  if (!wrap) return;
  var btn = wrap.querySelector("[data-open-tools-menu]");
  var menu = wrap.querySelector(".ld-menu");
  if (!btn || !menu) return;
  document.body.appendChild(menu);
  var bridge = document.createElement("div");
  bridge.className = "ld-menu-bridge";
  bridge.hidden = true;
  document.body.appendChild(bridge);
  var pinned = false;
  var closeTimer = null;
  var CLOSE_GRACE = 280;
  var phone = window.matchMedia("(max-width: 560px)");

  // Places the open panel under the Tools button, moved left as
  // far as it must to stay inside the viewport, and caps its
  // height to the room below the bar so a short window scrolls
  // the panel instead of cutting it off (the sheet pins it by
  // rule at phone widths). Sizes the bridge over the gap between
  // the button and the panel's top edge.
  function place() {
    var wr = wrap.getBoundingClientRect();
    var br = btn.getBoundingClientRect();
    var vw = document.documentElement.clientWidth;
    var menuTop, menuLeft;
    if (phone.matches) {
      menu.style.top = "";
      menu.style.left = "";
      menuTop = 64;
      menuLeft = 8;
    } else {
      menuTop = wr.bottom + 14;
      menuLeft = Math.max(12, Math.min(wr.left - 14, vw - menu.offsetWidth - 12));
      menu.style.top = menuTop + "px";
      menu.style.left = menuLeft + "px";
    }
    menu.style.maxHeight = Math.max(160, window.innerHeight - menuTop - 12) + "px";
    var bLeft = Math.min(br.left, menuLeft);
    bridge.style.top = br.bottom + "px";
    bridge.style.left = bLeft + "px";
    bridge.style.width = (br.right - bLeft + 6) + "px";
    bridge.style.height = Math.max(0, menuTop - br.bottom) + "px";
  }
  function cancelClose() {
    if (closeTimer) { clearTimeout(closeTimer); closeTimer = null; }
  }
  function focusInside() {
    var a = document.activeElement;
    return !!a && (wrap.contains(a) || menu.contains(a));
  }
  function setOpen(v) {
    cancelClose();
    if (menu.hidden === !v) return;
    menu.hidden = !v;
    bridge.hidden = !v;
    if (v) place();
    btn.setAttribute("aria-expanded", v ? "true" : "false");
  }
  function isOpen() { return !menu.hidden; }
  // A click pins the panel open, a hover-opened one included;
  // a click on a pinned panel closes it.
  btn.addEventListener("click", function () {
    pinned = !(isOpen() && pinned);
    setOpen(pinned);
  });
  if (window.matchMedia("(hover: hover)").matches) {
    [btn, bridge, menu].forEach(function (el) {
      el.addEventListener("pointerenter", function () { setOpen(true); });
      el.addEventListener("pointerleave", function () {
        cancelClose();
        closeTimer = setTimeout(function () {
          closeTimer = null;
          if (!pinned && !focusInside()) setOpen(false);
        }, CLOSE_GRACE);
      });
    });
  }
  window.addEventListener("resize", function () { if (isOpen()) place(); });
  window.addEventListener("scroll", function () { if (isOpen()) place(); }, { passive: true });
  wrap.addEventListener("focusin", function () { setOpen(true); });
  menu.addEventListener("focusin", function () { setOpen(true); });
  function onFocusOut(e) {
    if (!pinned && !wrap.contains(e.relatedTarget) && !menu.contains(e.relatedTarget)) setOpen(false);
  }
  wrap.addEventListener("focusout", onFocusOut);
  menu.addEventListener("focusout", onFocusOut);
  document.addEventListener("click", function (e) {
    if (!wrap.contains(e.target) && !menu.contains(e.target) && !bridge.contains(e.target)) { pinned = false; setOpen(false); }
  });
  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape" && isOpen()) {
      pinned = false;
      setOpen(false);
      btn.focus();
    }
  });
})();

// Back to top: the button rides the floating cluster and only
// shows once the reader is deep enough to need it.
(function () {
  var btn = document.getElementById("ldTop");
  if (!btn) return;
  function sync() {
    btn.hidden = window.scrollY < 600;
  }
  window.addEventListener("scroll", sync, { passive: true });
  sync();
  btn.addEventListener("click", function () {
    window.scrollTo({ top: 0 });
  });
})();

// The liquid glass surface: the header bar gets a
// displacement map generated for its exact size, so the
// refraction layer in landing.css can bend the backdrop at
// its rim. The map is neutral in the interior; only the rim
// band shifts, strongest at the edge. Maps are regenerated
// when the bar changes size. If a map never lands, or the
// browser has no backdrop-filter url() support, the bar
// keeps its frost and rim light un-displaced.
//
// The Tools menu is not a liquid surface: its frost stands
// on the menu's own backdrop-filter alone, with no filter
// layer over it, so no filter machinery can take it down.
(function () {
  function liquid(el, fe, opts) {
    if (!el || !fe) return function () {};
    var lastW = 0, lastH = 0;
    function build() {
      var W = el.offsetWidth, H = el.offsetHeight;
      if (!W || !H || (W === lastW && H === lastH)) return;
      lastW = W; lastH = H;
      var scale = opts.scale || 1;
      var w = Math.max(2, Math.round(W * scale)), h = Math.max(2, Math.round(H * scale));
      var R = opts.radius * scale, RIM = opts.rim * scale, MAXOFF = opts.maxoff;
      var cv = document.createElement("canvas");
      cv.width = w; cv.height = h;
      var ctx = cv.getContext("2d");
      if (!ctx) return;
      var img = ctx.createImageData(w, h);
      var data = img.data;
      // Signed distance to the surface's border: negative inside.
      function sd(x, y) {
        var qx = Math.abs(x - w / 2) - (w / 2 - R);
        var qy = Math.abs(y - h / 2) - (h / 2 - R);
        var ax = Math.max(qx, 0), ay = Math.max(qy, 0);
        return Math.sqrt(ax * ax + ay * ay) + Math.min(Math.max(qx, qy), 0) - R;
      }
      var EPS = 1.25;
      for (var y = 0; y < h; y++) {
        for (var x = 0; x < w; x++) {
          var px = x + 0.5, py = y + 0.5;
          var depth = -sd(px, py); // px inside the shape
          var t = Math.max(0, 1 - depth / RIM);
          var s = t * t * (3 - 2 * t); // smoothstep falloff
          var gx = sd(px + EPS, py) - sd(px - EPS, py);
          var gy = sd(px, py + EPS) - sd(px, py - EPS);
          var gl = Math.sqrt(gx * gx + gy * gy) || 1;
          // The gradient points outward; push the sample outward.
          var ox = (gx / gl) * s * MAXOFF;
          var oy = (gy / gl) * s * MAXOFF;
          var i = (y * w + x) * 4;
          data[i] = Math.max(0, Math.min(255, 128 + ox * (127 / MAXOFF)));
          data[i + 1] = Math.max(0, Math.min(255, 128 + oy * (127 / MAXOFF)));
          data[i + 2] = 128;
          data[i + 3] = 255;
        }
      }
      ctx.putImageData(img, 0, 0);
      fe.setAttribute("href", cv.toDataURL());
      fe.setAttribute("width", W);
      fe.setAttribute("height", H);
    }
    return build;
  }

  var buildBar = liquid(document.querySelector(".ld-hbar"), document.getElementById("ld-liquid-map"),
    { radius: 0, rim: 16, maxoff: 9 });
  buildBar();
  var timer = null;
  window.addEventListener("resize", function () {
    if (timer) clearTimeout(timer);
    timer = setTimeout(buildBar, 150);
  });
})();

// Gallery: a film reel of short muted clips and stills. The focused
// slide is centred in the stage at full size, its neighbours
// smaller and dimmed on either side. The arrows step the reel,
// and so does a horizontal swipe on the stage or on the open
// modal's media; a click on a side slide focuses it, and a click on the
// focused slide opens it full size in the gallery modal, where
// the arrow keys step the reel behind the same clip. Only the
// clip in focus ever plays: stepping the reel, opening the
// modal, scrolling the gallery off screen or hiding the tab
// pauses everything else. Behind the focused slide, and behind
// the modal's media, an ambient layer runs a blurred copy of the
// same media, so its colours wash the panel around it. Without
// the script the reel is a
// plain sideways-scrolling row of posters; the script adds
// ld-gal-on and drives the track's transform instead.
(function () {
  var gal = document.querySelector("[data-gallery]");
  if (!gal) return;
  var stage = gal.querySelector(".ld-gal-stage");
  var track = gal.querySelector("[data-gal-track]");
  var slides = Array.prototype.slice.call(gal.querySelectorAll("[data-gal-slide]"));
  if (!stage || !track || !slides.length) return;
  var cap = gal.querySelector("[data-gal-cap]");
  var modal = document.getElementById("ldGalleryModal");
  var modalVid = modal ? modal.querySelector("[data-gal-modal-vid]") : null;
  var modalImg = modal ? modal.querySelector("[data-gal-modal-img]") : null;
  var modalCap = modal ? modal.querySelector("[data-gal-modal-cap]") : null;
  var amb = gal.querySelector("[data-gal-ambient]");
  var ambVid = amb ? amb.querySelector("[data-gal-amb-vid]") : null;
  var ambImg = amb ? amb.querySelector("[data-gal-amb-img]") : null;
  var mAmb = modal ? modal.querySelector("[data-gal-modal-ambient]") : null;
  var mAmbVid = mAmb ? mAmb.querySelector("[data-gal-mamb-vid]") : null;
  var mAmbImg = mAmb ? mAmb.querySelector("[data-gal-mamb-img]") : null;
  var ambSlide = -1;
  var cur = 0;
  var galVisible = true;
  var reduced = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  gal.classList.add("ld-gal-on");
  function vidOf(s) { return s.querySelector("[data-gal-vid]"); }
  function mediaOf(s) { return s.querySelector("[data-gal-vid], [data-gal-img]"); }
  // The ambient layer behind a slide (and behind the modal's media)
  // is a blurred copy of the slide's own media, so the media throws
  // its colours onto the panel around it. fillAmbient points a
  // layer's video or image at the slide's media and shapes the
  // layer to the media's aspect; driveAmbient keeps a layer's clip
  // playing in step with the clip it mirrors.
  function fillAmbient(box, vid, img, s) {
    if (!box || !vid || !img) return;
    var m = mediaOf(s);
    if (!m) return;
    if (m.getAttribute("width") && m.getAttribute("height")) {
      box.style.aspectRatio = m.getAttribute("width") + " / " + m.getAttribute("height");
    }
    var v = vidOf(s);
    if (v) {
      if (vid.getAttribute("src") !== v.getAttribute("src")) {
        vid.src = v.getAttribute("src");
        vid.poster = v.getAttribute("poster") || "";
      }
      vid.hidden = false;
      img.hidden = true;
    } else {
      var im = s.querySelector("[data-gal-img]");
      if (!im) return;
      if (img.getAttribute("src") !== im.getAttribute("src")) img.src = im.getAttribute("src");
      img.hidden = false;
      vid.hidden = true;
      if (!vid.paused) vid.pause();
    }
  }
  // Seeking a clip that has not buffered yet can kill the play()
  // the same call just asked for (Blink drops the promise when a
  // seek interrupts a load), so a seek waits for enough data;
  // the clip then starts at 0 and pullAmbient pulls it in step
  // once it is playing.
  function driveAmbient(vid, srcVid, on) {
    if (!vid || vid.hidden) return;
    if (on && srcVid) {
      if (vid.readyState >= 2 && Math.abs(vid.currentTime - srcVid.currentTime) > 1.5) {
        try { vid.currentTime = srcVid.currentTime; } catch (e) {}
      }
      tryPlay(vid);
    } else if (!vid.paused) vid.pause();
  }
  // Two decoders drift apart within seconds, and a clip whose
  // colours change (the schemes reel) would throw the wrong light;
  // the source clip's timeupdate pulls its ambient copy back in.
  // If the ambient copy stalled (a refused play, a seek that
  // starved the load), the same heartbeat restarts it: while its
  // source is playing, the ambient copy has to be playing too.
  function pullAmbient(vid, srcVid) {
    if (!vid || vid.hidden || !srcVid || srcVid.paused) return;
    if (vid.paused) {
      if (vid.readyState >= 2 && Math.abs(vid.currentTime - srcVid.currentTime) > 0.35) {
        try { vid.currentTime = srcVid.currentTime; } catch (e) {}
      }
      tryPlay(vid);
      return;
    }
    if (vid.readyState >= 2 && Math.abs(vid.currentTime - srcVid.currentTime) > 0.35) {
      try { vid.currentTime = srcVid.currentTime; } catch (e) {}
    }
  }
  function tryPlay(v) {
    if (!v || !v.paused) return;
    var p = v.play();
    if (p && p.catch) p.catch(function () {});
  }
  function syncPlay() {
    var modalOpen = !!(modal && !modal.hidden);
    slides.forEach(function (s, j) {
      var v = vidOf(s);
      if (!v) return;
      if (!reduced && galVisible && !document.hidden && !modalOpen && j === cur) tryPlay(v);
      else if (!v.paused) v.pause();
    });
    if (modalVid) {
      if (!reduced && !document.hidden && modalOpen && !modalVid.hidden) tryPlay(modalVid);
      else if (!modalVid.paused) modalVid.pause();
    }
    driveAmbient(ambVid, vidOf(slides[cur]), !reduced && galVisible && !document.hidden && !modalOpen);
    driveAmbient(mAmbVid, modalVid, !reduced && !document.hidden && modalOpen && modalVid && !modalVid.hidden);
  }
  function captionOf(i) {
    var c = slides[i].querySelector("figcaption");
    return c ? c.textContent : "";
  }
  function fillModal() {
    var vid = vidOf(slides[cur]);
    var img = slides[cur].querySelector("[data-gal-img]");
    if (vid) {
      if (modalVid.getAttribute("src") !== vid.getAttribute("src")) {
        modalVid.src = vid.getAttribute("src");
        modalVid.poster = vid.getAttribute("data-full-poster") || vid.getAttribute("poster") || "";
      }
      modalVid.setAttribute("aria-label", vid.getAttribute("aria-label") || "");
      modalVid.hidden = false;
      if (modalImg) modalImg.hidden = true;
    } else if (img && modalImg) {
      modalImg.src = img.getAttribute("data-full") || img.getAttribute("src");
      modalImg.alt = img.getAttribute("alt") || "";
      modalImg.hidden = false;
      modalVid.hidden = true;
      if (!modalVid.paused) modalVid.pause();
    }
    modalCap.textContent = captionOf(cur);
    fillAmbient(mAmb, mAmbVid, mAmbImg, slides[cur]);
    if (mAmb) mAmb.classList.add("is-on");
  }
  function centerX() {
    var s = slides[cur];
    return stage.clientWidth / 2 - s.offsetLeft - s.offsetWidth / 2;
  }
  function focus(i) {
    cur = ((i % slides.length) + slides.length) % slides.length;
    slides.forEach(function (s, j) { s.classList.toggle("is-active", j === cur); });
    track.style.transform = "translateX(" + centerX() + "px)";
    if (cap) cap.textContent = captionOf(cur);
    if (ambSlide !== cur) {
      ambSlide = cur;
      fillAmbient(amb, ambVid, ambImg, slides[cur]);
      if (amb) { amb.classList.remove("is-on"); void amb.offsetWidth; amb.classList.add("is-on"); }
    }
    if (modal && !modal.hidden) fillModal();
    syncPlay();
  }
  function openModal() {
    if (!modal) return;
    fillModal();
    modal.hidden = false;
    document.body.style.overflow = "hidden";
    syncPlay();
  }
  function closeModal() {
    if (!modal) return;
    modal.hidden = true;
    document.body.style.overflow = "";
    syncPlay();
  }
  gal.querySelector("[data-gal-prev]").addEventListener("click", function () { focus(cur - 1); });
  gal.querySelector("[data-gal-next]").addEventListener("click", function () { focus(cur + 1); });
  slides.forEach(function (s, j) {
    var m = mediaOf(s);
    if (!m) return;
    m.addEventListener("click", function () {
      if (j === cur) openModal(); else focus(j);
    });
  });
  slides.forEach(function (s) {
    var v = vidOf(s);
    if (!v) return;
    v.addEventListener("timeupdate", function () {
      if (slides[cur] === s) pullAmbient(ambVid, v);
    });
  });
  if (modalVid) modalVid.addEventListener("timeupdate", function () { pullAmbient(mAmbVid, modalVid); });
  // A play() asked for while a clip is still fetching its source
  // can be refused (Blink), and the refusal is silent, so when a
  // clip has enough data to play, retry the whole sync: the
  // ambient copies and the modal clip cannot stay paused after a
  // single refused attempt.
  [ambVid, mAmbVid, modalVid].forEach(function (v) {
    if (!v) return;
    v.addEventListener("canplay", syncPlay);
  });
  // Swipe: a horizontal drag steps the reel through the same
  // focus() the arrows use. On the stage the track follows the
  // pointer and the release either steps one slide or settles
  // back; the click a drag ends with is swallowed so it cannot
  // also focus or open the slide it landed on. Vertical pans
  // stay with the page: the stage's touch-action hands them to
  // the browser, which cancels the pointer, and a mostly
  // vertical mouse drag simply never turns live.
  var drag = null;
  var swallowClick = false;
  function swipeMove(e) {
    if (!drag || e.pointerId !== drag.id) return;
    var dx = e.clientX - drag.x;
    var dy = e.clientY - drag.y;
    if (!drag.live) {
      if (Math.abs(dy) > Math.abs(dx)) { swipeAbort(); return; }
      if (Math.abs(dx) < 8) return;
      drag.live = true;
      gal.classList.add("ld-gal-drag");
    }
    if (drag.follow) track.style.transform = "translateX(" + (centerX() + dx) + "px)";
  }
  function swipeEnd(e) {
    if (!drag || e.pointerId !== drag.id) return;
    var dx = e.clientX - drag.x;
    var live = drag.live;
    swipeAbort();
    if (!live) return;
    swallowClick = true;
    setTimeout(function () { swallowClick = false; }, 250);
    if (dx <= -56) focus(cur + 1);
    else if (dx >= 56) focus(cur - 1);
    else focus(cur);
  }
  function swipeAbort() {
    if (!drag) return;
    var follow = drag.follow;
    drag = null;
    gal.classList.remove("ld-gal-drag");
    window.removeEventListener("pointermove", swipeMove);
    window.removeEventListener("pointerup", swipeEnd);
    window.removeEventListener("pointercancel", swipeAbort);
    if (follow) focus(cur);
  }
  function addSwipe(el, follow) {
    if (!el) return;
    el.addEventListener("dragstart", function (e) { e.preventDefault(); });
    el.addEventListener("click", function (e) {
      if (!swallowClick) return;
      swallowClick = false;
      e.stopPropagation();
      e.preventDefault();
    }, true);
    el.addEventListener("pointerdown", function (e) {
      if (drag || e.isPrimary === false) return;
      if (e.pointerType === "mouse" && e.button !== 0) return;
      drag = { id: e.pointerId, x: e.clientX, y: e.clientY, live: false, follow: follow };
      window.addEventListener("pointermove", swipeMove);
      window.addEventListener("pointerup", swipeEnd);
      window.addEventListener("pointercancel", swipeAbort);
    });
  }
  addSwipe(stage, true);
  if (modal) addSwipe(modal.querySelector(".ld-gal-card"), false);
  if ("IntersectionObserver" in window) {
    new IntersectionObserver(function (entries) {
      galVisible = entries[0].isIntersecting;
      syncPlay();
    }, { threshold: 0.1 }).observe(gal);
  }
  document.addEventListener("visibilitychange", syncPlay);
  if (modal) {
    modal.querySelectorAll("[data-gal-close]").forEach(function (el) {
      el.addEventListener("click", closeModal);
    });
    modal.querySelector("[data-gal-mprev]").addEventListener("click", function () { focus(cur - 1); });
    modal.querySelector("[data-gal-mnext]").addEventListener("click", function () { focus(cur + 1); });
    document.addEventListener("keydown", function (e) {
      if (modal.hidden) return;
      if (e.key === "Escape") closeModal();
      if (e.key === "ArrowLeft") focus(cur - 1);
      if (e.key === "ArrowRight") focus(cur + 1);
    });
  }
  var resizeTimer = null;
  window.addEventListener("resize", function () {
    if (resizeTimer) clearTimeout(resizeTimer);
    resizeTimer = setTimeout(function () { focus(cur); }, 120);
  });
  focus(0);
})();

