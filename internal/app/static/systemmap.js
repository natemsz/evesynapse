// The map inside one system: its star, planets and stargates, and what a
// D-Scan from any of them reaches. One drawing for both views: flat looks
// straight down with distances shrunk toward the edge, 3D tilts the same
// picture and brings it to true scale. SVG, so every celestial is a real,
// focusable thing. SystemMap(host, sys, leave) draws sys (systemMapData in
// intel_placepages.go) into host. With leave it is a zoom level of the
// universe map: zooming out well past the whole system calls leave. It
// opens flat or in 3D as the reader last had one, but with flat always flat,
// and then what they switch to is for this visit only. It returns
// zoomBy(factor), fit() and key(name) for that map's buttons and keys.
(() => {
  const NS = 'http://www.w3.org/2000/svg', RANGE = 2147483647 / 149597870.7; // AU the scanner reaches
  const TYPES = { 11: ['Temperate', '#7fcf97'], 12: ['Ice', '#b9dcee'], 13: ['Gas', '#b7a2ef'], 2014: ['Oceanic', '#63b9e4'], 2015: ['Lava', '#ee8156'], 2016: ['Barren', '#cbb08a'], 2017: ['Storm', '#8ea3c9'], 2063: ['Plasma', '#e87a9c'], 30889: ['Shattered', '#9aa5b1'] };
  const STAR = { O: '#a9c0ff', B: '#b9ccff', A: '#dbe5ff', F: '#fff3dc', G: '#ffe6ad', K: '#ffc27d', M: '#ff9b6b' };
  const el = (n, a = {}, t) => { const e = document.createElementNS(NS, n); for (const k in a) e.setAttribute(k, a[k]); if (t !== undefined) e.textContent = t; return e; };
  const set = (e, a) => { for (const k in a) e.setAttribute(k, a[k]); return e; };
  const mk = (n, c, t) => { const e = document.createElement(n); if (c) e.className = c; if (t !== undefined) e.textContent = t; return e; };
  const dist = (a, b) => Math.hypot(a[0] - b[0], a[1] - b[1], a[2] - b[2]), mix = (a, b, t) => a + (b - a) * t, clamp = (v, a, b) => Math.min(b, Math.max(a, v));
  const secShown = s => s > 0 && s < 0.05 ? 0.1 : Math.round(s * 10) / 10 + 0;
  const secColor = s => `var(--sec-${Math.max(0, Math.round(secShown(s) * 10))})`;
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

  window.SystemMap = function (host, sys, leave, flat) {
    const id = 'sm' + ++uid, touch = matchMedia('(hover: none), (pointer: coarse)').matches, calm = matchMedia('(prefers-reduced-motion: reduce)').matches;
    const cls = /^Sun (\w+)/.exec(sys.star || '')?.[1] || '', starColor = STAR[cls[0]] || STAR.G; // "Sun K5 (Orange Bright)"
    // --- What there is to draw ---
    const [level, rise] = plane(sys.planets || []);
    const things = [
      { key: 'star', kind: 'star', name: sys.name + ' star', p: [0, 0, 0], size: 6, color: starColor },
      ...(sys.planets || []).map((b, i) => ({ ...b, key: 'p' + i, kind: 'planet', p: level(b.at), short: b.name.startsWith(sys.name + ' ') ? b.name.slice(sys.name.length + 1) : b.name,
        type: (TYPES[b.type] || TYPES[30889])[0], color: (TYPES[b.type] || TYPES[30889])[1], size: clamp(3 + Math.log10((b.radius || 1e6) / 1e6) * 4, 4, 11) })),
      ...(sys.gates || []).map((b, i) => ({ ...b, key: 'g' + i, kind: 'gate', p: level(b.at), name: `${b.name} gate`, short: b.name, color: secColor(b.security), size: 7 })),
    ];
    const by = new Map(things.map(t => [t.key, t])), bodies = things.filter(t => t.kind !== 'star');
    const from0 = bodies.map(t => Math.hypot(...t.p)), far = Math.max(...from0), near0 = Math.min(...from0), edge = 1.06 * Math.max(...bodies.map(t => Math.hypot(t.p[0], t.p[2]))), K = 0.6, squeeze = r => Math.asinh(r / K) / Math.asinh(far / K);
    let W = 0, H = 0, fs = 0, tilt = 0, yaw = 0, pitch = Math.PI / 2, zoom = 1, moving = false, pinned = null, over = null, view = flat ? 'flat' : last(), raf = 0, down = null;
    let center = [0, 0, 0], shift = [0, 0]; // the place 3D turns around, and how far from the middle it is drawn
    const VIEW3D = { yaw: -0.5, pitch: 0.5 }, FLAT = { yaw: 0, pitch: Math.PI / 2, zoom: 1, center: [0, 0, 0], shift: [0, 0] };

    // --- The parts of the drawing ---
    const root = mk('div', 'sm'), plot = mk('div', 'sm-plot'), svg = el('svg', { role: 'group', 'aria-label': 'Map of ' + sys.name });
    const defs = el('defs'), gGrid = el('g'), gOrbit = el('g'), gDrop = el('g'), gScan = el('g'), gMark = el('g'), gLabel = el('g', { class: 'sm-labels' });
    const starFill = el('radialGradient', { id: id + 'star' }); starFill.append(el('stop', { offset: 0, 'stop-color': '#fff' }), el('stop', { offset: 0.16, 'stop-color': starColor }), el('stop', { offset: 0.3, 'stop-color': starColor, 'stop-opacity': 0.32 }), el('stop', { offset: 1, 'stop-color': starColor, 'stop-opacity': 0 }));
    const ball = el('radialGradient', { id: id + 'ball' }); ball.append(el('stop', { offset: 0, 'stop-color': 'var(--accent)', 'stop-opacity': 0 }), el('stop', { offset: 0.7, 'stop-color': 'var(--accent)', 'stop-opacity': 0.025 }), el('stop', { offset: 1, 'stop-color': 'var(--accent)', 'stop-opacity': 0.13 }));
    defs.append(starFill, ball); svg.append(defs, gGrid, gOrbit, gDrop, gScan, gMark, gLabel);
    const spokes = el('path', { class: 'sm-ring' }); gGrid.append(spokes);
    const rings = [0.2, 0.5, 1, 2, 5, 10, 20, 40, 80, 160].filter(r => r < edge).map(r => { const e = el('path', { class: 'sm-ring' }), t = el('text', { class: 'sm-au' }, r + ' AU'); gGrid.append(e, t); return { r, e, t }; });
    const sphere = el('circle', { class: 'sm-ball', fill: `url(#${id}ball)` }), reach = el('path', { class: 'sm-reach' }), globe = ['is-far', 'is-near'].map(c => el('path', { class: 'sm-globe ' + c })), scanAu = el('text', { class: 'sm-au is-scan' }, RANGE.toFixed(2) + ' AU'); gScan.append(sphere, ...globe, reach, scanAu);
    for (const t of things) {
      const g = t.g = el('g', { class: 'sm-mark is-' + t.kind, tabindex: 0, role: 'button', 'aria-label': t.name, 'data-key': t.key }); g.style.setProperty('--c', t.color);
      if (t.kind === 'star') g.append(el('circle', { r: 26, fill: `url(#${id}star)` }));
      if (t.kind === 'planet') {
        t.fill = el('radialGradient', { id: id + t.key, r: 0.85 }); const c = t.color;
        t.fill.append(el('stop', { offset: 0, 'stop-color': `color-mix(in srgb, #fff 45%, ${c})` }), el('stop', { offset: 0.38, 'stop-color': c }), el('stop', { offset: 1, 'stop-color': `color-mix(in srgb, #07090c 76%, ${c})` })); defs.append(t.fill);
        g.append(el('circle', { class: 'sm-body', r: t.size, fill: `url(#${id + t.key})` }));
        t.arcs = [0, 1, 2, 3].map(i => { const e = el('path', { class: 'sm-orbit', 'stroke-opacity': [0.09, 0.14, 0.24, 0.42][i] }); gOrbit.append(e); return e; });
        if (t.stations) g.append(el('path', { class: 'sm-station', d: `M${t.size - 1} ${-t.size - 4}h6v6h-6z` }));
      }
      if (t.kind === 'gate') g.append(el('path', { class: 'sm-body', d: 'M0 -7L7 0L0 7L-7 0Z' }), el('circle', { class: 'sm-dot', r: 1.6 }));
      g.append(el('circle', { class: 'sm-halo', r: t.size + 6 }));
      if (t.kind !== 'star') { t.drop = el('path', { class: 'sm-drop' + (t.p[1] < 0 ? ' is-under' : '') }); t.foot = el('ellipse', { class: 'sm-foot', rx: 3.5 }); t.foot.style.setProperty('--c', t.color); gDrop.append(t.drop, t.foot); }
      t.label = el('text', { class: 'sm-label is-' + t.kind }); gLabel.append(t.label); gMark.append(g);
      // The name is written once; as the map moves only the distance after it changes.
      t.sec = t.kind === 'gate' ? ' ' + secShown(t.security).toFixed(1) : ''; t.away = el('tspan', { class: 'sm-d' });
      if (t.kind !== 'star') { const sec = el('tspan', { class: 'sm-s' }, t.sec); sec.style.fill = t.color; t.label.append(el('tspan', { class: 'sm-n' }, t.short), sec, t.away); }
    }
    const strip = mk('div', 'sm-strip'), choice = mk('div', 'sm-choice'); strip.setAttribute('role', 'status'); choice.hidden = true;
    const bar = mk('div', 'sm-bar'), seg = mk('div', 'l-seg'), fit = mk('button', 'btn btn-quiet small sm-reset', 'Reset view'); fit.type = 'button';
    const modes = [['flat', 'Flat'], ['3d', '3D']].map(([k, t]) => { const b = mk('button', k === view ? 'on' : '', t); b.type = 'button'; b.setAttribute('aria-pressed', k === view); b.onclick = () => turn(k); seg.append(b); return [k, b]; });
    const zooms = [['Zoom out', '\u2212', 1 / 1.5], ['Zoom in', '+', 1.5]].map(([l, t, f]) => { const b = mk('button', 'btn btn-quiet small sm-zoom', t); b.type = 'button'; b.setAttribute('aria-label', l); b.onclick = () => zoomBy(f); return b; });
    const side = mk('button', 'btn btn-quiet small sm-side', 'Side view'); side.type = 'button';
    side.onclick = () => { settle(); glide(whole(yaw, pitch ? 0 : VIEW3D.pitch)); };
    const move = mk('button', 'btn btn-quiet small sm-move', 'Move'); move.type = 'button';
    move.onclick = () => { moving = !moving; say(); redraw(); };
    bar.append(fit, ...zooms, move, side, seg); plot.append(svg, choice); root.append(bar, plot, strip); root.tabIndex = -1; host.append(root); // a press on the map gives it the keys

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
    const circle = r => Array.from({ length: 73 }, (_, i) => place([Math.cos(i / 36 * Math.PI) * r, 0, Math.sin(i / 36 * Math.PI) * r]));
    const line = pts => 'M' + pts.map(q => q[0].toFixed(1) + ' ' + q[1].toFixed(1)).join('L');
    const inReach = (a, t) => dist(a.p, t.p) <= RANGE;

    function draw() {
      raf = 0; if (!W) return;
      const from = over || pinned, focused = gMark.contains(document.activeElement) && document.activeElement;
      for (const t of things) t.q = place(t.p);
      const star = things[0].q;
      // On the flat map a gate that sits on its planet steps aside.
      if (tilt < 1) for (const t of things) { if (t.kind !== 'gate') continue; for (let i = 0; i < 8; i++) { const hit = things.find(o => o !== t && (o.kind !== 'gate' || o.set) && Math.hypot(o.q[0] - t.q[0], o.q[1] - t.q[1]) < 19); if (!hit) break; const a = Math.atan2(t.q[1] - star[1], t.q[0] - star[0]) + i * 0.55, k = 1 - tilt; t.q = [mix(t.q[0], hit.q[0] + Math.cos(a) * 20, k), mix(t.q[1], hit.q[1] + Math.sin(a) * 20, k), t.q[2]]; if (k < 1) break; } t.set = true; }
      things.forEach(t => { t.set = false; });
      // The plane the planets go around in: solid from above, dashed from below.
      // Its smaller rings come in as they get room.
      const rim = circle(edge), hub = circle(24 / perAU());
      gGrid.setAttribute('opacity', tilt); gOrbit.setAttribute('stroke-width', 1 + tilt * 0.3); gGrid.classList.toggle('is-under', pitch < 0); move.hidden = side.hidden = view !== '3d'; move.setAttribute('aria-pressed', moving); side.setAttribute('aria-pressed', !pitch);
      set(spokes, { d: line(rim) + rim.map((q, i) => i % 6 || !i ? '' : line([hub[i], q])).join('') });
      for (const o of rings) { const pts = circle(o.r), q = pts[54], opacity = o.on = clamp(o.r * perAU() / 14 - 2, 0, 1); set(o.e, { d: line(pts), opacity }); set(o.t, { x: q[0], y: q[1] - 4, opacity }); }
      for (const t of bodies) {
        if (t.arcs) { // the orbit, brightest behind its planet
          const R = Math.hypot(t.p[0], t.p[2]), a0 = Math.atan2(t.p[2], t.p[0]), part = [[0, 1], [0, 0.42], [0, 0.22], [0, 0.09]];
          t.arcs.forEach((e, i) => { const pts = [], n = i ? 26 : 90; for (let j = 0; j <= n; j++) { const a = a0 - (part[i][1] * j / n) * Math.PI * 2; pts.push(place([Math.cos(a) * R, t.p[1] * Math.cos(a - a0), Math.sin(a) * R])); } e.setAttribute('d', line(pts)); });
          const dx = star[0] - t.q[0], dy = star[1] - t.q[1], l = Math.hypot(dx, dy) || 1; set(t.fill, { fx: 0.5 + dx / l * 0.32, fy: 0.5 + dy / l * 0.32 });
        }
        const f = place([t.p[0], 0, t.p[2]]); set(t.drop, { d: line([t.q, f]), opacity: tilt }); set(t.foot, { cx: f[0], cy: f[1], ry: Math.max(1, 3.5 * Math.abs(Math.sin(pitch))), opacity: Math.hypot(f[0] - t.q[0], f[1] - t.q[1]) > t.size + 3 ? tilt : 0 });
      }
      // What a D-Scan reaches: a ball in 3D, and the circle it cuts level
      // with where it is made, which the flat map bends like everything else.
      gScan.style.opacity = from ? 1 : 0;
      if (from) { set(sphere, { cx: from.q[0], cy: from.q[1], r: RANGE * perAU(), opacity: tilt }); set(reach, { d: line(Array.from({ length: 120 }, (_, i) => { const a = i / 60 * Math.PI; return place([from.p[0] + Math.cos(a) * RANGE, from.p[1], from.p[2] + Math.sin(a) * RANGE]); })) + 'Z', 'fill-opacity': 0.13 * (1 - tilt) }); const at = place([from.p[0], from.p[1], from.p[2] + RANGE]); set(scanAu, { x: at[0], y: at[1] - 4 }); round(from); }
      // Marks, the nearest last.
      [...things].sort((a, b) => (a === from) - (b === from) || a.q[2] - b.q[2]).forEach((t, i) => { if (gMark.children[i] !== t.g && tilt) gMark.insertBefore(t.g, gMark.children[i] || null); t.g.setAttribute('transform', `translate(${t.q[0].toFixed(1)} ${t.q[1].toFixed(1)})`);
        t.g.classList.toggle('is-from', t === from); t.g.classList.toggle('is-pinned', t === pinned); t.g.classList.toggle('is-out', !!from && t !== from && !inReach(from, t)); t.g.setAttribute('aria-pressed', t === pinned); });
      if (from && gMark.lastChild !== from.g) gMark.append(from.g);
      if (focused && document.activeElement !== focused) focused.focus({ preventScroll: true });
      labels(from);
    }
    // The lines around the ball, its far half fainter than its near one.
    function round(from) {
      const half = [[], []];
      if (tilt) for (const ring of GLOBE) {
        let run, was;
        for (let i = 0; i <= 60; i++) { const v = ring(i / 30 * Math.PI), q = place(from.p.map((n, j) => n + v[j] * RANGE)), front = +(q[2] >= from.q[2]); run?.push(q); if (front !== was) half[was = front].push(run = [q]); }
      }
      half.forEach((runs, i) => set(globe[i], { d: runs.map(line).join(''), opacity: tilt }));
    }
    function labels(from) {
      const boxes = things.map(t => [t.q[0] - t.size - 2, t.q[1] - t.size - 2, t.q[0] + t.size + 2, t.q[1] + t.size + 2]);
      // From the side the plane is a line, which no name may sit on.
      const [px, py] = place([0, 0, 0]), pr = edge * perAU(); if (tilt && pr * Math.abs(Math.sin(pitch)) < 8) boxes.push([px - pr, py - 1, px + pr, py + 1]);
      const order = [...bodies].sort((a, b) => (b === from) - (a === from) || (a.kind === 'planet') - (b.kind === 'planet'));
      for (const t of order) {
        t.label.classList.toggle('is-out', !!from && t !== from && !inReach(from, t));
        const h = fs + 2, gap = t.size + (from ? 9 : 5), X = t.q[0], Y = t.q[1], out = X >= things[0].q[0] ? 1 : -1, low = Y >= things[0].q[1] ? 1 : -1;
        // In a drag it stays on its side while there is room, and one with no
        // room waits for the end: a turning map must not flicker.
        const drag = down?.moved, sides = t.side && (drag || t.side[2] === 1) ? [t.side] : [];
        if ((!drag || t.side) && X > 0 && X < W && Y > 0 && Y < H) for (const m of t.kind === 'planet' && tilt ? [1] : [1, 1.7, 2.6, 3.6]) for (const [sx, sy] of [[out, 0], [-out, 0], [0, low], [0, -low], [out, low], [out, -low], [-out, low], [-out, -low]]) sides.push([sx, sy, m]);
        else sides.length = 0;
        t.side = null;
        // A crowded planet gives up the unit before its distance.
        for (const unit of from && t !== from ? t.kind === 'planet' ? [' AU', ''] : [' AU'] : [null]) {
          const away = unit === null ? '' : ' ' + au(dist(from.p, t.p)) + unit, w = (t.short.length * 0.56 + t.sec.length * 0.5 + away.length * 0.46) * fs + 3;
          for (const side of sides) {
            const [sx, sy, m] = side, x = X + sx * gap * (sy ? 0.8 : m), y = Y + sy * (gap * m + (sx ? 0 : 4)), l = sx > 0 ? x : sx < 0 ? x - w : x - w / 2, b = [l, y - h / 2, l + w, y + h / 2];
            if (b[0] < 3 || b[2] > W - 3 || b[1] < 3 || b[3] > H - 3 || boxes.some((c, i) => things[i] !== t && b[0] < c[2] && b[2] > c[0] && b[1] < c[3] && b[3] > c[1])) continue;
            boxes.push(b); set(t.label, { x, y, 'text-anchor': sx > 0 ? 'start' : sx < 0 ? 'end' : 'middle' }); t.side = side; if (t.away.textContent !== away) t.away.textContent = away; break;
          }
          if (t.side) break;
        }
        t.label.style.display = t.side ? '' : 'none';
      }
      // The rings' figures take what room is left.
      for (const { r, t, on } of rings) { const x = +t.getAttribute('x'), y = +t.getAttribute('y') - 4, w = (r + ' AU').length * 3.4 + 2, b = [x - w, y - 7, x + w, y + 7], free = on && !boxes.some(c => b[0] < c[2] && b[2] > c[0] && b[1] < c[3] && b[3] > c[1]); t.style.display = free ? '' : 'none'; if (free) boxes.push(b); }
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
      const a = mk('span'), what = from.kind === 'planet' ? [from.type + ' planet', from.moons && plural(from.moons, 'moon'), from.belts && plural(from.belts, 'belt'), from.stations && plural(from.stations, 'station')].filter(Boolean).join(', ') : from.kind === 'gate' ? 'Security ' + secShown(from.security).toFixed(1) : (cls + ' star').trim();
      const h = Math.abs(from.p[1]); a.append(mk('b', '', from.name), mk('i', '', h < 0.1 ? what : `${what}, ${au(h)} AU ${from.p[1] > 0 ? 'above' : 'below'} the planets`));
      const b = mk('span', 'sm-sum'); b.append(mk('b', '', `${seen.length} of ${rest.length}`), ' other planets and gates within 14.36 AU');
      // Whichever list is shorter tells more.
      strip.append(a, b, mk('small', '', !seen.length ? 'No planet or gate is in reach' : !out.length ? 'All of them are in reach' : seen.length < out.length ? 'In reach: ' + seen.map(t => t.short).join(', ') : 'Out of reach: ' + out.map(t => t.short).join(', ')));
    }
    function pin(t) { pinned = pinned === t ? null : t; over = null; choice.hidden = true; say(); redraw(); }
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
      modes.forEach(([m, b]) => { b.className = m === k ? 'on' : ''; b.setAttribute('aria-pressed', m === k); }); say(); reset(900);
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
    function zoomBy(f) { settle(); const to = zoomed(f); if (to) glide(to, 260); }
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
    const at = e => { const r = svg.getBoundingClientRect(); return [e.clientX - r.left, e.clientY - r.top]; };
    let dragged = false; const fingers = new Map();
    svg.addEventListener('pointerdown', e => {
      settle(); dragged = false; svg.setPointerCapture(e.pointerId); fingers.set(e.pointerId, at(e));
      if (fingers.size === 1) down = { at: at(e), moved: false, turn: view === '3d' && (e.button > 0 || e.shiftKey) === moving };
      else if (down) down.moved = true;
    });
    svg.addEventListener('pointermove', e => {
      const was = fingers.get(e.pointerId), now = at(e);
      if (!was || !down) { if (e.pointerType === 'mouse') { const t = near(...now, 14)[0] || null; hover(t); svg.classList.toggle('is-over', !!t); } return; }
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
    svg.addEventListener('pointerup', lift); svg.addEventListener('pointercancel', lift);
    svg.addEventListener('pointerleave', () => { if (!down) hover(null); });
    svg.addEventListener('contextmenu', e => { if (view === '3d') e.preventDefault(); });
    // On the click, not before it: a list opened sooner would take the same tap.
    svg.addEventListener('click', e => {
      if (dragged) { dragged = false; return; } const [x, y] = at(e), hits = near(x, y, e.pointerType === 'mouse' ? 14 : 24);
      if (!hits.length) { choice.hidden = true; if (pinned) pin(pinned); return; }
      // A finger covers more than one: ask which.
      if (e.pointerType !== 'mouse' && hits.length > 1) { choice.replaceChildren(...hits.map(t => { const b = mk('button', '', t.name); b.type = 'button'; b.onclick = () => { if (pinned !== t) pin(t); else choice.hidden = true; }; return b; })); choice.hidden = false; choice.style.left = clamp(x - 90, 6, W - choice.offsetWidth - 6) + 'px'; choice.style.top = clamp(y + 16, 6, H - choice.offsetHeight - 6) + 'px'; return; }
      pin(hits[0]);
    });
    svg.addEventListener('wheel', e => { e.preventDefault(); settle(); const to = zoomed(Math.exp(-e.deltaY * (e.deltaMode === 1 ? 0.032 : e.ctrlKey ? 0.01 : 0.002)), ...at(e)); if (to) { ({ zoom, shift } = to); redraw(); } }, { passive: false });
    svg.addEventListener('keydown', e => { const t = by.get(e.target.dataset?.key); if (t && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); pin(t); } if (e.key === 'Escape' && pinned) { e.preventDefault(); pin(pinned); } });
    new ResizeObserver(() => { const opening = !W; W = plot.clientWidth; H = plot.clientHeight; fs = parseFloat(getComputedStyle(gLabel).fontSize); set(svg, { viewBox: `0 0 ${W} ${H}`, width: W, height: H }); if (opening && W) take(home()); draw(); }).observe(plot);
    say();
    // In a modal the keys work wherever its focus is.
    const modal = !leave && host.closest('.modal-backdrop');
    const press = e => { if (!root.isConnected) modal.removeEventListener('keydown', press); else if (!e.altKey && !e.ctrlKey && !e.metaKey && key(e.key)) e.preventDefault(); };
    if (modal) modal.addEventListener('keydown', press);
    return { zoomBy, fit: () => reset(), key };
  };
})();
