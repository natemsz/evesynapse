/* mapgl.js -- draws the map (map.js) with WebGL.
 *
 * MapGL(canvas, lost) gives a pen that takes the canvas 2D calls the
 * map makes. The map draws the same way whichever it holds, so every
 * layer is written once and both show the same things. done ends a
 * frame, and may ask for one more (again).
 *
 * Each circle, ring, line, box, name or picture is one instance of a
 * quad. They collect in the order they were drawn and go to the
 * graphics chip together (flush). A path that is drawn again, the flat
 * map's gates, stays on the chip and only its place and look are sent.
 *
 * The pen knows the calls the map uses, no more. null when WebGL would
 * be slow or is missing: the map then keeps its canvas.
 *
 * With bodies, for the map of a solar system (systemmap.js), it also
 * draws planets and suns, which a canvas cannot: ball and sun.
 */
(() => {
  'use strict';
  const DISC = 0, RING = 1, LINE = 2, PIC = 3, GLASS = 4, BOX = 5, BALL = 6, SUN = 7; // GLASS: a disc filled from a picture
  const SOLID = 8, EDGE = 16; // a shape in two parts, see shape()
  const SIZE = 12, ATLAS = 2048, PAD = 2, TAU = Math.PI * 2, REST = 120; // ms a name keeps its size before it is painted at it

  // geo is where: a circle's middle and radius, a line's ends, a picture's
  // corners, a box's middle and half sizes. how is a dash (on, off, start,
  // round ends) or a place in the picture sheet. more is half a line's width
  // or a box's turn. A kept path takes its look from the uniforms instead.
  const VERTEX = `#version 300 es
    precision highp float;
    layout(location=0) in vec4 geo;
    layout(location=1) in vec4 how;
    layout(location=2) in vec2 place;
    layout(location=3) in vec4 ink;
    layout(location=4) in float more;
    uniform vec2 view;
    uniform vec3 move;
    uniform bool kept;
    uniform vec4 keptInk, keptHow;
    uniform vec2 keptMore;
    out vec2 at;
    flat out vec4 g, h, color;
    flat out float m;
    flat out int kind;
    void main() {
      vec2 c = vec2(gl_VertexID & 1, gl_VertexID >> 1) * 2. - 1., p;
      kind = int(place.y);
      int k = kind & 7;
      g = geo; h = how; m = more; color = ink;
      float z = place.x;
      if (kept) {
        g = geo * move.x;
        g.xy += move.yz;
        if (k == ${LINE}) g.zw += move.yz;
        h = vec4(keptHow.xy, how.z * move.x, keptHow.w); m = keptMore.x; color = keptInk;
        z = keptMore.y + float(gl_InstanceID);
      }
      if (k == ${LINE}) {
        vec2 along = g.zw - g.xy;
        float len = length(along);
        along = len > 0. ? along / len : vec2(1, 0);
        at = vec2(c.x * (len * .5 + m + 1.) + len * .5, c.y * (m + 1.));
        p = g.xy + along * at.x + vec2(-along.y, along.x) * at.y;
        g.z = len;
      } else if (k == ${PIC}) {
        at = c * .5 + .5;
        p = mix(g.xy, g.zw, at);
      } else if (k == ${BOX}) {
        at = c * (g.zw + 1.);
        p = g.xy + mat2(cos(m), sin(m), -sin(m), cos(m)) * at;
      } else {
        at = c * (g.z + m + 1.);
        p = g.xy + at;
      }
      gl_Position = vec4(p.x / view.x * 2. - 1., 1. - p.y / view.y * 2., 1. - z * ${2 ** -20}, 1);
    }`;
  // cover is how much of a pixel something d from its middle and w wide
  // each way takes up, right for lines thinner than a pixel too.
  const FRAGMENT = bodies => `#version 300 es
    precision highp float;
    in vec2 at;
    flat in vec4 g, h, color;
    flat in float m;
    flat in int kind;
    uniform sampler2D sheet;
    out vec4 o;
    float cover(float d, float w) { return clamp(w - d + .5, 0., 1.) - clamp(-w - d + .5, 0., 1.); }
    float dash(float s) {
      float p = mod(s, h.x + h.y);
      return p < h.x ? clamp(min(p, h.x - p) + .5, 0., 1.) : clamp(.5 - min(p - h.x, h.x + h.y - p), 0., 1.);
    }
    ${bodies ? BODIES : ''}
    void main() {
      int k = kind & 7;
      float a;
      vec4 c = color;
      if (k == ${LINE}) {
        a = h.w > 0. ? cover(length(vec2(max(0., max(-at.x, at.x - g.z)), at.y)), m)
                     : cover(abs(at.y), m) * cover(abs(at.x - g.z * .5), g.z * .5);
        if (h.x > 0.) a *= dash(h.z + at.x);
      } else if (k == ${RING}) {
        a = cover(abs(length(at) - g.z), m);
        if (h.x > 0.) a *= dash(mod(atan(at.y, at.x) + ${TAU}, ${TAU}) * g.z);
      } else if (k == ${BOX}) {
        a = cover(abs(at.x), g.z) * cover(abs(at.y), g.w);
      } else if (k == ${PIC}) {
        a = 1.;
        c = texture(sheet, mix(h.xy, h.zw, at)) * color.a;
        ${bodies ? `} else if (k == ${BALL}) { c = ball(); a = 1.; } else if (k == ${SUN}) { c = sun(); a = 1.;` : ''}
      } else {
        // A soft edge gives a dot more light than its size, a small one most,
        // so it stands a little further in: the far ones on a 3D map stay faint.
        a = clamp(sqrt(max(0., g.z * g.z - 1. / 12.)) - length(at) + .5, 0., 1.);
        if (k == ${GLASS}) c = texture(sheet, mix(h.xy, h.zw, at / g.z * .5 + .5)) * color.a;
      }
      if (a <= 0. || (kind & ${SOLID}) > 0 && a < .999 || (kind & ${EDGE}) > 0 && a >= .999) discard;
      o = c * a;
    }`;

  // Planets in the colors and with the marks of the game's own art, lit by
  // their sun, and the sun. The marks come in with size: a planet of a few
  // pixels is its color (ink), light and shadow. For a ball how is the light
  // (its angle on the screen and how far it comes from the front) and the
  // view (yaw, pitch); the kind and a seed are in g.w.
  const BODIES = `
    const vec3 LOW[9] = vec3[9](vec3(.13,.29,.45), vec3(.50,.68,.76), vec3(.52,.45,.34), vec3(.05,.17,.38), vec3(.10,.06,.05), vec3(.42,.24,.09), vec3(.22,.31,.37), vec3(.02,.05,.08), vec3(.15,.12,.12));
    const vec3 HIGH[9] = vec3[9](vec3(.36,.46,.22), vec3(.86,.94,.97), vec3(.86,.78,.62), vec3(.16,.42,.70), vec3(.30,.14,.09), vec3(.82,.56,.27), vec3(.58,.68,.73), vec3(.06,.16,.23), vec3(.36,.29,.27));
    float grain(vec3 p) { p = fract(p * .3183099 + .1) * 17.; return fract(p.x * p.y * p.z * (p.x + p.y + p.z)); }
    float noise(vec3 p) {
      vec3 i = floor(p), f = fract(p); f = f * f * (3. - 2. * f);
      return mix(mix(mix(grain(i), grain(i + vec3(1,0,0)), f.x), mix(grain(i + vec3(0,1,0)), grain(i + vec3(1,1,0)), f.x), f.y),
                 mix(mix(grain(i + vec3(0,0,1)), grain(i + vec3(1,0,1)), f.x), mix(grain(i + vec3(0,1,1)), grain(i + vec3(1,1,1)), f.x), f.y), f.z);
    }
    float cloud(vec3 p) { return noise(p) * .55 + noise(p * 2.1 + 3.) * .28 + noise(p * 4.3 + 7.) * .17; }
    // From the screen to the body's own axes: the way back through place().
    vec3 turned(vec3 v, float yaw, float pitch) {
      float s = sin(pitch), c = cos(pitch), y = v.y * s - v.z * c;
      return vec3(v.x * cos(yaw) + y * sin(yaw), v.y * c + v.z * s, y * cos(yaw) - v.x * sin(yaw));
    }
    float vein(float v, float w) { return 1. - smoothstep(0., w, abs(v - .5)); }
    // The ground at p, and in a what shines by itself.
    vec4 ground(int type, vec3 p, float seed) {
      vec3 q = p + seed * 19.;
      float a = cloud(q * 1.9), b = cloud(q * 3.6 + a * 2.), glow = 0.;
      vec3 low = LOW[type], high = HIGH[type], c = mix(low, high, b);
      if (type == 0) { // sea and land under clouds, with ice at the poles
        c = mix(mix(low, high, smoothstep(.47, .53, a)), vec3(.9), max(smoothstep(.56, .74, b) * .75, smoothstep(.76, .88, abs(p.y))));
      } else if (type == 1) c = mix(c, low * .7, vein(a, .03) * .8); // cracks
      else if (type == 2) c = mix(low, high, .5 + .5 * sin(p.y * 12. + (a - .5) * 2.5)); // bands
      else if (type == 3) c = mix(c, vec3(.85), smoothstep(.58, .8, b) * .6); // sea and thin cloud
      else if (type == 4) { glow = vein(b, .07) * smoothstep(.36, .56, a); c = mix(c, vec3(1., .47, .10), glow); }
      else if (type == 6) c = mix(low, high, cloud(vec3(q.x, q.y * 2.6, q.z) * 2. + a * 3.)) ; // winds
      else if (type == 7) { glow = smoothstep(.50, .64, b); c = mix(c, vec3(.16, .78, 1.), glow); }
      else if (type == 8) { glow = vein(b, .035); c = mix(c, vec3(.95, .22, .10), glow); }
      return vec4(c, glow);
    }
    vec4 ball() {
      int type = int(g.w);
      float seed = fract(g.w), r = g.z, l = length(at);
      if (type == 8) r *= 1. - .22 * smoothstep(.52, .62, noise(vec3(at / max(l, 1e-3) * 2.3, seed * 19.))); // its broken edge
      vec3 light = vec3(vec2(cos(h.x), sin(h.x)) * sqrt(max(0., 1. - h.y * h.y)), h.y), mean = color.rgb / max(color.a, 1e-3);
      vec2 e = vec2(at.x, -at.y) / g.z;
      vec3 n = vec3(e, sqrt(max(0., 1. - dot(e, e))));
      float fine = smoothstep(6., 18., g.z), day = smoothstep(-.3, .65, dot(n, light));
      vec4 s = ground(type, turned(n, h.z, h.w), seed);
      vec3 c = mix(mean, s.rgb, fine) * mix(mix(.34, .10, fine), 1.12, day) * (.7 + .3 * n.z);
      c = mix(c, s.rgb, s.a * fine * .8);
      float air = type == 4 || type >= 7 ? 0. : 1.;
      c += vec3(.55, .75, 1.) * pow(1. - n.z, 3.) * day * mix(.15, .55, air * fine);
      float body = clamp(r - l + .5, 0., 1.), haze = air * fine * (1. - body) * exp(-max(0., l - r) / (r * .045)) * .55 * smoothstep(-.1, .7, dot(normalize(vec3(e, .001)), light));
      return vec4(c * body + vec3(.55, .75, 1.) * haze, body + haze * .6) * color.a;
    }
    // h.x is 1 for the disc and 0 for the light around it.
    vec4 sun() {
      float r = g.z, l = length(at), body = clamp(r - l + .5, 0., 1.);
      vec3 tint = color.rgb / max(color.a, 1e-3);
      if (h.x > 0.) {
        vec2 e = vec2(at.x, -at.y) / r;
        float z = sqrt(max(0., 1. - dot(e, e))), fine = smoothstep(8., 24., r), b = cloud(turned(vec3(e, z), h.y, h.z) * 6.);
        vec3 c = mix(mix(tint, vec3(1), .25 + .5 * z * z), tint * (.55 + .9 * b) + .25 * smoothstep(.55, .75, b), fine * .8);
        return vec4(min(mix(c, mix(tint, vec3(1), .7), pow(1. - z, 2.) * fine), 1.), 1) * body * color.a;
      }
      float out_ = max(0., l - r) / r, end = 1. - smoothstep(.55, 1., l / (r + m)), rays = .7 + .6 * noise(vec3(at / max(l, 1e-3) * 5., g.w * 19.));
      float a = (exp(-out_ * 5.) * .6 + exp(-out_ * 1.1) * .22 * rays) * end;
      return vec4(mix(tint, vec3(1), .35 * exp(-out_ * 6.)), 1) * a * color.a;
    }`;

  // A path keeps its circles, lines and boxes apart, as they are drawn apart.
  class Path {
    constructor() { this.times = 0; this.reset(); }
    reset() { this.circles = []; this.lines = []; this.boxes = []; this.x = null; this.start = 0; }
    moveTo(x, y) { this.x = this.x0 = x; this.y = this.y0 = y; this.len = 0; this.start = this.lines.length; }
    lineTo(x, y) {
      if (this.x === null) { this.moveTo(x, y); return; }
      this.lines.push(this.x, this.y, x, y, this.len);
      this.len += Math.hypot(x - this.x, y - this.y); this.x = x; this.y = y;
    }
    closePath() {
      this.lineTo(this.x0, this.y0);
      const l = this.lines, s = this.start;
      if (l.length - s === 20) this.boxes.push((l[s] + l[s + 10]) / 2, (l[s + 1] + l[s + 11]) / 2, Math.hypot(l[s + 2] - l[s], l[s + 3] - l[s + 1]) / 2, Math.hypot(l[s + 7] - l[s + 5], l[s + 8] - l[s + 6]) / 2, Math.atan2(l[s + 3] - l[s + 1], l[s + 2] - l[s]));
    }
    rect(x, y, w, h) { this.moveTo(x, y); this.lineTo(x + w, y); this.lineTo(x + w, y + h); this.lineTo(x, y + h); this.closePath(); }
    arc(x, y, r, from, to) {
      if (to - from >= TAU - 1e-6) { this.circles.push(x, y, r); this.x = null; } else this.ellipse(x, y, r, r, 0, from, to);
    }
    ellipse(x, y, rx, ry, turn, from, to) {
      const n = Math.ceil(96 * (to - from) / TAU);
      for (let i = 0; i <= n; i++) { const a = from + (to - from) * i / n, at = [x + Math.cos(a) * rx, y + Math.sin(a) * ry]; if (i) this.lineTo(...at); else this.moveTo(...at); }
    }
    quadraticCurveTo(cx, cy, x, y) {
      const x0 = this.x, y0 = this.y;
      for (let i = 1; i <= 24; i++) { const t = i / 24, u = 1 - t; this.lineTo(u * u * x0 + 2 * u * t * cx + t * t * x, u * u * y0 + 2 * u * t * cy + t * t * y); }
    }
  }

  const STATE = { globalAlpha: 1, globalCompositeOperation: 'source-over', fillStyle: '#000', strokeStyle: '#000', lineWidth: 1, lineCap: 'butt', lineJoin: 'miter', font: '10px sans-serif', textAlign: 'start', textBaseline: 'alphabetic', dash: [], k: 1, dx: 0, dy: 0 };

  window.MapGL = (canvas, lost, again, bodies) => {
    const gl = canvas.getContext('webgl2', { alpha: true, antialias: false, depth: true, powerPreference: 'default', failIfMajorPerformanceCaveat: true });
    if (!gl) return null;
    const free = () => gl.getExtension('WEBGL_lose_context')?.loseContext();
    // A chip played by the processor is several times slower than the canvas.
    const chip = gl.getParameter(gl.getExtension('WEBGL_debug_renderer_info')?.UNMASKED_RENDERER_WEBGL ?? gl.RENDERER);
    if (/swiftshader|llvmpipe|softpipe|basic render/i.test(chip)) { free(); return null; }
    const program = gl.createProgram();
    for (const [type, text] of [[gl.VERTEX_SHADER, VERTEX], [gl.FRAGMENT_SHADER, FRAGMENT(bodies)]]) { const s = gl.createShader(type); gl.shaderSource(s, text); gl.compileShader(s); gl.attachShader(program, s); }
    gl.linkProgram(program);
    if (!gl.getProgramParameter(program, gl.LINK_STATUS)) { free(); return null; }
    gl.useProgram(program);
    const u = {}; for (const n of ['view', 'move', 'kept', 'keptInk', 'keptHow', 'keptMore']) u[n] = gl.getUniformLocation(program, n);

    const layout = buffer => {
      const vao = gl.createVertexArray(); gl.bindVertexArray(vao); gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
      [[4, 0], [4, 16], [2, 32], [4, 40, gl.UNSIGNED_BYTE], [1, 44]].forEach(([n, off, type = gl.FLOAT], i) => { gl.enableVertexAttribArray(i); gl.vertexAttribPointer(i, n, type, type !== gl.FLOAT, SIZE * 4, off); gl.vertexAttribDivisor(i, 1); });
      return vao;
    };
    const buffer = gl.createBuffer(), vao = layout(buffer);
    let data = new Float32Array(SIZE * 4096), inks = new Uint32Array(data.buffer), n = 0, z = 1;
    const texture = () => { const t = gl.createTexture(); gl.bindTexture(gl.TEXTURE_2D, t); for (const [k, v] of [[gl.TEXTURE_MIN_FILTER, gl.LINEAR], [gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE], [gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE]]) gl.texParameteri(gl.TEXTURE_2D, k, v); return t; };

    // The sheet holds every name and small picture in use. Full, it starts over.
    const sheet = document.createElement('canvas'), ctx = sheet.getContext('2d', { willReadFrequently: true }); sheet.width = sheet.height = ATLAS;
    const sheetTexture = texture(); gl.texStorage2D(gl.TEXTURE_2D, 1, gl.RGBA8, ATLAS, ATLAS);
    let placed = new Map(), pictures = new WeakMap(), round = 0, fresh = [], cx = 0, cy = 0, ch = 0;
    // For names that change size: each one's newest picture at any size, when
    // each size was first asked for, and how this frame got on.
    let newest = new Map(), asked = new Map(), last = 0, sharpened = 0, rough = false, timer = 0;
    const big = []; // the last few large pictures, each with a texture of its own

    gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL, true);
    gl.enable(gl.BLEND); gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA);
    gl.enable(gl.DEPTH_TEST); gl.depthFunc(gl.LESS);

    function flush() {
      for (const [x, y, w, h] of fresh) gl.texSubImage2D(gl.TEXTURE_2D, 0, x, y, gl.RGBA, gl.UNSIGNED_BYTE, ctx.getImageData(x, y, w, h));
      fresh = [];
      if (!n) return;
      gl.bindVertexArray(vao); gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
      gl.bufferData(gl.ARRAY_BUFFER, data, gl.STREAM_DRAW, 0, n * SIZE);
      gl.drawArraysInstanced(gl.TRIANGLE_STRIP, 0, 4, n);
      n = 0;
    }
    // room: a free place on the sheet, w by h.
    function room(w, h) {
      if (cx + w > ATLAS) { cx = 0; cy += ch; ch = 0; }
      if (cy + h > ATLAS) { flush(); placed = new Map(); newest = new Map(); asked.clear(); round++; cx = cy = ch = 0; ctx.setTransform(1, 0, 0, 1, 0, 0); ctx.clearRect(0, 0, ATLAS, ATLAS); }
      const at = [cx, cy, w, h]; cx += w; ch = Math.max(ch, h); fresh.push(at);
      return at;
    }
    const uv = ([x, y, w, h]) => [x / ATLAS, y / ATLAS, (x + w) / ATLAS, (y + h) / ATLAS];

    // Colors as the chip takes them: four bytes, already multiplied by alpha.
    const known = new Map();
    function rgba(style) {
      let c = known.get(style);
      if (!c) {
        const p = document.createElement('canvas').getContext('2d', { willReadFrequently: true }); p.fillStyle = style;
        const m = /^#(..)(..)(..)$/.exec(p.fillStyle) || /^rgba\((\d+), (\d+), (\d+), ([\d.]+)\)$/.exec(p.fillStyle);
        if (m) c = m[4] === undefined ? [1, 2, 3].map(i => parseInt(m[i], 16)).concat(1) : [+m[1], +m[2], +m[3], +m[4]];
        else { p.fillRect(0, 0, 1, 1); const d = p.getImageData(0, 0, 1, 1).data; c = [d[0], d[1], d[2], d[3] / 255]; }
        if (known.size > 4000) known.clear();
        known.set(style, c);
      }
      return c;
    }
    function ink(style, alpha) { const [r, g, b, a] = rgba(style), k = a * alpha; return (Math.round(k * 255) << 24 | Math.round(b * k) << 16 | Math.round(g * k) << 8 | Math.round(r * k)) >>> 0; }

    function put(kind, a, b, c, d, e, f, g, h, color, more, depth) {
      if ((n + 1) * SIZE > data.length) { const wide = new Float32Array(data.length * 2); wide.set(data); data = wide; inks = new Uint32Array(data.buffer); }
      const o = n++ * SIZE;
      data[o] = a; data[o + 1] = b; data[o + 2] = c; data[o + 3] = d; data[o + 4] = e; data[o + 5] = f; data[o + 6] = g; data[o + 7] = h;
      data[o + 8] = depth ?? z++; data[o + 9] = kind; inks[o + 10] = color; data[o + 11] = more;
    }

    // A font's size, and the font without it.
    const fonts = new Map(), sized = font => fonts.get(font) || fonts.set(font, [parseFloat(/([\d.]+)px/.exec(font)[1]), font.replace(/[\d.]+px/, '')]).get(font);

    const pen = {
      ...STATE, path: new Path(), saved: [], smooth: false,
      newPath: () => new Path(),
      save() { const s = {}; for (const k in STATE) s[k] = this[k]; this.saved.push(s); },
      restore() { Object.assign(this, this.saved.pop()); },
      setTransform(a, b, c, d, e, f) { this.k = a; this.dx = e; this.dy = f; },
      setLineDash(d) { this.dash = d; },
      beginPath() { this.path.reset(); },
      createRadialGradient(...at) { const g = { at, stops: [], addColorStop: (t, c) => g.stops.push([t, c]) }; return g; },
      measureText(t) { ctx.font = this.font; return ctx.measureText(t); },
      clearRect() {
        n = 0; z = 1; this.saved.length = 0; sharpened = 0; rough = false;
        gl.viewport(0, 0, canvas.width, canvas.height); gl.uniform2f(u.view, canvas.width, canvas.height); gl.clear(gl.COLOR_BUFFER_BIT | gl.DEPTH_BUFFER_BIT);
      },
      blend() { const add = this.globalCompositeOperation === 'lighter'; if (add !== this.adds) { flush(); this.adds = add; gl.blendFunc(gl.ONE, add ? gl.ONE : gl.ONE_MINUS_SRC_ALPHA); } },

      // shape draws a path's circles, boxes and lines. Where a see-through
      // path covers itself it must not get stronger: those go in one depth,
      // where the first to land wins, their solid parts before their edges.
      // Thin lines get square ends instead: with round ones, each gate at a
      // system would light the same spot again.
      shape(path, stroke) {
        this.blend();
        const style = stroke ? this.strokeStyle : this.fillStyle, { k, dx, dy, dash } = this, { circles, lines, boxes } = path;
        const half = this.lineWidth * k / 2, [on, off] = dash.length ? [dash[0] * k, dash[1] * k] : [0, 0], color = style.stops ? 0 : ink(style, this.globalAlpha), cap = +(this.lineCap === 'round' && (half > 1 || color >>> 24 === 255));
        if (path !== this.path && ++path.times > 1 && stroke && !circles.length) return this.keep(path, color, on, off, cap, half);
        if (style.stops) { for (let i = 0; i < circles.length; i += 3) this.glass(style, circles[i] * k + dx, circles[i + 1] * k + dy, circles[i + 2] * k); return; }
        const many = circles.length / 3 + (stroke ? lines.length / 5 : boxes.length / 5) > 1;
        const parts = many && color >>> 24 < 255 && (!stroke || half > 1) ? [SOLID, EDGE] : [0], depth = parts.length > 1 ? z++ : undefined, joined = parts.length > 1 ? 1 : cap;
        for (const part of parts) {
          for (let i = 0; i < circles.length; i += 3) put((stroke ? RING : DISC) + part, circles[i] * k + dx, circles[i + 1] * k + dy, circles[i + 2] * k, 0, on, off, 0, 0, color, stroke ? half : 0, depth);
          if (stroke) for (let i = 0; i < lines.length; i += 5) put(LINE + part, lines[i] * k + dx, lines[i + 1] * k + dy, lines[i + 2] * k + dx, lines[i + 3] * k + dy, on, off, lines[i + 4] * k, joined, color, half, depth);
          else for (let i = 0; i < boxes.length; i += 5) put(BOX + part, boxes[i] * k + dx, boxes[i + 1] * k + dy, boxes[i + 2] * k, boxes[i + 3] * k, 0, 0, 0, 0, color, boxes[i + 4], depth);
        }
      },
      keep(path, color, on, off, cap, half) {
        flush();
        if (!path.vao) {
          const l = path.lines, own = new Float32Array(l.length / 5 * SIZE);
          for (let i = 0, o = 0; i < l.length; i += 5, o += SIZE) { own.set([l[i], l[i + 1], l[i + 2], l[i + 3]], o); own[o + 6] = l[i + 4]; own[o + 9] = LINE; }
          const b = gl.createBuffer(); path.vao = layout(b); gl.bufferData(gl.ARRAY_BUFFER, own, gl.STATIC_DRAW); path.count = l.length / 5;
        }
        gl.bindVertexArray(path.vao);
        gl.uniform1i(u.kept, 1); gl.uniform3f(u.move, this.k, this.dx, this.dy); gl.uniform4f(u.keptHow, on, off, 0, cap); gl.uniform2f(u.keptMore, half, z);
        gl.uniform4f(u.keptInk, (color & 255) / 255, (color >>> 8 & 255) / 255, (color >>> 16 & 255) / 255, (color >>> 24) / 255);
        gl.drawArraysInstanced(gl.TRIANGLE_STRIP, 0, 4, path.count); gl.uniform1i(u.kept, 0); z += path.count;
      },
      stroke(path) { this.shape(path || this.path, true); },
      fill(path) { this.shape(path || this.path, false); },
      fillRect(x, y, w, h) { this.blend(); const { k, dx, dy } = this; put(BOX, (x + w / 2) * k + dx, (y + h / 2) * k + dy, w * k / 2, h * k / 2, 0, 0, 0, 0, ink(this.fillStyle, this.globalAlpha), 0); },
      // A gradient is painted once, on a small square, and stretched.
      glass({ at: [x0, y0, r0, x1, y1, r1], stops }, x, y, r) {
        const S = 128, key = 'glass' + [(x0 - x1) / r1, (y0 - y1) / r1, r0 / r1].map(v => v.toFixed(3)) + stops;
        let p = placed.get(key);
        if (!p) {
          const [ax, ay] = room(S, S), h = S / 2, g = ctx.createRadialGradient(ax + h + (x0 - x1) / r1 * h, ay + h + (y0 - y1) / r1 * h, r0 / r1 * h, ax + h, ay + h, h);
          stops.forEach(s => g.addColorStop(...s)); ctx.setTransform(1, 0, 0, 1, 0, 0); ctx.fillStyle = g; ctx.fillRect(ax, ay, S, S);
          placed.set(key, p = uv([ax + 0.5, ay + 0.5, S - 1, S - 1]));
        }
        put(GLASS, x, y, r, 0, ...p, ink('#fff', this.globalAlpha), 0);
      },

      // A name is painted once and kept. One that changes size, as many do in
      // a zoom, has its picture stretched, and is painted again when the size
      // has settled, a few a frame: sending the chip every name at every size
      // is what a phone cannot do in time.
      text(t, x, y, stroke) {
        this.blend();
        const { k, font, textBaseline } = this, [size, face] = sized(font), style = stroke ? this.strokeStyle : this.fillStyle, wide = stroke ? this.lineWidth : 0, name = [face, k, style, wide, textBaseline, t].join('|'), key = size + name;
        let p = placed.get(key);
        if (!p && (p = newest.get(name))) {
          const now = performance.now();
          if (!asked.has(key)) asked.set(key, last = now);
          if (now - asked.get(key) > REST && sharpened < 16) { sharpened++; p = null; } else rough = true;
        }
        if (!p) {
          ctx.font = font; const w = ctx.measureText(t).width, up = Math.ceil((size * 1.1 + wide) * k) + PAD, left = Math.ceil(wide * k) + PAD;
          const [ax, ay, aw, ah] = room(Math.ceil(w * k) + left * 2, up * 2);
          ctx.setTransform(k, 0, 0, k, ax + left, ay + up); ctx.textBaseline = textBaseline; ctx.textAlign = 'left'; ctx.lineJoin = this.lineJoin;
          if (stroke) { ctx.lineWidth = wide; ctx.strokeStyle = style; ctx.strokeText(t, 0, 0); } else { ctx.fillStyle = style; ctx.fillText(t, 0, 0); }
          placed.set(key, p = { px: size, w, left, up, size: [aw, ah], uv: uv([ax, ay, aw, ah]) }); newest.set(name, p);
        }
        // On whole pixels, as canvas text is, names stay sharp. One that is
        // stretched, or turns with the map (smooth), glides.
        const f = size / p.px, snap = f === 1 && !this.smooth ? Math.round : v => v;
        const X = snap((x - (this.textAlign === 'center' ? p.w * f / 2 : 0)) * k + this.dx) - p.left * f, Y = snap(y * k + this.dy) - p.up * f;
        put(PIC, X, Y, X + p.size[0] * f, Y + p.size[1] * f, ...p.uv, ink('#fff', this.globalAlpha), 0);
      },
      fillText(t, x, y) { this.text(t, x, y, false); },
      strokeText(t, x, y) { this.text(t, x, y, true); },
      drawImage(img, x, y, w, h) {
        this.blend();
        const { k, dx, dy } = this, at = [x * k + dx, y * k + dy, (x + w) * k + dx, (y + h) * k + dy], color = ink('#fff', this.globalAlpha);
        if (img.width <= 1024 && img.height <= 128) {
          let p = pictures.get(img);
          if (!p || p.round !== round) { const [ax, ay] = room(img.width + PAD, img.height + PAD); ctx.setTransform(1, 0, 0, 1, 0, 0); ctx.drawImage(img, ax, ay); pictures.set(img, p = { round, uv: uv([ax, ay, img.width, img.height]) }); }
          put(PIC, ...at, ...p.uv, color, 0);
          return;
        }
        flush();
        let p = big.find(b => b.img === img);
        if (!p) { if (big.length > 2) gl.deleteTexture(big.shift().texture); big.push(p = { img, texture: texture() }); gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, img); }
        gl.bindTexture(gl.TEXTURE_2D, p.texture); put(PIC, ...at, 0, 0, 1, 1, color, 0); flush(); gl.bindTexture(gl.TEXTURE_2D, sheetTexture);
      },
      // A planet: its kind (0 to 8), a seed from 0 to 1, the way the light comes
      // from and the view's turn; its color is fillStyle.
      ball(x, y, r, kind, seed, [lx, ly, lz], yaw, pitch) { this.blend(); const { k, dx, dy } = this; put(BALL, x * k + dx, y * k + dy, r * k, kind + seed * 0.99, Math.atan2(ly, lx), lz, yaw, pitch, ink(this.fillStyle, this.globalAlpha), r * k * 0.2); },
      // The disc of a sun, or with reach the light around it, that far out.
      sun(x, y, r, seed, yaw, pitch, reach = 0) { this.blend(); const { k, dx, dy } = this; put(SUN, x * k + dx, y * k + dy, r * k, seed, reach ? 0 : 1, yaw, pitch, 0, ink(this.fillStyle, this.globalAlpha), reach * k); },
      done() { flush(); clearTimeout(timer); if (rough) timer = setTimeout(again, Math.max(0, last + REST + 1 - performance.now())); else asked.clear(); },
      // Gives the chip its memory back now, not when the page is cleaned up.
      close() { clearTimeout(timer); canvas.removeEventListener('webglcontextlost', lost); free(); },
    };
    for (const m of ['moveTo', 'lineTo', 'closePath', 'rect', 'arc', 'ellipse', 'quadraticCurveTo']) pen[m] = function (...a) { this.path[m](...a); };
    canvas.addEventListener('webglcontextlost', lost);
    gl.bindTexture(gl.TEXTURE_2D, sheetTexture);
    return pen;
  };
})();
