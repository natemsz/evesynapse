// The map inside one system: its star, planets and stargates, and what a
// D-Scan from any of them reaches. One drawing for both views: flat looks
// straight down with distances shrunk toward the edge, 3D tilts the same
// picture and brings it to true scale. SVG, so every celestial is a real,
// focusable thing. SystemMap(host, sys, leave) draws sys (systemMapData in
// intel_placepages.go) into host. With leave it is a zoom level of the
// universe map: a plain wheel zooms, and zooming out past the whole system
// calls leave. It returns zoomBy(factor) and fit() for that map's buttons.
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
  let uid = 0;

  window.SystemMap = function (host, sys, leave) {
    const id = 'sm' + ++uid, touch = matchMedia('(hover: none), (pointer: coarse)').matches, calm = matchMedia('(prefers-reduced-motion: reduce)').matches;
    const cls = /^Sun (\w+)/.exec(sys.star || '')?.[1] || '', starColor = STAR[cls[0]] || STAR.G; // "Sun K5 (Orange Bright)"
    // --- What there is to draw ---
    const things = [
      { key: 'star', kind: 'star', name: sys.name + ' star', p: [0, 0, 0], size: 6, color: starColor },
      ...(sys.planets || []).map((b, i) => ({ ...b, key: 'p' + i, kind: 'planet', p: b.at, short: b.name.startsWith(sys.name + ' ') ? b.name.slice(sys.name.length + 1) : b.name,
        type: (TYPES[b.type] || TYPES[30889])[0], color: (TYPES[b.type] || TYPES[30889])[1], size: clamp(3 + Math.log10((b.radius || 1e6) / 1e6) * 4, 4, 11) })),
      ...(sys.gates || []).map((b, i) => ({ ...b, key: 'g' + i, kind: 'gate', p: b.at, name: `${b.name} gate`, short: b.name, color: secColor(b.security), size: 7 })),
    ];
    const by = new Map(things.map(t => [t.key, t])), bodies = things.filter(t => t.kind !== 'star');
    const far = Math.max(...bodies.map(t => Math.hypot(...t.p))), K = 0.6, squeeze = r => Math.asinh(r / K) / Math.asinh(far / K);
    let W = 0, H = 0, tilt = 0, yaw = 0, pitch = Math.PI / 2, zoom = 1, center = [0, 0, 0], shift = [0, 0], framed = 1, pinned = null, over = null, view = 'flat', raf = 0;
    const VIEW3D = { yaw: -0.5, pitch: 0.5 };

    // --- The parts of the drawing ---
    const root = mk('div', 'sm'), plot = mk('div', 'sm-plot'), svg = el('svg', { role: 'group', 'aria-label': 'Map of ' + sys.name });
    const defs = el('defs'), gGrid = el('g'), gOrbit = el('g'), gDrop = el('g'), gScan = el('g'), gMark = el('g'), gLabel = el('g', { class: 'sm-labels' });
    const starFill = el('radialGradient', { id: id + 'star' }); starFill.append(el('stop', { offset: 0, 'stop-color': '#fff' }), el('stop', { offset: 0.16, 'stop-color': starColor }), el('stop', { offset: 0.3, 'stop-color': starColor, 'stop-opacity': 0.32 }), el('stop', { offset: 1, 'stop-color': starColor, 'stop-opacity': 0 }));
    const ball = el('radialGradient', { id: id + 'ball' }); ball.append(el('stop', { offset: 0, 'stop-color': 'var(--accent)', 'stop-opacity': 0 }), el('stop', { offset: 0.7, 'stop-color': 'var(--accent)', 'stop-opacity': 0.025 }), el('stop', { offset: 1, 'stop-color': 'var(--accent)', 'stop-opacity': 0.13 }));
    defs.append(starFill, ball); svg.append(defs, gGrid, gOrbit, gDrop, gScan, gMark, gLabel);
    const rings = [5, 10, 20, 40, 80].filter(r => r < far * 1.3).map(r => { const e = el('path', { class: 'sm-ring' }), t = el('text', { class: 'sm-au' }, r + ' AU'); gGrid.append(e, t); return { r, e, t }; });
    const sphere = el('circle', { class: 'sm-ball', fill: `url(#${id}ball)` }), girdle = el('ellipse', { class: 'sm-girdle' }); gScan.append(sphere, girdle);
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
      t.drop = el('path', { class: 'sm-drop' }); gDrop.append(t.drop);
      t.label = el('text', { class: 'sm-label is-' + t.kind }); gLabel.append(t.label); gMark.append(g);
    }
    const strip = mk('div', 'sm-strip'), choice = mk('div', 'sm-choice'); strip.setAttribute('role', 'status'); choice.hidden = true;
    const bar = mk('div', 'sm-bar'), seg = mk('div', 'l-seg'), fit = mk('button', 'btn btn-quiet small sm-reset', 'Reset view'); fit.type = 'button';
    const modes = [['flat', 'Flat'], ['3d', '3D']].map(([k, t]) => { const b = mk('button', k === view ? 'on' : '', t); b.type = 'button'; b.setAttribute('aria-pressed', k === view); b.onclick = () => turn(k); seg.append(b); return [k, b]; });
    const zooms = [['Zoom out', '\u2212', 1 / 1.5], ['Zoom in', '+', 1.5]].map(([l, t, f]) => { const b = mk('button', 'btn btn-quiet small sm-zoom', t); b.type = 'button'; b.setAttribute('aria-label', l); b.onclick = () => glide({ zoom: clamp(zoom * f, 0.6, 24) }); return b; });
    bar.append(fit, ...zooms, seg); plot.append(svg, choice); root.append(bar, plot, strip); host.append(root);

    // --- Where a point lands: x to the left and z up, as the game has it ---
    const span = () => Math.min(W, H) / 2 - (W < 500 ? 30 : 42);
    const scale = r => span() * mix(squeeze(r), r / far, tilt) * mix(1, zoom, tilt);
    const perAU = () => span() / far * zoom;
    function place(p) {
      const q = [p[0] - center[0] * tilt, p[1] - center[1] * tilt, p[2] - center[2] * tilt], r = Math.hypot(...q) || 1e-9, rr = Math.hypot(...p) || 1e-9;
      // Flat measures from the star, 3D from what it turns around.
      const flat = span() * squeeze(rr) / rr, deep = perAU();
      const v = [mix(p[0] * flat, q[0] * deep, tilt), mix(p[1] * flat, q[1] * deep, tilt), mix(p[2] * flat, q[2] * deep, tilt)];
      const x = -v[0], y = v[2], c = Math.cos(yaw), s = Math.sin(yaw), px = x * c - y * s, py = x * s + y * c;
      const m = tilt * Math.min(1, framed / zoom); // zoomed in, what it turns around moves to the middle
      return [W / 2 + px + shift[0] * m, H / 2 - (py * Math.sin(pitch) + v[1] * Math.cos(pitch)) + shift[1] * m, -py * Math.cos(pitch) + v[1] * Math.sin(pitch)];
    }
    const line = pts => 'M' + pts.map(q => q[0].toFixed(1) + ' ' + q[1].toFixed(1)).join('L');
    const inReach = (a, t) => dist(a.p, t.p) <= RANGE;

    function draw() {
      raf = 0; if (!W) return;
      const from = over || pinned;
      for (const t of things) t.q = place(t.p);
      // On the flat map a gate that sits on its planet steps aside.
      if (tilt < 1) for (const t of things) { if (t.kind !== 'gate') continue; for (let i = 0; i < 8; i++) { const hit = things.find(o => o !== t && (o.kind !== 'gate' || o.set) && Math.hypot(o.q[0] - t.q[0], o.q[1] - t.q[1]) < 19); if (!hit) break; const a = Math.atan2(t.q[1] - H / 2, t.q[0] - W / 2) + i * 0.55, k = 1 - tilt; t.q = [mix(t.q[0], hit.q[0] + Math.cos(a) * 20, k), mix(t.q[1], hit.q[1] + Math.sin(a) * 20, k), t.q[2]]; if (k < 1) break; } t.set = true; }
      things.forEach(t => { t.set = false; });
      const star = by.get('star').q;
      for (const { r, e, t } of rings) { const pts = []; for (let i = 0; i <= 72; i++) { const a = i / 72 * Math.PI * 2; pts.push(place([Math.cos(a) * r, 0, Math.sin(a) * r])); } set(e, { d: line(pts), opacity: tilt }); const q = pts[54]; set(t, { x: q[0], y: q[1] - 4, opacity: tilt }); }
      for (const t of bodies) {
        if (t.arcs) { // the orbit, brightest behind its planet
          const R = Math.hypot(t.p[0], t.p[2]), a0 = Math.atan2(t.p[2], t.p[0]), part = [[0, 1], [0, 0.42], [0, 0.22], [0, 0.09]];
          t.arcs.forEach((e, i) => { const pts = [], n = i ? 26 : 90; for (let j = 0; j <= n; j++) { const a = a0 - (part[i][1] * j / n) * Math.PI * 2; pts.push(place([Math.cos(a) * R, t.p[1] * Math.cos(a - a0), Math.sin(a) * R])); } e.setAttribute('d', line(pts)); });
          const dx = star[0] - t.q[0], dy = star[1] - t.q[1], l = Math.hypot(dx, dy) || 1; set(t.fill, { fx: 0.5 + dx / l * 0.32, fy: 0.5 + dy / l * 0.32 });
        }
        set(t.drop, { d: line([t.q, place([t.p[0], 0, t.p[2]])]), opacity: tilt });
      }
      const deep = from && tilt > 0.6 ? (tilt - 0.6) / 0.4 : 0; gScan.style.opacity = deep;
      if (deep) { const R = RANGE * perAU(), q = from.q; set(sphere, { cx: q[0], cy: q[1], r: R }); set(girdle, { cx: q[0], cy: q[1], rx: R, ry: R * Math.sin(pitch) }); }
      // Marks, the nearest last.
      [...things].sort((a, b) => (a === from) - (b === from) || a.q[2] - b.q[2]).forEach((t, i) => { if (gMark.children[i] !== t.g && tilt) gMark.insertBefore(t.g, gMark.children[i] || null); t.g.setAttribute('transform', `translate(${t.q[0].toFixed(1)} ${t.q[1].toFixed(1)})`);
        t.g.classList.toggle('is-from', t === from); t.g.classList.toggle('is-pinned', t === pinned); t.g.classList.toggle('is-in', !!from && t !== from && inReach(from, t)); t.g.classList.toggle('is-out', !!from && t !== from && !inReach(from, t)); t.g.setAttribute('aria-pressed', t === pinned); });
      if (from && gMark.lastChild !== from.g) gMark.append(from.g);
      labels(from);
    }
    function labels(from) {
      const fs = parseFloat(getComputedStyle(gLabel).fontSize), boxes = things.map(t => [t.q[0] - t.size - 2, t.q[1] - t.size - 2, t.q[0] + t.size + 2, t.q[1] + t.size + 2]);
      const order = [...bodies].sort((a, b) => (b === from) - (a === from) || (a.kind === 'planet') - (b.kind === 'planet'));
      for (const t of order) {
        const sec = t.kind === 'gate' ? ' ' + secShown(t.security).toFixed(1) : '';
        t.label.replaceChildren(el('tspan', { class: 'sm-n' }, t.short)); if (sec) { const s = el('tspan', { class: 'sm-s' }, sec); s.style.fill = t.color; t.label.append(s); } const s1 = el('tspan', { class: 'sm-d' }); t.label.append(s1);
        t.label.classList.toggle('is-out', !!from && t !== from && !inReach(from, t));
        const h = fs + 2, gap = t.size + (from ? 9 : 5), X = t.q[0], Y = t.q[1], out = X >= W / 2 ? 1 : -1, down = Y >= H / 2 ? 1 : -1;
        let done = false;
        // A crowded planet gives up the unit before its distance.
        for (const unit of from && t !== from ? t.kind === 'planet' ? [' AU', ''] : [' AU'] : [null]) {
        const far1 = unit === null ? '' : ' ' + au(dist(from.p, t.p)) + unit, w = (t.short.length * 0.56 + sec.length * 0.5 + far1.length * 0.46) * fs + 3; s1.textContent = far1;
        for (const m of [1, 1.7, 2.6, 3.6]) { for (const [dx, dy, side] of [[out * gap * m, 0, out], [-out * gap * m, 0, -out], [0, down * (gap * m + 4), 0], [0, -down * (gap * m + 4), 0], [out * gap * 0.8, down * gap * m, out], [out * gap * 0.8, -down * gap * m, out], [-out * gap * 0.8, down * gap * m, -out], [-out * gap * 0.8, -down * gap * m, -out]]) {
          const x = X + dx, y = Y + dy, l = side > 0 ? x : side < 0 ? x - w : x - w / 2, b = [l, y - h / 2, l + w, y + h / 2];
          if (b[0] < 3 || b[2] > W - 3 || b[1] < 3 || b[3] > H - 3 || boxes.some((c, i) => things[i] !== t && b[0] < c[2] && b[2] > c[0] && b[1] < c[3] && b[3] > c[1]) || (m > 1 && t.kind === 'planet' && tilt)) continue;
          boxes.push(b); set(t.label, { x, y, 'text-anchor': side > 0 ? 'start' : side < 0 ? 'end' : 'middle' }); done = true; break;
        } if (done) break; }
        if (done) break; }
        t.label.style.display = done ? '' : 'none';
      }
      // The rings' figures take what room is left.
      for (const { r, t } of rings) { const x = +t.getAttribute('x'), y = +t.getAttribute('y') - 4, w = (r + ' AU').length * 3.4 + 2, b = [x - w, y - 7, x + w, y + 7], free = !boxes.some(c => b[0] < c[2] && b[2] > c[0] && b[1] < c[3] && b[3] > c[1]); t.style.display = free ? '' : 'none'; if (free) boxes.push(b); }
    }
    // The zoom and the shift that put everything in view, turned around that place.
    function fits(at, y, p) {
      const c = Math.cos(y), s = Math.sin(y), u = span() / far, side = W < 500 ? 46 : 120, box = [0, 0, 0, 0];
      for (const t of bodies) { const [a, b, d] = t.p.map((v, i) => (v - at[i]) * u), X = -a * c - d * s, Y = (-a * s + d * c) * Math.sin(p) + b * Math.cos(p); box[0] = Math.min(box[0], X); box[1] = Math.max(box[1], X); box[2] = Math.min(box[2], Y); box[3] = Math.max(box[3], Y); }
      const k = clamp(Math.min((W - 2 * side) / (box[1] - box[0] || 1), (H - 88) / (box[3] - box[2] || 1)), 0.6, 24);
      return { zoom: k, shift: [-(box[0] + box[1]) / 2 * k, (box[2] + box[3]) / 2 * k] };
    }
    const whole = () => { const at = pinned ? pinned.p : [0, 0, 0]; return { ...VIEW3D, center: at, ...fits(at, VIEW3D.yaw, VIEW3D.pitch) }; };
    const redraw = () => { raf ||= requestAnimationFrame(draw); };

    // --- The answer, in words ---
    function say() {
      const from = over || pinned; strip.classList.toggle('is-on', !!from); strip.replaceChildren();
      if (!from) { strip.append(mk('span', '', (touch ? 'Tap' : 'Click') + ' a celestial to view D-Scan range'), mk('small', '', 'It is 14.36 AU for every ship')); return; }
      const rest = bodies.filter(t => t !== from), seen = rest.filter(t => inReach(from, t)), out = rest.filter(t => !inReach(from, t));
      const a = mk('span'), what = from.kind === 'planet' ? [from.type + ' planet', from.moons && plural(from.moons, 'moon'), from.belts && plural(from.belts, 'belt'), from.stations && plural(from.stations, 'station')].filter(Boolean).join(', ') : from.kind === 'gate' ? 'Security ' + secShown(from.security).toFixed(1) : (cls + ' star').trim();
      a.append(mk('b', '', from.name), mk('i', '', what));
      const b = mk('span', 'sm-sum'); b.append(mk('b', '', `${seen.length} of ${rest.length}`), ' other planets and gates within 14.36 AU');
      // Whichever list is shorter tells more.
      strip.append(a, b, mk('small', '', !seen.length ? 'No planet or gate is in reach' : !out.length ? 'All of them are in reach' : seen.length < out.length ? 'In reach: ' + seen.map(t => t.short).join(', ') : 'Out of reach: ' + out.map(t => t.short).join(', ')));
    }
    function pin(t) { pinned = pinned === t ? null : t; over = null; choice.hidden = true; if (tilt === 1) { const at = pinned ? pinned.p : [0, 0, 0]; glide({ center: at, ...fits(at, yaw, pitch) }); } say(); redraw(); }
    function hover(t) { if (over === t) return; over = t; say(); redraw(); }

    // --- Moving the view ---
    let run = 0;
    function glide(to, ms = 420) {
      const a = { tilt, yaw, pitch, zoom, center: [...center], shift: [...shift] }, b = { ...a, ...to }, me = ++run, t0 = performance.now(); if (calm) ms = 0;
      const step = now => { if (me !== run) return; const t = ms ? clamp((now - t0) / ms, 0, 1) : 1, e = t < 0.5 ? 4 * t ** 3 : 1 - (-2 * t + 2) ** 3 / 2; tilt = mix(a.tilt, b.tilt, e); yaw = mix(a.yaw, b.yaw, e); pitch = mix(a.pitch, b.pitch, e); zoom = Math.exp(mix(Math.log(a.zoom), Math.log(b.zoom), e)); center = a.center.map((v, i) => mix(v, b.center[i], e)); shift = a.shift.map((v, i) => mix(v, b.shift[i], e)); if (to.shift) framed = zoom; draw(); if (t < 1) requestAnimationFrame(step); };
      requestAnimationFrame(step);
    }
    function turn(k, ms = 900) { view = k; root.classList.toggle('is-3d', k === '3d'); modes.forEach(([m, b]) => { b.className = m === k ? 'on' : ''; b.setAttribute('aria-pressed', m === k); }); glide(k === '3d' ? { tilt: 1, ...whole() } : { tilt: 0, yaw: 0, pitch: Math.PI / 2, zoom: 1, center: [0, 0, 0], shift: [0, 0] }, ms); }
    fit.onclick = () => glide(whole());
    // The flat map always shows the whole system, so from there out is out.
    const past = z => leave && (view === 'flat' || z < whole().zoom * 0.75);
    function zoomBy(f) {
      if (f < 1 && past(zoom * f)) leave();
      else if (view === '3d') glide({ zoom: clamp(zoom * f, 0.6, 24) }, 260);
    }

    // --- Pointer and keys: hover previews, a press pins, a drag turns ---
    const near = (x, y, d) => things.filter(t => Math.hypot(t.q[0] - x, t.q[1] - y) < Math.max(d, t.size + 4)).sort((a, b) => Math.hypot(a.q[0] - x, a.q[1] - y) - Math.hypot(b.q[0] - x, b.q[1] - y));
    const at = e => { const r = svg.getBoundingClientRect(); return [e.clientX - r.left, e.clientY - r.top]; };
    let down = null; const fingers = new Map();
    svg.addEventListener('pointerdown', e => { down = { x: e.clientX, y: e.clientY, yaw, pitch, zoom, moved: false }; if (view === '3d' || leave) { svg.setPointerCapture(e.pointerId); fingers.set(e.pointerId, e); if (fingers.size === 2) { const [a, b] = [...fingers.values()]; down.gap = Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY); } run++; } });
    svg.addEventListener('pointermove', e => {
      if (down && (Math.abs(e.clientX - down.x) + Math.abs(e.clientY - down.y) > 6)) down.moved = true;
      if (down && down.moved && fingers.size) { fingers.set(e.pointerId, e); if (fingers.size === 2 && down.gap) { const [a, b] = [...fingers.values()], k = Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY) / down.gap; if (k < 0.8 && past(down.zoom * k)) { fingers.clear(); down = null; leave(); return; } if (view === '3d') zoom = clamp(down.zoom * k, 0.6, 24); } else if (view === '3d') { yaw = down.yaw - (e.clientX - down.x) * 0.008; pitch = clamp(down.pitch + (e.clientY - down.y) * 0.006, 0.02, Math.PI / 2); } redraw(); return; }
      if (e.pointerType === 'mouse' && !down) { const t = near(...at(e), 14)[0] || null; hover(t); svg.classList.toggle('is-over', !!t); }
    });
    const lift = e => { fingers.delete(e.pointerId); }; svg.addEventListener('pointercancel', e => { lift(e); down = null; }); svg.addEventListener('pointerleave', () => { if (!down) hover(null); });
    let dragged = false;
    svg.addEventListener('pointerup', e => { lift(e); dragged = !!down?.moved; down = null; });
    // On the click, not before it: a list opened sooner would take the same tap.
    svg.addEventListener('click', e => {
      if (dragged) { dragged = false; return; } const [x, y] = at(e), hits = near(x, y, e.pointerType === 'mouse' ? 14 : 24);
      if (!hits.length) { choice.hidden = true; if (pinned) pin(pinned); return; }
      // A finger covers more than one: ask which.
      if (e.pointerType !== 'mouse' && hits.length > 1) { choice.replaceChildren(...hits.map(t => { const b = mk('button', '', t.name); b.type = 'button'; b.onclick = () => { if (pinned !== t) pin(t); else choice.hidden = true; }; return b; })); choice.hidden = false; choice.style.left = clamp(x - 90, 6, W - choice.offsetWidth - 6) + 'px'; choice.style.top = clamp(y + 16, 6, H - choice.offsetHeight - 6) + 'px'; return; }
      pin(hits[0]);
    });
    svg.addEventListener('wheel', e => { if (!leave && (view !== '3d' || !(e.ctrlKey || e.metaKey))) return; e.preventDefault(); const z = zoom * Math.exp(-e.deltaY * (e.deltaMode === 1 ? 0.032 : 0.002)); if (e.deltaY > 0 && past(z)) leave(); else if (view === '3d') { zoom = clamp(z, 0.6, 24); redraw(); } }, { passive: false });
    svg.addEventListener('keydown', e => { const t = by.get(e.target.dataset?.key); if (t && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); pin(t); } if (e.key === 'Escape' && pinned) { e.preventDefault(); pin(pinned); } });
    new ResizeObserver(() => { W = plot.clientWidth; H = plot.clientHeight; set(svg, { viewBox: `0 0 ${W} ${H}`, width: W, height: H }); draw(); }).observe(plot);
    say();
    return { zoomBy, fit: () => { if (view === '3d') glide(whole()); } };
  };
})();
