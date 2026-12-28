// The map inside one system: its star, planets and stargates, and what a
// D-Scan from any of them reaches. One drawing for both views: flat looks
// straight down with distances shrunk toward the edge, 3D tilts the same
// picture and brings it to true scale. It draws with the universe map's pens
// (mapgl.js): WebGL, with planets lit by their sun, or a canvas for a reader
// who chose that or has no use for the other. Over it lies a focusable thing
// for every celestial. SystemMap(host, sys, leave) draws sys (systemMapData in
// intel_placepages.go) into host. With leave it is a zoom level of the
// universe map: zooming out well past the whole system calls leave. It
// opens flat or in 3D as the reader last had one, but with flat always flat,
// and then what they switch to is for this visit only. With small it is a
// still picture of the planets. webgl says what to draw with; without it
// that is the reader's saved choice. It returns zoomBy(factor), fit() and key(name)
// for that map's buttons and keys, drawWith(webgl) and close().
(() => {
  const RANGE = 2147483647 / 149597870.7; // AU the scanner reaches
  // A planet's name, its color far out, after the game's own art, and its place in the pen's list.
  const TYPES = { 11: ['Temperate', '#6f9f8f', 0], 12: ['Ice', '#b5d6e2', 1], 13: ['Gas', '#c2ad86', 2], 2014: ['Oceanic', '#3f7fc4', 3], 2015: ['Lava', '#c4512a', 4], 2016: ['Barren', '#b98045', 5], 2017: ['Storm', '#74909f', 6], 2063: ['Plasma', '#2fb6e8', 7], 30889: ['Shattered', '#7d5750', 8] };
  // A sun has the color its name says, "Sun G5 (Pink)", else that of its class.
  const SUNS = { Blue: '#7fb0ff', White: '#e8f0ff', Yellow: '#ffd060', Gold: '#ffc860', Orange: '#ff9a3c', Red: '#ff5630', Pink: '#dc9cf0' }, CLASSES = { O: 'Blue', B: 'Blue', A: 'White', F: 'White', G: 'Yellow', K: 'Orange', M: 'Red' };
  const mk = (n, c, t) => { const e = document.createElement(n); if (c) e.className = c; if (t !== undefined) e.textContent = t; return e; };
  const dist = (a, b) => Math.hypot(a[0] - b[0], a[1] - b[1], a[2] - b[2]), mix = (a, b, t) => a + (b - a) * t, clamp = (v, a, b) => Math.min(b, Math.max(a, v)), smooth = (v, a, b) => { const t = clamp((v - a) / (b - a), 0, 1); return t * t * (3 - 2 * t); };
  const secShown = s => s > 0 && s < 0.05 ? 0.1 : Math.round(s * 10) / 10 + 0;
  const secColor = s => `--sec-${Math.max(0, Math.round(secShown(s) * 10))}`;
  const au = v => v < 0.1 ? '<0.1' : v < 10 ? v.toFixed(1) : Math.round(v).toString();
  const plural = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`;
  // The lines of a globe, each a circle a goes around: four of latitude and
  // the eight of longitude.
  const GLOBE = [...[-60, -30, 30, 60].map(d => d * Math.PI / 180).map(h => a => [Math.cos(h) * Math.cos(a), Math.sin(h), Math.cos(h) * Math.sin(a)]), ...[0, 1, 2, 3].map(i => i * Math.PI / 4).map(y => a => [Math.cos(a) * Math.cos(y), Math.sin(a), Math.cos(a) * Math.sin(y)])];
  // A system's planets go around in one plane, or close to it, which the game
  // tilts by up to 18 degrees. 3D is drawn level with that plane: it takes a
  // place in space there, and back again for the flat map.
  function plane(planets) {
    let xx = 1e-3, zz = 1e-3, xz = 0, xy = 0, zy = 0;
    for (const { at: [x, y, z] } of planets) { const k = 1 / (x * x + y * y + z * z); xx += k * x * x; zz += k * z * z; xz += k * x * z; xy += k * x * y; zy += k * z * y; }
    const d = xx * zz - xz * xz, a = (xy * zz - zy * xz) / d, b = (zy * xx - xy * xz) / d, l = Math.hypot(a, 1, b), up = [0, 1, 0], out = [-a / l, 1 / l, -b / l];
    const dot = (u, v) => u[0] * v[0] + u[1] * v[1] + u[2] * v[2], half = up.map((v, i) => v + out[i]);
    return [[out, up], [up, out]].map(([from, to]) => p => { const h = dot(half, p) / half[1], f = 2 * dot(from, p); return p.map((v, i) => v - h * half[i] + f * to[i]); });
  }
  const SAVED = 'evesynapse-system-map-3d';
  const last = () => { try { return localStorage.getItem(SAVED) === '1' ? '3d' : 'flat'; } catch { return 'flat'; } };
  let uid = 0;

  window.SystemMap = function (host, sys, leave, flat, small, webgl) {
    const id = 'sm' + ++uid, touch = matchMedia('(hover: none), (pointer: coarse)').matches, calm = matchMedia('(prefers-reduced-motion: reduce)').matches;
    const cls = /^Sun (\w+)/.exec(sys.star || '')?.[1] || '', sun = sys.star || ''; // "Sun K5 (Orange Bright)"
    // --- What there is to draw ---
    const [level, rise] = plane(sys.planets || []);
    const things = [
      { key: 'star', kind: 'star', name: sys.name + ' star', p: [0, 0, 0], least: /giant|bright/i.test(sun) ? 10.5 : /small|dwarf/i.test(sun) ? 6.5 : 8, color: SUNS[/Blue|White|Yellow|Gold|Orange|Red|Pink/.exec(sun)?.[0] || CLASSES[cls[0]] || 'Yellow'] },
      ...(sys.planets || []).map((b, i) => ({ ...b, key: 'p' + i, kind: 'planet', p: level(b.at), short: b.name.startsWith(sys.name + ' ') ? b.name.slice(sys.name.length + 1) : b.name,
        look: TYPES[b.type] || TYPES[30889], color: (TYPES[b.type] || TYPES[30889])[1], least: (small ? 1.6 : 1) * clamp(2.4 + Math.log10((b.radius || 1e6) / 1e6) * 3.2, 3.2, 8) })),
      ...(sys.gates || []).map((b, i) => ({ ...b, key: 'g' + i, kind: 'gate', p: level(b.at), name: `${b.name} gate`, short: b.name, color: secColor(b.security), size: 7 })),
    ];
    const by = new Map(things.map(t => [t.key, t])), bodies = things.filter(t => t.kind !== 'star');
    const from0 = bodies.map(t => Math.hypot(...t.p)), far = Math.max(...from0), near0 = Math.min(...from0), edge = 1.06 * Math.max(...bodies.map(t => Math.hypot(t.p[0], t.p[2]))), K = 0.6, squeeze = r => Math.asinh(r / K) / Math.asinh(far / K);
    let W = 0, H = 0, fs = 0, tilt = 0, yaw = 0, pitch = Math.PI / 2, zoom = 1, moving = false, pinned = null, over = null, view = flat ? 'flat' : last(), raf = 0, down = null, start = 1; // start: how far 3D is zoomed when it opens
    // How near a body's nearest neighbour is, on the flat map and in space: as
    // the map is zoomed in, planets and the sun grow only into that room.
    const bent = t => { const r = Math.hypot(...t.p) || 1e-9; return rise(t.p).map(v => v / r * squeeze(r)); };
    for (const t of things) if (t.kind !== 'gate') { const rest = things.filter(o => o !== t && o.kind !== 'gate'); t.room = [Math.min(...rest.map(o => Math.hypot(bent(o)[0] - bent(t)[0], bent(o)[2] - bent(t)[2]))), Math.min(...rest.map(o => dist(o.p, t.p)))]; }
    // Gates right at a planet stand around it, side by side.
    const planets = things.filter(t => t.kind === 'planet');
    for (const t of things) if (t.kind === 'gate') { const at = planets.find(o => dist(o.p, t.p) < 0.1); if (at) { t.home = at; t.nth = (at.gates = at.gates || []).push(t) - 1; } }
    let center = [0, 0, 0], shift = [0, 0]; // the place 3D turns around, and how far from the middle it is drawn
    const VIEW3D = { yaw: -0.5, pitch: 0.5 }, FLAT = { yaw: 0, pitch: Math.PI / 2, zoom: 1, center: [0, 0, 0], shift: [0, 0] };

    // --- The parts of the map ---
    const root = mk('div', 'sm'), plot = mk('div', 'sm-plot'), pad = mk('div', 'sm-pad'); pad.setAttribute('role', 'group'); pad.setAttribute('aria-label', 'Map of ' + sys.name);
    if (!small) for (const t of things) {
      const g = t.g = mk('div', 'sm-mark'); g.setAttribute('role', 'button'); g.setAttribute('aria-label', t.name); g.dataset.key = t.key; g.tabIndex = 0; pad.append(g);
    }
    const rings = [0.2, 0.5, 1, 2, 5, 10, 20, 40, 80, 160].filter(r => r < edge);
    const strip = mk('div', 'sm-strip'), choice = mk('div', 'sm-choice'); strip.setAttribute('role', 'status'); choice.hidden = true;
    const bar = mk('div', 'sm-bar'), seg = mk('div', 'l-seg'), fit = mk('button', 'btn btn-quiet sm-reset', 'Reset view'); fit.type = 'button';
    const modes = [['flat', '2D'], ['3d', '3D']].map(([k, t]) => { const b = mk('button', k === view ? 'on' : '', t); b.type = 'button'; b.setAttribute('aria-pressed', k === view); b.onclick = () => turn(k); seg.append(b); return [k, b]; });
    const zooms = [['Zoom out', '\u2212', 1 / 1.5], ['Zoom in', '+', 1.5]].map(([l, t, f]) => { const b = mk('button', 'btn btn-quiet sm-zoom', t); b.type = 'button'; b.setAttribute('aria-label', l); b.onclick = () => zoomBy(f); return b; });
    const side = mk('button', 'btn btn-quiet sm-side', 'Side view'); side.type = 'button';
    side.onclick = () => { settle(); glide(whole(yaw, pitch ? 0 : VIEW3D.pitch)); };
    const move = mk('button', 'btn btn-quiet sm-move', 'Move'); move.type = 'button';
    move.onclick = () => { moving = !moving; press(); say(); redraw(); };
    bar.append(fit, ...zooms, move, side, seg); plot.append(pad, choice); root.append(...(small ? [plot] : [bar, plot, strip])); root.tabIndex = -1; host.append(root); // a press on the map gives it the keys

    const press = () => { move.hidden = side.hidden = view !== '3d'; move.setAttribute('aria-pressed', moving); for (const t of things) t.g?.setAttribute('aria-pressed', t === pinned); };

    // --- The pen, and what it writes with ---
    let pen, face, dpr = 1, ink = {}, words = new Map();
    function drawWith(webgl) {
      if (pen && webgl === !!pen.ball) return;
      pen?.close?.(); face?.remove();
      face = mk('canvas', 'sm-face'); pen = webgl && window.MapGL ? window.MapGL(face, () => drawWith(false), redraw, true) : null;
      if (!pen) { face = mk('canvas', 'sm-face'); pen = face.getContext('2d'); }
      pad.before(face); size();
    }
    function size() {
      // A small one is drawn at the size it is shown.
      dpr = Math.min(window.devicePixelRatio || 1, 2.5) * (small && W ? plot.getBoundingClientRect().width / W : 1);
      face.width = Math.round(W * dpr); face.height = Math.round(H * dpr); redraw();
    }
    // The page's colors and type, again when the reader changes theme.
    function look() {
      const css = getComputedStyle(plot), tok = n => css.getPropertyValue(n).trim();
      ink = { line: tok('--sm-line'), orbit: tok('--sm-orbit'), name: tok('--sm-name'), quiet: tok('--sm-quiet'), station: tok('--sm-station'), ground: tok('--sm-ground'), accent: tok('--accent'), body: css.fontFamily, num: tok('--font-num') };
      fs = parseFloat(css.fontSize); words = new Map();
      for (const t of things) { if (t.kind === 'gate') t.color = tok(secColor(t.security)); t.reach = null; }
    }
    // word paints a line of text once, as a picture with a dark edge, and
    // gives it back: parts are its pieces, each a text, color, size and face.
    function word(...parts) {
      const key = parts.join('|'); let p = words.get(key);
      if (p) return p;
      if (words.size > 600) words = new Map();
      const cv = mk('canvas'), g = cv.getContext('2d'), m = 3, font = ([, , size, num]) => `${size}px ${num ? ink.num : ink.body}`, wide = parts.map(q => { g.font = font(q); return g.measureText(q[0]).width; });
      p = { cv, m, w: Math.ceil(wide.reduce((a, b) => a + b, 0)), h: Math.ceil(fs * 1.4) };
      cv.width = Math.ceil((p.w + 2 * m) * dpr); cv.height = Math.ceil((p.h + 2 * m) * dpr);
      g.scale(dpr, dpr); g.lineJoin = 'round'; g.textBaseline = 'middle'; g.lineWidth = 3.5; g.strokeStyle = ink.ground;
      for (const edge of [true, false]) parts.reduce((x, q, i) => { g.font = font(q); g.fillStyle = q[1]; if (edge) g.strokeText(q[0], x, p.h / 2 + m); else g.fillText(q[0], x, p.h / 2 + m); return x + wide[i]; }, m);
      words.set(key, p); return p;
    }
    // On whole pixels a name is sharp; while the map moves it glides.
    function write(p, x, y, alpha = 1) {
      const at = v => down?.moved || goal ? v : Math.round(v * dpr) / dpr;
      pen.globalAlpha = alpha; pen.drawImage(p.cv, at(x - p.m), at(y - p.h / 2 - p.m), p.cv.width / dpr, p.cv.height / dpr);
    }
    const trace = pts => { pen.beginPath(); pts.forEach((q, i) => i ? pen.lineTo(q[0], q[1]) : pen.moveTo(q[0], q[1])); };
    function line(pts, color, wide, alpha, dash = []) { if (alpha <= 0) return; trace(pts); pen.strokeStyle = color; pen.lineWidth = wide; pen.globalAlpha = alpha; pen.setLineDash(dash); pen.stroke(); }

    // --- Where a point lands: x to the left and z up, as the game has it. A
    // point is given level with the planets' plane, which is where y is 0. ---
    const span = () => Math.min(W, H) / 2 - (W < 500 ? 30 : 42);
    const perAU = () => span() / far * zoom;
    function place(p) {
      const r = Math.hypot(...p) || 1e-9, flat = span() * squeeze(r) / r * zoom, deep = perAU();
      const high = rise(p), v = p.map((n, i) => mix(high[i] * flat, (n - center[i]) * deep, tilt));
      const x = -v[0], y = v[2], c = Math.cos(yaw), s = Math.sin(yaw), px = x * c - y * s, py = x * s + y * c;
      return [W / 2 + px + shift[0], H / 2 - (py * Math.sin(pitch) + v[1] * Math.cos(pitch)) + shift[1], -py * Math.cos(pitch) + v[1] * Math.sin(pitch)];
    }
    // Points along a circle around the sun, enough of them to look round.
    const arc = (r, from, turns, high = () => 0) => { const n = Math.ceil(clamp(6 * Math.sqrt(mix(span() * squeeze(r) * zoom, r * perAU(), tilt)), 48, 400) * turns); return Array.from({ length: n + 1 }, (_, i) => { const a = i / n * turns * Math.PI * 2; return place([Math.cos(from - a) * r, high(a), Math.sin(from - a) * r]); }); };
    const inReach = (a, t) => dist(a.p, t.p) <= RANGE;

    // How large planets and the sun are drawn: small on the whole map, for the
    // room between them, and larger the closer in, as far as there is room.
    function grow() {
      const k = 1 + 0.75 * Math.log2(Math.max(1, zoom / mix(1, start, tilt)));
      for (const t of things) t.size = t.kind === 'gate' ? 7 : Math.max(t.least, Math.min(t.least * k, t.kind === 'star' ? 40 : 26, mix(t.room[0] * span() * zoom, t.room[1] * perAU(), tilt) * 0.42));
    }
    function draw() {
      raf = 0; if (!W) return;
      const from = over || pinned, focused = pad.querySelector(':focus-visible'), still = !down?.moved && !goal;
      grow();
      for (const t of things) t.q = place(t.p);
      const star = things[0];
      // On the flat map a gate that sits on something steps aside. In 3D only
      // those right at a planet do, to stand around it.
      for (const t of things) {
        if (t.home && tilt) { const o = t.home, a = Math.atan2(o.q[1] - star.q[1], o.q[0] - star.q[0]) + (t.nth - (o.gates.length - 1) / 2) * 18 / (o.size + 12), l = o.size + 12; t.at3 = [o.q[0] + Math.cos(a) * l, o.q[1] + Math.sin(a) * l, o.q[2] + 1e-3]; } else t.at3 = t.q;
        if (t.kind === 'gate' && tilt < 1) for (let i = 0; i < 8; i++) { const hit = things.find(o => o !== t && (o.kind !== 'gate' || o.set) && Math.hypot(o.q[0] - t.q[0], o.q[1] - t.q[1]) < o.size + 12); if (!hit) break; const a = Math.atan2(t.q[1] - star.q[1], t.q[0] - star.q[0]) + i * 0.55; t.q = [hit.q[0] + Math.cos(a) * (hit.size + 13), hit.q[1] + Math.sin(a) * (hit.size + 13), t.q[2]]; }
        t.set = true;
      }
      for (const t of things) { t.set = false; if (t.kind === 'gate') t.q = t.q.map((v, i) => mix(v, t.at3[i], tilt)); }

      pen.setTransform(dpr, 0, 0, dpr, 0, 0); pen.clearRect(0, 0, W, H); pen.globalAlpha = 1; pen.lineCap = 'butt';
      sunlight(star);
      // How far out the plane of the planets is: solid from above, dashed from
      // below. The smaller rings come in as they get room.
      const marks = [];
      if (tilt) for (const r of rings) { const on = tilt * clamp(r * perAU() / 14 - 2, 0, 1); if (on) { line(arc(r, 0, 1), ink.line, 1, on * 0.08, pitch < 0 ? [3, 6] : []); marks.push([r, place([0, 0, -r]), on]); } }
      for (const t of bodies) {
        if (t.kind === 'planet') { // the orbit, brightest behind its planet
          const R = Math.hypot(t.p[0], t.p[2]), a0 = Math.atan2(t.p[2], t.p[0]);
          const pts = arc(R, a0, 1, a => t.p[1] * Math.cos(a)), wide = small ? 2 : 1 + tilt * 0.3;
          line(pts, ink.orbit, wide, 0.1);
          for (let i = 1; i <= 8; i++) line(pts.slice(0, Math.ceil(pts.length * 0.5 * (i / 8) ** 1.6) + 1), ink.orbit, wide, 0.075);
        }
        if (!tilt || t.home) continue;
        // How high it is over the plane, or under it.
        const f = place([t.p[0], 0, t.p[2]]), l = Math.hypot(f[0] - t.q[0], f[1] - t.q[1]), h = Math.max(1, 3.5 * Math.abs(Math.sin(pitch)));
        if (l < 1) continue;
        line([t.q, f], ink.line, 1, tilt * 0.24, t.p[1] < 0 ? [3, 3] : []);
        if (l > t.size + 3) { pen.lineCap = 'round'; line([[f[0] - 3.5 + h / 2, f[1]], [f[0] + 3.5 - h / 2, f[1]]], t.color, h, tilt * 0.75); pen.lineCap = 'butt'; }
      }
      if (from) scan(from, marks);
      // Marks, the nearest last.
      for (const t of [...things].sort((a, b) => (a === from) - (b === from) || a.q[2] - b.q[2])) mark(t, !!from && t !== from && !inReach(from, t));
      for (const [t, dash] of [[from, from !== pinned], [focused && by.get(focused.dataset.key), false]]) if (t) { pen.beginPath(); pen.arc(t.q[0], t.q[1], t.size + 6, 0, Math.PI * 2); pen.strokeStyle = ink.accent; pen.lineWidth = 2; pen.globalAlpha = 1; pen.setLineDash(dash ? [3, 3] : []); pen.stroke(); }
      if (!small) labels(from, marks);
      pen.done?.();
      if (still && !small) for (const t of things) t.g.style.transform = `translate(${Math.round(t.q[0])}px, ${Math.round(t.q[1])}px)`;
    }
    // The light around the sun, under everything else.
    function sunlight({ q: [x, y], size, color }) {
      const far = size * 5.5; pen.fillStyle = color; pen.globalAlpha = 1;
      if (pen.sun) { pen.sun(x, y, size, seedOf(things[0]), yaw, pitch, far); return; }
      const g = pen.createRadialGradient(x, y, size * 0.8, x, y, far); [[0, 40], [0.25, 14], [1, 0]].forEach(([at, a]) => g.addColorStop(at, `color-mix(in srgb, ${color} ${a}%, transparent)`));
      pen.fillStyle = g; pen.beginPath(); pen.arc(x, y, far, 0, Math.PI * 2); pen.fill();
    }
    const seedOf = t => Math.abs(Math.sin(t.name.length * 12.9 + t.p[0] * 78.2 + t.p[2] * 37.7)) % 1;
    const disc = (x, y, r, fill, alpha) => { pen.beginPath(); pen.arc(x, y, r, 0, Math.PI * 2); pen.fillStyle = fill; pen.globalAlpha = alpha; pen.fill(); };
    function mark(t, out) {
      const [x, y] = t.q, r = t.size; if (x < -60 || y < -60 || x > W + 60 || y > H + 60) return;
      if (t.kind === 'gate') {
        pen.beginPath(); pen.moveTo(x, y - r); pen.lineTo(x + r, y); pen.lineTo(x, y + r); pen.lineTo(x - r, y); pen.closePath();
        pen.globalAlpha = 1; pen.fillStyle = ink.ground; pen.fill(); pen.strokeStyle = t.color; pen.lineWidth = out ? 1.2 : 1.8; pen.globalAlpha = out ? 0.55 : 1; pen.setLineDash([]); pen.stroke(); disc(x, y, 1.6, t.color, out ? 0.3 : 1);
        return;
      }
      // Out of reach it is there, faintly, and what is behind it is not.
      const alpha = out ? 0.3 : 1; if (out) disc(x, y, r, ink.ground, 1);
      pen.globalAlpha = alpha; pen.fillStyle = t.color;
      if (t.kind === 'star') { if (pen.sun) pen.sun(x, y, r, seedOf(t), yaw, pitch); else { disc(x, y, r, t.color, alpha); disc(x, y, r * 0.6, `color-mix(in srgb, #fff 60%, ${t.color})`, alpha); } return; }
      // Lit by the sun, and a little from the front: one on this side of the
      // sun would be all shadow.
      const unit = d => d.map(v => v / (Math.hypot(...d) || 1)), s = things[0].q, d = unit([s[0] - x, y - s[1], s[2] - t.q[2]]), light = unit([d[0], d[1], d[2] + 0.6]);
      // The flat map shows them from the side too: from above, all bands are rings.
      if (pen.ball) pen.ball(x, y, r, t.look[2], seedOf(t), light, yaw, mix(0.45, pitch, tilt));
      else {
        const g = pen.createRadialGradient(x + light[0] * r * 0.5, y - light[1] * r * 0.5, 0, x, y, r); g.addColorStop(0, `color-mix(in srgb, #fff 35%, ${t.look[1]})`); g.addColorStop(0.4, t.look[1]); g.addColorStop(1, `color-mix(in srgb, #07090c 70%, ${t.look[1]})`);
        disc(x, y, r, g, alpha);
      }
      if (t.stations && Math.hypot(x - s[0], y - s[1]) > things[0].size + r + 6) { pen.globalAlpha = out ? 0.3 : 1; pen.fillStyle = ink.ground; pen.fillRect(x + r * 0.7 + 1, y - r * 0.7 - 7, 6, 6); pen.fillStyle = ink.station; pen.fillRect(x + r * 0.7 + 2, y - r * 0.7 - 6, 4, 4); }
    }
    // What a D-Scan reaches: a ball in 3D, and the circle it cuts level with
    // where it is made, which the flat map bends like everything else. Closer
    // in than its edge there is nothing more to learn from it: what fills it
    // goes, and the edge stays.
    function scan(from, marks) {
      const pts = Array.from({ length: 121 }, (_, i) => { const a = i / 60 * Math.PI; return place([from.p[0] + Math.cos(a) * RANGE, from.p[1], from.p[2] + Math.sin(a) * RANGE]); });
      const [x, y] = from.q, R = RANGE * perAU(), xs = pts.map(q => q[0]), ys = pts.map(q => q[1]), l = Math.min(...xs), t = Math.min(...ys), w = Math.max(...xs) - l, h = Math.max(...ys) - t, full = 1 - smooth(Math.max(w, h) / 2 / Math.max(W, H), 0.5, 0.9);
      if (tilt < 1 && full) { pen.globalAlpha = 0.13 * (1 - tilt) * full; pen.drawImage(from.reach ||= fill(pts, l, t, w, h), l, t, w, h); }
      if (tilt) {
        if (full) {
          const g = pen.createRadialGradient(x, y, 0, x, y, R); [[0, 0], [0.7, 2.5], [1, 13]].forEach(([at, a]) => g.addColorStop(at, `color-mix(in srgb, ${ink.accent} ${a}%, transparent)`)); disc(x, y, R, g, tilt * full);
          for (const ring of GLOBE) { // its far half fainter than its near one
            let run = [], was;
            const end = () => line(run, ink.accent, 1, tilt * full * (was ? 0.24 : 0.08));
            for (let i = 0; i <= 60; i++) { const v = ring(i / 30 * Math.PI), q = place(from.p.map((n, j) => n + v[j] * RANGE)), front = q[2] >= from.q[2]; run.push(q); if (front !== was && was !== undefined) { end(); run = [q]; } was = front; }
            end();
          }
        }
        pen.beginPath(); pen.arc(x, y, R, 0, Math.PI * 2); pen.strokeStyle = ink.accent; pen.lineWidth = 1; pen.globalAlpha = tilt * 0.5; pen.setLineDash([]); pen.stroke();
      }
      line(pts, ink.accent, 1, mix(0.4, 0.4 * full, tilt), [3, 5]);
      marks.push([RANGE.toFixed(2), pts[30], 1]);
    }
    // The flat map's reach, filled: a picture, made once for each celestial.
    function fill(pts, l, t, w, h) {
      const cv = mk('canvas'), g = cv.getContext('2d'); cv.width = cv.height = 512; g.fillStyle = ink.accent;
      pts.forEach((q, i) => g[i ? 'lineTo' : 'moveTo']((q[0] - l) / w * 512, (q[1] - t) / h * 512)); g.fill(); return cv;
    }
    function labels(from, marks) {
      const boxes = things.map(t => [t.q[0] - t.size - 2, t.q[1] - t.size - 2, t.q[0] + t.size + 2, t.q[1] + t.size + 2]), tiny = fs * 0.95;
      // From the side the plane is a line, which no name may sit on.
      const [px, py] = place([0, 0, 0]), pr = edge * perAU(); if (tilt && pr * Math.abs(Math.sin(pitch)) < 8) boxes.push([px - pr, py - 1, px + pr, py + 1]);
      // The range's figure is always there; those of the rings take what room
      // the names leave.
      const figure = ([r, [x, y], on], color, alpha) => { const name = word([r + ' AU', color, fs * 0.82, true]), b = [x - name.w / 2 - 2, y - 15, x + name.w / 2 + 2, y - 1]; if (color === ink.accent || !boxes.some(c => b[0] < c[2] && b[2] > c[0] && b[1] < c[3] && b[3] > c[1])) { boxes.push(b); write(name, x - name.w / 2, y - 8, on * alpha); } };
      if (from) figure(marks.pop(), ink.accent, 1);
      const order = [...bodies].sort((a, b) => (b === from) - (a === from) || (a.kind === 'planet') - (b.kind === 'planet'));
      for (const t of order) {
        const h = fs + 2, gap = t.size + (from ? 9 : 5), X = t.q[0], Y = t.q[1], out = X >= things[0].q[0] ? 1 : -1, low = Y >= things[0].q[1] ? 1 : -1, faint = from && t !== from && !inReach(from, t) ? 0.42 : 1;
        // In a drag it stays on its side while there is room, and one with no
        // room waits for the end: a turning map must not flicker.
        const drag = down?.moved, sides = t.side && (drag || t.side[2] === 1) ? [t.side] : [];
        if ((!drag || t.side) && X > 0 && X < W && Y > 0 && Y < H) for (const m of t.kind === 'planet' && tilt ? [1] : [1, 1.7, 2.6, 3.6]) for (const [sx, sy] of [[out, 0], [-out, 0], [0, low], [0, -low], [out, low], [out, -low], [-out, low], [-out, -low]]) sides.push([sx, sy, m]);
        else sides.length = 0;
        t.side = null;
        // A crowded planet gives up the unit before its distance.
        for (const unit of from && t !== from ? t.kind === 'planet' ? [' AU', ''] : [' AU'] : [null]) {
          const name = word(t.kind === 'planet' ? [t.short, ink.quiet, tiny] : [t.short, ink.name, fs], ...(t.kind === 'gate' ? [[' ' + secShown(t.security).toFixed(1), t.color, fs]] : []), ...(unit === null ? [] : [[' ' + au(dist(from.p, t.p)) + unit, ink.quiet, tiny, true]])), w = name.w;
          for (const side of sides) {
            const [sx, sy, m] = side, x = X + sx * gap * (sy ? 0.8 : m), y = Y + sy * (gap * m + (sx ? 0 : 4)), l = sx > 0 ? x : sx < 0 ? x - w : x - w / 2, b = [l, y - h / 2, l + w, y + h / 2];
            if (b[0] < 3 || b[2] > W - 3 || b[1] < 3 || b[3] > H - 3 || boxes.some((c, i) => things[i] !== t && b[0] < c[2] && b[2] > c[0] && b[1] < c[3] && b[3] > c[1])) continue;
            boxes.push(b); t.side = side; write(name, l, y, faint); break;
          }
          if (t.side) break;
        }
      }
      for (const m of marks) figure(m, ink.quiet, 0.65);
    }
    // 3D from an angle, at first the opening one: the planets' plane and every
    // gate in view, with room around them.
    function whole(yaw = VIEW3D.yaw, pitch = VIEW3D.pitch) {
      const c = Math.cos(yaw), s = Math.sin(yaw), u = span() / far, xs = [], ys = [];
      for (const [x, y, z] of [...Array.from({ length: 24 }, (_, i) => [Math.cos(i / 12 * Math.PI) * edge, 0, Math.sin(i / 12 * Math.PI) * edge]), ...bodies.map(t => t.p)]) { xs.push((-x * c - z * s) * u); ys.push(-((z * c - x * s) * Math.sin(pitch) + y * Math.cos(pitch)) * u); }
      const [l, r, a, b] = [Math.min(...xs), Math.max(...xs), Math.min(...ys), Math.max(...ys)], k = Math.min(W * 0.8 / (r - l || 1), H * 0.76 / (b - a || 1));
      return { yaw, pitch, center: [0, 0, 0], zoom: k, shift: [-(l + r) / 2 * k, -(a + b) / 2 * k] };
    }
    const redraw = () => { raf ||= requestAnimationFrame(draw); };

    // --- The answer, in words ---
    function say() {
      const from = over || pinned; strip.classList.toggle('is-on', !!from); strip.replaceChildren();
      if (!from) { strip.append(mk('span', '', (touch ? 'Tap' : 'Click') + ' a celestial to view D-Scan range'), mk('small', '', touch ? `Drag to ${view === '3d' && !moving ? 'turn' : 'move'} the map, pinch to zoom` : view === '3d' ? `Drag to ${moving ? 'move' : 'turn'} the map, right-drag to ${moving ? 'turn' : 'move'} it, scroll to zoom` : 'Drag to move the map, scroll to zoom')); return; }
      const rest = bodies.filter(t => t !== from), seen = rest.filter(t => inReach(from, t)), out = rest.filter(t => !inReach(from, t));
      const a = mk('span'), what = from.kind === 'planet' ? [from.look[0] + ' planet', from.moons && plural(from.moons, 'moon'), from.belts && plural(from.belts, 'belt'), from.stations && plural(from.stations, 'station')].filter(Boolean).join(', ') : from.kind === 'gate' ? 'Security ' + secShown(from.security).toFixed(1) : (cls + ' star').trim();
      const h = Math.abs(from.p[1]); a.append(mk('b', '', from.name), mk('i', '', h < 0.1 ? what : `${what}, ${au(h)} AU ${from.p[1] > 0 ? 'above' : 'below'} the planets`));
      const b = mk('span', 'sm-sum'); b.append(mk('b', '', `${seen.length} of ${rest.length}`), ' other planets and gates within 14.36 AU');
      // Whichever list is shorter tells more.
      strip.append(a, b, mk('small', '', !seen.length ? 'No planet or gate is in reach' : !out.length ? 'All of them are in reach' : seen.length < out.length ? 'In reach: ' + seen.map(t => t.short).join(', ') : 'Out of reach: ' + out.map(t => t.short).join(', ')));
    }
    function pin(t) { pinned = pinned === t ? null : t; over = null; choice.hidden = true; press(); say(); redraw(); }
    function hover(t) { if (over === t) return; over = t; say(); redraw(); }

    // --- Moving the view ---
    let goal = null;
    const take = v => { ({ tilt, yaw, pitch, zoom, center, shift } = v); };
    // A hand on the map ends a glide where it was going.
    function settle() { if (goal) { take(goal); goal = null; draw(); } }
    function glide(to, ms = 420) {
      settle();
      const a = { tilt, yaw, pitch, zoom, center, shift }, b = goal = { ...a, ...to }, t0 = performance.now(); if (calm) ms = 0;
      const step = now => {
        if (goal !== b) return;
        const t = ms ? clamp((now - t0) / ms, 0, 1) : 1, e = t < 0.5 ? 4 * t ** 3 : 1 - (-2 * t + 2) ** 3 / 2, z = Math.exp(mix(Math.log(a.zoom), Math.log(b.zoom), e)), s = a.zoom === b.zoom ? e : (z - a.zoom) / (b.zoom - a.zoom);
        if (t === 1) return settle();
        take({ tilt: mix(a.tilt, b.tilt, e), yaw: mix(a.yaw, b.yaw, e), pitch: mix(a.pitch, b.pitch, e), zoom: z, center: a.center.map((v, i) => mix(v, b.center[i], e)), shift: a.shift.map((v, i) => mix(v, b.shift[i], s)) });
        draw(); requestAnimationFrame(step);
      };
      requestAnimationFrame(step);
    }
    const home = () => view === '3d' ? { tilt: 1, ...whole() } : { tilt: 0, ...FLAT }, reset = ms => glide(home(), ms);
    function turn(k) {
      view = k; if (!flat) try { localStorage.setItem(SAVED, k === '3d' ? '1' : '0'); } catch { /* private mode */ }
      modes.forEach(([m, b]) => { b.className = m === k ? 'on' : ''; b.setAttribute('aria-pressed', m === k); }); press(); say(); reset(900);
    }
    fit.onclick = () => reset();
    // The view zoomed by f with the point at x, y staying where it is. In
    // goes until the innermost orbit is larger than the map; out past the
    // least leaves for the universe map, where there is one, and is null.
    function zoomed(f, x = W / 2, y = H / 2) {
      const least = 0.3 * (view === '3d' ? whole().zoom : 1), most = view === '3d' ? Math.max(40, 3 * far / near0) : 30;
      if (leave && f < 1 && zoom * f < least) { goal = down = null; fingers.clear(); leave(); return null; }
      const z = clamp(zoom * f, least, most), m = [x - W / 2, y - H / 2];
      return { zoom: z, shift: shift.map((v, i) => m[i] + (v - m[i]) * z / zoom) };
    }
    // The buttons and keys zoom toward what is picked, or else the sun.
    function zoomBy(f) { settle(); const [x, y] = (pinned || things[0]).q, to = x > 0 && x < W && y > 0 && y < H ? zoomed(f, x, y) : zoomed(f); if (to) glide(to, 260); }
    // The keys of the universe map, here too. True when it took the key.
    function key(k) {
      const way = { ArrowLeft: [1, 0], a: [1, 0], ArrowRight: [-1, 0], d: [-1, 0], ArrowUp: [0, 1], w: [0, 1], ArrowDown: [0, -1], s: [0, -1] }[k];
      if (way) { settle(); glide({ shift: shift.map((v, i) => v + way[i] * 90) }, 180); }
      else if ('+=e'.includes(k)) zoomBy(1.5);
      else if ('-_q'.includes(k)) zoomBy(1 / 1.5);
      else if ('0f'.includes(k)) reset();
      else if (k === '3') turn(view === '3d' ? 'flat' : '3d');
      else return false;
      return true;
    }
    // 3D turns around what is nearest the middle, wherever that is drawn.
    function pivot() {
      const off = t => Math.hypot(t.q[0] - W / 2, t.q[1] - H / 2), t = things.reduce((a, b) => off(b) < off(a) ? b : a), q = place(t.p);
      center = t.p; shift = [q[0] - W / 2, q[1] - H / 2];
    }

    // --- Pointer and keys: hover previews, a press pins, a drag turns ---
    const near = (x, y, d) => things.filter(t => Math.hypot(t.q[0] - x, t.q[1] - y) < Math.max(d, t.size + 4)).sort((a, b) => Math.hypot(a.q[0] - x, a.q[1] - y) - Math.hypot(b.q[0] - x, b.q[1] - y));
    const at = e => { const r = pad.getBoundingClientRect(); return [e.clientX - r.left, e.clientY - r.top]; };
    let dragged = false; const fingers = new Map();
    pad.addEventListener('pointerdown', e => {
      settle(); dragged = false; pad.setPointerCapture(e.pointerId); fingers.set(e.pointerId, at(e));
      if (fingers.size === 1) down = { at: at(e), moved: false, turn: view === '3d' && (e.button > 0 || e.shiftKey) === moving };
      else if (down) down.moved = true;
    });
    pad.addEventListener('pointermove', e => {
      const was = fingers.get(e.pointerId), now = at(e);
      if (!was || !down) { if (e.pointerType === 'mouse') { const t = near(...now, 14)[0] || null; hover(t); pad.classList.toggle('is-over', !!t); } return; }
      if (!down.moved && Math.hypot(now[0] - down.at[0], now[1] - down.at[1]) <= 6) return;
      fingers.set(e.pointerId, now);
      if (!down.moved) { down.moved = true; hover(null); if (down.turn) pivot(); return; }
      const dx = now[0] - was[0], dy = now[1] - was[1];
      if (fingers.size > 1) { // two fingers move the map with them and zoom it between them
        const o = [...fingers].find(([k]) => k !== e.pointerId)[1], gap = q => Math.max(20, Math.hypot(q[0] - o[0], q[1] - o[1]));
        shift = [shift[0] + dx / 2, shift[1] + dy / 2];
        const to = zoomed(gap(now) / gap(was), (now[0] + o[0]) / 2, (now[1] + o[1]) / 2); if (!to) return;
        ({ zoom, shift } = to);
      } else if (down.turn) { yaw -= dx * 0.008; pitch = clamp(pitch + dy * 0.006, -Math.PI / 2, Math.PI / 2); } // from below too
      else shift = [shift[0] + dx, shift[1] + dy];
      redraw();
    });
    const lift = e => { fingers.delete(e.pointerId); dragged = !!down?.moved; if (!fingers.size) down = null; else if (down?.turn) pivot(); redraw(); };
    pad.addEventListener('pointerup', lift); pad.addEventListener('pointercancel', lift);
    pad.addEventListener('pointerleave', () => { if (!down) hover(null); });
    pad.addEventListener('contextmenu', e => { if (view === '3d') e.preventDefault(); });
    // On the click, not before it: a list opened sooner would take the same tap.
    pad.addEventListener('click', e => {
      if (dragged) { dragged = false; return; } const own = by.get(e.target.dataset.key); if (own) { pin(own); return; } // a screen reader's press
      const [x, y] = at(e), hits = near(x, y, e.pointerType === 'mouse' ? 14 : 24);
      if (!hits.length) { choice.hidden = true; if (pinned) pin(pinned); return; }
      // A finger covers more than one: ask which.
      if (e.pointerType !== 'mouse' && hits.length > 1) { choice.replaceChildren(...hits.map(t => { const b = mk('button', '', t.name); b.type = 'button'; b.onclick = () => { if (pinned !== t) pin(t); else choice.hidden = true; }; return b; })); choice.hidden = false; choice.style.left = clamp(x - 90, 6, W - choice.offsetWidth - 6) + 'px'; choice.style.top = clamp(y + 16, 6, H - choice.offsetHeight - 6) + 'px'; return; }
      pin(hits[0]);
    });
    pad.addEventListener('wheel', e => { e.preventDefault(); settle(); const to = zoomed(Math.exp(-e.deltaY * (e.deltaMode === 1 ? 0.032 : e.ctrlKey ? 0.01 : 0.002)), ...at(e)); if (to) { ({ zoom, shift } = to); redraw(); } }, { passive: false });
    pad.addEventListener('keydown', e => { const t = by.get(e.target.dataset?.key); if (t && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); pin(t); } if (e.key === 'Escape' && pinned) { e.preventDefault(); pin(pinned); } });
    pad.addEventListener('focusin', () => redraw()); pad.addEventListener('focusout', () => redraw());

    // --- Its size, its colors, its end ---
    const watch = new ResizeObserver(() => { const opening = !W; W = plot.clientWidth; H = plot.clientHeight; if (!W) return; look(); start = whole().zoom; if (opening) take(home()); size(); draw(); });
    const theme = new MutationObserver(() => { look(); redraw(); });
    function close() { watch.disconnect(); theme.disconnect(); document.removeEventListener('evesynapse:content-will-swap', close); pen.close?.(); }
    if (webgl === undefined) try { webgl = !small && localStorage.getItem('evesynapse-map-renderer') !== 'canvas'; } catch { webgl = false; /* private mode */ }
    drawWith(webgl); press(); watch.observe(plot); theme.observe(document.documentElement, { attributes: true, attributeFilter: ['data-scheme', 'data-vision', 'class'] }); document.addEventListener('evesynapse:content-will-swap', close);
    say();
    // In a modal the keys work wherever its focus is.
    const modal = !leave && host.closest('.modal-backdrop');
    const typed = e => { if (!root.isConnected) modal.removeEventListener('keydown', typed); else if (!e.altKey && !e.ctrlKey && !e.metaKey && key(e.key)) e.preventDefault(); };
    if (modal) modal.addEventListener('keydown', typed);
    return { zoomBy, fit: () => reset(), key, drawWith, close };
  };
})();
