/* map.js -- the universe map (map.html).
 *
 * Draws New Eden's known space on one canvas from the stored map
 * payload (universe_map.go), in two views:
 *
 *   - New Eden: every system at its true top-down position. Region
 *     names label the picture; system names appear as you zoom in.
 *   - Tactical: one region alone, on its own decluttered layout
 *     (computed at import, never here), every system named, gates to
 *     neighbouring regions drawn as labeled stubs that lead there.
 *
 * Clicking a region name enters its tactical view; zooming back
 * out of one returns to New Eden at the same place. Zooming deep
 * into a region enters it too, but only when the "Zoom to
 * tactical" preference is on (it is off by default). The search,
 * the system card and the region index enter one directly. The
 * URL keeps ?region= and ?system=, so a view can be shared.
 *
 * Canvas 2D, drawn on demand: the gate network is a few Path2D
 * batches per view in world coordinates (in New Eden, by line
 * class: in-region jumps solid, region-border jumps dashed, each
 * in its lower end's security color); systems are batched by
 * security color; labels are culled against an occupancy grid so
 * they never pile up.
 * Colors come from the page: the legend's .sec-N swatches and the
 * --map-* tokens in map.css, re-read when the theme changes.
 */
(function () {
  "use strict";

  /**
   * The stored payload (Go: universeMapPayload, universe_map.go).
   * Systems are columnar: index i is one system across every array.
   * @typedef {Object} UniversePayload
   * @property {number} v
   * @property {{id:number,name:string,x:number,y:number,px:number,py:number}[]} regions
   *   x, y: label point in the universe frame; px, py: in the projected
   *   frame.
   * @property {{id:number,name:string,r:number}[]} cons  r: region index.
   * @property {{id:number[],n:string[],x:number[],y:number[],px:number[],py:number[],s:number[],r:number[],c:number[],f:number[],p:number[]}} sys
   *   x, y: universe frame (0..10000); px, py: projected frame;
   *   s: true security; r: region index; c: constellation index (-1 none);
   *   f: faction ID; p: label prominence (higher names first).
   * @property {number[]} gates  stargate pairs as flattened index pairs.
   */

  // One fetch per payload URL for the life of the page shell: the
  // URL is content-hashed, so a swap back to the map redraws from
  // memory.
  var payloads = {};
  function loadPayload(url) {
    if (!payloads[url]) {
      payloads[url] = fetch(url, { credentials: "same-origin" }).then(function (r) {
        if (!r.ok) throw new Error("HTTP " + r.status);
        return r.json();
      });
      payloads[url].catch(function () { delete payloads[url]; });
    }
    return payloads[url];
  }

  // --- Security, as EVE shows it (core_linkfuncs.go secRound) ---
  function secRounded(s) {
    var r = Math.sign(s) * Math.round(Math.abs(s) * 10) / 10;
    if (s > 0 && s < 0.05) r = 0.1;
    return r;
  }
  function secTier(s) {
    var r = secRounded(s);
    return r <= 0 ? 0 : Math.round(r * 10);
  }
  function secText(s) {
    var r = secRounded(s);
    return (r === 0 ? 0 : r).toFixed(1);
  }

  // A gate line wears the security class of its lower-security
  // end -- the end that decides how dangerous the jump is: 0 high
  // (0.45 and up), 1 low (0.05 to 0.45), 2 null (below 0.05). A
  // jump that crosses a region border is drawn dashed; the draw
  // batch index is the class, plus 3 for a border crossing, so
  // the web strokes in at most six batches: three solid, three
  // dashed.
  function gateClass(sa, sb) {
    var m = Math.min(sa, sb);
    return m >= 0.45 ? 0 : m >= 0.05 ? 1 : 2;
  }
  function gateBatch(sa, sb, ra, rb) {
    return gateClass(sa, sb) + (ra !== rb ? 3 : 0);
  }

  // Region names thin out as system names take over, but never
  // vanish: the name stays readable (and clickable) however deep
  // the zoom, so it can always carry the reader into the region.
  function regionLabelAlpha(f) {
    return f > 6 ? Math.max(0.55, 1 - (f - 6) / 14) : 1;
  }
  // System names are rationed by zoom tier, f the multiple of
  // the fit zoom: at 0 the region names are the picture and no
  // system is named; at 1 a few regions fill the view and names keep
  // apart (labelRoom), the prominent systems first, so the tier
  // stays readable however dense the cluster; at 2 a single
  // region or less fills the view and every system in view is
  // named. A pure function of the view's scale: the tier changes
  // with the same redraw that settles the picture, never mid-way
  // through a separate pass.
  function labelTier(f) {
    return f <= 6 ? 0 : f <= 24 ? 1 : 2;
  }
  // labelRoom is the clear space, in pixels, a system's name keeps on
  // each side in the middle tier: wide where the tier starts, none where
  // it ends. The zoom alone sets it, so the same names win wherever the
  // view is dragged.
  function labelRoom(f) { return Math.max(0, 26 * (1 - Math.log(f / 6) / Math.log(4))); }
  // boxesOverlap is the label collision rule: the box x, y, w, h
  // against a placed box [x, y, w, h]. Edges that merely touch
  // do not collide.
  function boxesOverlap(x, y, w, h, o) {
    return x < o[0] + o[2] && x + w > o[0] && y < o[1] + o[3] && y + h > o[1];
  }
  // The mousewheel always zooms about the cursor, never pans:
  // wheel up (negative delta) zooms in, wheel down zooms out. A
  // pinch (browsers send it as a wheel with ctrlKey set) zooms
  // faster. Panning stays on drag and the arrow/WASD keys.
  function wheelZoomFactor(dy, pinch) {
    return Math.exp(-dy * (pinch ? 0.012 : 0.0024));
  }
  // Zoomed-out picking: a system with something on it (interest
  // w, 0 to 1) reaches farther than a bare one, and at a similar
  // distance wins; a system right under the pointer (within dot)
  // still beats everything.
  function pickReach(w) { return 14 + 10 * w; }
  function pickScore(d, w, dot) {
    return d <= dot * dot ? d - 1e6 : (d + 4) / ((1 + 3 * w) * (1 + 3 * w));
  }
  // A shareable view: the camera centre (in whichever world the
  // map is showing) and its zoom as a multiple of the fit zoom.
  function formatView(x, y, f) {
    return Math.round(x) + "," + Math.round(y) + "," + Math.round(f * 1000) / 1000;
  }
  function parseView(s) {
    if (!s) return null;
    var p = String(s).split(",");
    if (p.length !== 3) return null;
    var x = +p[0], y = +p[1], f = +p[2];
    if (!isFinite(x) || !isFinite(y) || !isFinite(f) || f <= 0) return null;
    return { x: x, y: y, f: f };
  }
  // --- Sovereignty territory: field and outlines ---
  // territoryField: who holds each cell of a grid over bounds b
  // ([x0, y0, x1, y1], gw cells across). Every source (flat arrays:
  // owner o, position x/y, strength w) pulls on the land around it,
  // less by the square of the distance (counted in units) and not at
  // all past reach. What an owner's sources pull adds up, so its
  // systems hold the space between them as one body, a big holding
  // reaches farther than a lone system, and close by a system still
  // wins its own ground. Each cell keeps its strongest holder and how
  // hard the runner-up pulls: the border runs where the two are equal.
  var TERRITORY_CORE = 0.05;
  function territoryField(src, b, gw, unit, reach) {
    var cell = (b[2] - b[0]) / gw, gh = Math.max(1, Math.ceil((b[3] - b[1]) / cell)), N = gw * gh;
    var best = new Float32Array(N), second = new Float32Array(N), acc = new Float32Array(N);
    var who = new Int32Array(N).fill(-1);
    var per = cell * cell / (unit * unit), end = 1 / (TERRITORY_CORE + reach * reach);
    reach *= unit / cell;
    var byOwner = {};
    for (var n = 0; n < src.o.length; n++) (byOwner[src.o[n]] = byOwner[src.o[n]] || []).push(n);
    Object.keys(byOwner).forEach(function (ok) {
      var x0 = gw, y0 = gh, x1 = -1, y1 = -1, x, y, q;
      byOwner[ok].forEach(function (n) {
        var cx = (src.x[n] - b[0]) / cell - 0.5, cy = (src.y[n] - b[1]) / cell - 0.5, w = src.w[n];
        var ay = Math.max(0, Math.ceil(cy - reach)), by = Math.min(gh - 1, Math.floor(cy + reach));
        if (ay < y0) y0 = ay; if (by > y1) y1 = by;
        for (y = ay; y <= by; y++) {
          var dy2 = (y - cy) * (y - cy), half = Math.sqrt(reach * reach - dy2), row = y * gw;
          var ax = Math.max(0, Math.ceil(cx - half)), bx = Math.min(gw - 1, Math.floor(cx + half));
          if (ax < x0) x0 = ax; if (bx > x1) x1 = bx;
          for (x = ax; x <= bx; x++) acc[row + x] += w * (1 / (TERRITORY_CORE + per * ((x - cx) * (x - cx) + dy2)) - end);
        }
      });
      for (y = y0; y <= y1; y++) for (x = x0; x <= x1; x++) {
        q = y * gw + x;
        var v = acc[q];
        if (v > best[q]) { second[q] = best[q]; best[q] = v; who[q] = +ok; }
        else if (v > second[q]) second[q] = v;
        acc[q] = 0;
      }
    });
    return { gw: gw, gh: gh, cell: cell, x0: b[0], y0: b[1], best: best, second: second, who: who };
  }
  // territoryLead: how far holder o is ahead in cell q, below zero where
  // it does not have it: as far behind as the one that leads is ahead, so
  // both sides of a border put it in the same place.
  function territoryLead(F, floor, q, o) {
    if (q < 0) return -floor;
    var lead = Math.min(F.best[q] - floor, F.best[q] - F.second[q]);
    return F.who[q] === o ? lead : -Math.abs(lead);
  }
  // territoryPieces: the pieces the land falls into, numbered from 1:
  // cells of one holder that touch, where it leads. Cells that touch at
  // a corner join where the outline does.
  function territoryPieces(F, floor) {
    var gw = F.gw, N = F.who.length, piece = new Int32Array(N), last = 0;
    for (var from = 0; from < N; from++) {
      if (piece[from] || !(territoryLead(F, floor, from, F.who[from]) > 0)) continue;
      var todo = [from], o = F.who[from];
      piece[from] = ++last;
      while (todo.length) {
        var q = todo.pop(), x = q % gw;
        for (var dy = -gw; dy <= gw; dy += gw) for (var dx = x ? -1 : 0; dx <= (x < gw - 1 ? 1 : 0); dx++) {
          var t = q + dy + dx;
          if (t < 0 || t >= N || piece[t] || !(territoryLead(F, floor, t, o) > 0)) continue;
          if (dx && dy && !(territoryLead(F, floor, q, o) + territoryLead(F, floor, t, o) + territoryLead(F, floor, q + dx, o) + territoryLead(F, floor, q + dy, o) > 0)) continue;
          piece[t] = last;
          todo.push(t);
        }
      }
    }
    return piece;
  }
  // territoryOutlines: every holder's land as closed outlines in world
  // units, by holder. Traced (marching squares) where a holder's lead
  // over the runner-up, or its strength over floor, crosses zero, the
  // crossing placed between cell centres by the values, then rounded
  // twice (Chaikin): smooth at any zoom, with no grid steps. One pass
  // over the grid serves every holder; a square is looked at only for
  // the holders of its corners, the only ones that can lead there. Where
  // three or more borders come together they share one point (meet), which
  // the rounding keeps, so no gap opens between them.
  function territoryOutlines(F, floor) {
    var gw = F.gw, gh = F.gh, who = F.who;
    // Edge ids: horizontal (x,y)-(x+1,y) is 2*((y+1)*W+(x+1)),
    // vertical (x,y)-(x,y+1) the same plus one; W spans the grid and
    // the ring of empty cells around it.
    var W = gw + 2, st = {}, met = 0;
    function g(q, o) { return territoryLead(F, floor, q, o); }
    function at(x, y) { return x >= 0 && y >= 0 && x < gw && y < gh ? y * gw + x : -1; }
    function edge(s, x, y, vert, ga, gb) {
      var id = 2 * ((y + 1) * W + (x + 1)) + (vert ? 1 : 0);
      if (!s.pts[id]) {
        var t = ga / (ga - gb);
        s.pts[id] = [F.x0 + (x + (vert ? 0 : t) + 0.5) * F.cell, F.y0 + (y + (vert ? t : 0) + 0.5) * F.cell];
      }
      return id;
    }
    // meet: the point where the borders in a square come together, the
    // middle of where they enter it; none where a holder's land joins
    // across a diagonal and parts the others.
    function meet(x, y, qs) {
      var lead = qs.map(function (q) { return territoryLead(F, floor, q, who[q]); });
      if (Math.min.apply(null, lead) <= 0) return null;
      var px = 0, py = 0, n = 0;
      for (var e = 0; e < 4; e++) {
        var f = (e + 1) % 4, t = lead[e] / (lead[e] + lead[f]);
        if (who[qs[e]] === who[qs[f]]) continue;
        px += [t, 1, 1 - t, 0][e];
        py += [0, t, 1, 1 - t][e];
        n++;
      }
      if ([0, 1].some(function (c) {
        var o = who[qs[c]];
        return o === who[qs[c + 2]] && qs.reduce(function (sum, q) { return sum + g(q, o); }, 0) > 0;
      })) return null;
      return [F.x0 + (x + px / n + 0.5) * F.cell, F.y0 + (y + py / n + 0.5) * F.cell, true];
    }
    function seg(s, a, b, by) {
      if (by) {
        s.pts[--met] = by;
        seg(s, a, met);
        a = met;
      }
      s.segs.push(a, b);
      var n = s.segs.length / 2 - 1;
      (s.ends[a] = s.ends[a] || []).push(n);
      (s.ends[b] = s.ends[b] || []).push(n);
    }
    function trace(o, x, y, qa, qb, qc, qd, by) {
      var a = g(qa, o), b = g(qb, o), c = g(qc, o), d = g(qd, o);
      var k = (a > 0 ? 8 : 0) | (b > 0 ? 4 : 0) | (c > 0 ? 2 : 0) | (d > 0 ? 1 : 0);
      if (k === 0 || k === 15) return;
      var s = st[o] || (st[o] = { pts: {}, segs: [], ends: {} });
      var mid = a + b + c + d > 0;
      // Top, right, bottom, left edges of the square, made on demand.
      var T = k === 3 || k === 12 || k === 1 || k === 14 || k === 2 || k === 13 ? -1 : edge(s, x, y, false, a, b);
      var R = k === 1 || k === 14 || k === 6 || k === 9 || k === 7 || k === 8 ? -1 : edge(s, x + 1, y, true, b, c);
      var B = k === 4 || k === 11 || k === 3 || k === 12 || k === 7 || k === 8 ? -1 : edge(s, x, y + 1, false, d, c);
      var L = k === 2 || k === 13 || k === 4 || k === 11 || k === 6 || k === 9 ? -1 : edge(s, x, y, true, a, d);
      switch (k) {
        case 1: case 14: seg(s, L, B, by); break;
        case 2: case 13: seg(s, B, R, by); break;
        case 3: case 12: seg(s, L, R, by); break;
        case 4: case 11: seg(s, T, R, by); break;
        case 6: case 9: seg(s, T, B, by); break;
        case 7: case 8: seg(s, L, T, by); break;
        case 5: if (mid) { seg(s, L, T, by); seg(s, B, R, by); } else { seg(s, T, R, by); seg(s, L, B, by); } break;
        case 10: if (mid) { seg(s, T, R, by); seg(s, L, B, by); } else { seg(s, L, T, by); seg(s, B, R, by); } break;
      }
    }
    for (var y = -1; y < gh; y++) {
      for (var x = -1; x < gw; x++) {
        var qa = at(x, y), qb = at(x + 1, y), qc = at(x + 1, y + 1), qd = at(x, y + 1);
        var wa = qa < 0 ? -1 : who[qa], wb = qb < 0 ? -1 : who[qb], wc = qc < 0 ? -1 : who[qc], wd = qd < 0 ? -1 : who[qd];
        if (wa < 0 && wb < 0 && wc < 0 && wd < 0) continue;
        var by = wa >= 0 && wb >= 0 && wc >= 0 && wd >= 0 && (wa !== wb) + (wb !== wc) + (wc !== wd) + (wd !== wa) > 2 ? meet(x, y, [qa, qb, qc, qd]) : null;
        if (wa >= 0) trace(wa, x, y, qa, qb, qc, qd, by);
        if (wb >= 0 && wb !== wa) trace(wb, x, y, qa, qb, qc, qd, by);
        if (wc >= 0 && wc !== wa && wc !== wb) trace(wc, x, y, qa, qb, qc, qd, by);
        if (wd >= 0 && wd !== wa && wd !== wb && wd !== wc) trace(wd, x, y, qa, qb, qc, qd, by);
      }
    }
    // Chain each holder's segments into closed loops, then round them.
    var out = {};
    Object.keys(st).forEach(function (ok) {
      var s = st[ok], segs = s.segs, nseg = segs.length / 2, used = new Uint8Array(nseg), loops = [];
      for (var s0 = 0; s0 < nseg; s0++) {
        if (used[s0]) continue;
        used[s0] = 1;
        var loop = [segs[2 * s0]], cur = segs[2 * s0 + 1], guard = nseg + 2;
        while (cur !== loop[0] && guard-- > 0) {
          loop.push(cur);
          var nx = -1, cand = s.ends[cur];
          for (var ci = 0; ci < cand.length; ci++) if (!used[cand[ci]]) { nx = cand[ci]; break; }
          if (nx < 0) break;
          used[nx] = 1;
          cur = segs[2 * nx] === cur ? segs[2 * nx + 1] : segs[2 * nx];
        }
        if (loop.length < 3) continue;
        var sm = loop.map(function (id) { return s.pts[id]; });
        for (var pass = 0; pass < 2; pass++) {
          var rough = sm;
          sm = [];
          for (var i = 0; i < rough.length; i++) {
            var p = rough[i], q = rough[(i + 1) % rough.length];
            if (p[2]) sm.push(p);
            sm.push([0.75 * p[0] + 0.25 * q[0], 0.75 * p[1] + 0.25 * q[1]], [0.25 * p[0] + 0.75 * q[0], 0.25 * p[1] + 0.75 * q[1]]);
          }
        }
        loops.push(sm);
      }
      if (loops.length) out[ok] = loops;
    });
    return out;
  }
  // territoryLoops: one holder's outlines (territoryOutlines).
  function territoryLoops(F, o, floor) { return territoryOutlines(F, floor)[o] || []; }

  // sovFieldKey names a built territory field: the view, the
  // coordinate frame it was traced from, and the NPC setting.
  // The frame belongs in the key: a field built from one frame's
  // positions is wrong ground in the other, and with both frames
  // cached, toggling the projection redraws territory from the
  // field built for the frame now in use (the frame-dependent
  // fitK rides along inside the field, under the same key).
  function sovFieldKey(mode, region, npc, projOn) {
    return (mode === "universe" ? "u" : "r" + region) + (projOn ? ":p" : ":t") + (npc ? ":n1" : ":n0");
  }
  // viewFits: whether a shared view's centre lies within the bounds
  // being shown ([x0, y0, x1, y1]), a quarter of their size to spare.
  function viewFits(v, b) {
    var mx = (b[2] - b[0]) * 0.25, my = (b[3] - b[1]) * 0.25;
    return v.x >= b[0] - mx && v.x <= b[2] + mx && v.y >= b[1] - my && v.y <= b[3] + my;
  }
  // The zoom that fits a route's span (dx by dy world units) into
  // the free part of the canvas (fw by fh px), pad px to spare.
  function routeFitScale(dx, dy, fw, fh, pad) {
    return Math.min((fw - 2 * pad) / Math.max(dx, 1), (fh - 2 * pad) / Math.max(dy, 1));
  }

  // --- Graph: derived once per payload ---
  function prepare(P) {
    if (P._g) return P._g;
    var S = P.sys, n = S.id.length, i, j, a, b;
    var adj = new Array(n), tier = new Uint8Array(n), lower = new Array(n);
    var byID = {};
    for (i = 0; i < n; i++) {
      adj[i] = [];
      tier[i] = secTier(S.s[i]);
      lower[i] = S.n[i].toLowerCase();
      byID[S.id[i]] = i;
    }
    for (i = 0; i < P.gates.length; i += 2) {
      a = P.gates[i]; b = P.gates[i + 1];
      adj[a].push(b); adj[b].push(a);
    }
    // The projected frame, for payloads that carry one; older
    // payloads fall back to the true frame throughout.
    var px = S.px && S.px.length === n ? S.px : S.x;
    var py = S.py && S.py.length === n ? S.py : S.y;
    var R = P.regions.length;
    var members = [], bounds = [], pbounds = [], exits = [], regionByID = {};
    for (j = 0; j < R; j++) {
      members.push([]); exits.push([]);
      bounds.push([Infinity, Infinity, -Infinity, -Infinity]);
      pbounds.push([Infinity, Infinity, -Infinity, -Infinity]);
      regionByID[P.regions[j].id] = j;
    }
    for (i = 0; i < n; i++) {
      var r = S.r[i], bb = bounds[r], pb = pbounds[r];
      members[r].push(i);
      if (S.x[i] < bb[0]) bb[0] = S.x[i];
      if (S.y[i] < bb[1]) bb[1] = S.y[i];
      if (S.x[i] > bb[2]) bb[2] = S.x[i];
      if (S.y[i] > bb[3]) bb[3] = S.y[i];
      if (px[i] < pb[0]) pb[0] = px[i];
      if (py[i] < pb[1]) pb[1] = py[i];
      if (px[i] > pb[2]) pb[2] = px[i];
      if (py[i] > pb[3]) pb[3] = py[i];
      for (j = 0; j < adj[i].length; j++) {
        if (S.r[adj[i][j]] !== r) exits[r].push([i, adj[i][j]]);
      }
    }
    // Constellation label points, in both frames.
    var C = P.cons.length, cu = [], cp = [], cn = new Array(C);
    for (j = 0; j < C; j++) { cu.push([0, 0]); cp.push([0, 0]); cn[j] = 0; }
    for (i = 0; i < n; i++) {
      var c = S.c[i];
      if (c < 0) continue;
      cu[c][0] += S.x[i]; cu[c][1] += S.y[i];
      cp[c][0] += px[i]; cp[c][1] += py[i];
      cn[c]++;
    }
    for (j = 0; j < C; j++) {
      if (!cn[j]) continue;
      cu[j][0] /= cn[j]; cu[j][1] /= cn[j];
      cp[j][0] /= cn[j]; cp[j][1] /= cn[j];
    }
    var ux = 0, uy = 0, pux = 0, puy = 0;
    for (i = 0; i < n; i++) {
      if (S.x[i] > ux) ux = S.x[i];
      if (S.y[i] > uy) uy = S.y[i];
      if (px[i] > pux) pux = px[i];
      if (py[i] > puy) puy = py[i];
    }
    var regionLower = P.regions.map(function (rg) { return rg.name.toLowerCase(); });
    // Label precedence: the payload's prominence first (hubs,
    // station systems, the best-connected), then by ID, so the
    // same names win wherever the map is panned. A payload older
    // than the prominence array falls back to gate degree.
    var prom = S.p && S.p.length === n ? S.p : null;
    function byPrio(a, b) { return (prom ? prom[b] - prom[a] : adj[b].length - adj[a].length) || S.id[a] - S.id[b]; }
    var prio = [];
    for (i = 0; i < n; i++) prio.push(i);
    prio.sort(byPrio);
    var membersPrio = members.map(function (m) { return m.slice().sort(byPrio); });
    P._g = {
      prio: prio, membersPrio: membersPrio,
      n: n, adj: adj, tier: tier, lower: lower, byID: byID, regionByID: regionByID,
      members: members, bounds: bounds, pbounds: pbounds, exits: exits, consU: cu, consP: cp,
      uniW: ux, uniH: uy, projW: pux, projH: puy, px: px, py: py, regionLower: regionLower
    };
    return P._g;
  }

  // frameX/frameY are the map's one coordinate choice, for the
  // universe and a region alike (a region is a crop of the same
  // frame): the projected frame when Improved Projection is on,
  // the true frame otherwise. Everything that draws, picks or
  // measures a system goes through them (as wx/wy in the view).
  function frameX(G, S, i, projOn) { return projOn ? G.px[i] : S.x[i]; }
  function frameY(G, S, i, projOn) { return projOn ? G.py[i] : S.y[i]; }

  // --- 3D: the pure part ---
  // orbit3 turns an offset from the pivot in the true frame (dx
  // east, dy south, dh up, all in frame units) into the 3D view:
  // turned about the vertical by yaw, then tilted back by pitch (0
  // looks straight down, as the 2D map does). out gets the offset
  // on the screen plane and the depth toward the viewer. A sphere
  // stays a circle of the same radius (no perspective), so jump
  // ranges and zone bands draw as true circles.
  function orbit3(dx, dy, dh, yaw, pitch, out) {
    var cy = Math.cos(yaw), sy = Math.sin(yaw), cp = Math.cos(pitch), sp = Math.sin(pitch);
    var rx = dx * cy - dy * sy, ry = dx * sy + dy * cy;
    out[0] = rx;
    out[1] = ry * cp - dh * sp;
    out[2] = ry * sp + dh * cp;
    return out;
  }
  // swapStops: for each stop between a jump route's ends, the
  // systems a jump could go through instead: in range of both the
  // stop before and the stop after (near(u) lists where u reaches).
  function swapStops(path, near) {
    var out = [];
    for (var s = 1; s < path.length - 1; s++) {
      var a = near(path[s - 1]), b = near(path[s + 1]), inA = {}, c = [], m;
      for (m = 0; m < a.length; m++) inA[a[m]] = 1;
      for (m = 0; m < b.length; m++) if (inA[b[m]] && b[m] !== path[s]) c.push(b[m]);
      out.push(c);
    }
    return out;
  }
  // bestSwaps: of each stop's stand-ins (swapStops), the few that
  // come closest to the stop the planner chose, judged by the route's
  // preference. Fewest jumps ties every stand-in, so the quietest cyno
  // points come first; least fatigue weighs the light years of the
  // two legs; avoid danger weighs the threat where the cyno is lit. A
  // stand-in clearly worse than the chosen stop is not offered.
  // legs(p, c, n) is the light years from p through c to n; danger(c)
  // the price of lighting a cyno in c (routeCost "calm").
  var SWAP_SHOW = 2, SWAP_LY_SLACK = 1.1, SWAP_LY_PLUS = 0.5, SWAP_DANGER_SLACK = 2;
  function bestSwaps(path, swaps, mode, legs, danger) {
    return swaps.map(function (cands, k) {
      var p = path[k], s = path[k + 1], n = path[k + 2];
      var ly0 = legs(p, s, n), d0 = danger(s);
      var keep = cands.filter(function (c) {
        return mode === "safe" ? legs(p, c, n) <= ly0 * SWAP_LY_SLACK + SWAP_LY_PLUS : danger(c) <= d0 + SWAP_DANGER_SLACK;
      });
      keep.sort(function (a, b) {
        var dd = danger(a) - danger(b), dl = legs(p, a, n) - legs(p, b, n);
        return mode === "safe" ? dl || dd : dd || dl;
      });
      return keep.slice(0, SWAP_SHOW);
    });
  }
  // routeText: a route as plain text for a chat message. The stops sit
  // in a code block, which keeps their columns in Discord and is
  // harmless elsewhere; the map link follows outside it, so chat makes
  // it clickable. r: { head, sub, stops: [{ name, sec, region, leg,
  // mark, alts }], notes, url }. A route too long for one message
  // keeps its ends, its marked stops and its region changes, and
  // counts the systems between.
  var ROUTE_TEXT_MAX = 1800;
  function routeText(r) {
    var stops = r.stops, n = stops.length;
    function pad(t, w) { return t + " ".repeat(Math.max(0, w - t.length)); }
    function render(keep) {
      var w = 0, lw = 0, rw = 0, nw = String(n - 1).length, out = [], gap = 0;
      stops.forEach(function (s, k) {
        if (!keep(k)) return;
        w = Math.max(w, s.name.length);
        lw = Math.max(lw, (s.leg || "").length);
        if (k === 0 || s.region !== stops[k - 1].region) rw = Math.max(rw, s.region.length);
      });
      stops.forEach(function (s, k) {
        if (!keep(k)) { gap++; return; }
        if (gap) { out.push(" ".repeat(nw + 2) + "(" + gap + (gap === 1 ? " system)" : " systems)")); gap = 0; }
        var tail = [pad(k === 0 || s.region !== stops[k - 1].region ? s.region : "", rw)];
        if (s.mark) tail.push(s.mark);
        if (s.alts && s.alts.length) tail.push("or " + s.alts.join(", "));
        var line = " ".repeat(nw - String(k).length) + k + ". " + pad(s.name, w) + " " + " ".repeat(Math.max(0, 4 - s.sec.length)) + s.sec +
          (lw ? "  " + " ".repeat(lw - (s.leg || "").length) + (s.leg || "") : "") + "  " + tail.join("  ");
        out.push(line.replace(/\s+$/, ""));
      });
      var text = "```\n" + r.head + "\n" + r.sub + "\n\n" + out.join("\n") + (r.notes.length ? "\n\n" + r.notes.join("\n") : "") + "\n```";
      return r.url ? text + "\n" + r.url : text;
    }
    var text = render(function () { return true; });
    if (text.length <= ROUTE_TEXT_MAX) return text;
    text = render(function (k) { return k === 0 || k === n - 1 || stops[k].mark || stops[k].region !== stops[k - 1].region; });
    if (text.length <= ROUTE_TEXT_MAX) return text;
    return render(function (k) { return k === 0 || k === n - 1 || !!stops[k].mark; });
  }

  // The Improved Projection's preference key. Keep the "2": the key
  // without it can hold an off that was a default, never a reader's
  // choice.
  var PROJ_PREF_KEY = "evesynapse-map-projection-2";

  // resolveProj settles the projection for one visit: a link's
  // proj= wins for that visit; otherwise the remembered
  // preference; on unless an explicit off is remembered.
  function resolveProj(stored, query) {
    if (query === "1") return true;
    if (query === "0") return false;
    return stored !== "0";
  }

  // --- Live layers: the pure part ---

  /**
   * The live layers payload (Go: mapLayersPayload, map_layers.go).
   * Systems are keyed by ID; joinLayers maps them onto the universe
   * payload's indices. Every layer carries at: its fetch time (unix).
   * @typedef {Object} LayersPayload
   * @property {{at:number,id:number[],ship:number[],pod:number[],npc:number[]}} kills
   * @property {{at:number,id:number[],n:number[]}} jumps
   * @property {{at:number,id:number[],a:number[],f:number[]}} sov  a: alliance index (-1 none); f: NPC faction
   * @property {{id:number,name:string,cap:number}[]} alliances  cap: the capital system (absent when none)
   * @property {{at:number,id:number[],occ:number[],own:number[],state:string[],pct:number[]}} fw
   * @property {{at:number,list:{cons:number,staging:number,sys:number[],state:string,inf:number,boss:boolean,f:number}[]}} inc
   * @property {{id:number,name:string}[]} factions
   * @property {{at:number,list:{id:number,sys:number,who:string,pilots:number,value:number,isk:string,at:number}[]}} battles
   *   the last days' battle reports, most ISK destroyed first
   */

  var FW_STATE = { uncontested: 1, contested: 2, vulnerable: 3, captured: 4 };

  // joinLayers maps a layers payload onto per-system arrays indexed
  // like the universe payload, with each heat layer's maximum.
  function joinLayers(P, L) {
    var G = prepare(P), n = G.n, i, j;
    var J = { at: {}, max: {}, factions: {}, alliances: L.alliances || [], incs: [] };
    function each(part, name, fn) {
      part = part || {};
      J.at[name] = part.at || 0;
      var ids = part.id || [];
      for (j = 0; j < ids.length; j++) {
        i = G.byID[ids[j]];
        if (i !== undefined) fn(i, j, part);
      }
    }
    J.ship = new Int32Array(n); J.pod = new Int32Array(n); J.npc = new Int32Array(n); J.kills = new Int32Array(n);
    each(L.kills, "kills", function (i, j, p) {
      J.ship[i] = p.ship[j]; J.pod[i] = p.pod[j]; J.npc[i] = p.npc[j];
      J.kills[i] = p.ship[j] + p.pod[j];
    });
    J.at.npc = J.at.kills;
    J.jumps = new Int32Array(n);
    each(L.jumps, "jumps", function (i, j, p) { J.jumps[i] = p.n[j]; });
    J.sovA = new Int16Array(n).fill(-1); J.sovF = new Float64Array(n);
    J.sovAdm = new Float32Array(n); J.sovVS = new Float64Array(n); J.sovVE = new Float64Array(n); J.sovSince = new Float64Array(n);
    J.sovContest = {};
    J.allianceMembers = J.alliances.map(function () { return []; });
    J.capOf = J.alliances.map(function (a) { var c = a.cap ? G.byID[a.cap] : undefined; return c === undefined ? -1 : c; });
    each(L.sov, "sov", function (i, j, p) {
      J.sovA[i] = p.a[j];
      J.sovF[i] = p.f[j];
      if (p.adm) { J.sovAdm[i] = p.adm[j]; J.sovVS[i] = p.vs[j]; J.sovVE[i] = p.ve[j]; J.sovSince[i] = p.since[j]; }
      if (p.a[j] >= 0 && J.allianceMembers[p.a[j]]) J.allianceMembers[p.a[j]].push(i);
    });
    ((L.sov && L.sov.contests) || []).forEach(function (c) {
      var ci = G.byID[c.sys];
      if (ci !== undefined) J.sovContest[ci] = c;
    });
    J.fwOcc = new Float64Array(n); J.fwOwn = new Float64Array(n); J.fwState = new Uint8Array(n); J.fwPct = new Uint8Array(n);
    each(L.fw, "fw", function (i, j, p) {
      J.fwOcc[i] = p.occ[j]; J.fwOwn[i] = p.own[j];
      J.fwState[i] = FW_STATE[p.state[j]] || 1; J.fwPct[i] = p.pct[j];
    });
    J.inc = new Uint8Array(n); J.incOf = new Int16Array(n).fill(-1);
    var inc = L.inc || {};
    J.at.inc = inc.at || 0;
    (inc.list || []).forEach(function (x, xi) {
      J.incs.push(x);
      (x.sys || []).forEach(function (id) {
        var s = G.byID[id];
        if (s !== undefined) { J.inc[s] = Math.max(J.inc[s], 1); J.incOf[s] = xi; }
      });
      var st = G.byID[x.staging];
      if (st !== undefined) { J.inc[st] = 2; J.incOf[st] = xi; }
    });
    (L.factions || []).forEach(function (f) { J.factions[f.id] = f.name; });
    ["kills", "npc", "jumps"].forEach(function (k) {
      var arr = J[k], m = 0;
      for (i = 0; i < n; i++) if (arr[i] > m) m = arr[i];
      J.max[k] = m;
    });
    // Threat: the decayed score on a fixed scale (THREAT_TOP is
    // "extreme"), kills in the last hour, the latest kill, camps,
    // and each system's spillover from its gate neighbours.
    J.threat = new Float32Array(n); J.threatHour = new Int32Array(n); J.threatLast = new Float64Array(n);
    each(L.threat, "threat", function (i, j, p) {
      J.threat[i] = p.s[j] / 100; J.threatHour[i] = p.k1[j]; J.threatLast[i] = p.last[j];
    });
    J.max.threat = THREAT_TOP;
    J.camps = []; J.campOf = new Int16Array(n).fill(-1);
    ((L.threat || {}).camps || []).forEach(function (c) {
      var s = G.byID[c.sys];
      if (s === undefined) return;
      J.campOf[s] = J.camps.length;
      J.camps.push({ sys: s, n: c.n, kind: c.kind, gid: c.gid, group: c.group, since: c.since, cel: c.cel || "", spread: !!c.spread });
    });
    // Battles: each system's costliest report, most ISK first; n
    // counts the system's reports and size is its share of the top one.
    J.battles = []; J.battleOf = new Int16Array(n).fill(-1);
    J.at.battles = (L.battles || {}).at || 0;
    ((L.battles || {}).list || []).forEach(function (b) {
      var s = G.byID[b.sys];
      if (s === undefined) return;
      if (J.battleOf[s] >= 0) { J.battles[J.battleOf[s]].n++; return; }
      J.battleOf[s] = J.battles.length;
      J.battles.push({ s: s, id: b.id, who: b.who, pilots: b.pilots, value: b.value, isk: b.isk, at: b.at, n: 1 });
    });
    J.battles.forEach(function (b) { b.size = J.battles[0].value > 0 ? Math.sqrt(b.value / J.battles[0].value) : 0; });
    J.spill = new Float32Array(n);
    for (i = 0; i < n; i++) {
      var nb = G.adj[i], m2 = 0;
      for (j = 0; j < nb.length; j++) if (J.threat[nb[j]] > m2) m2 = J.threat[nb[j]];
      J.spill[i] = m2 * THREAT_SPILL;
    }
    return J;
  }

  // The threat scale: the decayed score at which each level starts.
  // A fresh kill is worth 1 and halves every 45 minutes.
  var THREAT_LEVELS = [
    { at: 0, name: "Quiet" }, { at: 0.5, name: "Low" }, { at: 2, name: "Medium" },
    { at: 5, name: "High" }, { at: 10, name: "Extreme" }
  ];
  var THREAT_TOP = 10;
  var THREAT_SPILL = 0.3; // a neighbour's share of a system's threat
  function threatLevel(score) {
    var lv = 0;
    for (var i = 0; i < THREAT_LEVELS.length; i++) if (score >= THREAT_LEVELS[i].at) lv = i;
    return lv;
  }

  // heatT places a value on its layer's log scale, 0..1.
  function heatT(v, max) {
    return v <= 0 || max <= 0 ? 0 : Math.log(1 + v) / Math.log(1 + max);
  }
  // heatRanks: where each active system ranks among the active ones,
  // 0 the quietest to 1 the busiest, ties sharing their middle rank.
  // A share of the single busiest made everything glow (one system
  // with 30,000 jumps puts one with 100 near half); a rank spreads
  // the colors over what is actually there. order lists the active
  // systems quietest first.
  function heatRanks(vals, order) {
    var pct = new Float32Array(vals.length), n = order.length;
    for (var a = 0; a < n;) {
      var b = a;
      while (b + 1 < n && vals[order[b + 1]] === vals[order[a]]) b++;
      var p = n > 1 ? (a + b) / 2 / (n - 1) : 1;
      for (var m = a; m <= b; m++) pct[order[m]] = p;
      a = b + 1;
    }
    return pct;
  }
  // heatCurve turns a rank into heat by the legend's scale (gain,
  // -3 to 5): toward "Hottest" only the top few percent glow, toward
  // "All activity" most do; the middle lights the busiest third.
  function heatCurve(p, gain) {
    return Math.pow(p, 2 * Math.pow(2, -(gain || 0) / 2));
  }

  // allianceHue gives every alliance its own stable hue: neighbours
  // with near IDs still land far apart on the wheel.
  function allianceHue(id) {
    return (Math.imul(id | 0, 2654435761) >>> 0) % 360;
  }
  // Hues for the holders actually on the map, assigned to stand
  // apart: largest first, each a golden-angle step (137.5 deg)
  // from the last, so neighbours never land on near-identical
  // hues the way hashed IDs can. Past a full turn of the wheel,
  // a lightness offset keeps repeats apart too. counts is each
  // alliance's held-system count; the result is indexed the
  // same way, [hue, lightnessOffset] per alliance.
  function sovPalette(counts) {
    var order = counts.map(function (c, i) { return i; });
    order.sort(function (a, b) { return counts[b] - counts[a] || a - b; });
    var out = [];
    order.forEach(function (a, idx) {
      out[a] = [Math.round(idx * 137.508) % 360, idx < 6 ? 0 : ((idx % 3) - 1) * 7];
    });
    return out;
  }

  // --- Routing: the pure part ---
  // Routes are planned here, over the payload's gates: Dijkstra with
  // a price for entering each system. "short" prices every jump the
  // same; "calm" adds the live threat (its level, gate camps, and
  // its spill onto gate neighbours), so the route bends around
  // trouble when a detour is cheap; "safe" does that and also
  // prices leaving high-sec steeply, as the game's own "safer" does.
  var ROUTE_MODES = { short: 1, safe: 1, calm: 1 };
  var THREAT_PRICE = [0, 3, 10, 40, 120];
  var CAMP_PRICE = 400, LOWSEC_PRICE = 50;
  // Intel reports never price a route: a report is not danger (a
  // neutral, a friendly, a clear), so a route only names the reported
  // systems it crosses (routeSummary) and the pilot decides.
  function routeCost(G, LY, mode) {
    return function (j) {
      var c = 1;
      if (mode === "short") return c;
      if (mode === "safe" && G.tier[j] < 5) c += LOWSEC_PRICE;
      if (LY) {
        c += THREAT_PRICE[threatLevel(LY.threat[j])];
        if (LY.campOf[j] >= 0) c += CAMP_PRICE;
        if (threatLevel(LY.spill[j]) >= 2) c += 2;
      }
      return c;
    };
  }
  // planRoute: the cheapest path from a to b as system indices, a
  // and b included; null when no gates join them.
  // next, when given, lists a system's neighbours in place of its
  // gates (jump legs, gates plus jump bridges); cost is asked of each
  // step as cost(to, from).
  function planRoute(G, a, b, cost, next) {
    var R = searchRoutes(G, a, b, cost, next);
    if (R.dist[b] === Infinity) return null;
    var path = [];
    for (var at = b; at !== -1; at = R.prev[at]) path.push(at);
    return path.reverse();
  }
  // searchRoutes is the search behind it: the price of reaching every
  // system from a, and the one before each on the way. It stops once b
  // is settled; with b -1 it prices them all.
  function searchRoutes(G, a, b, cost, next) {
    var n = G.n, dist = new Float64Array(n).fill(Infinity), prev = new Int32Array(n).fill(-1);
    var heap = [], i;
    function push(d, v) {
      heap.push([d, v]);
      for (i = heap.length - 1; i > 0;) {
        var p = (i - 1) >> 1;
        if (heap[p][0] <= heap[i][0]) break;
        var t = heap[p]; heap[p] = heap[i]; heap[i] = t; i = p;
      }
    }
    function pop() {
      var top = heap[0], last = heap.pop();
      if (heap.length) {
        heap[0] = last;
        for (i = 0; ;) {
          var l = 2 * i + 1, r = l + 1, m = i;
          if (l < heap.length && heap[l][0] < heap[m][0]) m = l;
          if (r < heap.length && heap[r][0] < heap[m][0]) m = r;
          if (m === i) break;
          var t = heap[m]; heap[m] = heap[i]; heap[i] = t; i = m;
        }
      }
      return top;
    }
    dist[a] = 0;
    push(0, a);
    while (heap.length) {
      var top = pop(), u = top[1];
      if (top[0] > dist[u]) continue;
      if (u === b) break;
      var nb = next ? next(u) : G.adj[u];
      for (var k = 0; k < nb.length; k++) {
        var v = nb[k], d = dist[u] + cost(v, u);
        if (d < dist[v]) { dist[v] = d; prev[v] = u; push(d, v); }
      }
    }
    return { dist: dist, prev: prev };
  }

  // A trip is a route through chosen stops, in their order: points is
  // the start, the stops and the destination.
  var ROUTE_STOPS_MAX = 20;
  // planTrip joins the best route of each leg. path is null when a leg
  // has none, and gap is then that leg's end in points.
  function planTrip(G, points, cost, next) {
    var path = [points[0]];
    for (var k = 1; k < points.length; k++) {
      var leg = planRoute(G, points[k - 1], points[k], cost, next);
      if (!leg) return { path: null, gap: k };
      for (var m = 1; m < leg.length; m++) path.push(leg[m]);
    }
    return { path: path, gap: 0 };
  }
  // pointsAt: where along path each of points is reached, in order;
  // null when the path does not hold them all.
  function pointsAt(path, points) {
    var at = [], from = 0;
    for (var k = 0; k < points.length; k++) {
      var i = path.indexOf(points[k], from);
      if (i < 0) return null;
      at.push(i);
      from = i + 1;
    }
    return at;
  }
  // tripCosts: the price of going from each point to each other one.
  function tripCosts(G, points, cost, next) {
    return points.map(function (p) {
      var d = searchRoutes(G, p, -1, cost, next).dist;
      return points.map(function (q) { return d[q]; });
    });
  }
  // bestOrder: the cheapest order for the stops between a fixed start
  // and destination, as indices into d (tripCosts: the start first, the
  // destination last). Up to ORDER_EXACT stops it is the best there is;
  // past that, each stop goes where it adds least, then stops move and
  // stretches turn around for as long as that helps.
  var ORDER_EXACT = 10;
  function bestOrder(d) {
    var m = d.length - 2, end = m + 1, now = [], k;
    for (k = 1; k <= m; k++) now.push(k);
    function price(o) {
      var sum = 0, at = 0;
      for (var x = 0; x < o.length; x++) { sum += d[at][o[x]]; at = o[x]; }
      return sum + d[at][end];
    }
    // Every set of stops, and the cheapest way through it that ends
    // at each of its stops.
    function exact() {
      var full = 1 << m, cost = new Float64Array(full * m).fill(Infinity), prev = new Int8Array(full * m).fill(-1), s, a, b;
      for (a = 0; a < m; a++) cost[(1 << a) * m + a] = d[0][a + 1];
      for (s = 1; s < full; s++) for (a = 0; a < m; a++) {
        var c = cost[s * m + a];
        if (c === Infinity) continue;
        for (b = 0; b < m; b++) {
          if (s & (1 << b)) continue;
          var to = (s | (1 << b)) * m + b, cb = c + d[a + 1][b + 1];
          if (cb < cost[to]) { cost[to] = cb; prev[to] = a; }
        }
      }
      var last = -1, best = Infinity, out = [];
      for (a = 0; a < m; a++) {
        var tot = cost[(full - 1) * m + a] + d[a + 1][end];
        if (tot < best) { best = tot; last = a; }
      }
      if (last < 0) return now;
      for (s = full - 1; last >= 0;) {
        out.push(last + 1);
        var was = prev[s * m + last];
        s &= ~(1 << last);
        last = was;
      }
      return out.reverse();
    }
    function near() {
      var o = [], left = now.slice(), x, y, z, t, c, best, bc;
      while (left.length) {
        best = null; bc = Infinity;
        for (x = 0; x < left.length; x++) for (y = 0; y <= o.length; y++) {
          t = o.slice(0, y).concat(left[x], o.slice(y));
          c = price(t);
          if (!best || c < bc) { best = t; bc = c; z = x; }
        }
        o = best;
        left.splice(z, 1);
      }
      for (var better = true; better;) {
        better = false;
        bc = price(o);
        for (x = 0; x < m && !better; x++) for (y = 0; y < m && !better; y++) {
          if (x === y) continue;
          t = o.slice();
          t.splice(y, 0, t.splice(x, 1)[0]);
          if (price(t) < bc - 1e-9) { o = t; better = true; break; }
          if (y < x) continue;
          t = o.slice(0, x).concat(o.slice(x, y + 1).reverse(), o.slice(y + 1));
          if (price(t) < bc - 1e-9) { o = t; better = true; }
        }
      }
      return o;
    }
    if (m < 2) return now;
    var found = m <= ORDER_EXACT ? exact() : near();
    return price(found) < price(now) - 1e-9 ? found : now;
  }
  // Places to avoid are system, constellation and region IDs (their
  // ranges never meet). Entering an avoided system costs more than any
  // detour, so a route crosses one only where there is no other way,
  // and then as few as it can.
  var AVOID_PRICE = 1e6;
  // avoidMask marks every system the places cover; null when none do.
  function avoidMask(P, G, ids) {
    var on = {}, out = new Uint8Array(G.n), any = false;
    ids.forEach(function (id) { on[id] = 1; });
    for (var i = 0; i < G.n; i++) {
      var c = P.sys.c[i];
      if (on[P.sys.id[i]] || on[P.regions[P.sys.r[i]].id] || (c >= 0 && on[P.cons[c].id])) { out[i] = 1; any = true; }
    }
    return any ? out : null;
  }
  // avoidCost is a route's cost with the avoided systems priced out.
  function avoidCost(cost, mask) {
    return mask ? function (v, u) { return cost(v, u) + (mask[v] ? AVOID_PRICE : 0); } : cost;
  }

  // routeSummary: the jumps by security band, the camps on the way,
  // and the systems hot enough to warn of (Medium threat and up),
  // hottest first. A trip can pass a system twice: its jumps count
  // both times, its warnings once.
  function routeSummary(G, LY, path, intel) {
    var s = { jumps: path.length - 1, high: 0, low: 0, nul: 0, camps: [], hot: [], top: 0, reported: [] };
    path.forEach(function (i, at) {
      if (at === 0) return; // where you start is not part of the trip
      var t = G.tier[i];
      if (t >= 5) s.high++; else if (t > 0) s.low++; else s.nul++;
      if (path.indexOf(i, 1) < at) return;
      if (intel && intel[i] > 0) s.reported.push(i);
      if (!LY) return;
      if (LY.campOf[i] >= 0) s.camps.push(i);
      var lv = threatLevel(LY.threat[i]);
      if (lv > s.top) s.top = lv;
      if (lv >= 2) s.hot.push(i);
    });
    if (LY) s.hot.sort(function (x, y) { return LY.threat[y] - LY.threat[x]; });
    return s;
  }

  // --- Ansiblex cost zones: the pure part ---
  // An Ansiblex jump's capacitor cost grows with how far the jump
  // lands from the bridge owner's alliance capital, in CCP's five
  // bands (patch 2026-09-22). Distances count to a tenth of a light
  // year, as the bands are written. An alliance without a capital
  // pays the zone 5 rate everywhere, so an unknown distance is zone 5.
  var BRIDGE_ZONES = [
    { zone: 1, upTo: 5, mult: 0 }, { zone: 2, upTo: 10, mult: 2 }, { zone: 3, upTo: 15, mult: 6 },
    { zone: 4, upTo: 20, mult: 9 }, { zone: 5, upTo: Infinity, mult: 15 }
  ];
  function bridgeZone(ly) {
    if (!(ly >= 0)) return BRIDGE_ZONES[4];
    var d = Math.round(ly * 10) / 10;
    for (var k = 0; k < 4; k++) if (d <= BRIDGE_ZONES[k].upTo) return BRIDGE_ZONES[k];
    return BRIDGE_ZONES[4];
  }

  // --- Jump drives: the pure part ---
  // /map/jump.json carries every known-space system's true position in
  // light years and every jump-capable ship's base range (map_jump.go).
  // A jump lands on a cyno: never in high-sec (security 0.5 and up),
  // Pochven, or Zarzakh; Jump Drive Calibration adds 20% range a level.
  var POCHVEN = 10000070, ZARZAKH = 30100000;
  function jumpRange(base, jdc) { return base * (1 + 0.2 * Math.max(0, Math.min(5, jdc | 0))); }
  function joinJump(G, J) {
    var n = G.n, x = new Float64Array(n).fill(NaN), y = new Float64Array(n), z = new Float64Array(n);
    var dest = new Uint8Array(n);
    for (var k = 0; k < J.id.length; k++) {
      var i = G.byID[J.id[k]];
      if (i === undefined) continue;
      x[i] = J.x[k]; y[i] = J.y[k]; z[i] = J.z[k];
      dest[i] = G.tier[i] < 5 && J.region[k] !== POCHVEN && J.id[k] !== ZARZAKH ? 1 : 0;
    }
    return { x: x, y: y, z: z, dest: dest, ships: J.ships || [], grids: {} };
  }
  function lyBetween(JI, a, b) {
    var dx = JI.x[a] - JI.x[b], dy = JI.y[a] - JI.y[b], dz = JI.z[a] - JI.z[b];
    return Math.sqrt(dx * dx + dy * dy + dz * dz);
  }
  // jumpNeighbours lists where a jump of range R can land from i:
  // systems that take a cyno within R light years, found through a
  // grid of R-sized cells (built once per range).
  function jumpNeighbours(JI, i, R) {
    var key = R.toFixed(3), g = JI.grids[key];
    if (!g) {
      g = { cells: {}, near: {} };
      for (var s = 0; s < JI.x.length; s++) {
        if (!JI.dest[s] || isNaN(JI.x[s])) continue;
        var c = Math.floor(JI.x[s] / R) + "," + Math.floor(JI.y[s] / R) + "," + Math.floor(JI.z[s] / R);
        (g.cells[c] = g.cells[c] || []).push(s);
      }
      JI.grids[key] = g;
    }
    if (g.near[i]) return g.near[i];
    var out = [];
    if (!isNaN(JI.x[i])) {
      var cx = Math.floor(JI.x[i] / R), cy = Math.floor(JI.y[i] / R), cz = Math.floor(JI.z[i] / R);
      for (var a = -1; a <= 1; a++) for (var b = -1; b <= 1; b++) for (var d = -1; d <= 1; d++) {
        var list = g.cells[(cx + a) + "," + (cy + b) + "," + (cz + d)];
        if (!list) continue;
        for (var m = 0; m < list.length; m++) {
          var t = list[m];
          if (t !== i && lyBetween(JI, i, t) <= R) out.push(t);
        }
      }
    }
    g.near[i] = out;
    return out;
  }
  // jumpFatigue estimates fatigue and waits along legs (light years),
  // as CCP has it: each jump's distance counts times the ship's
  // fatigue multiplier; the reactivation wait is (1 + that) minutes or
  // a tenth of the fatigue held, whichever is more, at most 30; the
  // fatigue becomes 10 x (1 + that) minutes, or what was held times
  // (1 + that) when that is more, at most 5 hours; it wears off in
  // real time, so a wait between jumps takes off as much.
  function jumpFatigue(legs, mult, start) {
    var f = start || 0, waits = 0, last = 0;
    legs.forEach(function (ly, at) {
      var eff = ly * mult;
      if (at > 0) { f = Math.max(0, f - last); waits += last; }
      last = Math.min(30, Math.max(1 + eff, f / 10));
      f = Math.min(300, Math.max(10 * (1 + eff), f * (1 + eff)));
    });
    return { fatigue: f, waits: waits };
  }

  // --- Intel channels: the pure part ---
  // joinIntel indexes /map/intel.json by system: each system's reports
  // newest first, its freshness (1 just now, 0 at 30 minutes), and a
  // weight for its fresh hostile reports, by which a route names the
  // reported systems it crosses (never steering around them). A clear
  // newer than a system's last hostile report clears it; the weight
  // fades with age and is more for a bigger count.
  var INTEL_LIVE = 1800, INTEL_PRICE = 200;
  function intelFresh(at, now) { return Math.max(0, 1 - (now - at) / INTEL_LIVE); }
  function joinIntel(G, D, now) {
    var I = { channels: D.channels || [], bySys: {}, systems: [], prices: new Float32Array(G.n), hostile: 0, clear: 0 };
    I.names = {};
    I.channels.forEach(function (c) { I.names[c.id] = c.name; });
    (D.reports || []).forEach(function (r) {
      var i = G.byID[r.sys];
      if (i === undefined || intelFresh(r.at, now) <= 0) return;
      // Chatter and questions are not reports of anything; only
      // friendlies named is calm, like a clear.
      if (r.kind === "chatter" || r.kind === "question") return;
      if (r.kind === "friendly") r.calm = true;
      // A gate reading stands under both ends of its gate:
      // the system it was reported from, and the system the
      // gate leads to.
      var pins = [i];
      if (r.gate) {
        var j = G.byID[r.gate];
        if (j !== undefined && j !== i) pins.push(j);
      }
      pins.forEach(function (p) {
        if (!I.bySys[p]) { I.bySys[p] = []; I.systems.push(p); }
        I.bySys[p].push(r);
      });
    });
    I.systems.forEach(function (i) {
      var list = I.bySys[i].sort(function (a, b) { return b.at - a.at || b.id - a.id; });
      var last = list[0];
      if (last.clear || last.calm) { I.clear++; return; }
      I.hostile++;
      I.prices[i] = INTEL_PRICE * intelFresh(last.at, now) * (last.n > 5 ? 1.5 : 1);
    });
    I.systems.sort(function (a, b) { return I.bySys[b][0].at - I.bySys[a][0].at; });
    return I;
  }

  // Stub length past a region's edge system, in region-frame units.
  var STUB = 70;

  function mount(el, P, ownURL) {
    var G = prepare(P), S = P.sys;
    var stage = el.querySelector(".map-stage");
    var canvas = el.querySelector(".map-canvas");
    // The map draws on this canvas, or with WebGL on one of its own under
    // it (mapgl.js), whose pen takes the same calls. This one stays on top
    // for the pointer and the keys either way (drawWith).
    var plain = canvas.getContext("2d"), ctx = plain, face = canvas;
    var statusEl = el.querySelector(".map-status");
    var hintEl = el.querySelector(".map-hint");
    var card = el.querySelector(".map-card");
    var crumbSep = el.querySelector(".map-crumb-sep");
    var crumbRegion = el.querySelector(".map-crumb-region");
    var crumbSystem = el.querySelector(".map-crumb-system");
    var findInput = el.querySelector(".map-find-input");
    var findList = el.querySelector(".map-find-list");
    var zoomPref = el.querySelector("[data-map-zoom-tactical]");
    var root = el.ownerDocument;
    // Compact: the intel dashboard's copy (data-map-compact on a
    // wrapper). It follows the dashboard's events, never the page
    // URL: it neither opens on ?system= nor writes it back.
    var compact = !!(el.closest && el.closest("[data-map-compact]"));

    // Whether zooming in stops at a region's tactical view on the way
    // to a system. On, every level opens in 2D, and 3D lasts for that
    // visit. Off, the default, it goes straight to the system, and New
    // Eden (UNIVERSE_3D_KEY) and systems (systemmap.js) each open in 2D
    // or 3D as the reader last had them. All per browser.
    var ZOOM_TACTICAL_KEY = "evesynapse-map-zoom-tactical", UNIVERSE_3D_KEY = "evesynapse-map-3d";
    var zoomTactical = false, universe3D = false;
    try { zoomTactical = window.localStorage.getItem(ZOOM_TACTICAL_KEY) === "1"; universe3D = window.localStorage.getItem(UNIVERSE_3D_KEY) === "1"; } catch (e) { /* private mode */ }

    var cw = 0, ch = 0, dpr = 1;
    // Name pictures for 3D (labelSprite), by font, color and text;
    // made again once a web font arrives, or a scheme changes colors.
    var spriteCache = {}, spriteCount = 0;
    function onFonts() { spriteCache = {}; spriteCount = 0; }
    if (root.fonts && root.fonts.addEventListener) root.fonts.addEventListener("loadingdone", onFonts);
    var mode = "universe", region = -1;
    var cam = { x: 0, y: 0, k: 1 };
    // 3D: the true positions, orbited (project3). t runs from 0 (the
    // 2D map) to 1 (3D), and a switch animates it; from the game's
    // layout the first half moves each system to its true place and
    // the second tilts. p is the pivot system; hold, while the view
    // moves, is the screen point the pivot is kept at. V3 holds the
    // frame's positions (null in 2D); F3 the jump route's
    // neighbourhood (focus3).
    var V3 = null, F3 = null;
    var v3 = { on: false, t: 0, anim: null, yaw: 0, pitch: 0.95, p: -1, hold: null,
      fromProj: false, wasProj: false, k0: 1, k1: 1, pending: false };
    var sel = -1, hover = -1;
    var raf = 0, hintTimer = 0, fitted = false;
    var colors = null, font = "sans-serif", fontDisplay = "\"Eve Sans Neue\", \"Segoe UI\", sans-serif";
    var labelBoxes = []; // region labels hit-tested in the universe view
    var pathCache = {};
    var widthCache = {};

    // --- Colors from the page ---
    function readColors() {
      spriteCache = {};
      spriteCount = 0;
      var cs = getComputedStyle(el);
      function tok(name, fallback) {
        var v = cs.getPropertyValue(name).trim();
        return v || fallback;
      }
      var sec = [];
      for (var t = 0; t <= 10; t++) {
        var sw = el.querySelector('.map-swatch[data-tier="' + t + '"]');
        sec[t] = sw ? getComputedStyle(sw).color : "#888";
      }
      // The universe web's line colors: the dot palette's own
      // color for each security class (the 1.0 blue, the 0.4
      // amber, the 0.0 magenta), muted -- structure, not a
      // rainbow. Border-crossing jumps stroke stronger than
      // in-region ones.
      function lineColor(tier, alpha) {
        var rgb = rgbOf(sec[tier]);
        return "rgba(" + rgb[0] + "," + rgb[1] + "," + rgb[2] + "," + alpha + ")";
      }
      colors = {
        sec: sec,
        gate: tok("--map-gate", "rgba(255,180,120,0.22)"),
        gateInter: tok("--map-gate-inter", "rgba(255,120,60,0.4)"),
        gateLine: [lineColor(10, 0.4), lineColor(4, 0.4), lineColor(0, 0.4)],
        gateLineX: [lineColor(10, 0.6), lineColor(4, 0.6), lineColor(0, 0.6)],
        gateHot: tok("--map-gate-hot", "#ff6a1a"),
        label: tok("--map-label", "#faf3e6"),
        labelDim: tok("--map-label-dim", "#b39a7d"),
        region: tok("--map-region", "rgba(255,210,122,0.75)"),
        cons: tok("--map-cons", "rgba(201,160,106,0.45)"),
        accent: tok("--map-accent", "#ff6a1a"),
        halo: tok("--map-halo", "rgba(10,7,4,0.85)"),
        // The live layers.
        dim: tok("--map-dim", "rgba(200,180,160,0.28)"),
        feed: tok("--map-feed", "#ff4d3a"),
        feedBig: tok("--map-feed-big", "#ffd27a"),
        feedNPC: tok("--map-feed-npc", "#b08a74"),
        heatLo: rgbOf(tok("--map-heat-lo", "#7a2a0c")),
        // The heat ramp, quiet to white-hot, in six steps.
        heatRamp: [rgbOf(tok("--map-heat-0", "#3b0f70")), rgbOf(tok("--map-heat-1", "#8c2981")), rgbOf(tok("--map-heat-2", "#de4968")),
          rgbOf(tok("--map-heat-3", "#fe9f6d")), rgbOf(tok("--map-heat-4", "#fcfdbf")), rgbOf(tok("--map-heat-5", "#ffffff"))],
        heatHi: rgbOf(tok("--map-heat-hi", "#ff6a1a")),
        heatCore: rgbOf(tok("--map-heat-core", "#ffe2a8")),
        heatBlend: tok("--map-heat-blend", "lighter"),
        npc: tok("--map-npc", "#9a8f86"),
        unheld: tok("--map-unheld", "rgba(200,180,160,0.35)"),
        sovL: tok("--map-sov-l", "62%"),
        // Sovereignty marks: a contest, a window open now, a claim
        // taken in the last 7 days.
        sovContest: tok("--map-sov-contest", "#ff3b3b"),
        sovOpen: tok("--map-sov-open", "#f0b429"),
        sovNew: tok("--map-sov-new", "#e8e0d8"),
        threatRamp: [rgbOf(tok("--map-threat-lo", "#e0a020")), rgbOf(tok("--map-threat-hi", "#e0301c")), rgbOf(tok("--map-threat-core", "#fff0e0"))],
        // Ansiblex cost zones, 1 (free) to 5 (the full rate).
        zones: [tok("--map-zone-1", "#5ce0c8"), tok("--map-zone-2", "#b8e05a"), tok("--map-zone-3", "#f0b429"),
          tok("--map-zone-4", "#ff6a2a"), tok("--map-zone-5", "rgba(214,120,110,0.55)")],
        route: tok("--map-route", "#ffd27a"),
        bridge: tok("--map-bridge", "#9fd8ff"),
        bridgeHalo: tok("--map-bridge-halo", "rgba(0,0,0,0.8)"),
        routeHalo: tok("--map-route-halo", "rgba(255,210,122,0.25)"),
        intel: rgbOf(tok("--map-intel", "#3fd8ff")),
        intelClear: rgbOf(tok("--map-intel-clear", "#4fbf6a")),
        data: {
          pilots: rgbOf(tok("--map-d-pilots", "#6ff29a")), fleet: rgbOf(tok("--map-d-fleet", "#6aa8ff")),
          clones: rgbOf(tok("--map-d-clones", "#c4a1ff")), market: rgbOf(tok("--map-d-market", "#ffd24a")),
          industry: rgbOf(tok("--map-d-industry", "#ffa45c")), structures: rgbOf(tok("--map-d-structures", "#5ce0d8")),
          posted: rgbOf(tok("--map-d-posted", "#e6dccb"))
        },
        camp: tok("--map-camp", "#ff3b3b"),
        inc: tok("--map-inc", "#c64bd6"),
        incStage: tok("--map-inc-staging", "#ff4fd8"),
        faction: {
          500001: tok("--map-f-caldari", "#3d8bff"),
          500002: tok("--map-f-minmatar", "#d8452f"),
          500003: tok("--map-f-amarr", "#e8b54a"),
          500004: tok("--map-f-gallente", "#3fbf7a")
        }
      };
      font = cs.fontFamily || font;
      fontDisplay = tok("--map-font-display", fontDisplay);
      widthCache = {};
    }
    // rgbOf normalizes any CSS color to [r, g, b] through the
    // canvas's own parser.
    function rgbOf(c) {
      plain.fillStyle = "#000";
      plain.fillStyle = c;
      var v = plain.fillStyle;
      if (v.charAt(0) === "#") return [parseInt(v.substr(1, 2), 16), parseInt(v.substr(3, 2), 16), parseInt(v.substr(5, 2), 16)];
      var m = v.match(/[\d.]+/g) || [0, 0, 0];
      return [+m[0], +m[1], +m[2]];
    }

    // --- Views ---
    // wx/wy are the map's one coordinate choice (frameX/frameY):
    // the projected frame when Improved Projection is on, the
    // true frame otherwise, in the universe and in a region
    // alike -- a region is a crop of the frame in use, so its
    // systems, gates, labels and territory all follow the
    // projection setting. Everything that draws, picks or
    // measures goes through them.
    function wx(i) { return V3 ? V3.x[i] : frameX(G, S, i, projOn); }
    function wy(i) { return V3 ? V3.y[i] : frameY(G, S, i, projOn); }
    // A region's label point: its systems' middle in 3D.
    function regLX(i) { var rg = P.regions[i]; return V3 ? V3.rx[i] : projOn && rg.px !== undefined ? rg.px : rg.x; }
    function regLY(i) { var rg = P.regions[i]; return V3 ? V3.ry[i] : projOn && rg.py !== undefined ? rg.py : rg.y; }
    // A region's bounds in the universe frame in use.
    function uBounds(r) { return projOn ? G.pbounds[r] : G.bounds[r]; }

    function viewBounds() {
      if (mode === "universe") return [0, 0, projOn ? G.projW : G.uniW, projOn ? G.projH : G.uniH];
      var bb = uBounds(region);
      return [bb[0] - STUB - 30, bb[1] - STUB - 30, bb[2] + STUB + 30, bb[3] + STUB + 30];
    }
    function fitOn(w, h) {
      var b = viewBounds();
      var bw = Math.max(b[2] - b[0], 1), bh = Math.max(b[3] - b[1], 1);
      return Math.min(w / bw, h / bh) * 0.92;
    }
    function fitK() { return fitOn(cw, ch); }
    // closeness: the zoom what is named and how large it is drawn go by,
    // counted on the stage a full HD page has. Up to that it is the
    // multiple of the fit zoom; a larger stage, as in full screen, has
    // room for more at the same multiple.
    var PAGE_STAGE = [1600, 730];
    function closeness() { return cam.k / fitOn(Math.min(cw, PAGE_STAGE[0]), Math.min(ch, PAGE_STAGE[1])); }
    // framed: what the view was fitted to, as a function giving its centre
    // and zoom, so another stage size can fit it again (resize). Null once
    // the reader pans or zooms.
    var framed = null;
    function frame(view, dur) {
      var v = view();
      if (!v) return;
      flyTo(v.x, v.y, v.k, dur);
      framed = view;
    }
    function fit() {
      var b = viewBounds();
      cam.x = (b[0] + b[2]) / 2;
      cam.y = (b[1] + b[3]) / 2;
      cam.k = fitK();
      framed = whole;
    }
    function minK() { return fitK() * (mode === "universe" ? 0.6 : 0.5); }
    function maxK() { return fitK() * (mode === "universe" ? 60 : 8); }
    function clampK(k) { return Math.min(Math.max(k, minK()), maxK()); }

    // --- Motion ---
    // Every camera change but a drag glides: a "fly" eases position
    // and zoom (zoom in log space, so it feels even at any scale)
    // to a target; a "zoom" eases the scale about a fixed screen
    // point, so the point under the cursor stays put. Wheel and
    // touchpad zoom chase a running target instead, so a burst of
    // wheel ticks reads as one smooth glide. Any touch on the map
    // stops the motion where it is; reduced motion jumps.
    var anim = null, wheelZ = null;
    var still = !!(window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches);
    function ease(t) { return 1 - Math.pow(1 - t, 3); }
    // hop (log zoom) pulls the camera back midway, so a long flight
    // shows where it is going.
    function flyTo(x, y, k, dur, hop) {
      wheelZ = framed = null;
      k = clampK(k);
      if (still || !cw) { anim = null; cam.x = x; cam.y = y; cam.k = k; syncURL(); schedule(); return; }
      anim = { kind: "fly", t0: performance.now(), dur: dur || 320, hop: hop || 0,
        x0: cam.x, y0: cam.y, l0: Math.log(cam.k), x1: x, y1: y, l1: Math.log(k) };
      schedule();
    }
    function glideZoom(px, py, factor, dur) {
      wheelZ = null;
      var k = clampK((anim && anim.kind === "zoom" ? Math.exp(anim.l1) : cam.k) * factor);
      if (still) { landZoom(px, py, k, factor > 1 ? 1 : -1); return; }
      anim = { kind: "zoom", t0: performance.now(), dur: dur || 260, px: px, py: py,
        l0: Math.log(cam.k), l1: Math.log(k) };
      schedule();
    }
    // Without motion a zoom is there at once. The address waits for the
    // last tick of the wheel: browsers refuse one that changes too often.
    var landSync = 0;
    function landZoom(px, py, k, dir) {
      setZoomAt(px, py, k);
      recentre(dir);
      afterZoom(dir, px, py);
      schedule();
      clearTimeout(landSync);
      landSync = setTimeout(syncURL, 250);
    }
    function stopMotion() { anim = null; wheelZ = null; }
    // Scale about a screen point: the world point under it stays.
    function setZoomAt(px, py, k) {
      var before = toWorld(px, py);
      framed = null;
      cam.k = clampK(k);
      var after = toWorld(px, py);
      cam.x += before[0] - after[0];
      cam.y += before[1] - after[1];
    }
    // One frame of motion; true while more remains.
    function stepMotion(now) {
      var more = false, moving = !!(anim || wheelZ);
      if (anim) {
        var t = Math.min(1, (now - anim.t0) / anim.dur), e = ease(t);
        if (anim.kind === "fly") {
          cam.x = anim.x0 + (anim.x1 - anim.x0) * e;
          cam.y = anim.y0 + (anim.y1 - anim.y0) * e;
          cam.k = clampK(Math.exp(anim.l0 + (anim.l1 - anim.l0) * e - anim.hop * Math.sin(Math.PI * e)));
          if (t >= 1) anim = null; else more = true;
        } else {
          var a = anim;
          setZoomAt(a.px, a.py, Math.exp(a.l0 + (a.l1 - a.l0) * e));
          if (t >= 1) anim = null; else more = true;
          recentre(a.l1 > a.l0 ? 1 : -1);
          afterZoom(a.l1 > a.l0 ? 1 : -1, a.px, a.py);
        }
      }
      if (wheelZ) {
        var lk = Math.log(cam.k), lt = Math.log(wheelZ.k);
        var done = Math.abs(lt - lk) < 0.004;
        setZoomAt(wheelZ.px, wheelZ.py, Math.exp(done ? lt : lk + (lt - lk) * 0.3));
        recentre(lt > lk ? 1 : -1);
        var w = wheelZ;
        if (done) wheelZ = null; else more = true;
        afterZoom(lt > lk ? 1 : -1, w.px, w.py);
        if (wheelZ === w && !done) more = true;
      }
      // The glide has settled: the address now says where it ended,
      // not where it began.
      if (moving && !anim && !wheelZ) syncURL();
      return more;
    }
    // A wheel tick or touchpad pinch: move the running target.
    function chaseZoom(px, py, factor) {
      anim = null;
      var base = wheelZ ? wheelZ.k : cam.k;
      var k = clampK(base * factor);
      if (still) { landZoom(px, py, k, factor > 1 ? 1 : -1); return; }
      wheelZ = { k: k, px: px, py: py };
      schedule();
    }

    // The ghost end of a gate leaving the region: past the edge
    // system, pointing the way the neighbour lies in the frame
    // in use.
    function ghost(i, j) {
      var dx = wx(j) - wx(i), dy = wy(j) - wy(i);
      var d = Math.sqrt(dx * dx + dy * dy) || 1;
      return [wx(i) + dx / d * STUB, wy(i) + dy / d * STUB];
    }

    function paths() {
      // In 3D the web moves every frame: built fresh, never kept.
      var key = V3 ? "" : mode === "universe" ? (projOn ? "up" : "u") : "r" + region + (projOn ? "p" : "t");
      if (key && pathCache[key]) return pathCache[key];
      var intra = newPath(), inter = newPath(), stubs = newPath();
      var web = null;
      var i, a, b;
      if (mode === "universe") {
        // The web, batched by line class (gateBatch): solid
        // in-region jumps, then the dashed border crossings,
        // each in its lower end's security color.
        // In 3D with depth showing, one set per two depth slices, a
        // gate in the slice of its nearer end.
        var DBw = V3 && D3 && D3.on ? D3.band : null;
        web = [];
        for (i = 0; i < (DBw ? 3 * SLICES3 : 6); i++) web.push(newPath());
        for (i = 0; i < P.gates.length; i += 2) {
          a = P.gates[i]; b = P.gates[i + 1];
          var p = web[(DBw ? (Math.min(DBw[a], DBw[b]) >> 1) * 6 : 0) + gateBatch(S.s[a], S.s[b], S.r[a], S.r[b])];
          p.moveTo(wx(a), wy(a));
          p.lineTo(wx(b), wy(b));
        }
      } else {
        var ms = G.members[region];
        for (i = 0; i < ms.length; i++) {
          a = ms[i];
          var nb = G.adj[a];
          for (var k = 0; k < nb.length; k++) {
            b = nb[k];
            if (S.r[b] === region) {
              if (a < b) {
                var q = S.c[a] === S.c[b] ? intra : inter;
                q.moveTo(wx(a), wy(a));
                q.lineTo(wx(b), wy(b));
              }
            } else {
              var g = ghost(a, b);
              stubs.moveTo(wx(a), wy(a));
              stubs.lineTo(g[0], g[1]);
            }
          }
        }
      }
      var built = { intra: intra, inter: inter, stubs: stubs, web: web };
      if (key) pathCache[key] = built;
      return built;
    }

    function visible() { return mode === "universe" ? null : G.members[region]; }

    // --- Drawing ---
    function newPath() { return ctx.newPath ? ctx.newPath() : new Path2D(); }
    // drawWith switches between the canvas and WebGL. Where you are, what
    // is picked and what shows are the map's, so they stay. WebGL that is
    // missing, slow or lost leaves the canvas.
    function drawWith(webgl) {
      if (webgl === (ctx !== plain)) return;
      var size = [face.width, face.height];
      if (webgl) {
        var under = root.createElement("canvas"), pen = window.MapGL && window.MapGL(under, function () { drawAllWith(false); }, schedule);
        if (webglPref) webglPref.checked = !!pen;
        if (!pen) {
          if (webglPref) {
            webglPref.disabled = true;
            webglPref.closest("label").nextElementSibling.textContent = "Not available here: this browser has no fast graphics for it, so the map draws on a canvas.";
          }
          return;
        }
        under.className = "map-face";
        canvas.before(under);
        canvas.width = canvas.height = 1;
        face = under;
        ctx = pen;
      } else {
        if (webglPref) webglPref.checked = false;
        ctx.close();
        face.remove();
        face = canvas;
        ctx = plain;
      }
      face.width = size[0];
      face.height = size[1];
      pathCache = {};
      if (fitted) schedule();
    }
    // The same for the solar system that is open over it.
    function drawAllWith(webgl) {
      drawWith(webgl);
      if (solar.map) solar.map.drawWith(webgl);
    }
    function schedule() { if (!raf) raf = requestAnimationFrame(draw); }

    function textWidth(s, size) {
      var key = ctx.font + "|" + size + "|" + s;
      var w = widthCache[key];
      if (w === undefined) { w = ctx.measureText(s).width; widthCache[key] = w; }
      return w;
    }

    function radius() {
      var f = closeness();
      if (mode === "universe") return Math.min(1.3 + (f - 1) * 0.35, 6);
      return Math.min(3.4 + (f - 1) * 1.2, 10);
    }

    function draw(now) {
      raf = 0;
      if (!cw || !ch) return;
      if (stepMotion(now || performance.now())) schedule();
      if (v3.on || v3.anim) {
        if (step3(now || performance.now())) schedule();
        if (spinStep(now || performance.now())) schedule();
        if (glideStep(now || performance.now())) schedule();
        if (v3.on || v3.anim) {
          project3();
          if (v3.hold && v3.p >= 0) {
            cam.x = V3.x[v3.p] - (v3.hold[0] - cw / 2) / cam.k;
            cam.y = V3.y[v3.p] - (v3.hold[1] - ch / 2) / cam.k;
          }
        }
      }
      var k = cam.k, ox = cw / 2 - cam.x * k, oy = ch / 2 - cam.y * k;
      if (litStep(now || performance.now())) schedule();
      var i, t, F = focus3(), SF = sel3();
      // In 3D with no focus, depth decides how strongly each part
      // shows (depthBands3); a route or a selection decides instead.
      depthBands3(k);
      var DB = D3 && D3.on ? D3 : null;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, cw, ch);

      // Gates, in world coordinates.
      var pp = paths();
      ctx.setTransform(dpr * k, 0, 0, dpr * k, dpr * ox, dpr * oy);
      ctx.lineCap = "round";
      ctx.lineWidth = (mode === "universe" ? 0.7 : 1.4) / k;
      // In the projection at the widest tier the gate web is
      // texture behind the region names, not the picture: drawn
      // at reduced alpha until the reader zooms into it.
      if (mode === "universe" && projOn && labelTier(closeness()) === 0) ctx.globalAlpha = 0.45;
      // Around a jump route or a selection in 3D the web is the backdrop.
      if (F || SF) ctx.globalAlpha = 0.15;
      // Who holds what is the picture on the Sovereignty layer in 3D.
      if (V3 && layer === "sov") ctx.globalAlpha *= 0.55;
      if (LIT) ctx.globalAlpha *= 1 - 0.6 * LIT.q;
      if (pp.web) {
        // Solid batches first, then the border crossings in the
        // same class colors, dashed at a constant screen size. In 3D
        // the web comes in depth slices, the far ones first and faint.
        var slices = pp.web.length / 6, webA = ctx.globalAlpha;
        for (var sl = slices - 1; sl >= 0; sl--) {
          ctx.globalAlpha = webA * (slices > 1 ? sliceFade(2 * sl + 1) : 1);
          for (i = 0; i < 3; i++) {
            ctx.strokeStyle = colors.gateLine[i];
            ctx.stroke(pp.web[sl * 6 + i]);
          }
          ctx.setLineDash([5 / k, 4 / k]);
          for (i = 0; i < 3; i++) {
            ctx.strokeStyle = colors.gateLineX[i];
            ctx.stroke(pp.web[sl * 6 + i + 3]);
          }
          ctx.setLineDash([]);
        }
      } else {
        ctx.strokeStyle = colors.gate;
        ctx.stroke(pp.intra);
        ctx.strokeStyle = colors.gateInter;
        ctx.stroke(pp.inter);
      }
      ctx.globalAlpha = 1;
      if (mode !== "universe") {
        ctx.setLineDash([4 / k, 4 / k]);
        ctx.strokeStyle = colors.gateInter;
        ctx.stroke(pp.stubs);
        ctx.setLineDash([]);
      }
      // The selected system's gates, lit.
      if (sel >= 0 && (mode === "universe" || S.r[sel] === region)) {
        ctx.beginPath();
        var nb = G.adj[sel];
        for (i = 0; i < nb.length; i++) {
          var b = nb[i];
          ctx.moveTo(wx(sel), wy(sel));
          if (mode === "universe" || S.r[b] === region) ctx.lineTo(wx(b), wy(b));
          else { var gh = ghost(sel, b); ctx.lineTo(gh[0], gh[1]); }
        }
        ctx.lineWidth = (mode === "universe" ? 1.6 : 2.4) / k;
        ctx.strokeStyle = colors.gateHot;
        ctx.stroke();
      }
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      if (mode !== "universe") drawConstellations(k, ox, oy);

      // The planned route, under the systems it joins.
      drawRoute(k, ox, oy);

      // Systems: by security, or by the live layer showing.
      var r = radius(), list = visible(), n = list ? list.length : G.n;
      var pad = 40;
      var systems = function (list, n, rs) {
        var r = rs || radius();
        if (dataHeat()) {
          drawDataHeat(k, ox, oy, r, list, n, pad);
        } else if (layer === "security" || !LY) {
          for (t = 0; t <= 10; t++) {
            ctx.beginPath();
            for (var m = 0; m < n; m++) {
              i = list ? list[m] : m;
              if (G.tier[i] !== t) continue;
              var sx = wx(i) * k + ox, sy = wy(i) * k + oy;
              if (sx < -pad || sy < -pad || sx > cw + pad || sy > ch + pad) continue;
              ctx.moveTo(sx + r, sy);
              ctx.arc(sx, sy, r, 0, Math.PI * 2);
            }
            ctx.fillStyle = colors.sec[t];
            ctx.fill();
          }
        } else {
          drawLayer(k, ox, oy, r, list, n, pad);
        }
      };
      // With a holder lit: its systems come up, the others step back.
      var lit = function (list, n, rs, a) {
        if (!LIT) { ctx.globalAlpha = a; systems(list, n, rs); return; }
        var parts = [[], []];
        for (var m = 0; m < n; m++) { var j = list ? list[m] : m; parts[LIT.inside[j]].push(j); }
        ctx.globalAlpha = a * (1 - 0.8 * LIT.q);
        systems(parts[0], parts[0].length, rs);
        ctx.globalAlpha = a + (1 - a) * LIT.q;
        systems(parts[1], parts[1].length, (rs || r) * (1 + 0.2 * LIT.q));
      };
      if (layer === "sov" && LY && sovView === "territory" && !V3 && !dataHeat()) {
        var land = sovField();
        ctx.globalAlpha = LIT ? 1 - 0.7 * LIT.q : 1;
        drawTerritory(land, k, ox, oy);
        if (LIT && land) litLand(land, k, ox, oy);
        ctx.globalAlpha = 1;
      }
      // The zones as shaded ground in either 2D frame (3D shows the
      // systems and rings); the true frame adds exact rings.
      var zones = layer === "zones" && LY && !dataHeat(), Z = zones ? zoneData() : null;
      if (Z && Z.cap >= 0) {
        if (!V3) drawTerritory(zoneField(Z), k, ox, oy);
        drawZoneRings(Z, k, ox, oy);
      }
      if (V3) reaches().forEach(function (o) { drawReach3(o, k, ox, oy); });
      if (F) {
        // A jump route in 3D, in three strengths: space barely there
        // (the layer still shows through), everywhere a stop reaches
        // dimmed, and at full strength the route's stops and the
        // systems inside the range bubble showing.
        var B = bubble3();
        ctx.globalAlpha = 0.08;
        systems(null, G.n);
        ctx.globalAlpha = 0.35;
        systems(F.list, F.list.length);
        ctx.globalAlpha = 1;
        systems(B.list, B.list.length);
      } else if (SF) {
        // A selection in 3D, in four strengths (sel3).
        for (var st = 0; st < 4; st++) {
          ctx.globalAlpha = SEL3_ALPHA[st];
          systems(SF.lists[st], SF.lists[st].length);
        }
        ctx.globalAlpha = 1;
      } else if (DB) {
        // 3D: the far slices first, smaller and fainter.
        for (var db = BACK3; db >= 0; db--) {
          var dl = [];
          for (var dm = 0; dm < n; dm++) {
            var di = list ? list[dm] : dm;
            if (DB.band[di] === db) dl.push(di);
          }
          lit(dl, dl.length, r * sliceSize(db), sliceFade(db));
        }
        ctx.globalAlpha = 1;
      } else {
        lit(list, n, 0, 1);
        ctx.globalAlpha = 1;
      }
      if (zones) drawBridges(Z, k, ox, oy);

      // Ghost ends of the region's exits.
      if (mode !== "universe") {
        ctx.fillStyle = colors.labelDim;
        ctx.beginPath();
        var ex = G.exits[region];
        for (i = 0; i < ex.length; i++) {
          var g = ghost(ex[i][0], ex[i][1]);
          var gx = g[0] * k + ox, gy = g[1] * k + oy;
          ctx.moveTo(gx + r * 0.7, gy);
          ctx.arc(gx, gy, r * 0.7, 0, Math.PI * 2);
        }
        ctx.fill();
      }

      // Your data, then hover and selection rings over it.
      drawData(k, ox, oy, r);
      [hover, sel].forEach(function (s, idx) {
        if (s < 0 || (mode !== "universe" && S.r[s] !== region)) return;
        var hx = wx(s) * k + ox, hy = wy(s) * k + oy;
        ctx.beginPath();
        ctx.arc(hx, hy, r + (idx ? 4 : 3), 0, Math.PI * 2);
        ctx.lineWidth = idx ? 2 : 1.25;
        ctx.strokeStyle = idx ? colors.accent : colors.label;
        ctx.stroke();
      });
      drawJumpRange(k, ox, oy, r);
      drawFeed(k, ox, oy, r);
      drawIntel(k, ox, oy, r);
      drawMarks(k, ox, oy, r);
      drawPings(k, ox, oy, r);
      drawAvoided(k, ox, oy, r);
      drawRouteEnds(k, ox, oy, r);

      drawLabels(k, ox, oy, r);
      if (ctx.done) ctx.done();
    }

    // Labels never overlap: each claims cells of a coarse grid, and
    // one that would land on a claimed cell is skipped. The grid is
    // anchored to the map, not the screen, and labels claim in a
    // fixed order (most prominent systems first), so panning moves
    // labels and cells together and the same names win every frame.
    // Zooming moves overlaps every frame, so every name showing last
    // frame claims before any new one, whatever kind of name it is:
    // labels are gathered first and placed in three passes (always
    // shown, showing last frame, new), in their priority order within
    // each. A name holds its place until one already showing truly
    // covers it, so a new alliance name cannot push out a region name
    // that is showing (and lose it back the next frame): names stop
    // blinking in and out as the scale changes.
    var shownLabels = {};
    // A name takes more room when new than once it shows, so after many
    // new ones the rest find their places over the next few frames.
    function settleNames(frames) {
      if (frames && el.isConnected) requestAnimationFrame(function () { schedule(); settleNames(frames - 1); });
    }
    function namesAfresh() { shownLabels = {}; settleNames(4); }
    // sparse: until it is zoomed in, a compact map names only what is
    // newsworthy, and no constellation or system past the region's edge.
    function sparse() { return compact && cam.k <= fitK() * 2; }
    // newsworthy is the systems with intel on them, and those next to the
    // open one.
    function newsworthy() {
      var out = {};
      marks.concat(pings.map(function (p) { return p.i; }), IN && intelOn ? IN.systems : [], sel >= 0 ? G.adj[sel] : [])
        .forEach(function (i) { out[i] = 1; });
      return out;
    }
    // While the 3D view turns (its angle changed since the last frame),
    // names already showing hold their places and no new ones come in:
    // systems slide past each other as it turns, and in crowded space
    // names would otherwise win and lose their room frame to frame.
    var LABEL_HOLD_PAD = -8, BEYOND = 200, labelTurn = { yaw: NaN, pitch: NaN };
    function drawLabels(k, ox, oy, r) {
      var nextShown = {}, queue = [];
      var turning = !!V3 && (v3.yaw !== labelTurn.yaw || v3.pitch !== labelTurn.pitch);
      // Once the turn stops, names that came to overlap are sorted out.
      if (turning) settleNames(1);
      // The depth slices follow what is in view, so in 3D a name showing
      // also stays when a pan puts its system in the unnamed last slice.
      var stays = turning || !!V3 && D3.on && !D3.reach;
      labelTurn.yaw = V3 ? v3.yaw : NaN;
      labelTurn.pitch = V3 ? v3.pitch : NaN;
      // Items in priority order; the passes do the rest. slice, when
      // given, tells an item's slice of the depth in 3D: its name fades
      // with it, and one at the very back goes unnamed. holds tells
      // whether an item is the lit holder's (LIT).
      function inPlaceFirst(items, key, fn, slice, holds) {
        var base = ctx.globalAlpha, deep = slice && V3 && D3.on;
        for (var i = 0; i < items.length; i++) {
          var b = deep ? slice(items[i]) : 0;
          var held = LIT && holds && holds(items[i]), a = deep ? 0.3 + 0.7 * sliceFade(b) : 1;
          if (b === BACK3 && !held && !(stays && shownLabels[key(items[i])])) continue;
          if (LIT && holds) a = held ? a + (1 - a) * LIT.q : a * (1 - 0.8 * LIT.q);
          ctx.globalAlpha = base * a;
          fn(items[i]);
        }
        ctx.globalAlpha = base;
      }
      // Placed names as exact boxes, bucketed by screen area so a
      // check looks only at its neighbours. Exact geometry (not grid
      // cells, whose edges a gliding name keeps crossing) means a pair
      // of names moving apart or together changes once, not back and
      // forth.
      var BUCKET = 96, buckets = new Map();
      function within(x, y, w, h, by) { return x >= -by && y >= -by && x + w <= cw + by && y + h <= ch + by; }
      function bucket(v) { return Math.floor(v / BUCKET); }
      function free(x, y, w, h) {
        for (var b = bucket(y), by = bucket(y + h), ax = bucket(x + w); b <= by; b++) for (var a = bucket(x); a <= ax; a++) {
          var list = buckets.get(a * 1000 + b);
          for (var n = list ? list.length : 0; n--;) if (boxesOverlap(x, y, w, h, list[n])) return false;
        }
        return true;
      }
      function claim(x, y, w, h, room) {
        x -= room; y -= room; w += 2 * room; h += 2 * room;
        if (!free(x, y, w, h)) return false;
        for (var b = bucket(y), by = bucket(y + h), ax = bucket(x + w); b <= by; b++) for (var a = bucket(x); a <= ax; a++) {
          var at = a * 1000 + b, list = buckets.get(at);
          if (list) list.push([x, y, w, h]); else buckets.set(at, [[x, y, w, h]]);
        }
        return true;
      }
      // label queues a name; placed, when given, is told its box.
      function label(text, x, y, size, color, weight, force, key, face, placed) {
        queue.push({ text: text, x: x, y: y, size: size, color: color, weight: weight, force: force, key: key, face: face,
          placed: placed, alpha: ctx.globalAlpha, shown: !force && !!key && !!shownLabels[key], pass: force ? 0 : key && shownLabels[key] ? 1 : 2 });
        return queue[queue.length - 1];
      }
      function place(q) {
        ctx.font = (q.weight || "500") + " " + q.size + "px " + (q.face || font);
        var w = textWidth(q.text, q.size);
        var lx = q.x - w / 2, ly = q.y;
        // Geometric hysteresis: a name already showing claims a box
        // a little inside its text, a newcomer one a little outside,
        // so two names at the edge of touching don't trade places.
        if (turning && q.pass > 1 && !q.shown) return;
        var pad = q.shown ? (turning ? Math.max(LABEL_HOLD_PAD, 1 - Math.min(w, q.size) / 2) : -2) : 4;
        var inside = within(lx - pad, ly - pad, w + 2 * pad, q.size + 2 * pad, 12);
        if (!(inside || q.beyond) || !claim(lx - pad, ly - pad, w + 2 * pad, q.size + 2 * pad, turning ? 0 : q.room || 0)) { if (!q.force) return; }
        else if (!inside) return true;
        if (q.key) nextShown[q.key] = 1;
        ctx.globalAlpha = q.alpha;
        if (V3 && ctx === plain) labelSprite(q, w, lx, ly);
        else {
          ctx.lineWidth = 3;
          ctx.strokeStyle = colors.halo;
          ctx.strokeText(q.text, lx, ly + q.size * 0.8);
          ctx.fillStyle = q.color;
          ctx.fillText(q.text, lx, ly + q.size * 0.8);
        }
        if (q.placed) q.placed([lx, ly, w, q.size]);
        return true;
      }
      // In 3D the canvas draws a name as a picture of itself, made once and
      // placed at its exact spot: canvas text snaps to whole pixels,
      // so while the view turns, names drawn as text stepped a pixel
      // at a time against their smoothly moving systems.
      function labelSprite(q, w, lx, ly) {
        var key = ctx.font + "|" + q.color + "|" + dpr + "|" + q.text, sp = spriteCache[key];
        if (!sp) {
          if (spriteCount > 1500) { spriteCache = {}; spriteCount = 0; }
          var cv = root.createElement("canvas"), m = 3, sw = Math.ceil(w + 2 * m), sh = Math.ceil(q.size * 1.25 + 2 * m);
          cv.width = Math.ceil(sw * dpr);
          cv.height = Math.ceil(sh * dpr);
          var g = cv.getContext("2d");
          g.scale(dpr, dpr);
          g.font = ctx.font;
          g.lineJoin = "round";
          g.textBaseline = "alphabetic";
          g.lineWidth = 3;
          g.strokeStyle = colors.halo;
          g.strokeText(q.text, m, m + q.size * 0.8);
          g.fillStyle = q.color;
          g.fillText(q.text, m, m + q.size * 0.8);
          sp = spriteCache[key] = { cv: cv, w: sw, h: sh, m: m };
          spriteCount++;
        }
        ctx.drawImage(sp.cv, lx - sp.m, ly - sp.m, sp.w, sp.h);
      }
      // The hovered system is named under its dot, else over it. With no
      // room either way the tooltip has its name.
      function placeHovered() {
        if (hover < 0 || hover === sel || (mode !== "universe" && S.r[hover] !== region)) return;
        var q = { text: S.n[hover], x: wx(hover) * k + ox, y: wy(hover) * k + oy + r + 4, size: 13, color: colors.label, weight: "700", alpha: 1, pass: 0 };
        q.or = [q.y - 2 * (r + 4) - q.size];
        if (!queue.some(function (o) { return o.force && o.text === q.text; })) placeOr(q);
      }
      // placeOr: a name with other heights to try (or) takes the first
      // that is free.
      function placeOr(q) { return place(q) || (q.or || []).some(function (y) { q.y = y; return place(q); }); }
      // fresh, when given, places the new system names itself, last of the new.
      function placeAll(fresh) {
        for (var pass = 0; pass < 4; pass++) {
          for (var n = 0; n < queue.length; n++) if (queue[n].pass === pass) placeOr(queue[n]);
          if (!pass) placeHovered();
          if (pass === 2 && fresh) fresh();
        }
        ctx.globalAlpha = 1;
        queue = [];
        shownLabels = nextShown;
      }
      ctx.textBaseline = "alphabetic";
      ctx.smooth = !!V3;
      ctx.lineJoin = "round";
      var i, s, f = closeness();

      // The selected system and the route's ends are always named first.
      [sel, routeFrom, routeTo].concat(routeStops).forEach(function (s, at, all) {
        if (s < 0 || all.indexOf(s) !== at || (mode !== "universe" && S.r[s] !== region)) return;
        // The selected one with how far it is from the middle of a reach.
        var away = s === sel ? reachAway(s) : "";
        label(S.n[s] + (away && " · " + away), wx(s) * k + ox, wy(s) * k + oy + r + 4, 13, colors.label, "700", true);
      });

      if (V3) reachLabels(k, ox, oy, label, queue);

      if (mode === "universe") {
        labelBoxes = [];
        // In Territory mode the holders are the subject: their
        // names claim their cells first, at display size, and the
        // region names stay visible behind them -- smaller,
        // thinner, still there to click. Everywhere else region
        // names claim first.
        // So it is on the whole Sovereignty layer in 3D, where only the
        // regions alliances hold are named until the view is closer.
        var terrSov = layer === "sov" && LY && (V3 || sovView === "territory");
        if (terrSov) layerLabels(k, ox, oy, label, inPlaceFirst);
        var F3l = focus3();
        // A jump route in 3D names its stops before anything else.
        if (F3l) {
          routePath.forEach(function (s) {
            label(S.n[s], wx(s) * k + ox, wy(s) * k + oy + r + 4, 12, colors.route, "700", true, "j" + s);
          });
        }
        ctx.globalAlpha = regionLabelAlpha(f) * (terrSov && V3 && !F3l ? 0.75 : terrSov || F3l ? 0.5 : 1);
        var size = Math.min(12 + f * 0.8, 18) - (terrSov ? 3 : 0), regs = [];
        for (i = 0; i < P.regions.length; i++) {
          if (terrSov && V3 && f < 2.5 && !allianceLand(i)) continue;
          if (G.members[i].length || (turning && shownLabels["R" + i])) regs.push(i);
        }
        inPlaceFirst(regs, function (i) { return "R" + i; }, function (i) {
          var rg = P.regions[i];
          var q = label(rg.name.toUpperCase(), regLX(i) * k + ox, regLY(i) * k + oy - size / 2, size, colors.region, "600", false, "R" + i, fontDisplay,
            function (box) { labelBoxes.push({ r: i, b: box }); });
          // The holders' names have first call on the room in 3D too.
          if (terrSov && V3) q.pass = 3;
        }, function (i) { return bandOf(G.members[i], V3.rd[i]); }, function (i) { return litMost(G.members[i]); });
        ctx.globalAlpha = 1;
        if (!terrSov) layerLabels(k, ox, oy, label, inPlaceFirst);
        intelLabels(k, ox, oy, label, inPlaceFirst);
        dataLabels(k, ox, oy, label, inPlaceFirst);
        // System names by zoom tier (labelTier): none while the
        // region names are the picture, those with room around them
        // once it opens up, every system in view once a single
        // region fills it. Candidates queue in precedence order,
        // so the collision placement below keeps the best names.
        var ltier = labelTier(f), S3l = sel3(), room = labelRoom(f), kept = [], fresh = [];
        var nameAll = function (list) {
          inPlaceFirst(list, function (i) { return "s" + i; }, function (i) {
            var q = label(S.n[i], wx(i) * k + ox, wy(i) * k + oy + r + 3, 11, colors.labelDim, null, false, "s" + i);
            q.room = room;
            q.beyond = true;
          }, function (i) { return D3.band[i]; }, function (i) { return LIT.inside[i]; });
        };
        for (var o = 0; ltier && o < G.n; o++) {
          i = G.prio[o];
          // Those just out of view take their places too, unseen, so that a
          // drag never brings in a lesser name first, to keep the place.
          if (!within(wx(i) * k + ox, wy(i) * k + oy, 0, 0, BEYOND)) continue;
          var was = shownLabels["s" + i];
          if (!(was && stays)) {
            // Around a jump route in 3D only the stops, the systems that
            // could stand in for them and those inside a bubble are named.
            if (F3l && F3l.tier[i] < 2 && !(B3 && B3.inside[i])) continue;
            // Around a selection in 3D its jump reach is named; with
            // neither, all but the farthest depth slice; around a reach
            // the near half (NEAR3).
            if (!F3l && V3 && (S3l ? S3l.tier[i] < 2 : D3 && D3.band[i] > (D3.reach ? NEAR3 : BACK3 - 1))) continue;
          }
          (was ? kept : fresh).push(i);
        }
        nameAll(kept);
        // Most of the new ones have no room for even the shortest name: that
        // is told before anything is made of them.
        var side = room + 10, tall = 2 * room + 19;
        placeAll(!turning && function () {
          fresh.forEach(function (i) {
            if (!free(wx(i) * k + ox - side, wy(i) * k + oy + r - 1 - room, 2 * side, tall)) return;
            var at = queue.length;
            ctx.globalAlpha = 1; // place leaves the last name's
            nameAll([i]);
            if (queue.length > at) placeOr(queue[at]);
          });
        });
        return;
      }

      // Tactical: the layer's own labels, every system, the exits.
      var named = sparse() ? newsworthy() : null;
      layerLabels(k, ox, oy, label, inPlaceFirst);
      intelLabels(k, ox, oy, label, inPlaceFirst);
      dataLabels(k, ox, oy, label, inPlaceFirst);
      inPlaceFirst(G.membersPrio[region], function (s) { return "t" + s; }, function (s) {
        if (named && !named[s]) return;
        label(S.n[s], wx(s) * k + ox, wy(s) * k + oy + r + 3, 12, colors.label, null, false, "t" + s);
      });
      var ex = G.exits[region], seen = {}, exits = [];
      for (i = 0; i < ex.length; i++) {
        if (named || seen[ex[i][1]]) continue;
        seen[ex[i][1]] = 1;
        exits.push(ex[i]);
      }
      inPlaceFirst(exits, function (e) { return "x" + e[1]; }, function (e) {
        var to = e[1], g = ghost(e[0], to);
        label(S.n[to] + " · " + P.regions[S.r[to]].name, g[0] * k + ox, g[1] * k + oy + r + 2, 10.5, colors.labelDim, null, false, "x" + to);
      });
      placeAll();
    }

    // --- Live layers ---
    // layer is what the systems are colored by; LY is the joined
    // layers payload (joinLayers), null until it loads. Heat layers
    // (kills, NPC kills, jumps) dim the map and glow each active
    // system by its share of the hour's busiest, on a log scale;
    // sovereignty colors by holder; Faction Warfare by occupier with
    // its contest progress as an arc; incursions mark infested
    // systems and ring the staging system.
    var layer = "security", LY = null;
    // The layer the URL asked for, read before anything rewrites the
    // URL, and kept in it until the layers payload arrives.
    var startQuery = new URLSearchParams(compact ? "" : ownURL.split("?")[1]);
    var wantLayer = startQuery.get("layer");
    var HEAT = { kills: 1, npc: 1, jumps: 1, threat: 1 };
    var heatOrder = {};
    // The heat layers' scale: a gain in powers of two on the value
    // that glows white-hot (the hour's busiest, or Extreme for
    // threat), set from the legend and remembered per browser. Up
    // brings quiet systems out; down picks out only the hottest.
    var GAIN_KEY = "evesynapse-map-gain", heatGain = {};
    try { heatGain = JSON.parse(localStorage.getItem(GAIN_KEY) || "{}") || {}; } catch (e) { heatGain = {}; }
    // Threat's scale sits one step toward "Hottest" (THREAT_GAIN_SHIFT),
    // so at the slider's middle only Medium and up glow strongly.
    var THREAT_GAIN_SHIFT = -1;
    function heatMax(name) {
      var g = (+heatGain[name] || 0) + (name === "threat" ? THREAT_GAIN_SHIFT : 0);
      var top = DATA_HEAT[name] ? (MINE ? MINE.max[name] : 1) : LY.max[name];
      return Math.max(top * Math.pow(2, -g), name === "threat" ? 0.25 : 1);
    }
    // heatTop is the value the legend's scale ends at, as said:
    // threat's by the gain, the ranked layers' their busiest.
    function heatTop(name) {
      var full = DATA_HEAT[name] ? (MINE ? MINE.max[name] : 1) : LY.max[name];
      var m = name === "threat" ? heatMax(name) : full;
      return heatValue(name, m) + (m < full ? "+" : "");
    }
    function heatValue(name, v) {
      return DATA_HEAT[name] && DATA_HEAT[name].isk ? window.EveSynapseContent.iskCompact(v) : Math.round(v).toLocaleString();
    }
    // heatRanked: a ranked heat layer's systems quietest first, each
    // one's rank, and the values in order, built once per payload.
    function heatRanked(name, vals, ids) {
      var c = heatOrder[name];
      if (c && c.vals === vals) return c;
      var order = [];
      if (ids) order = ids.slice();
      else for (var i = 0; i < vals.length; i++) if (vals[i] > 0) order.push(i);
      order = order.filter(function (i) { return vals[i] > 0; });
      order.sort(function (a, b) { return vals[a] - vals[b]; });
      c = heatOrder[name] = { vals: vals, order: order, pct: heatRanks(vals, order) };
      return c;
    }
    // heatBar: the legend's color scale, every step of the ramp
    // (from is where a layer's quietest mark starts on it).
    function heatBar(g, from) {
      var stops = [], lo = from || 0;
      for (var s = 0; s <= 6; s++) stops.push(heatColor(lo + (1 - lo) * s / 6, 1));
      g.style.background = "linear-gradient(to right," + stops.join(",") + ")";
    }
    // heatNote: what the brightest colors stand for, in the layer's
    // own numbers, at the scale set now.
    function heatNote(box, name, c) {
      if (!c || c.order.length < 10) return;
      var gain = +heatGain[name] || 0, p = Math.pow(0.75, 1 / (2 * Math.pow(2, -gain / 2)));
      var note = root.createElement("p");
      note.className = "map-layer-row muted map-heat-note";
      note.textContent = "Brightest from " + heatValue(name, heatAt(c, p)) + " (top " + Math.max(1, Math.round((1 - p) * 100)) + "%)";
      box.appendChild(note);
    }
    // heatAt: the value at rank p (0 to 1) of a ranked layer.
    function heatAt(c, p) {
      return c.order.length ? c.vals[c.order[Math.min(c.order.length - 1, Math.floor(p * c.order.length))]] : 0;
    }
    // drawHeat: the heat for the systems in order (quietest first)
    // that are in list (null: all of them), each at tOf(i), 0 to 1.
    // Glows and dots are batched in HEAT_STEPS color steps, one path
    // a step, so a frame fills a few dozen paths, not thousands, and
    // overlapping glows of one step do not stack. Only from
    // HEAT_GLOW_FROM up does a system glow, and a glow's color stops
    // short of white (HEAT_GLOW_TOP) so neighbouring glows on the
    // additive blend do not merge into white blobs; every active
    // system keeps its colored dot, white only at the very top.
    var HEAT_STEPS = 24, HEAT_GLOW_FROM = 0.3, HEAT_GLOW_TOP = 0.62;
    // Threat glows as it always has: every danger level glows, full
    // size, up to white-hot at Extreme, since there the white is the
    // message rather than noise.
    var HEAT_RANKED = { from: HEAT_GLOW_FROM, top: HEAT_GLOW_TOP, base: 1, size: 8, a0: 0.08, a1: 0.22 };
    var HEAT_LEVELS = { from: 0, top: 1, base: 2, size: 13, a0: 0.18, a1: 0.3 };
    function drawHeat(k, ox, oy, r, list, order, tOf, ramp, pad, style) {
      style = style || HEAT_RANKED;
      var keep = null, glow = [], dots = [], i, m, s;
      if (list) {
        keep = new Uint8Array(G.n);
        for (m = 0; m < list.length; m++) keep[list[m]] = 1;
      }
      // Glows widen as the flat map zooms in; in 3D they go
      // by their system's depth, since there the galaxy fills the view.
      var grow = V3 ? r / radius() : mode === "universe" ? Math.min(1 + (closeness() - 1) * 0.15, 3) : 0.9;
      for (m = 0; m < order.length; m++) {
        i = order[m];
        if (keep && !keep[i]) continue;
        if (mode !== "universe" && S.r[i] !== region) continue;
        var sx = wx(i) * k + ox, sy = wy(i) * k + oy;
        if (sx < -pad || sy < -pad || sx > cw + pad || sy > ch + pad) continue;
        // Clamped: threat's scale at "All activity" puts busy systems
        // past 1, and a step past the last would never be drawn.
        var t = Math.min(1, Math.max(0, tOf(i)));
        s = Math.round(t * HEAT_STEPS);
        if (t > 0 && t >= style.from) {
          var rr = r + (style.base + style.size * t) * grow;
          if (!glow[s]) glow[s] = newPath();
          glow[s].moveTo(sx + rr, sy);
          glow[s].arc(sx, sy, rr, 0, Math.PI * 2);
        }
        if (!dots[s]) dots[s] = newPath();
        dots[s].moveTo(sx + r + 0.6, sy);
        dots[s].arc(sx, sy, r + 0.6, 0, Math.PI * 2);
      }
      ctx.globalCompositeOperation = colors.heatBlend;
      for (s = 0; s <= HEAT_STEPS; s++) {
        if (!glow[s]) continue;
        ctx.fillStyle = heatColor(Math.min(s / HEAT_STEPS, style.top), style.a0 + style.a1 * s / HEAT_STEPS, ramp);
        ctx.fill(glow[s]);
      }
      ctx.globalCompositeOperation = "source-over";
      for (s = 0; s <= HEAT_STEPS; s++) {
        if (!dots[s]) continue;
        ctx.fillStyle = heatColor(s / HEAT_STEPS, 1, ramp);
        ctx.fill(dots[s]);
      }
    }
    // Sovereignty can show as dots (each system its holder's color)
    // or as territory: the influence-map look, each holder's
    // space filled and edged where it meets a neighbour's.
    var SOV_KEY = "evesynapse-map-sov", sovView = "systems", sovFields = {};
    try { if (localStorage.getItem(SOV_KEY) === "territory") sovView = "territory"; } catch (e) { /* private mode */ }
    if (startQuery.get("sov") === "territory") sovView = "territory";
    // NPC faction territory (the grey empires) can be hidden so
    // only alliance borders show; on unless turned off.
    var sovNPC = true;
    try { sovNPC = localStorage.getItem("evesynapse-map-sov-npc") !== "0"; } catch (e) { /* private mode */ }
    if (startQuery.get("npc") === "0") sovNPC = false;
    if (startQuery.get("npc") === "1") sovNPC = true;
    // Zones: the Ansiblex cost zones around one alliance's capital.
    // The alliance is a link's zones=, else the one last picked, else
    // (when the layer opens) the holder of the selected system, of a
    // pilot's system, or the largest holder with a capital. Distances
    // are true light years from /map/jump.json, worked out once per
    // capital.
    var ZONES_KEY = "evesynapse-map-zones", zonesID = +startQuery.get("zones") || 0, zoneCache = null, lyScale = 0;
    if (!zonesID) { try { zonesID = +localStorage.getItem(ZONES_KEY) || 0; } catch (e) { /* private mode */ } }
    // Improved Projection: the universe in the game's own
    // authored 2D layout, the default view. A remembered
    // preference, on every visit until the reader changes it
    // (only an explicit off is remembered as off); a link's
    // proj= settles it for that visit only, without touching
    // the preference. The preference lives under PROJ_PREF_KEY:
    // an off stored under the pre-default key is not read.
    var PROJ_KEY = PROJ_PREF_KEY, projStored = null;
    try { projStored = window.localStorage.getItem(PROJ_KEY); } catch (e) { /* private mode */ }
    // The dashboard's compact map always draws the improved
    // projection: it has no toggle, and the full map's preference
    // is the full map's.
    var projOn = compact ? true : resolveProj(projStored, startQuery.get("proj"));
    var projPref = el.querySelector("[data-map-proj]");

    // heatColor walks a three-stop ramp (the heat ramp unless one is
    // given: threat has its own, amber through red to white-hot).
    function heatColor(t, a, ramp) {
      ramp = ramp || colors.heatRamp;
      t = Math.min(Math.max(t, 0), 1);
      if (ramp.length > 3) {
        // An even ramp of any length.
        var f = t * (ramp.length - 1), j = Math.min(ramp.length - 2, Math.floor(f)), x = f - j, p = ramp[j], q = ramp[j + 1];
        return "rgba(" + Math.round(p[0] + (q[0] - p[0]) * x) + "," + Math.round(p[1] + (q[1] - p[1]) * x) + "," + Math.round(p[2] + (q[2] - p[2]) * x) + "," + a + ")";
      }
      var lo = ramp[0], hi = ramp[1], core = ramp[2], c;
      if (t < 0.75) {
        var u = t / 0.75;
        c = [lo[0] + (hi[0] - lo[0]) * u, lo[1] + (hi[1] - lo[1]) * u, lo[2] + (hi[2] - lo[2]) * u];
      } else {
        var w = (t - 0.75) / 0.25;
        c = [hi[0] + (core[0] - hi[0]) * w, hi[1] + (core[1] - hi[1]) * w, hi[2] + (core[2] - hi[2]) * w];
      }
      return "rgba(" + Math.round(c[0]) + "," + Math.round(c[1]) + "," + Math.round(c[2]) + "," + a + ")";
    }
    var sovPal = null, sovPalLY = null;
    function allianceColor(ai) {
      var al = LY.alliances[ai];
      if (al && LY.allianceMembers) {
        if (sovPalLY !== LY) {
          sovPalLY = LY;
          sovPal = sovPalette(LY.allianceMembers.map(function (mem) { return mem.length; }));
        }
        var p = sovPal[ai];
        if (p) {
          var baseL = parseFloat(colors.sovL) || 62;
          var li = Math.max(32, Math.min(78, Math.round(baseL + p[1])));
          return "hsl(" + p[0] + ",68%," + li + "%)";
        }
      }
      return "hsl(" + allianceHue(al ? al.id : ai) + ",68%," + colors.sovL + ")";
    }

    function zonesAlliance() {
      if (!LY || !zonesID) return -1;
      for (var a = 0; a < LY.alliances.length; a++) if (LY.alliances[a].id === zonesID) return a;
      return -1;
    }
    // zonesEnsure settles the layer's alliance when none is picked
    // yet (or the picked one holds nothing now).
    function zonesEnsure() {
      if (!LY || zonesAlliance() >= 0) return;
      var a = sel >= 0 ? LY.sovA[sel] : -1;
      if (a < 0 && MINE && MINE.pilots) {
        for (var p = 0; p < MINE.pilots.length && a < 0; p++) {
          var at = G.byID[MINE.pilots[p].sys];
          if (at !== undefined) a = LY.sovA[at];
        }
      }
      if (a < 0) {
        var most = 0;
        for (var b = 0; b < LY.alliances.length; b++) {
          if (LY.capOf[b] >= 0 && LY.allianceMembers[b].length > most) { most = LY.allianceMembers[b].length; a = b; }
        }
      }
      zonesID = a >= 0 ? LY.alliances[a].id : 0;
    }
    // zoneData: the picked alliance, its capital and every system's
    // light years from it (null until the jump data is in).
    function zoneData() {
      var a = zonesAlliance();
      if (a < 0 || !JUMP) return null;
      var c = LY.capOf[a];
      if (c < 0) return { a: a, cap: -1 };
      if (zoneCache && zoneCache.cap === c && zoneCache.J === JUMP) { zoneCache.a = a; return zoneCache; }
      var ly = new Float32Array(G.n), zone = new Uint8Array(G.n);
      for (var i = 0; i < G.n; i++) {
        ly[i] = isNaN(JUMP.x[i]) ? NaN : lyBetween(JUMP, c, i);
        zone[i] = bridgeZone(ly[i]).zone;
      }
      zoneCache = { a: a, cap: c, J: JUMP, ly: ly, zone: zone };
      return zoneCache;
    }
    // The true frame's units per light year, read off the two payloads
    // (the frame is the real x and z, scaled), for the zone rings.
    function frameLY() {
      if (lyScale || !JUMP) return lyScale;
      var lo = -1, hi = -1;
      for (var i = 0; i < G.n; i++) {
        if (isNaN(JUMP.x[i])) continue;
        if (lo < 0 || JUMP.x[i] < JUMP.x[lo]) lo = i;
        if (hi < 0 || JUMP.x[i] > JUMP.x[hi]) hi = i;
      }
      if (lo >= 0 && JUMP.x[hi] > JUMP.x[lo]) lyScale = (S.x[hi] - S.x[lo]) / (JUMP.x[hi] - JUMP.x[lo]);
      return lyScale;
    }
    // The zone rings around the capital: each band's reach seen from
    // above, so only in the true frame (the game's own layout is not
    // to scale).
    // drawBridges: the reader's Ansiblex bridges (their alliance's and
    // corporation's, map_bridges.go), each pair once, as a bowed line
    // so it never reads as a gate. A bridge whose holder's zones are
    // the ones shown wears the zone of its dearer landing.
    function drawBridges(Z, k, ox, oy) {
      if (!MINE || !MINE.bridges || !MINE.bridges.length) return;
      var seen = {};
      ctx.save();
      ctx.setLineDash([]);
      MINE.bridges.forEach(function (b) {
        var a = G.byID[b.from], c = G.byID[b.to];
        if (a === undefined || c === undefined) return;
        var key = Math.min(a, c) + "-" + Math.max(a, c);
        if (seen[key]) return;
        seen[key] = 1;
        var pa, pc;
        if (mode === "universe") { pa = [wx(a), wy(a)]; pc = [wx(c), wy(c)]; }
        else {
          var ina = S.r[a] === region, inc = S.r[c] === region;
          if (!ina && !inc) return;
          pa = ina ? [wx(a), wy(a)] : ghost(c, a);
          pc = inc ? [wx(c), wy(c)] : ghost(a, c);
        }
        var x1 = pa[0] * k + ox, y1 = pa[1] * k + oy, x2 = pc[0] * k + ox, y2 = pc[1] * k + oy;
        var col = colors.bridge;
        if (Z && Z.cap >= 0 && LY.sovA[a] === Z.a) col = colors.zones[Math.max(Z.zone[a], Z.zone[c]) - 1];
        var qx = (x1 + x2) / 2 - (y2 - y1) * 0.18, qy = (y1 + y2) / 2 + (x2 - x1) * 0.18;
        // A dark halo first, so the line stands off the shaded bands.
        ctx.beginPath();
        ctx.moveTo(x1, y1);
        ctx.quadraticCurveTo(qx, qy, x2, y2);
        var fade = (fadeOf(a) + fadeOf(c)) / 2;
        ctx.globalAlpha = 0.55 * fade;
        ctx.strokeStyle = colors.bridgeHalo;
        ctx.lineWidth = 4.5;
        ctx.stroke();
        ctx.strokeStyle = ctx.fillStyle = col;
        ctx.globalAlpha = 0.95 * fade;
        ctx.lineWidth = 2;
        ctx.stroke();
        ctx.beginPath();
        ctx.arc(x1, y1, 2.6, 0, Math.PI * 2);
        ctx.moveTo(x2 + 2.6, y2);
        ctx.arc(x2, y2, 2.6, 0, Math.PI * 2);
        ctx.fill();
      });
      ctx.restore();
    }
    function bridgePairs() {
      if (!MINE || !MINE.bridges) return 0;
      var seen = {};
      MINE.bridges.forEach(function (b) { seen[Math.min(b.from, b.to) + "-" + Math.max(b.from, b.to)] = 1; });
      return Object.keys(seen).length;
    }
    function drawZoneRings(Z, k, ox, oy) {
      var u = frameLY();
      if (!u || projOn || V3) return;
      var cx = wx(Z.cap) * k + ox, cy = wy(Z.cap) * k + oy;
      ctx.save();
      ctx.setLineDash([4, 5]);
      ctx.lineWidth = 1.2;
      ctx.font = "600 11px " + fontDisplay;
      ctx.textAlign = "center";
      for (var z = 0; z < 4; z++) {
        var rr = BRIDGE_ZONES[z].upTo * u * k;
        if (rr < 14) continue;
        ctx.strokeStyle = colors.zones[z];
        ctx.globalAlpha = 0.55;
        ctx.beginPath();
        ctx.arc(cx, cy, rr, 0, Math.PI * 2);
        ctx.stroke();
        ctx.globalAlpha = 0.9;
        ctx.fillStyle = colors.zones[z];
        ctx.fillText(BRIDGE_ZONES[z].upTo + " LY", cx, cy - rr - 4);
      }
      ctx.restore();
    }

    // --- 3D ---
    function smooth3(t) { return t * t * (3 - 2 * t); }
    function morph3() { return v3.fromProj ? Math.min(1, v3.t * 2) : 1; }
    function tilt3() { return v3.fromProj ? Math.max(0, Math.min(1, v3.t * 2 - 1)) : v3.t; }
    // project3 fills V3 for this frame: each system's place in the
    // frame (moving from the game's layout to the true one while t
    // is in its first half, when the switch began there) with its
    // true height, turned about the pivot.
    function project3() {
      var n = G.n, R = P.regions.length, u = frameLY(), m = smooth3(morph3()), q = smooth3(tilt3());
      if (!V3) V3 = { x: new Float64Array(n), y: new Float64Array(n), d: new Float64Array(n), rx: new Float64Array(R), ry: new Float64Array(R), rd: new Float64Array(R), pitch: 0, yaw: 0, rise: 0 };
      var yaw = v3.yaw * q, pitch = v3.pitch * q, o = [0, 0, 0], fp = v3.fromProj, i;
      var bx = function (j) { return fp ? G.px[j] + (S.x[j] - G.px[j]) * m : S.x[j]; };
      var by = function (j) { return fp ? G.py[j] + (S.y[j] - G.py[j]) * m : S.y[j]; };
      var bh = function (j) { return isNaN(JUMP.x[j]) ? 0 : JUMP.y[j] * u * m; };
      var p = v3.p >= 0 ? v3.p : 0, px = bx(p), py = by(p), ph = bh(p);
      var cnt = new Int32Array(R);
      V3.rx.fill(0); V3.ry.fill(0); V3.rd.fill(0);
      for (i = 0; i < n; i++) {
        orbit3(bx(i) - px, by(i) - py, bh(i) - ph, yaw, pitch, o);
        V3.x[i] = px + o[0];
        V3.y[i] = py + o[1];
        V3.d[i] = o[2];
        V3.rx[S.r[i]] += V3.x[i]; V3.ry[S.r[i]] += V3.y[i]; V3.rd[S.r[i]] += V3.d[i]; cnt[S.r[i]]++;
      }
      for (i = 0; i < R; i++) if (cnt[i]) { V3.rx[i] /= cnt[i]; V3.ry[i] /= cnt[i]; V3.rd[i] /= cnt[i]; }
      V3.pitch = pitch;
      V3.yaw = yaw;
      V3.rise = Math.sin(pitch) * m; // how far up the screen a height goes
    }
    // step3 moves a switch along; true while more remains.
    function step3(now) {
      var a = v3.anim;
      if (!a) return false;
      var e = Math.min(1, (now - a.t0) / a.dur);
      v3.t = a.from + (a.to - a.from) * e;
      if (v3.fromProj) cam.k = Math.exp(Math.log(v3.k0) + (Math.log(v3.k1) - Math.log(v3.k0)) * smooth3(morph3()));
      if (e < 1) return true;
      v3.anim = null;
      if (v3.on) {
        // Hold the pivot where it was once more, at the final layout,
        // before letting go: a switch that ends in its first frame
        // (reduced motion) has not laid the systems out yet, and the
        // view would stay on the old frame's ground.
        if (v3.hold && v3.p >= 0) {
          project3();
          cam.x = V3.x[v3.p] - (v3.hold[0] - cw / 2) / cam.k;
          cam.y = V3.y[v3.p] - (v3.hold[1] - ch / 2) / cam.k;
        }
        v3.hold = null;
        syncURL();
        // Opened with a jump route: the view closes in on it. Opened
        // on the whole of New Eden: the turned galaxy, which has its
        // own shape, is framed and centered.
        if (focus3() || (v3.wide && reach3())) fitRoute();
        else if (v3.wide) flyFit();
      } else finish2D();
      return false;
    }
    // The frame scale either way, for keeping the view's size across
    // a switch from or to the game's layout.
    function projScale() {
      var was = projOn, kp, kt;
      projOn = true; kp = fitK();
      projOn = false; kt = fitK();
      projOn = was;
      return kp / kt;
    }
    function enter3D() {
      if (compact || v3.on) return;
      if (!JUMP) { v3.pending = true; loadJump(); hint("Loading star positions…"); return; }
      if (!frameLY()) return;
      v3.back = false;
      if (mode !== "universe") leaveRegion();
      stopMotion();
      var p = travel === "jump" && routePath && routePath.length ? routePath[routePath.length >> 1] : sel >= 0 ? sel : nearestUniverse(cam.x, cam.y);
      if (p < 0) return;
      v3.p = p;
      v3.hold = [(wx(p) - cam.x) * cam.k + cw / 2, (wy(p) - cam.y) * cam.k + ch / 2];
      // Opened on the whole of New Eden with nothing picked: it is
      // framed again once the switch ends (step3).
      v3.wide = sel < 0 && cam.k <= fitK() * 1.5;
      v3.wasProj = v3.fromProj = projOn;
      if (projOn) {
        v3.k0 = cam.k;
        v3.k1 = cam.k / projScale();
        projOn = false;
      }
      v3.on = true;
      v3.anim = { t0: performance.now(), dur: still ? 1 : v3.fromProj ? 750 : 500, from: v3.t, to: 1 };
      F3 = null;
      sync3D();
      hint("3D: drag to turn the view, Shift drag to pan." + (spins ? " Left alone, it turns slowly." : ""));
      spinWake();
      if (layer === "zones") renderLegend();
      schedule();
    }
    // exit3D goes back to the 2D map, animated unless instant, with
    // the system nearest the middle held in place.
    function exit3D(instant) {
      if (!v3.on) return;
      v3.on = false;
      spinWake();
      v3.pending = false;
      if (V3) {
        var p = nearestUniverse(cam.x, cam.y);
        if (p >= 0) { v3.p = p; v3.hold = [(V3.x[p] - cam.x) * cam.k + cw / 2, (V3.y[p] - cam.y) * cam.k + ch / 2]; }
      }
      if (v3.fromProj) { v3.k1 = cam.k; v3.k0 = cam.k * projScale(); }
      if (instant || still || !V3) { v3.anim = null; v3.t = 0; finish2D(); return; }
      v3.anim = { t0: performance.now(), dur: v3.fromProj ? 750 : 500, from: v3.t, to: 0 };
      sync3D();
      schedule();
    }
    function finish2D() {
      var p = v3.p, hold = v3.hold;
      V3 = null;
      F3 = null;
      v3.t = 0;
      v3.hold = null;
      projOn = v3.wasProj;
      if (v3.fromProj) cam.k = v3.k0;
      if (hold && p >= 0) {
        cam.x = wx(p) - (hold[0] - cw / 2) / cam.k;
        cam.y = wy(p) - (hold[1] - ch / 2) / cam.k;
      }
      sync3D();
      syncURL();
      if (layer === "zones") renderLegend();
      schedule();
    }
    // A region's tactical view is 2D only.
    function toggle3D() {
      if (mode !== "universe") return;
      if (!zoomTactical) try { window.localStorage.setItem(UNIVERSE_3D_KEY, v3.on ? "0" : "1"); } catch (e) { /* private mode */ }
      if (v3.on) exit3D(); else enter3D();
    }
    // repivot3 turns the view about the system nearest the middle
    // from here on, held where it is on screen.
    // glide3 brings system p to the middle of the view in 3D: it
    // becomes the pivot, held where it stands, and the hold eases to
    // the centre. The hold is let go when the glide ends, unless the
    // spin is turning about it.
    var GLIDE3_MS = 800;
    function glide3(p) {
      if (!V3 || p < 0) return;
      hold3(p);
      v3.glide = { from: v3.hold.slice(), t0: performance.now(), dur: still ? 1 : GLIDE3_MS };
      schedule();
    }
    function glideStep(now) {
      var g = v3.glide;
      if (!g || !v3.hold) { v3.glide = null; return false; }
      var e = Math.min(1, (now - g.t0) / g.dur), s = smooth3(e);
      v3.hold[0] = g.from[0] + (cw / 2 - g.from[0]) * s;
      v3.hold[1] = g.from[1] + (ch / 2 - g.from[1]) * s;
      if (e < 1) return true;
      v3.glide = null;
      // Let go after this frame has placed the view on it.
      if (!spin.on) setTimeout(function () { if (!v3.glide && !spin.on) { v3.hold = null; syncURL(); } }, 0);
      return false;
    }
    // middle3: the system nearest New Eden's middle, in true space.
    var mid3 = -1;
    function middle3() {
      if (mid3 >= 0 || !JUMP) return mid3;
      var sx = 0, sy = 0, sh = 0, c = 0, i;
      for (i = 0; i < G.n; i++) if (!isNaN(JUMP.x[i])) { sx += S.x[i]; sy += S.y[i]; sh += JUMP.y[i]; c++; }
      if (!c) return -1;
      sx /= c; sy /= c; sh /= c;
      var u = frameLY(), best = Infinity;
      for (i = 0; i < G.n; i++) {
        if (isNaN(JUMP.x[i])) continue;
        var d = Math.pow(S.x[i] - sx, 2) + Math.pow(S.y[i] - sy, 2) + Math.pow((JUMP.y[i] - sh) * u, 2);
        if (d < best) { best = d; mid3 = i; }
      }
      return mid3;
    }

    // The idle spin: in 3D, after a quiet spell the view turns slowly,
    // a full turn in two minutes, because motion is the strongest
    // depth cue a flat screen has. It turns about what the view is on,
    // brought to the middle first: the selected system, a jump route's
    // middle stop, New Eden's middle when the whole of it shows, or
    // else the system nearest the middle of the view. Any touch,
    // wheel, key or pointer move stops it, lets go of the view, and
    // starts the wait again. Never under reduced motion, and never on
    // a hidden tab.
    var SPIN_IDLE_MS = 6000, SPIN_TURN_MS = 120000;
    var spin = { on: false, last: 0, timer: 0 };
    // Not over the game either (Axon's Map window and its site panel),
    // where a map nobody is touching must cost nothing.
    var spins = !still && !window.__axonPanel && !el.hasAttribute("data-map-home");
    function spinWake() {
      if (spin.on) { spin.on = false; v3.hold = null; v3.glide = null; syncURL(); }
      clearTimeout(spin.timer);
      spin.timer = 0;
      if (v3.on && spins) spin.timer = setTimeout(spinStart, SPIN_IDLE_MS);
    }
    function spinStart() {
      spin.timer = 0;
      if (!el.isConnected || !v3.on || !spins || !V3) return;
      if (v3.anim || gesture || document.hidden || solar.i >= 0) { spinWake(); return; }
      // Following kills, the spin turns about the kill showing.
      var p = TOUR.on && layer === "feed" && TOUR.cur ? TOUR.cur.s
        : sel >= 0 ? sel
        : focus3() ? routePath[routePath.length >> 1]
        : !(framed && reach3()) && cam.k <= fitK() * 1.5 ? middle3()
        : pivot3();
      if (p < 0) return;
      spin.on = true;
      spin.last = performance.now();
      // A framed view turns where it is; any other comes to the middle.
      if (framed) hold3(p); else glide3(p);
      schedule();
    }
    function spinStep(now) {
      if (!spin.on) return false;
      if (!v3.on || v3.anim || document.hidden) { spin.on = false; return false; }
      var dt = Math.min(100, Math.max(0, now - spin.last));
      spin.last = now;
      v3.yaw += dt / SPIN_TURN_MS * Math.PI * 2;
      return true;
    }
    // pivot3: what the view turns about: the middle of the globe it is
    // framed on, else the system nearest the middle of the stage.
    function pivot3() {
      var o = framed && reach3();
      return o ? o.at : nearestUniverse(cam.x, cam.y);
    }
    function hold3(p) {
      if (p < 0 || !V3) return;
      v3.p = p;
      v3.hold = [(V3.x[p] - cam.x) * cam.k + cw / 2, (V3.y[p] - cam.y) * cam.k + ch / 2];
    }
    function repivot3() { hold3(pivot3()); }
    function sync3D() {
      el.classList.toggle("map-3d", v3.on);
      el.querySelectorAll("[data-map-3d]").forEach(function (b) {
        b.setAttribute("aria-pressed", v3.on ? "true" : "false");
        if (b.classList.contains("map-route-3d")) b.textContent = v3.on ? "Back to 2D" : "See it in 3D";
      });
      if (projPref) projPref.disabled = v3.on || !!v3.anim;
      if (layer === "sov" || layer === "zones") renderLegend();
    }
    // --- 3D legibility ---
    // depthBands3 sorts the systems into SLICES3 slices by how near they
    // sit to the eye, read against the depths of the systems on
    // screen (their 10th to 90th percentile), so the slices divide
    // what is in view at any zoom: 0 the nearest, BACK3 the farthest. A
    // larger depth (orbit3's third value) is nearer: on a tilted view
    // the disc's near edge sits low on screen and raised systems rise.
    // The far slices draw first, smaller and fainter, and the farthest
    // goes unnamed. All that belongs to a system fades with it: its
    // layer's color, glow and rings, its gates, its name, your data. What
    // warns (intel, pings, watched hostiles) and the route stay strong.
    // The effect grows in with the switch, and is off (D3.on) while a
    // route or a selection decides what is strong.
    var SLICES3 = 8, BACK3 = SLICES3 - 1, NEAR3 = 3;
    var D3 = null;
    function depthBands3(k) {
      if (!V3) { D3 = null; return null; }
      var n = G.n;
      if (!D3 || D3.band.length !== n) D3 = { band: new Uint8Array(n) };
      D3.on = !focus3() && !sel3();
      var q = smooth3(tilt3()), i;
      var ox = cw / 2 - cam.x * k, oy = ch / 2 - cam.y * k, step = Math.max(1, Math.floor(n / 2000)), seen = [];
      for (i = 0; i < n; i += step) {
        var sx = V3.x[i] * k + ox, sy = V3.y[i] * k + oy;
        if (sx >= 0 && sy >= 0 && sx <= cw && sy <= ch) seen.push(V3.d[i]);
      }
      seen.sort(function (a, b) { return a - b; });
      var lo = seen.length > 8 ? seen[Math.floor(seen.length * 0.1)] : 0;
      var hi = seen.length > 8 ? seen[Math.floor(seen.length * 0.9)] : 0;
      var near = reach3();
      if (near) {
        lo = V3.d[near.at] - near.ly * frameLY();
        hi = V3.d[near.at] + near.ly * frameLY();
      }
      D3.lo = lo;
      D3.hi = hi;
      D3.q = q;
      D3.reach = near;
      for (i = 0; i < n; i++) D3.band[i] = !near ? depthBand3(V3.d[i]) : near.inside[i] ? Math.min(BACK3 - 1, depthBand3(V3.d[i])) : BACK3;
      // The selected system and where its gates lead stay in sight.
      if (near && sel >= 0) [sel].concat(G.adj[sel]).forEach(function (i) { D3.band[i] = Math.min(NEAR3, D3.band[i]); });
      return D3;
    }
    // depthBand3: the slice for a depth, by D3's on-screen range.
    function depthBand3(d) {
      if (!(D3.hi > D3.lo)) return 0;
      var far = (1 - Math.max(0, Math.min(1, (d - D3.lo) / (D3.hi - D3.lo)))) * D3.q;
      return Math.min(BACK3, Math.floor(far * SLICES3));
    }
    // bandOf: the slice for the name of what holds the systems in sys, at
    // depth d. Around a reach it is named when a third of them are inside.
    function bandOf(sys, d) {
      if (!D3.reach) return depthBand3(d);
      var inside = sys.filter(function (i) { return D3.reach.inside[i]; }).length;
      return inside * 3 >= sys.length ? Math.min(BACK3 - 1, depthBand3(d)) : BACK3;
    }
    // sliceFade, sliceSize: how strong and how large a slice draws. The
    // nearest two fifths keep full strength, and the farthest never drops
    // so low that its regions are lost.
    // Around a reach all inside it stays strong, and the back is what is
    // outside.
    function sliceFade(b) {
      var near = Math.min(1, (1 - b / BACK3) / 0.6);
      return !D3.reach ? 0.38 + 0.62 * near : b === BACK3 ? 1 - 0.8 * D3.q : 0.35 + 0.65 * near;
    }
    function sliceSize(b) { return 1 + (D3.reach && b < BACK3 ? 0.4 - 0.9 * b / BACK3 : 0.25 - 0.6 * b / BACK3) * D3.q; }
    // fadeOf: how strong a system's own marks are, 1 on a flat map.
    function fadeOf(i) { return V3 && D3.on ? sliceFade(D3.band[i]) : 1; }
    // LIT: on the Sovereignty layer, all that one holder has, lit while
    // the rest steps back: the holder of the system under the pointer,
    // else of the selected one. q is how far it has come up.
    var LIT = null, LIT_MS = 200;
    function heldLike(i) {
      if (i < 0 || (mode !== "universe" && S.r[i] !== region)) return null;
      var land = sovView === "territory" && !V3, a = LY.sovA[i], f = LY.sovF[i];
      if (a >= 0) return function (j) { return LY.sovA[j] === a; };
      return f > 0 && !(land && (G.tier[i] > 0 || !sovNPC)) ? function (j) { return LY.sovA[j] < 0 && LY.sovF[j] === f; } : null;
    }
    function litStep(now) {
      var on = layer === "sov" && LY && !dataHeat() && !focus3() && !reach3();
      var at = !on ? -1 : heldLike(hover) ? hover : sel, like = on && heldLike(at), to = like ? 1 : 0;
      if (!LIT && !to) return false;
      if (!LIT) LIT = { q: 0, to: 0 };
      if (like && !(LIT.inside && LIT.inside[at])) {
        LIT.at = at;
        LIT.a = LY.sovA[at];
        LIT.inside = new Uint8Array(G.n);
        var all = [];
        for (var j = 0; j < G.n; j++) if (like(j)) { LIT.inside[j] = 1; if (mode === "universe" || S.r[j] === region) all.push(j); }
        LIT.name = LIT.a < 0 ? null : { a: LIT.a, key: "A" + LIT.a, sys: thickest(all), n: all.length };
      }
      if (LIT.to !== to) { LIT.to = to; LIT.from = LIT.q; LIT.t0 = now; }
      var t = still ? 1 : Math.min(1, (now - LIT.t0) / LIT_MS);
      LIT.q = LIT.from + (to - LIT.from) * smooth3(t);
      if (t >= 1 && !to) LIT = null;
      return t < 1;
    }
    // litMost: whether a third or more of these systems are lit.
    function litMost(sys) { return sys.filter(function (i) { return LIT.inside[i]; }).length * 3 >= sys.length; }
    // sel3: with no jump route, a selected system is the focus in 3D:
    // it and its gate neighbours at full strength; next what is near
    // by the way the route panel travels (within three gate jumps, or
    // where a jump from it lands with the planner's ship and pilot);
    // its region after that; and the rest of space barely there.
    var S3 = null;
    function sel3() {
      if (!V3 || sel < 0 || focus3() || reach3() || LIT) return null;
      var R = travel === "jump" && JUMP ? jumpRangeNow() : 0, key = sel + "|" + travel + "|" + R;
      if (S3 && S3.key === key) return S3;
      var tier = new Uint8Array(G.n), lists = [[], [], [], []], i;
      G.members[S.r[sel]].forEach(function (j) { tier[j] = 1; });
      if (R > 0) jumpNeighbours(JUMP, sel, R).forEach(function (j) { tier[j] = 2; });
      else if (travel !== "jump") {
        var ring = [sel], seen = {};
        seen[sel] = 1;
        for (var hop = 0; hop < SEL3_GATE_HOPS; hop++) {
          var next = [];
          ring.forEach(function (u) {
            G.adj[u].forEach(function (v) { if (!seen[v]) { seen[v] = 1; tier[v] = 2; next.push(v); } });
          });
          ring = next;
        }
      }
      tier[sel] = 3;
      G.adj[sel].forEach(function (j) { tier[j] = 3; });
      for (i = 0; i < G.n; i++) lists[tier[i]].push(i);
      S3 = { key: key, tier: tier, lists: lists };
      return S3;
    }
    var SEL3_ALPHA = [0.1, 0.35, 0.65, 1], SEL3_GATE_HOPS = 3;

    // focus3: a jump route's neighbourhood in 3D. tier 3 the stops,
    // 2 the systems that could stand in for a stop, 1 everywhere a
    // stop reaches; null without a planned jump route.
    function focus3() {
      if (!V3 || travel !== "jump" || !JUMP || !routePath || routePath.length < 2) return null;
      var R = jumpRangeNow();
      if (!(R > 0)) return null;
      var key = routePath.join(",") + "|" + R;
      if (F3 && F3.key === key) return F3;
      var tier = new Uint8Array(G.n), near = function (u) { return jumpNeighbours(JUMP, u, R); };
      routePath.forEach(function (s) { near(s).forEach(function (j) { tier[j] = 1; }); });
      var swaps = swapStops(routePath, near);
      swaps.forEach(function (c) { c.forEach(function (j) { tier[j] = 2; }); });
      routePath.forEach(function (s) { tier[s] = 3; });
      var list = [];
      for (var i = 0; i < G.n; i++) if (tier[i]) list.push(i);
      F3 = { key: key, tier: tier, list: list, swaps: swaps };
      return F3;
    }
    // bubble3: the range bubbles showing (around the start, and
    // around the midway stop under the pointer or selected; the
    // destination gets none, though "Route to here" leaves it
    // selected with its card open) and the systems
    // inside them, with the route's stops; null without a jump route.
    var B3 = null;
    function bubble3() {
      var F = focus3();
      if (!F) return null;
      var R = jumpRangeNow(), stopAt = -1;
      [hover, sel].some(function (s) {
        var at = s >= 0 ? routePath.indexOf(s) : -1;
        if (at > 0 && at < routePath.length - 1) { stopAt = at; return true; }
        return false;
      });
      var centres = [routeFrom];
      if (stopAt > 0) centres.push(routePath[stopAt]);
      var key = F.key + "|" + centres.join(",");
      if (B3 && B3.key === key) return B3;
      var inside = new Uint8Array(G.n), list = [];
      centres.forEach(function (c) { jumpNeighbours(JUMP, c, R).forEach(function (j) { inside[j] = 1; }); });
      routePath.forEach(function (s) { inside[s] = inside[s] || 2; });
      for (var i = 0; i < G.n; i++) if (inside[i]) list.push(i);
      B3 = { key: key, centres: centres, stopAt: stopAt, inside: inside, list: list,
        reaches: centres.map(function (c) { return { at: c, ly: R, list: jumpNeighbours(JUMP, c, R) }; }) };
      return B3;
    }
    // reach3: what 3D is about while a reach shows without a jump route:
    // the cost zones round a capital, or the first jump from a start.
    // What is inside keeps its strength, the rest of space is barely
    // there (depthBands3).
    var R3 = null;
    function reach3() {
      if (!V3 || !JUMP || focus3()) return null;
      var R = travel === "jump" && routeFrom >= 0 ? jumpRangeNow() : 0, Z = null, at = routeFrom, i;
      if (!(R > 0)) {
        Z = layer === "zones" && LY && !dataHeat() ? zoneData() : null;
        if (!Z || Z.cap < 0) return null;
        at = Z.cap;
        R = BRIDGE_ZONES[3].upTo;
      }
      var key = (Z ? "zones|" : "jump|") + at + "|" + R;
      if (R3 && R3.key === key) return R3;
      R3 = { key: key, at: at, ly: R, zone: Z && Z.zone, list: [], inside: new Uint8Array(G.n) };
      if (Z) { for (i = 0; i < G.n; i++) if (Z.zone[i] < 5) R3.list.push(i); }
      else R3.list = jumpNeighbours(JUMP, at, R).concat(at);
      R3.list.forEach(function (i) { R3.inside[i] = 1; });
      return R3;
    }
    // reachAway: how far a system is from the middle of the reach showing.
    function reachAway(i) {
      var o = reach3(), ly = o && i !== o.at ? lyBetween(JUMP, o.at, i) : NaN;
      return ly > 0 ? ly.toFixed(2) + " LY" : "";
    }
    // reaches: every reach showing in 3D: { at, ly, list, zone }, zone
    // each system's cost zone when it is the zones.
    function reaches() {
      var B = bubble3(), one = reach3();
      return B ? B.reaches : one ? [one] : [];
    }
    // The distances marked on a reach, nearest first, and their colors.
    function reachSteps(o) {
      return o.zone ? [0, 1, 2, 3].map(function (z) { return { ly: BRIDGE_ZONES[z].upTo, color: colors.zones[z] }; }) : [{ ly: o.ly, color: colors.route }];
    }
    // drawReach3: how far something reaches in 3D, drawn as the solar
    // system map draws a D-Scan: a glass globe with its lines, the near
    // half stronger. Its distances are rings on the level of its middle.
    var REACH_STANDS = 40;
    var GLOBE3 = [-60, -30, 30, 60, 0, 45, 90, 135];
    function drawReach3(o, k, ox, oy) {
      var u = frameLY() * k, big = o.ly * u, cx = wx(o.at) * k + ox, cy = wy(o.at) * k + oy;
      var steps = reachSteps(o), rim = steps[steps.length - 1].color, c = rgbOf(rim), q = smooth3(tilt3());
      function tint(a) { return "rgba(" + c[0] + "," + c[1] + "," + c[2] + "," + a + ")"; }
      ctx.save();
      var g = ctx.createRadialGradient(cx, cy, 0, cx, cy, big);
      g.addColorStop(0, tint(0));
      g.addColorStop(0.7, tint(0.025));
      g.addColorStop(1, tint(0.13));
      ctx.globalAlpha = q;
      ctx.fillStyle = g;
      ctx.beginPath();
      ctx.arc(cx, cy, big, 0, Math.PI * 2);
      ctx.fill();
      ctx.globalAlpha = 0.5 * q;
      ctx.lineWidth = 1.2;
      ctx.strokeStyle = rim;
      ctx.stroke();
      // The globe's lines: four of latitude, then eight of longitude.
      var halves = [newPath(), newPath()], p = [0, 0, 0];
      GLOBE3.forEach(function (deg, n) {
        var h = deg * Math.PI / 180, ch = Math.cos(h), sh = Math.sin(h), was = -1;
        for (var s = 0; s <= 60; s++) {
          var a = s * Math.PI / 30, ca = Math.cos(a), sa = Math.sin(a);
          if (n < 4) orbit3(ch * ca, ch * sa, sh, V3.yaw, V3.pitch, p);
          else orbit3(ca * ch, ca * sh, sa, V3.yaw, V3.pitch, p);
          var x = cx + p[0] * big, y = cy + p[1] * big, half = p[2] < 0 ? 0 : 1;
          if (was >= 0) halves[was].lineTo(x, y);
          if (half !== was) halves[half].moveTo(x, y);
          was = half;
        }
      });
      ctx.lineWidth = 1;
      [0.08, 0.24].forEach(function (a, n) { ctx.globalAlpha = a * q; ctx.stroke(halves[n]); });
      // The rings, the far half fainter.
      var tilt = Math.max(0.02, Math.cos(V3.pitch));
      steps.forEach(function (st) {
        ctx.strokeStyle = st.color;
        ctx.lineWidth = 1.6;
        [0.4, 0.9].forEach(function (a, near) {
          ctx.globalAlpha = a * q;
          ctx.beginPath();
          ctx.ellipse(cx, cy, st.ly * u, st.ly * u * tilt, 0, near ? 0 : Math.PI, near ? Math.PI : Math.PI * 2);
          ctx.stroke();
        });
      });
      // Where the systems picked out are: out along that level, then up to
      // them, or down by a dashed line. With few inside, every one stands
      // on it; more would be a forest.
      var picked = [sel, hover].filter(function (i, n, l) { return i >= 0 && i !== o.at && o.list.indexOf(i) >= 0 && l.indexOf(i) === n; });
      function stand(i, out, a) {
        var x = wx(i) * k + ox, y = wy(i) * k + oy, foot = y + (JUMP.y[i] - JUMP.y[o.at]) * V3.rise * u;
        ctx.strokeStyle = ctx.fillStyle = steps[o.zone ? o.zone[i] - 1 : 0].color;
        if (out) {
          ctx.globalAlpha = 0.5 * a * q;
          ctx.beginPath();
          ctx.moveTo(cx, cy);
          ctx.lineTo(x, foot);
          ctx.stroke();
        }
        ctx.globalAlpha = a * q;
        ctx.beginPath();
        ctx.moveTo(x, y);
        ctx.lineTo(x, foot);
        if (foot < y) ctx.setLineDash([3, 3]);
        ctx.stroke();
        ctx.setLineDash([]);
        ctx.beginPath();
        ctx.arc(x, foot, out ? 2.5 : 1.4, 0, Math.PI * 2);
        ctx.fill();
      }
      ctx.lineWidth = 1;
      if (o.list.length <= REACH_STANDS) o.list.forEach(function (i) { if (i !== o.at) stand(i, false, 0.36); });
      ctx.lineWidth = 1.6;
      picked.forEach(function (i) { stand(i, true, 0.9); });
      ctx.restore();
    }
    // reachRoom: for each ring of a reach, the ways out from its middle,
    // the emptiest first. A name put there turns with the map and stays
    // clear of the systems.
    function reachRoom(o) {
      if (o.room) return o.room;
      var u = frameLY();
      return (o.room = reachSteps(o).map(function (st) {
        var ways = [];
        for (var n = 0; n < 24; n++) {
          var a = n * Math.PI / 12, x = S.x[o.at] + Math.cos(a) * st.ly * u, y = S.y[o.at] + Math.sin(a) * st.ly * u, near = 0;
          o.list.forEach(function (i) { near += 1 / (1 + (Math.pow(S.x[i] - x, 2) + Math.pow(S.y[i] - y, 2)) / (u * u)); });
          ways.push({ x: Math.cos(a), y: Math.sin(a), near: near });
        }
        return ways.sort(function (a, b) { return a.near - b.near; });
      }));
    }
    // reachLabels names the capital and each ring, where there is room on
    // it, on screen and clear of the panels.
    function reachLabels(k, ox, oy, label, queue) {
      var all = reaches(), p = [0, 0, 0];
      if (!all.length) return;
      var at = canvas.getBoundingClientRect(), taken = [];
      el.querySelectorAll(".map-route, .map-card, .map-layer-legend, .map-legend").forEach(function (o) {
        if (o.hidden || !o.offsetParent) return;
        var b = o.getBoundingClientRect();
        if (b.width && b.height) taken.push([b.left - at.left, b.top - at.top, b.width, b.height]);
      });
      all.forEach(function (o) {
        if (o.zone && o.at !== sel) label(S.n[o.at], wx(o.at) * k + ox, wy(o.at) * k + oy + radius() + 8, 13, colors.route, "700", true, "Z" + o.at);
      });
      queue.forEach(function (n) {
        ctx.font = n.weight + " " + n.size + "px " + (n.face || font);
        var w = textWidth(n.text, n.size);
        taken.push([n.x - w / 2, n.y, w, n.size]);
      });
      ctx.font = "600 12px " + fontDisplay;
      all.forEach(function (o) {
        var u = frameLY() * k, cx = wx(o.at) * k + ox, cy = wy(o.at) * k + oy, room = reachRoom(o);
        reachSteps(o).forEach(function (st, z) {
          var text = (o.zone ? "Zone " + (z + 1) + " · " : "") + +st.ly.toFixed(2) + " LY", w = textWidth(text, 12) + 8;
          room[z].some(function (way) {
            orbit3(way.x, way.y, 0, V3.yaw, V3.pitch, p);
            var x = cx + p[0] * st.ly * u, y = cy + p[1] * st.ly * u - 6, box = [x - w / 2, y - 4, w, 20];
            if (box[0] < 2 || box[1] < 2 || box[0] + w > cw - 2 || box[1] + 20 > ch - 2) return false;
            if (taken.some(function (b) { return boxesOverlap(box[0], box[1], w, 20, b); })) return false;
            taken.push(box);
            label(text, x, y, 12, st.color, "600", true, "Q" + o.at + "|" + z, fontDisplay);
            return true;
          });
        });
      });
    }

    // draw3DRange: the stand-ins for the stop under the pointer or
    // selected, ringed.
    function draw3DRange(k, ox, oy, r) {
      var F = focus3(), B = bubble3(), stopAt = B ? B.stopAt : -1;
      if (!F || stopAt < 1 || stopAt >= routePath.length - 1) return;
      ctx.beginPath();
      F.swaps[stopAt - 1].forEach(function (i) {
        var x = wx(i) * k + ox, y = wy(i) * k + oy;
        ctx.moveTo(x + r + 3, y);
        ctx.arc(x, y, r + 3, 0, Math.PI * 2);
      });
      ctx.globalAlpha = 0.9;
      ctx.lineWidth = 1.4;
      ctx.strokeStyle = colors.route;
      ctx.stroke();
      ctx.globalAlpha = 1;
    }

    // --- Live kills ---
    // The layer's kills, newest first: the recent kills the server
    // holds (/map/kills.json), then each one the killboard's stream
    // (/intel/kills/stream) sends while the layer is on. A blip fades
    // over the hour; one that has just arrived rings out. The stream
    // is open only while the layer shows.
    var FEED_KEEP_MS = 3600000, FEED_RING_MS = 3200, FEED_MAX = 300;
    var KF = { rows: [], byID: {}, src: null, state: "", fetched: false, open: null, frame: 0 };
    // Following new kills: the camera flies to each new kill and
    // shows its card for a few seconds. Kills in one system are one
    // stop (the card shows the newest), a system just shown waits
    // before it is a stop again, and a flood drops the oldest stops
    // and shortens the rest, so a fleet fight cannot hold the tour.
    // Moving the map or pointing at the card holds it a while.
    var TOUR_KEY = "evesynapse-map-follow-kills";
    var TOUR_SHOW_MS = 5000, TOUR_RUSH_MS = 2500, TOUR_FLY_MS = 900, TOUR_AGAIN_MS = 45000, TOUR_HOLD_MS = 20000, TOUR_STOPS = 6;
    var TOUR = { on: false, q: [], cur: null, timer: 0, redo: 0, seen: {}, hold: 0, over: false };
    try { TOUR.on = localStorage.getItem(TOUR_KEY) === "1"; } catch (err) { /* private mode */ }
    var killCard = el.querySelector(".map-kill-card");
    function feedAdd(k, live) {
      var i = G.byID[k.system];
      if (i === undefined || !k.id) return null;
      var b = KF.byID[k.id];
      if (b) { b.k = k; return b; }
      b = { k: k, s: i, t: Date.parse(k.time) || Date.now(), born: live && !still ? performance.now() : 0, f: -1, x: 0, y: 0, rad: 0 };
      KF.byID[k.id] = b;
      KF.rows.push(b);
      KF.rows.sort(function (a, c) { return c.t - a.t; });
      var cut = Date.now() - FEED_KEEP_MS;
      while (KF.rows.length && (KF.rows.length > FEED_MAX || KF.rows[KF.rows.length - 1].t < cut)) {
        var gone = KF.rows.pop();
        delete KF.byID[gone.k.id];
        if (KF.open === gone) closeKill();
        if (TOUR.cur === gone) TOUR.cur = null;
      }
      return b;
    }
    function feedState(s) {
      KF.state = s;
      if (layer === "feed") renderLegend();
    }
    function feedStart() {
      if (KF.src || compact) return;
      if (!("EventSource" in window)) { feedState("down"); return; }
      var src = KF.src = new EventSource("/intel/kills/stream");
      feedState("retry");
      src.addEventListener("open", function () { feedState("live"); });
      src.addEventListener("error", function () { feedState(src.readyState === EventSource.CLOSED ? "down" : "retry"); });
      function on(name, fn) {
        src.addEventListener(name, function (e) {
          if (!el.isConnected) { feedStop(); return; }
          var d;
          try { d = JSON.parse(e.data); } catch (err) { return; }
          fn(d);
        });
      }
      on("kill", function (k) {
        var fresh = !KF.byID[k.id], b = feedAdd(k, true);
        if (!b) return;
        if (layer === "feed") { renderLegend(); schedule(); }
        if (fresh) tourAdd(b);
      });
      on("kill-price", function (p) {
        var b = KF.byID[p.id];
        if (!b) return;
        b.k.value = p.value;
        b.k.big = p.big;
        if (tipFor === "k" + b.k.id) tipFor = -2;
        if (KF.open === b) openKill(b);
        if (layer === "feed") { renderLegend(); schedule(); }
      });
      // The first picture, fetched on each start so a layer turned
      // back on fills the gap; the stream may already have sent
      // some of it (each kill is kept once, by id).
      if (KF.fetched) return;
      KF.fetched = true;
      fetch("/map/kills.json", { credentials: "same-origin" }).then(function (r) { return r.ok ? r.json() : null; }).then(function (d) {
        if (!d || !el.isConnected) return;
        (d.kills || []).forEach(function (k) { feedAdd(k, false); });
        if (!d.live) { feedStop(); feedState("off"); }
        if (layer === "feed") { renderLegend(); schedule(); }
        if (!TOUR.cur && KF.rows.length) tourAdd(KF.rows[0]);
      }).catch(function () { KF.fetched = false; });
    }
    function feedStop() {
      if (KF.src) { KF.src.close(); KF.src = null; }
      KF.state = "";
      KF.fetched = false;
    }
    // The blips, with their screen places kept for picking. Kills in
    // one system spread round it, newest in the middle.
    function drawFeed(k, ox, oy, r) {
      if (layer !== "feed" || !KF.rows.length) return;
      var now = Date.now(), pnow = performance.now(), per = {}, ringing = false, m, b, i;
      KF.frame++;
      for (m = 0; m < KF.rows.length; m++) {
        b = KF.rows[m]; i = b.s;
        if (now - b.t > FEED_KEEP_MS) continue;
        if (mode !== "universe" && S.r[i] !== region) continue;
        var nth = per[i] = (per[i] || 0) + 1;
        var sx = wx(i) * k + ox, sy = wy(i) * k + oy;
        if (nth > 1) {
          var a = nth * 2.4, d = r * 1.4 + 2.2 * Math.sqrt(nth);
          sx += Math.cos(a) * d; sy += Math.sin(a) * d;
        }
        if (sx < -30 || sy < -30 || sx > cw + 30 || sy > ch + 30) continue;
        b.x = sx; b.y = sy; b.f = KF.frame;
        b.rad = Math.max(b.k.big ? 5 : isPod(b.k.shipType) ? 2.5 : 3.5, r * (b.k.big ? 1.9 : isPod(b.k.shipType) ? 0.9 : 1.3));
      }
      ctx.save();
      // Oldest first, so the newest sit on top.
      for (m = KF.rows.length - 1; m >= 0; m--) {
        b = KF.rows[m];
        if (b.f !== KF.frame) continue;
        var fade = (1 - 0.7 * Math.min(1, (now - b.t) / FEED_KEEP_MS)) * fadeOf(b.s);
        var col = b.k.big ? colors.feedBig : b.k.npc ? colors.feedNPC : colors.feed;
        ctx.globalAlpha = fade;
        ctx.beginPath();
        ctx.arc(b.x, b.y, b.rad, 0, Math.PI * 2);
        ctx.fillStyle = col;
        ctx.fill();
        ctx.lineWidth = 1;
        ctx.strokeStyle = colors.halo;
        ctx.stroke();
        // A new kill flashes, then two rings run out from it, the
        // second a beat behind the first.
        if (b.born) {
          var e = (pnow - b.born) / FEED_RING_MS;
          if (e < 1) {
            ringing = true;
            ctx.strokeStyle = col;
            if (e < 0.3) {
              ctx.globalAlpha = 0.45 * (1 - e / 0.3);
              ctx.fillStyle = col;
              ctx.beginPath();
              ctx.arc(b.x, b.y, b.rad + 5 + e * 20, 0, Math.PI * 2);
              ctx.fill();
            }
            [0, 0.28].forEach(function (lag) {
              var q = (e - lag) / (1 - lag);
              if (q <= 0) return;
              ctx.globalAlpha = 0.95 * (1 - q);
              ctx.lineWidth = 3 - q * 1.5;
              ctx.beginPath();
              ctx.arc(b.x, b.y, b.rad + 4 + q * 38, 0, Math.PI * 2);
              ctx.stroke();
            });
          } else b.born = 0;
        }
        if (KF.open === b) {
          ctx.globalAlpha = 1;
          ctx.lineWidth = 2;
          ctx.strokeStyle = colors.label;
          ctx.beginPath();
          ctx.arc(b.x, b.y, b.rad + 3, 0, Math.PI * 2);
          ctx.stroke();
        }
      }
      ctx.restore();
      if (KF.open) placeKill();
      if (ringing) schedule();
    }
    function isPod(t) { return t === 670 || t === 33328; }
    // pickKill: the blip under a point, nearest first; null if none.
    function pickKill(px, py) {
      if (layer !== "feed") return null;
      var best = null, bd = Infinity;
      KF.rows.forEach(function (b) {
        if (b.f !== KF.frame) return;
        var d = Math.hypot(b.x - px, b.y - py);
        if (d <= Math.max(b.rad + 4, 9) && d < bd) { bd = d; best = b; }
      });
      return best;
    }
    // The kill card: a summary of one kill beside its blip, with the
    // way on to the full killmail.
    function kcEl(tag, cls, text, parent) {
      var e = root.createElement(tag);
      if (cls) e.className = cls;
      if (text) e.textContent = text;
      if (parent) parent.appendChild(e);
      return e;
    }
    function kcLink(href, text, parent, cls) {
      var a = kcEl("a", cls || "", text, parent);
      a.href = href;
      return a;
    }
    function kcRow(label, parent) {
      var p = kcEl("p", "map-kill-row", "", parent);
      kcEl("span", "map-kill-k", label, p);
      return kcEl("span", "map-kill-v", "", p);
    }
    function openKill(b) {
      if (!killCard) return;
      var k = b.k;
      KF.open = b;
      killCard.textContent = "";
      var x = kcEl("button", "map-kill-close", "×", killCard);
      x.type = "button";
      x.setAttribute("data-map-kill-close", "");
      x.setAttribute("aria-label", "Close");
      var head = kcEl("div", "map-kill-head", "", killCard);
      var img = kcEl("img", "map-kill-ship", "", head);
      img.src = "https://images.evetech.net/types/" + k.shipType + "/icon?size=64";
      img.alt = "";
      img.width = 40; img.height = 40;
      var ht = kcEl("div", "", "", head);
      kcLink("/intel/kill/" + k.id + "/", k.ship || "Unknown ship", ht, "map-kill-title");
      var val = kcEl("p", "map-kill-value" + (k.big ? " big" : ""), k.value || "Pricing…", ht);
      if (!k.value) val.classList.add("muted");
      var v = kcRow(k.structure ? "Owner" : "Victim", killCard);
      if (k.structure) { if (k.corp) kcLink("/intel/kills/?corporation=" + k.corp, k.corpName, v); }
      else if (k.victim) kcLink("/intel/kills/?character=" + k.victim, k.victimName, v);
      var org = k.allianceName || (!k.structure && k.corpName);
      if (org) {
        var o = kcRow(k.allianceName ? "Alliance" : "Corp", killCard);
        if (k.allianceName) kcLink("/intel/kills/?alliance=" + k.alliance, k.allianceName, o);
        else kcLink("/intel/kills/?corporation=" + k.corp, k.corpName, o);
      }
      var f = kcRow("Final blow", killCard);
      if (k.final) kcLink("/intel/kills/?character=" + k.final, k.finalName, f);
      else if (k.finalCorp) kcLink("/intel/kills/?corporation=" + k.finalCorp, k.finalCorpName, f);
      else f.textContent = "NPC";
      f.appendChild(root.createTextNode(" · " + k.attackers + (k.attackers === 1 ? " attacker" : " attackers")));
      var w = kcRow("Where", killCard);
      kcEl("span", "sec sec-" + k.secTier, k.sec, w);
      w.appendChild(root.createTextNode(" "));
      kcLink("/intel/kills/?system=" + k.system, k.systemName, w);
      kcEl("span", "map-tip-region", " " + k.regionName, w);
      var t = kcRow("When", killCard);
      t.textContent = agoShort(Date.parse(k.time) / 1000) + " · " + k.when + " EVE";
      var near = killsNear(b);
      if (near) kcRow("Here", killCard).textContent = near;
      var tags = [k.solo && "solo", k.awox && "awox", k.npc && "NPC"].filter(Boolean);
      if (tags.length) {
        var tg = kcEl("p", "map-kill-tags", "", killCard);
        tags.forEach(function (s) { kcEl("span", s === "awox" ? "warn" : s === "NPC" ? "dim" : "", s, tg); });
      }
      var more = kcEl("p", "map-kill-links", "", killCard);
      kcLink("/intel/kill/" + k.id + "/", "Full killmail", more, "btn small");
      // A busy system offers its whole killboard too.
      if (near) kcLink("/intel/kills/?system=" + k.system, "System killboard", more, "btn small");
      // Share copies the kill's link (app.js's copy buttons).
      var share = kcEl("button", "btn small", "Share", more);
      share.type = "button";
      share.title = "Copy a link to this kill";
      share.setAttribute("data-copy", "");
      share.setAttribute("data-copy-url", "/intel/kill/" + k.id + "/");
      killCard.hidden = false;
      showTip(-1);
      placeKill();
      schedule();
    }
    function closeKill() {
      if (!KF.open) return;
      KF.open = null;
      el.classList.remove("map-kill-open");
      if (killCard) killCard.hidden = true;
      // A card hidden under the pointer never hears it leave.
      TOUR.over = false;
      schedule();
    }
    // killsNear: the layer's other kills in b's system in the last
    // 15 minutes, as a phrase; "" when there are none.
    function killsNear(b) {
      var cut = Date.now() - 900000, n = 0;
      for (var m = 0; m < KF.rows.length && KF.rows[m].t >= cut; m++) if (KF.rows[m].s === b.s && KF.rows[m] !== b) n++;
      return n ? n + (n === 1 ? " more kill" : " more kills") + " in 15 min" : "";
    }

    // The hover summary of one kill, in the system popover's place.
    function showKillTip(b, px, py) {
      if (!tipEl) return;
      if (KF.open === b) { showTip(-1); return; }
      var k = b.k;
      if (tipFor !== "k" + k.id) {
        tipFor = "k" + k.id;
        tipEl.textContent = "";
        var head = kcEl("p", "map-tip-head", "", tipEl);
        kcEl("strong", "", k.ship || "Unknown ship", head);
        if (k.value) kcEl("span", "map-tip-value" + (k.big ? " big" : ""), " " + k.value, head);
        var who = k.structure ? k.corpName : k.victimName;
        var org = k.allianceName || (!k.structure && k.corpName);
        var rows = [];
        if (who) rows.push([k.structure ? "Owner" : "Victim", who]);
        if (org) rows.push([k.allianceName ? "Alliance" : "Corp", org]);
        rows.push(["Final blow", (k.finalName || k.finalCorpName || "NPC") + " · " + k.attackers + (k.attackers === 1 ? " attacker" : " attackers")]);
        rows.push(["Where", k.sec + " " + k.systemName]);
        rows.push(["When", agoShort(Date.parse(k.time) / 1000)]);
        var near = killsNear(b);
        if (near) rows.push(["Here", near]);
        rows.forEach(function (r) {
          var p = kcEl("p", "map-tip-row", "", tipEl);
          kcEl("span", "", r[0], p);
          kcEl("span", "", r[1], p);
        });
        tipEl.hidden = false;
      }
      placeTip(px, py);
    }

    function tourHold() {
      if (!TOUR.on || layer !== "feed") return;
      var was = TOUR.hold > Date.now();
      TOUR.hold = Date.now() + TOUR_HOLD_MS;
      if (!was) renderLegend();
    }
    function tourStop() {
      clearTimeout(TOUR.timer); clearTimeout(TOUR.redo);
      TOUR.timer = TOUR.redo = 0;
      TOUR.q = []; TOUR.cur = null; TOUR.seen = {}; TOUR.hold = 0; TOUR.over = false;
    }
    function tourSet(on) {
      TOUR.on = on;
      try { localStorage.setItem(TOUR_KEY, on ? "1" : "0"); } catch (err) { /* private mode */ }
      tourStop();
      if (on && KF.rows.length) tourAdd(KF.rows[0]);
      renderLegend();
    }
    // tourAdd: a new kill for the tour.
    function tourAdd(b) {
      if (!TOUR.on || layer !== "feed" || isNaN(wx(b.s))) return;
      // A kill where the tour is now refreshes the card, at most
      // once a second or so however fast they come.
      if (TOUR.cur && TOUR.cur.s === b.s) {
        TOUR.cur = b;
        if (!TOUR.redo) TOUR.redo = setTimeout(function () {
          TOUR.redo = 0;
          if (TOUR.cur && KF.open && KF.open.s === TOUR.cur.s && KF.open !== TOUR.cur) openKill(TOUR.cur);
        }, 1200);
        return;
      }
      if (TOUR.seen[b.s] > Date.now()) return;
      for (var j = 0; j < TOUR.q.length; j++) if (TOUR.q[j].s === b.s) { TOUR.q[j] = b; return; }
      TOUR.q.push(b);
      // Over the cap, the oldest stop goes, sparing kills worth 1B.
      while (TOUR.q.length > TOUR_STOPS) {
        var drop = 0;
        for (j = 0; j < TOUR.q.length; j++) if (!TOUR.q[j].k.big) { drop = j; break; }
        TOUR.q.splice(drop, 1);
      }
      if (!TOUR.timer) tourNext();
    }
    function tourNext() {
      clearTimeout(TOUR.timer);
      TOUR.timer = 0;
      if (!TOUR.on || layer !== "feed") return;
      if (!el.isConnected) { tourStop(); return; }
      var wait = Math.max(TOUR.hold - Date.now(), 0);
      if (wait || TOUR.over || root.hidden) {
        TOUR.timer = setTimeout(tourNext, Math.max(wait, 1000));
        return;
      }
      var b = null;
      while (TOUR.q.length && !b) {
        b = TOUR.q.shift();
        if (KF.byID[b.k.id] !== b) b = null;
      }
      // Nothing waiting: the tour stays where it is until a kill.
      if (!b) { if (TOUR.hold) { TOUR.hold = 0; renderLegend(); } return; }
      TOUR.hold = 0;
      TOUR.cur = b;
      TOUR.seen[b.s] = Date.now() + TOUR_AGAIN_MS;
      if (mode !== "universe") leaveRegion();
      var x = wx(b.s), y = wy(b.s), fk = fitK();
      var k = Math.min(Math.max(cam.k, fk * 5), fk * 12);
      // In 3D the kill's place moves as the view turns: it becomes
      // the pivot and glides to the middle, held there while the view
      // spins, and the zoom eases in alongside.
      if (v3.on && V3) {
        glide3(b.s);
        glideZoom(cw / 2, ch / 2, k / cam.k, TOUR_FLY_MS);
        openKill(b);
        renderLegend();
        TOUR.timer = setTimeout(tourNext, TOUR_FLY_MS + (TOUR.q.length > 2 ? TOUR_RUSH_MS : TOUR_SHOW_MS));
        return;
      }
      // Pull back on a flight longer than the stage is wide.
      var far = Math.hypot(x - cam.x, y - cam.y) * k / Math.max(cw, 1);
      flyTo(x, y, k, TOUR_FLY_MS, far > 1 ? Math.min(2.4, Math.log(far) + 0.7) : 0);
      openKill(b);
      renderLegend();
      TOUR.timer = setTimeout(tourNext, TOUR_FLY_MS + (TOUR.q.length > 2 ? TOUR_RUSH_MS : TOUR_SHOW_MS));
    }
    if (killCard) {
      killCard.addEventListener("pointerenter", function () { TOUR.over = true; });
      killCard.addEventListener("pointerleave", function () { TOUR.over = false; });
    }
    // Beside the blip, flipped to stay on the stage; on a narrow
    // stage it sits along the bottom edge.
    function placeKill() {
      var b = KF.open;
      if (!b || !killCard || killCard.hidden) return;
      var w = killCard.offsetWidth, h = killCard.offsetHeight, gap = 14, x, y;
      // Narrow: the card takes the legend's corner while it is open.
      el.classList.toggle("map-kill-open", cw < 560);
      if (cw < 560) { x = (cw - w) / 2; y = ch - h - 8; }
      else {
        if (b.f !== KF.frame) { killCard.style.visibility = "hidden"; return; }
        x = b.x + gap; y = b.y - h / 2;
        if (x + w > cw - 6) x = b.x - gap - w;
        y = Math.min(Math.max(6, y), ch - h - 6);
      }
      killCard.style.visibility = "";
      killCard.style.transform = "translate(" + Math.max(6, x) + "px," + Math.max(6, y) + "px)";
    }

    // Battles as heat: a system with a report from the last days is lit
    // by what its costliest battle destroyed. The color carries the
    // ISK and the glow keeps one small size, so a big battle never
    // covers the systems around it. Even the smallest starts well up
    // the ramp, clear of the quiet systems.
    var HEAT_BATTLES = { from: 0, top: HEAT_GLOW_TOP, base: 3, size: 3, a0: 0.14, a1: 0.24 }, BATTLE_FLOOR = 0.4;
    function battleHeat(i) {
      var at = LY.battleOf[i];
      return at < 0 ? 0 : BATTLE_FLOOR + (1 - BATTLE_FLOOR) * LY.battles[at].size;
    }

    // drawLayer draws a layer's marks for the systems in list (null: all),
    // and only those: 3D calls it once for each slice of depth, or each
    // strength around a selection or a jump route.
    function drawLayer(k, ox, oy, r, list, n, pad) {
      var i, m, sx, sy, mine = null;
      if (list) {
        mine = new Uint8Array(G.n);
        for (m = 0; m < n; m++) mine[list[m]] = 1;
      }
      function on(i) {
        if (mine && !mine[i]) return false;
        sx = wx(i) * k + ox; sy = wy(i) * k + oy;
        return !(sx < -pad || sy < -pad || sx > cw + pad || sy > ch + pad);
      }
      function batch(color, rr, test) {
        ctx.beginPath();
        for (m = 0; m < n; m++) {
          i = list ? list[m] : m;
          if (!test(i) || !on(i)) continue;
          ctx.moveTo(sx + rr, sy);
          ctx.arc(sx, sy, rr, 0, Math.PI * 2);
        }
        ctx.fillStyle = color;
        ctx.fill();
      }
      // Live kills: the systems stay quiet under the marks.
      if (layer === "feed") {
        batch(colors.dim, r * 0.8, function () { return true; });
        return;
      }
      if (layer === "battles") {
        batch(colors.dim, r * 0.8, function (i) { return LY.battleOf[i] < 0; });
        drawHeat(k, ox, oy, r, list, LY.battles.map(function (b) { return b.s; }).reverse(), battleHeat, null, pad, HEAT_BATTLES);
        return;
      }
      if (HEAT[layer]) {
        var vals = LY[layer], max = heatMax(layer);
        var ramp = layer === "threat" ? colors.threatRamp : null;
        batch(colors.dim, r * 0.8, function (i) { return vals[i] <= 0; });
        // Threat spills along the gates: in a region's tactical view
        // a quiet system beside a dangerous one wears a faint ring.
        if (layer === "threat" && mode !== "universe") {
          ctx.setLineDash([3, 3]);
          ctx.lineWidth = 1.5;
          for (m = 0; m < n; m++) {
            i = list ? list[m] : m;
            if (LY.spill[i] < THREAT_LEVELS[1].at || vals[i] >= LY.spill[i] || !on(i)) continue;
            ctx.beginPath();
            ctx.arc(sx, sy, r + 5, 0, Math.PI * 2);
            ctx.strokeStyle = heatColor(heatT(LY.spill[i], max), 0.7, ramp);
            ctx.stroke();
          }
          ctx.setLineDash([]);
        }
        // Threat by its fixed danger levels; the others by rank, so
        // the colors spread over what is actually there.
        var tOf;
        if (layer === "threat") tOf = function (i) { return heatT(vals[i], max); };
        else {
          var rk = heatRanked(layer, vals), gain = +heatGain[layer] || 0;
          tOf = function (i) { return heatCurve(rk.pct[i], gain); };
        }
        var hc = layer === "threat" ? heatRanked("threat:order", vals) : heatRanked(layer, vals);
        drawHeat(k, ox, oy, r, list, hc.order, tOf, ramp, pad, layer === "threat" ? HEAT_LEVELS : HEAT_RANKED);
        // Camps: a ring around each.
        if (layer === "threat") {
          ctx.lineWidth = 2;
          ctx.strokeStyle = colors.camp;
          LY.camps.forEach(function (c) {
            if ((mode !== "universe" && S.r[c.sys] !== region) || !on(c.sys)) return;
            ctx.beginPath();
            ctx.arc(sx, sy, r + 9, 0, Math.PI * 2);
            ctx.stroke();
          });
        }
        return;
      }
      if (layer === "zones") {
        var Z = zoneData();
        if (!Z || Z.cap < 0) { batch(colors.dim, r * 0.8, function () { return true; }); return; }
        // Every system in its zone's color; the alliance's own space
        // (where its bridges stand) full size, the rest faint.
        var za0 = ctx.globalAlpha;
        for (var zi = 5; zi >= 1; zi--) {
          ctx.globalAlpha = za0 * (V3 ? 1 : 0.5);
          batch(colors.zones[zi - 1], r * 0.8, function (i) { return Z.zone[i] === zi && LY.sovA[i] !== Z.a; });
          ctx.globalAlpha = za0;
          batch(colors.zones[zi - 1], r * 1.15, function (i) { return Z.zone[i] === zi && LY.sovA[i] === Z.a; });
        }
        if (on(Z.cap)) {
          ctx.beginPath();
          ctx.arc(sx, sy, r * 1.15 + 5, 0, Math.PI * 2);
          ctx.lineWidth = 2;
          ctx.strokeStyle = colors.route;
          ctx.stroke();
        }
        return;
      }
      if (layer === "sov") {
        // Territory is a flat field, drawn under the systems; 3D shows the
        // systems alone.
        var land = sovView === "territory" && !V3;
        // On territory and in 3D empire space is quiet until it is lit,
        // and so is every NPC faction's while their borders are off.
        var npc = function (i) { return LY.sovF[i] > 0 && ((LIT && LIT.inside[i]) || !(((land || V3) && G.tier[i] > 0) || (land && !sovNPC))); };
        batch(colors.unheld, r * 0.8, function (i) { return LY.sovA[i] < 0 && !npc(i); });
        batch(colors.npc, r, function (i) { return LY.sovA[i] < 0 && npc(i); });
        for (var a = 0; a < LY.alliances.length; a++) {
          var mem = LY.allianceMembers[a];
          if (!mem.length) continue;
          ctx.beginPath();
          for (m = 0; m < mem.length; m++) {
            i = mem[m];
            if ((mode !== "universe" && S.r[i] !== region) || !on(i)) continue;
            ctx.moveTo(sx + r * 1.15, sy);
            ctx.arc(sx, sy, r * 1.15, 0, Math.PI * 2);
          }
          ctx.fillStyle = allianceColor(a);
          ctx.fill();
        }
        // The tracker's marks (/intel/sov/): a contest is a red ring,
        // a window open now an amber ring, a claim taken in the last
        // 7 days a light dot at the system's side.
        var nowS = Date.now() / 1000, weekAgo = nowS - 7 * 86400;
        var sovRing = function (color, rr, width, test) {
          ctx.beginPath();
          for (var q = 0; q < G.n; q++) {
            if (!test(q) || (mode !== "universe" && S.r[q] !== region) || !on(q)) continue;
            ctx.moveTo(sx + rr, sy);
            ctx.arc(sx, sy, rr, 0, Math.PI * 2);
          }
          ctx.lineWidth = width;
          ctx.strokeStyle = color;
          ctx.stroke();
        };
        // Drawn closer in and thinner far out, where systems touch.
        var off = Math.min(3, r);
        sovRing(colors.sovOpen, r * 1.15 + off, off / 2, function (q) { return LY.sovVS[q] && LY.sovVS[q] <= nowS && LY.sovVE[q] > nowS; });
        sovRing(colors.sovContest, r * 1.15 + 2 * off, off / 1.5, function (q) { return !!LY.sovContest[q]; });
        ctx.beginPath();
        for (var q2 = 0; q2 < G.n; q2++) {
          if (!(LY.sovSince[q2] > weekAgo) || (mode !== "universe" && S.r[q2] !== region) || !on(q2)) continue;
          ctx.moveTo(sx + r * 1.15 + 3.5, sy - r);
          ctx.arc(sx + r * 1.15 + 2, sy - r, 1.8, 0, Math.PI * 2);
        }
        ctx.fillStyle = colors.sovNew;
        ctx.fill();
        return;
      }
      if (layer === "fw") {
        batch(colors.dim, r * 0.8, function (i) { return !LY.fwState[i]; });
        Object.keys(colors.faction).forEach(function (f) {
          batch(colors.faction[f], r * 1.2, function (i) { return LY.fwState[i] && LY.fwOcc[i] === +f; });
        });
        // Contest progress: an arc around each contested system.
        ctx.lineWidth = Math.max(1.5, r * 0.5);
        for (m = 0; m < n; m++) {
          i = list ? list[m] : m;
          if (!LY.fwState[i] || LY.fwPct[i] <= 0 || !on(i)) continue;
          ctx.beginPath();
          ctx.arc(sx, sy, r * 1.2 + 3, -Math.PI / 2, -Math.PI / 2 + Math.PI * 2 * LY.fwPct[i] / 100);
          ctx.strokeStyle = LY.fwState[i] === 3 ? colors.accent : colors.label;
          ctx.stroke();
        }
        return;
      }
      if (layer === "inc") {
        batch(colors.dim, r * 0.8, function (i) { return !LY.inc[i]; });
        batch(colors.inc, r * 1.4, function (i) { return LY.inc[i] === 1; });
        batch(colors.incStage, r * 1.8, function (i) { return LY.inc[i] === 2; });
        ctx.lineWidth = 2;
        ctx.strokeStyle = colors.incStage;
        for (m = 0; m < n; m++) {
          i = list ? list[m] : m;
          if (LY.inc[i] !== 2 || !on(i)) continue;
          ctx.beginPath();
          ctx.arc(sx, sy, r * 1.8 + 5, 0, Math.PI * 2);
          ctx.stroke();
        }
      }
    }

    // --- Sovereignty as territory ---
    // Each held system pulls on the space around it for its holder (an
    // alliance, or the NPC faction of NPC null), and through its gates a
    // little for the next two systems, as the influence maps at
    // verite.space have it: the holder that pulls hardest has the land.
    // Empire space pulls too and is left clear. The color is stronger
    // where the hold is, and fades out into empty space.
    // The field is built once per view and NPC setting at a modest
    // grid (territoryField), and each holder's border traced from it
    // as smooth outlines (territoryOutlines). Every frame then only fills
    // and strokes those outlines: crisp at any zoom, nothing rebuilt
    // while zooming, and the other NPC setting built while idle so
    // the toggle is instant.
    var sovGW = 320, sovSettleTimer = 0, sovIdleTimer = 0, zoneSettleTimer = 0;
    try {
      if ((navigator.hardwareConcurrency || 8) <= 2 || (navigator.deviceMemory || 8) <= 2) sovGW = 240;
    } catch (e) { /* no hardware hints */ }
    function sovMoving() { return !!(anim || wheelZ || gesture); }
    function sovKey(npc) { return sovFieldKey(mode, region, npc, projOn); }
    // Build the view's field once the map has settled, then redraw.
    function sovSettle() {
      clearTimeout(sovSettleTimer);
      sovSettleTimer = setTimeout(function () {
        sovSettleTimer = 0;
        if (!el.isConnected || !LY || layer !== "sov" || sovView !== "territory") return;
        if (sovMoving()) { sovSettle(); return; }
        sovBuild(sovNPC);
        schedule();
      }, 180);
    }
    // The other NPC setting, built when the map is idle.
    function sovPrebuild() {
      clearTimeout(sovIdleTimer);
      sovIdleTimer = setTimeout(function () {
        if (!el.isConnected || !LY || layer !== "sov" || sovView !== "territory") return;
        if (sovMoving()) { sovPrebuild(); return; }
        sovBuild(!sovNPC);
      }, 600);
    }
    // sovNames: the systems each alliance name stands for. On territory
    // each piece of land wears its holder's name; without it, and in 3D,
    // an alliance is named once, where its systems are thickest. Few
    // systems go without a name, unless they are all it has.
    // Where the name goes is worked out as it is drawn: in 3D the
    // systems move. n is how many systems it stands for.
    var SOV_NAMED = 40;
    // allianceLand: whether alliances hold a third or more of a region.
    function allianceLand(r) { return G.members[r].filter(function (i) { return LY.sovA[i] >= 0; }).length * 3 >= G.members[r].length; }
    // thickest: of a list, the systems round the one with the most of
    // the others close by.
    function thickest(list) {
      var reach = Math.pow(G.uniW * 0.05, 2), best = [];
      list.forEach(function (i) {
        var by = list.filter(function (j) { return Math.pow(S.x[i] - S.x[j], 2) + Math.pow(S.y[i] - S.y[j], 2) < reach; });
        if (by.length > best.length) best = by;
      });
      return best;
    }
    function middle(list) {
      var x = 0, y = 0;
      list.forEach(function (i) { x += wx(i); y += wy(i); });
      return [x / list.length, y / list.length];
    }
    function sovNames(land) {
      var f = land ? sovFields[sovKey(sovNPC)] : null, key = f ? "" : "names:" + sovKey(false);
      if (f ? f.names : sovFields[key]) return f ? f.names : sovFields[key];
      var out = [], least = mode === "universe" ? 4 : 2;
      LY.allianceMembers.forEach(function (mem, a) {
        var at = {}, all = 0;
        mem.forEach(function (i) {
          if (mode !== "universe" && S.r[i] !== region) return;
          var p = f ? f.pieceAt(wx(i), wy(i), a) : 0;
          if (f && !p) return;
          (at[p] = at[p] || { a: a, key: "A" + a + "." + p, sys: [] }).sys.push(i);
          all++;
        });
        var mine = Object.keys(at).map(function (p) { return at[p]; }).sort(function (p, q) { return q.sys.length - p.sys.length; });
        mine.forEach(function (h) { h.n = h.sys.length; if (!f) h.sys = thickest(h.sys); });
        out = out.concat(mine.filter(function (h, n) { return h.n >= least || (!n && all >= least); }));
      });
      // Land that bends around its middle is named at the system nearest it.
      if (f) out.forEach(function (h) {
        var m = middle(h.sys), far = function (i) { return Math.hypot(wx(i) - m[0], wy(i) - m[1]); };
        if ("A" + h.a + "." + f.pieceAt(m[0], m[1], h.a) !== h.key) h.at = [h.sys.reduce(function (p, q) { return far(q) < far(p) ? q : p; })];
      });
      out.sort(function (p, q) { return q.n - p.n || p.a - q.a; });
      if (f) { f.names = out; settleNames(4); } else sovFields[key] = out;
      return out;
    }
    // zoneField: the Zones layer's bands as territory, zones 1 to 4
    // around the picked alliance's capital (zone 5 is everywhere
    // else), shaded with their edges drawn in whichever 2D frame is
    // showing. Built as the Sovereignty layer's is: never mid-move.
    function zoneField(Z) {
      var key = "z" + Z.cap + ":" + sovFieldKey(mode, region, false, projOn);
      if (sovFields[key]) return sovFields[key];
      if (sovMoving()) { zoneSettle(); return null; }
      var list = mode === "universe" ? null : G.members[region];
      var n = list ? list.length : G.n, ownerOf = new Int32Array(G.n).fill(-1);
      for (var m = 0; m < n; m++) {
        var i = list ? list[m] : m;
        ownerOf[i] = Z.zone[i] >= 1 && !isNaN(Z.ly[i]) ? Math.min(Z.zone[i], 5) - 1 : 4;
      }
      return fieldBuild(key, ownerOf, list, n, function (o) { return o < 4 ? colors.zones[o] : ""; });
    }
    function zoneSettle() {
      clearTimeout(zoneSettleTimer);
      zoneSettleTimer = setTimeout(function () {
        zoneSettleTimer = 0;
        if (!el.isConnected || !LY || layer !== "zones") return;
        if (sovMoving()) { zoneSettle(); return; }
        schedule();
      }, 180);
    }
    function sovField() {
      var f = sovFields[sovKey(sovNPC)];
      if (f) return f;
      // Mid-drag or mid-zoom, never build: draw once it settles.
      if (sovMoving()) { sovSettle(); return null; }
      f = sovBuild(sovNPC);
      sovPrebuild();
      return f;
    }
    function sovBuild(npc) {
      var key = sovKey(npc);
      if (sovFields[key]) return sovFields[key];
      var list = mode === "universe" ? null : G.members[region];
      var n = list ? list.length : G.n, A = LY.alliances.length;
      var ownerOf = new Int32Array(G.n).fill(-1), npcIdx = {}, none = A + 500, i, m;
      for (m = 0; m < n; m++) {
        i = list ? list[m] : m;
        if (LY.sovA[i] >= 0) ownerOf[i] = LY.sovA[i];
        else if (npc && LY.sovF[i] > 0 && G.tier[i] === 0) {
          if (npcIdx[LY.sovF[i]] === undefined) npcIdx[LY.sovF[i]] = A + Object.keys(npcIdx).length;
          ownerOf[i] = npcIdx[LY.sovF[i]];
        } else if (LY.sovF[i] > 0 || G.tier[i] > 0) ownerOf[i] = none;
      }
      return fieldBuild(key, ownerOf, list, n, function (o) { return o < A ? allianceColor(o) : o === none ? "" : colors.npc; }, function (o) { return o < A; });
    }
    // fieldBuild traces a territory field (territoryField) for the
    // systems' owners and stores it under key in sovFields: ownerOf
    // names each system's owner (-1 none), list the systems in view
    // (null: all of New Eden) and n how many, colorOf an owner's color.
    // The Sovereignty layer's holders and the Zones layer's bands both
    // paint through it.
    function fieldBuild(key, ownerOf, list, n, colorOf, spread) {
      var b = viewBounds(), unit = Math.sqrt((b[2] - b[0]) * (b[3] - b[1]) / Math.max(n, 1)), pull = {};
      // New Eden's holdings reach far into empty space; in a region, and
      // for the zones, land keeps close to its systems.
      var broad = !!spread && mode === "universe", reach = broad ? 15 : 4, floor = broad ? 1.3 : 0.6;
      function add(o, i, w) { if (!list || S.r[i] === region) { var at = o * G.n + i; pull[at] = (pull[at] || 0) + w; } }
      for (var m = 0; m < n; m++) {
        var i = list ? list[m] : m, o = ownerOf[i];
        if (o < 0) continue;
        add(o, i, 1);
        if (broad && spread(o)) G.adj[i].forEach(function (j) {
          add(o, j, 0.3);
          G.adj[j].forEach(function (l) { if (l !== i) add(o, l, 0.09); });
        });
      }
      var src = { o: [], x: [], y: [], w: [] };
      for (var at in pull) { var sys = at % G.n; src.o.push((at - sys) / G.n); src.x.push(wx(sys)); src.y.push(wy(sys)); src.w.push(pull[at]); }
      // The field runs past the view's edge, so territory at the
      // map's rim rounds off instead of being cut straight.
      var pad = (broad ? 12 : 4) * unit;
      b = [b[0] - pad, b[1] - pad, b[2] + pad, b[3] + pad];
      var F = territoryField(src, b, sovGW, unit, reach);
      var shapes = [], outlines = territoryOutlines(F, floor), pieces = territoryPieces(F, floor);
      function pieceAt(x, y, o) { var q = Math.floor((y - F.y0) / F.cell) * F.gw + Math.floor((x - F.x0) / F.cell); return F.who[q] === o ? pieces[q] : 0; }
      var bx0 = Infinity, by0 = Infinity, bx1 = -Infinity, by1 = -Infinity;
      Object.keys(outlines).forEach(function (ok) {
        var o = +ok, loops = outlines[ok], color = colorOf(o);
        if (!color) return;
        var path = new Path2D(), box = [Infinity, Infinity, -Infinity, -Infinity];
        loops.forEach(function (lp) {
          path.moveTo(lp[0][0], lp[0][1]);
          for (var q = 0; q < lp.length; q++) {
            if (q) path.lineTo(lp[q][0], lp[q][1]);
            box = [Math.min(box[0], lp[q][0]), Math.min(box[1], lp[q][1]), Math.max(box[2], lp[q][0]), Math.max(box[3], lp[q][1])];
          }
          path.closePath();
        });
        var c = rgbOf(color);
        bx0 = Math.min(bx0, box[0]); by0 = Math.min(by0, box[1]); bx1 = Math.max(bx1, box[2]); by1 = Math.max(by1, box[3]);
        shapes.push({ o: o, box: box, path: path, fill: "rgba(" + c[0] + "," + c[1] + "," + c[2] + ",0.42)", line: "rgba(" + c[0] + "," + c[1] + "," + c[2] + ",0.9)" });
      });
      // How strongly the land is held, as a picture that fades it.
      var glow = root.createElement("canvas"), g = glow.getContext("2d"), px = g.createImageData(glow.width = F.gw, glow.height = F.gh);
      for (var q = 0; q < F.best.length; q++) { var held = Math.min(1, F.best[q] / 4.2); px.data[4 * q + 3] = 255 * (0.12 + 0.88 * held * held * (3 - 2 * held)); }
      g.putImageData(px, 0, 0);
      sovFields[key] = { shapes: shapes, owner: ownerOf, bounds: [bx0, by0, bx1, by1], fitK: fitK(), glow: glow, pieceAt: pieceAt, at: [F.x0, F.y0, F.gw * F.cell, F.gh * F.cell] };
      return sovFields[key];
    }

    // Territory is painted into pictures and the pictures are drawn,
    // not the shapes: filling and outlining every holder's detailed
    // shape every frame is what made the territory view slow while
    // moving. A base picture holds the whole territory (up to 2048 px
    // across), painted once; a sharp picture holds the view and a
    // margin (up to 4096 px) at the zoom the map came to rest at, painted once each
    // time it settles. While the map moves, the GPU only moves and
    // scales a picture: the sharp one while it covers the view near
    // its zoom, else the base; once it settles, the view is painted
    // sharp again. Borders are drawn 1.6 px wide on screen at the
    // zoom each picture is painted for.
    function paintTerritory(f, w, h, scale, tx, ty, lineWidth) {
      var c = root.createElement("canvas");
      c.width = Math.max(1, Math.ceil(w));
      c.height = Math.max(1, Math.ceil(h));
      var g = c.getContext("2d");
      g.setTransform(scale, 0, 0, scale, tx, ty);
      g.lineJoin = "round";
      f.shapes.forEach(function (sh) {
        g.fillStyle = sh.fill;
        g.fill(sh.path, "evenodd");
      });
      g.lineWidth = lineWidth;
      f.shapes.forEach(function (sh) {
        g.strokeStyle = sh.line;
        g.stroke(sh.path);
      });
      g.globalCompositeOperation = "destination-in";
      g.drawImage(f.glow, f.at[0], f.at[1], f.at[2], f.at[3]);
      return c;
    }
    // litLand: the lit holder's own land over the rest, a picture of its
    // own painted once for each holder.
    function litLand(f, k, ox, oy) {
      var own = f.shapes.filter(function (sh) { return sh.o === f.owner[LIT.at]; })[0], P = LIT.land;
      if (!own) return;
      var b = own.box, w = b[2] - b[0], h = b[3] - b[1];
      if (!P || P.own !== own) {
        var s = Math.min(k * dpr, 1024 / Math.max(w, h));
        P = LIT.land = { own: own, canvas: paintTerritory({ shapes: [own], glow: f.glow, at: f.at }, w * s, h * s, s, -b[0] * s, -b[1] * s, 1.6 / k) };
      }
      ctx.globalAlpha = LIT.q;
      ctx.drawImage(P.canvas, b[0] * k + ox, b[1] * k + oy, w * k, h * k);
    }
    function drawTerritory(f, k, ox, oy) {
      if (!f) return;
      var b = f.bounds;
      if (!(b[2] > b[0])) return;
      // The view in world units.
      var vx0 = -ox / k, vy0 = -oy / k, vx1 = (cw - ox) / k, vy1 = (ch - oy) / k;
      var sharp = f.sharp;
      var covers = sharp && vx0 >= sharp.x0 && vy0 >= sharp.y0 && vx1 <= sharp.x1 && vy1 <= sharp.y1;
      if (!sovMoving() && !(covers && sharp.k === k)) {
        // At rest: paint the view, and a quarter of it each side, sharp.
        var mx = (vx1 - vx0) * 0.2, my = (vy1 - vy0) * 0.2;
        var x0 = vx0 - mx, y0 = vy0 - my, x1 = vx1 + mx, y1 = vy1 + my;
        // Never more than 4096 px on a side, so a big screen at a
        // high pixel ratio stays within a modest GPU's memory.
        var s = Math.min(k * dpr, 4096 / Math.max(x1 - x0, y1 - y0));
        sharp = f.sharp = { k: k, x0: x0, y0: y0, x1: x1, y1: y1,
          canvas: paintTerritory(f, (x1 - x0) * s, (y1 - y0) * s, s, -x0 * s, -y0 * s, 1.6 / k) };
        covers = true;
      }
      var r = sharp && sharp.k / k;
      if (covers && r > 0.5 && r < 2) {
        ctx.drawImage(sharp.canvas, sharp.x0 * k + ox, sharp.y0 * k + oy, (sharp.x1 - sharp.x0) * k, (sharp.y1 - sharp.y0) * k);
        return;
      }
      if (!f.base) {
        var bw = b[2] - b[0], bh = b[3] - b[1], bs = Math.min(2048 / bw, 2048 / bh);
        f.base = { s: bs, canvas: paintTerritory(f, bw * bs, bh * bs, bs, -b[0] * bs, -b[1] * bs, 1.6 / f.fitK) };
      }
      ctx.drawImage(f.base.canvas, b[0] * k + ox, b[1] * k + oy, (b[2] - b[0]) * k, (b[3] - b[1]) * k);
    }

    // The live layers' own labels, placed before system names:
    // alliance names over the space they hold, incursion staging
    // systems by name.
    function layerLabels(k, ox, oy, label, inPlaceFirst) {
      if (!LY) return;
      if (layer === "sov") {
        var land = sovView === "territory" && !V3, held = function (h) { return !!LIT && LIT.a === h.a; };
        // In 3D the larger holders are named, more of them closer in.
        var names = !V3 ? sovNames(land) : sovNames(false).filter(function (h) { return held(h) || h.n * closeness() >= SOV_NAMED; });
        // A holder too small for a standing name has one while it is lit.
        if (LIT && LIT.name && !names.some(held)) names = names.concat(LIT.name);
        inPlaceFirst(names, function (h) { return h.key; }, function (h) {
          var m = middle(h.at || h.sys), size = land ? 15 : mode === "universe" ? 11 : 12;
          // On New Eden's land a name is as big as the holding.
          if (land && mode === "universe") size = Math.max(11, Math.min(26, 10 + 0.8 * Math.sqrt(h.sys.length)) * Math.min(1, cw / 800));
          var q = label(LY.alliances[h.a].name || "Alliance " + LY.alliances[h.a].id, m[0] * k + ox, m[1] * k + oy - (land ? size / 2 : 6), size, allianceColor(h.a), "700", false, h.key, fontDisplay);
          // The lit holder's comes right after the system picked, near it
          // where that name is in the way.
          if (held(h) && LIT.to) { q.pass = 0; q.or = [-1, 1, -2, 2].map(function (n) { return q.y + n * (size + 9); }); }
        }, function (h) {
          return bandOf(h.sys, h.sys.reduce(function (sum, i) { return sum + V3.d[i]; }, 0) / h.sys.length);
        }, held);
      } else if (layer === "threat") {
        // A camp is named -- who, and how many kills -- once the
        // view is close enough to read it; New Eden shows the rings.
        if (mode === "universe" && closeness() < 2.5) return;
        inPlaceFirst(LY.camps, function (c) { return "C" + c.sys; }, function (c) {
          if (mode !== "universe" && S.r[c.sys] !== region) return;
          label("Camp · " + c.group + " · " + c.n + " kills", wx(c.sys) * k + ox, wy(c.sys) * k + oy + radius() + 12,
            12, colors.camp, "700", false, "C" + c.sys);
        }, function (c) { return D3.band[c.sys]; });
      } else if (layer === "battles") {
        inPlaceFirst(LY.battles, function (b) { return "B" + b.s; }, function (b) {
          if (mode !== "universe" && S.r[b.s] !== region) return;
          label((mode === "universe" && b.s !== sel ? S.n[b.s] + " · " : "") + plural(b.pilots.toLocaleString(), "pilot"), wx(b.s) * k + ox, wy(b.s) * k + oy + radius() + 14,
            12, colors.label, "600", false, "B" + b.s);
        }, function (b) { return D3.band[b.s]; });
      } else if (layer === "inc") {
        LY.incs.forEach(function (x) {
          var s = G.byID[x.staging];
          if (s === undefined || (mode !== "universe" && S.r[s] !== region)) return;
          label("Staging · " + S.n[s], wx(s) * k + ox, wy(s) * k + oy + radius() * 1.8 + 8, 12, colors.incStage, "700", true, "I" + s);
        });
      }
    }

    function setLayer(name, quiet) {
      if (name !== "security" && !LY) name = "security";
      // A data heat layer colors the systems; the picker's other
      // colorings wait until it is off.
      if (name !== "security" && dataHeat()) name = "security";
      if (!el.querySelector('[data-map-layer="' + name + '"]')) name = "security";
      layer = name;
      // On territory the holders' names go first, not the ones already up.
      if (name === "sov" && sovView === "territory" && !V3) namesAfresh();
      if (name === "zones") { zonesEnsure(); loadJump(); if (signedIn && !MINE) fetchMine(); }
      if (name === "feed") feedStart(); else { feedStop(); closeKill(); tourStop(); }
      showTip(-1);
      el.querySelectorAll("[data-map-layer]").forEach(function (b) {
        var on = b.getAttribute("data-map-layer") === name;
        b.setAttribute("aria-checked", on ? "true" : "false");
        // On a phone the picker scrolls sideways: keep the chosen
        // chip in view without moving the page.
        if (on && b.parentNode.scrollWidth > b.parentNode.clientWidth) {
          var row = b.parentNode;
          row.scrollLeft = Math.max(0, b.offsetLeft - row.offsetLeft - (row.clientWidth - b.offsetWidth) / 2);
        }
      });
      el.classList.toggle("map-live", name !== "security");
      try { localStorage.setItem("evesynapse-map-layer", name); } catch (e) { /* private mode */ }
      renderLegend();
      updateCard();
      if (!quiet) syncURL();
      if (name === "zones" && cam.k <= fitK() * 1.5) frameReach();
      schedule();
    }

    function eveTime(unix) {
      if (!unix) return "";
      var d = new Date(unix * 1000);
      return ("0" + d.getUTCHours()).slice(-2) + ":" + ("0" + d.getUTCMinutes()).slice(-2) + " EVE";
    }
    var LAYER_TITLES = { kills: "Ship and pod kills, last hour", npc: "NPC kills, last hour", jumps: "Jumps, last hour",
      sov: "Sovereignty", zones: "Ansiblex zones", feed: "Live kills", fw: "Faction Warfare", inc: "Incursions", threat: "Threat now", battles: "Battles, last 3 days" };

    // The legend for the layer showing: the security swatches for
    // Security, otherwise a scale or key built here.
    function renderLegend() {
      var secLegend = el.querySelector(".map-legend"), box = el.querySelector(".map-layer-legend");
      var dk = dataHeat();
      secLegend.hidden = layer !== "security" || !!dk;
      box.hidden = layer === "security" && !dk;
      if (dk) { renderDataLegend(box, dk); return; }
      if (layer === "security" || !LY) return;
      box.textContent = "";
      var h = root.createElement("p");
      h.className = "map-layer-title";
      h.textContent = LAYER_TITLES[layer];
      box.appendChild(h);
      function row(cls, color, text) {
        var p = root.createElement("p");
        p.className = "map-layer-row";
        var sw = root.createElement("span");
        sw.className = "map-layer-sw " + cls;
        sw.style.background = color;
        p.appendChild(sw);
        p.appendChild(root.createTextNode(text));
        box.appendChild(p);
      }
      if (layer === "threat") {
        // The levels, each in its color on the threat ramp (as the
        // scale has it).
        THREAT_LEVELS.forEach(function (lv, li) {
          if (!li) return;
          row("", heatColor(heatT(lv.at, heatMax("threat")), 1, colors.threatRamp), lv.name);
        });
        row("", colors.camp, LY.camps.length ? LY.camps.length + (LY.camps.length === 1 ? " gate camp" : " gate camps") : "No gate camps");
      } else if (HEAT[layer]) {
        var bar = root.createElement("p");
        bar.className = "map-heat";
        var g = root.createElement("span");
        g.className = "map-heat-bar";
        heatBar(g);
        bar.appendChild(root.createTextNode("1 "));
        bar.appendChild(g);
        var top = root.createElement("span");
        top.className = "map-heat-top";
        top.textContent = " " + heatTop(layer);
        bar.appendChild(top);
        box.appendChild(bar);
        heatNote(box, layer, heatRanked(layer, LY[layer]));
      } else if (layer === "sov") {
        var view = root.createElement("div");
        view.className = "l-seg map-layer-ctl map-layer-seg";
        view.setAttribute("role", "radiogroup");
        view.setAttribute("aria-label", "Show sovereignty as");
        [["systems", "Systems"], ["territory", "Territory"]].forEach(function (v) {
          var b = root.createElement("button");
          b.type = "button";
          b.setAttribute("role", "radio");
          b.setAttribute("aria-checked", sovView === v[0] ? "true" : "false");
          b.setAttribute("data-map-sov", v[0]);
          b.textContent = v[1];
          view.appendChild(b);
        });
        box.appendChild(view);
        if (sovView === "territory") {
          var npcRow = root.createElement("label");
          npcRow.className = "map-layer-ctl map-layer-npc";
          var npcCb = root.createElement("input");
          npcCb.type = "checkbox";
          npcCb.checked = sovNPC;
          npcCb.setAttribute("data-map-sov-npc", "");
          npcRow.appendChild(npcCb);
          npcRow.appendChild(root.createTextNode(" NPC faction borders"));
          box.appendChild(npcRow);
        }
        if (V3 && sovView === "territory") {
          var tn = root.createElement("p");
          tn.className = "map-layer-row muted";
          tn.textContent = "3D shows territory as systems.";
          box.appendChild(tn);
        }
        row("", "hsl(30,68%," + colors.sovL + ")", "Alliances");
        if (sovNPC || sovView !== "territory") row("", colors.npc, "NPC factions");
        if (sovView === "systems") row("", colors.unheld, "Unclaimed");
        // The tracker's marks, drawn as the map draws them.
        var ringRow = function (color, text) {
          row("", "transparent", text);
          var sw = box.lastChild.firstChild;
          sw.style.boxShadow = "inset 0 0 0 2px " + color;
        };
        ringRow(colors.sovContest, "Contest under way");
        ringRow(colors.sovOpen, "Vulnerable now");
        row("", colors.sovNew, "Taken in the last 7 days");
        var trk = root.createElement("p");
        trk.className = "map-layer-row";
        var trkA = root.createElement("a");
        trkA.href = "/intel/sov/";
        trkA.textContent = "Sovereignty tracker";
        trk.appendChild(trkA);
        box.appendChild(trk);
      } else if (layer === "zones") {
        // Whose zones: the alliances holding space, those with a
        // capital first.
        var pick = root.createElement("label");
        pick.className = "map-layer-ctl map-zones-pick";
        pick.appendChild(root.createTextNode("Alliance "));
        var zs = root.createElement("select");
        zs.setAttribute("data-map-zones", "");
        var za = zonesAlliance();
        LY.alliances.map(function (x, ai) { return ai; }).filter(function (ai) {
          return LY.capOf[ai] >= 0 || ai === za;
        }).sort(function (p, q) {
          return (LY.alliances[p].name || "").localeCompare(LY.alliances[q].name || "");
        }).forEach(function (ai) {
          var o = root.createElement("option");
          o.value = String(LY.alliances[ai].id);
          o.textContent = (LY.alliances[ai].name || "Alliance " + LY.alliances[ai].id) + (LY.capOf[ai] < 0 ? " (no capital)" : "");
          o.selected = ai === za;
          zs.appendChild(o);
        });
        pick.appendChild(zs);
        box.appendChild(pick);
        var zd = zoneData();
        var note = function (text) {
          var p = root.createElement("p");
          p.className = "map-layer-row muted";
          p.textContent = text;
          box.appendChild(p);
        };
        if (za < 0) {
          note("No alliance holds space right now.");
        } else if (!JUMP) {
          note("Loading distances…");
        } else if (zd && zd.cap < 0) {
          note("No capital set: every bridge jump costs the zone 5 rate.");
        } else if (zd) {
          var cp = root.createElement("p");
          cp.className = "map-layer-row";
          cp.appendChild(root.createTextNode("Capital "));
          var cb = root.createElement("button");
          cb.type = "button";
          cb.className = "map-zones-cap";
          cb.setAttribute("data-map-zones-cap", "");
          cb.textContent = S.n[zd.cap];
          cp.appendChild(cb);
          box.appendChild(cp);
        }
        BRIDGE_ZONES.forEach(function (bz, zi) {
          var band = zi === 0 ? "up to 5 LY" : zi === 4 ? "over 20 LY" : BRIDGE_ZONES[zi - 1].upTo + " to " + bz.upTo + " LY";
          row("", colors.zones[zi], "Zone " + bz.zone + " · " + band + " · " + (bz.mult ? bz.mult + "x cost" : "free"));
        });
        note("Cost is set by where the jump lands." + (v3.on ? " Rings show each band's reach." : projOn ? " Shading shows each band." : " Shading shows each band; rings mark its exact reach."));
        // The reader's bridges, drawn over the zones.
        var nb = bridgePairs();
        if (nb) row("", colors.bridge, plural(nb, "Ansiblex bridge") + " of your alliance");
        else note(!signedIn ? "Sign in to see your alliance's Ansiblex bridges."
          : !MINE ? "Loading your alliance's bridges…"
          : "No bridges known for your alliance yet. They show once a director in your alliance signs in here.");
      } else if (layer === "fw") {
        [[500003, "Amarr"], [500001, "Caldari"], [500004, "Gallente"], [500002, "Minmatar"]].forEach(function (f) {
          row("", colors.faction[f[0]], (LY.factions[f[0]] || f[1]).replace(/ (Empire|State|Federation|Republic)$/, ""));
        });
        var arc = root.createElement("p");
        arc.className = "map-layer-row muted";
        arc.textContent = "Arc: contest progress";
        box.appendChild(arc);
      } else if (layer === "inc") {
        row("", colors.inc, "Infested");
        row("", colors.incStage, "Staging");
        if (!LY.incs.length) row("", colors.dim, "No incursions right now");
      } else if (layer === "battles") {
        if (!LY.battles.length) row("", colors.dim, "No battle reports yet");
        else {
          // Brighter is more ISK destroyed, from the smallest to the top.
          if (LY.battles.length > 1) {
            var bscale = root.createElement("p"), bbar = root.createElement("span");
            bscale.className = "map-heat";
            bbar.className = "map-heat-bar";
            heatBar(bbar, BATTLE_FLOOR);
            bscale.appendChild(root.createTextNode(LY.battles[LY.battles.length - 1].isk + " "));
            bscale.appendChild(bbar);
            bscale.appendChild(root.createTextNode(" " + LY.battles[0].isk));
            box.appendChild(bscale);
          }
          var bl = root.createElement("ol");
          bl.className = "map-feed-latest";
          bl.setAttribute("aria-label", "Largest battles");
          LY.battles.slice(0, el.clientWidth < 600 ? 3 : 5).forEach(function (b) {
            var li = root.createElement("li"), btn = root.createElement("button"), nm = root.createElement("span"), vv = root.createElement("span");
            btn.type = "button";
            btn.setAttribute("data-map-battle", String(b.s));
            nm.textContent = S.n[b.s] + " · " + plural(b.pilots.toLocaleString(), "pilot");
            vv.className = "map-feed-value";
            vv.textContent = b.isk;
            btn.appendChild(nm);
            btn.appendChild(vv);
            li.appendChild(btn);
            bl.appendChild(li);
          });
          box.appendChild(bl);
        }
        var ball = root.createElement("p"), balla = root.createElement("a");
        ball.className = "map-layer-row";
        balla.href = "/intel/battles/";
        balla.textContent = "All battle reports";
        ball.appendChild(balla);
        box.appendChild(ball);
      } else if (layer === "feed") {
        row("", colors.feed, "Ship or pod kill");
        row("", colors.feedBig, "Worth 1B ISK or more");
        row("", colors.feedNPC, "Killed by NPCs");
        var hint1 = root.createElement("p");
        hint1.className = "map-layer-row muted";
        hint1.textContent = "Newest brightest. Point at a kill for a summary, select it for details.";
        box.appendChild(hint1);
        var tourRow = root.createElement("label");
        tourRow.className = "map-layer-ctl map-layer-check";
        var tourCb = root.createElement("input");
        tourCb.type = "checkbox";
        tourCb.checked = TOUR.on;
        tourCb.setAttribute("data-map-follow-kills", "");
        tourRow.appendChild(tourCb);
        tourRow.appendChild(root.createTextNode(" Follow new kills"));
        box.appendChild(tourRow);
        if (TOUR.on) {
          var tourNote = root.createElement("p");
          tourNote.className = "map-layer-row muted";
          tourNote.textContent = TOUR.hold > Date.now() ? "Paused while you move the map." : "Flies to each new kill. Kills in one system count as one stop.";
          box.appendChild(tourNote);
        }
        // The latest few, each a way to its blip; a busy system is
        // one row, its newest kill, with how many it has had.
        var latest = [], per = {}, cut15 = Date.now() - 900000;
        KF.rows.forEach(function (b) {
          if (per[b.s]) { if (b.t >= cut15) per[b.s].n++; return; }
          if (latest.length < 5) latest.push(per[b.s] = { b: b, n: 1 });
        });
        latest = latest.map(function (e) { e.b.many = e.n; return e.b; });
        if (latest.length) {
          var ol = root.createElement("ol");
          ol.className = "map-feed-latest";
          ol.setAttribute("aria-label", "Latest kills");
          latest.forEach(function (b) {
            var li = root.createElement("li");
            var btn = root.createElement("button");
            btn.type = "button";
            btn.setAttribute("data-map-kill", String(b.k.id));
            var nm = root.createElement("span");
            nm.textContent = b.many > 1 ? b.k.systemName + " · " + b.many + " kills in 15 min" : b.k.ship + " · " + b.k.systemName;
            var vv = root.createElement("span");
            vv.className = "map-feed-value";
            vv.textContent = b.many > 1 ? "" : b.k.value || "";
            btn.appendChild(nm);
            btn.appendChild(vv);
            li.appendChild(btn);
            ol.appendChild(li);
          });
          box.appendChild(ol);
        }
      }
      if (HEAT[layer]) {
        // The scale: a slider, ends labeled by what they do.
        var sc = root.createElement("label");
        sc.className = "map-layer-ctl map-scale";
        var lo = root.createElement("span");
        lo.textContent = "Hottest";
        var rng = root.createElement("input");
        rng.type = "range";
        rng.min = "-3"; rng.max = "5"; rng.step = "0.5";
        rng.value = String(+heatGain[layer] || 0);
        rng.setAttribute("data-map-gain", "");
        rng.setAttribute("aria-label", "Layer scale");
        var hi = root.createElement("span");
        hi.textContent = "All activity";
        sc.appendChild(lo);
        sc.appendChild(rng);
        sc.appendChild(hi);
        box.appendChild(sc);
      }
      var at = root.createElement("p");
      at.className = "map-layer-at muted";
      // Zones stand on the sovereignty data: its capitals.
      var atOf = LY.at[layer === "zones" ? "sov" : layer];
      at.textContent = atOf ? "As of " + eveTime(atOf) : "No data yet";
      if (layer === "feed") {
        at.textContent = { live: "Live", retry: "Connecting…", down: "Offline: showing the kills already in", off: "Live kills are off on this server" }[KF.state] || "";
        at.setAttribute("data-state", KF.state);
      }
      box.appendChild(at);
    }

    // --- The hover popover ---
    // The system under the mouse: its name, security and region,
    // then only what the layer showing says about it. Placed beside
    // the cursor and flipped at the stage's edges.
    var tipEl = el.querySelector(".map-tip"), tipFor = -2;

    // layerRows: what one layer says about system i, as [label,
    // value] rows. The popover shows the rows of the layer showing;
    // the card shows every layer's, briefly (rows that only say
    // "nothing here" are left out), so the two always agree. The two
    // kill counts come from different places and say so: the game's
    // own hourly count (the Kills layer, up to an hour behind) and
    // our killfeed (the Threat layer, live).
    function layerRows(i, name, brief) {
      var rows = [];
      if (!LY || (!LY.at[name] && name !== "sov" && name !== "zones")) return rows;
      switch (name) {
        case "threat": {
          if (LY.threat[i] > 0 || LY.threatHour[i]) {
            rows.push(["Threat", THREAT_LEVELS[threatLevel(LY.threat[i])].name]);
            rows.push(["Killfeed, last hour", LY.threatHour[i] + (LY.threatHour[i] === 1 ? " kill" : " kills"), killsHref(i)]);
            if (LY.threatLast[i]) rows.push(["Last kill", agoShort(LY.threatLast[i])]);
          } else if (LY.spill[i] >= THREAT_LEVELS[1].at) {
            rows.push(["Threat", "Quiet · danger next door"]);
          } else if (!brief) {
            rows.push(["Threat", "Quiet · no PvP kills lately"]);
          }
          if (LY.campOf[i] >= 0) {
            var c = LY.camps[LY.campOf[i]];
            rows.push(["Gate camp", (c.group ? c.group + " · " : "") + c.n + " kills since " + agoShort(c.since) + (c.cel ? " · on the " + c.cel : c.spread ? " · spread across the system" : ""), c.gid ? "/intel/kills/?" + c.kind + "=" + c.gid : ""]);
          }
          break;
        }
        case "kills":
          if (brief && !LY.ship[i] && !LY.pod[i]) break;
          rows.push(["Game count, last hour", LY.ship[i] + (LY.ship[i] === 1 ? " ship" : " ships") + " · " + LY.pod[i] + (LY.pod[i] === 1 ? " pod" : " pods"), killsHref(i)]);
          break;
        case "npc":
          if (brief && !LY.npc[i]) break;
          rows.push(["NPC kills, last hour", LY.npc[i].toLocaleString()]);
          break;
        case "jumps":
          if (brief && !LY.jumps[i]) break;
          rows.push(["Jumps, last hour", LY.jumps[i].toLocaleString()]);
          break;
        case "sov":
          if (LY.sovA[i] >= 0) {
            var al = LY.alliances[LY.sovA[i]];
            rows.push(["Sovereignty", al.name || "Alliance " + al.id, "/alliance/?alliance=" + al.id]);
            var nowT = Date.now() / 1000;
            var con = LY.sovContest[i];
            if (con) rows.push(["Contest", "Defender " + con.def + "% vs attackers " + con.att + "%" + (con.start > nowT ? ", starts in " + Math.round((con.start - nowT) / 60) + "m" : ""), "/intel/sov/?alliance=" + al.id]);
            if (!brief && LY.sovAdm[i]) rows.push(["ADM", LY.sovAdm[i].toFixed(1)]);
            if (LY.sovVS[i] && LY.sovVE[i] > nowT) {
              rows.push(["Vulnerable", LY.sovVS[i] <= nowT ? "Open, closes in " + Math.round((LY.sovVE[i] - nowT) / 60) + "m" : "Opens in " + Math.round((LY.sovVS[i] - nowT) / 60) + "m"]);
            }
            if (LY.sovSince[i] > nowT - 7 * 86400) rows.push(["Taken", Math.max(1, Math.round((nowT - LY.sovSince[i]) / 3600)) + "h ago"]);
          } else if (LY.sovF[i] > 0) {
            rows.push(["Sovereignty", LY.factions[LY.sovF[i]] || "NPC faction"]);
          } else if (!brief) {
            rows.push(["Sovereignty", "Unclaimed"]);
          }
          break;
        case "zones": {
          var Z = zoneData();
          if (!Z) break;
          var zal = LY.alliances[Z.a], zan = zal.name || "Alliance " + zal.id;
          if (Z.cap < 0) {
            if (!brief) rows.push(["Bridge zone", "Zone 5 · " + zan + " has no capital set"]);
            break;
          }
          var bz = bridgeZone(Z.ly[i]);
          rows.push(["Bridge zone", "Zone " + bz.zone + " · " + (i === Z.cap ? zan + "'s capital" : Z.ly[i].toFixed(1) + " LY from " + S.n[Z.cap]) + " · " + (bz.mult ? bz.mult + "x cost" : "free")]);
          break;
        }
        case "fw":
          if (LY.fwState[i]) {
            rows.push(["Faction Warfare", (LY.factions[LY.fwOcc[i]] || "Occupied") + " · " +
              ["", "Uncontested", "Contested", "Vulnerable", "Captured"][LY.fwState[i]] + (LY.fwPct[i] ? " " + LY.fwPct[i] + "%" : ""), "/intel/fw/"]);
          } else if (!brief) {
            rows.push(["Faction Warfare", "Not a warzone system"]);
          }
          break;
        case "battles":
          if (LY.battleOf[i] >= 0) {
            var bt = LY.battles[LY.battleOf[i]];
            rows.push(["Battle", bt.who]);
            rows.push(["", plural(bt.pilots.toLocaleString(), "pilot") + " · " + bt.isk + " ISK destroyed · " + agoShort(bt.at)]);
            if (bt.n > 1) rows.push(["Reports", bt.n + " in 3 days"]);
          } else if (!brief) {
            rows.push(["Battle", "None in the last 3 days"]);
          }
          break;
        case "inc":
          if (LY.incOf[i] >= 0) {
            var x = LY.incs[LY.incOf[i]];
            rows.push(["Incursion", (LY.inc[i] === 2 ? "Staging · " : "Infested · ") + x.state + " · " + Math.round(x.inf * 100) + "% influence" + (x.boss ? " · boss" : ""), "/intel/incursions/"]);
          } else if (!brief) {
            rows.push(["Incursion", "None here"]);
          }
          break;
      }
      return rows;
    }
    function tipRows(i) {
      var away = layer === "zones" ? "" : reachAway(i);
      return (away ? [["From " + S.n[reach3().at], away]] : []).concat(dataRows(i), intelRows(i, 2), layer === "security" || dataHeat() ? [] : layerRows(i, layer, false));
    }
    function liveRows(i) {
      var rows = [];
      rows = dataRows(i).concat(intelRows(i, 3));
      ["threat", "kills", "npc", "jumps", "sov", "fw", "inc"].forEach(function (name) { rows = rows.concat(layerRows(i, name, true)); });
      if (layer === "zones") rows = rows.concat(layerRows(i, "zones", true));
      return rows;
    }

    function showTip(i, px, py) {
      if (!tipEl) return;
      if (i < 0 || (mode !== "universe" && S.r[i] !== region)) {
        tipEl.hidden = true;
        tipFor = -2;
        return;
      }
      if (i !== tipFor) {
        tipFor = i;
        tipEl.textContent = "";
        var head = root.createElement("p");
        head.className = "map-tip-head";
        var sec = root.createElement("span");
        sec.className = "sec sec-" + G.tier[i];
        sec.textContent = secText(S.s[i]);
        head.appendChild(sec);
        var nm = root.createElement("strong");
        nm.textContent = " " + S.n[i];
        head.appendChild(nm);
        var rg = root.createElement("span");
        rg.className = "map-tip-region";
        rg.textContent = " " + P.regions[S.r[i]].name;
        head.appendChild(rg);
        tipEl.appendChild(head);
        tipRows(i).forEach(function (r) {
          var p = root.createElement("p");
          p.className = "map-tip-row";
          var k = root.createElement("span");
          k.textContent = r[0];
          var v = root.createElement("span");
          v.textContent = r[1];
          p.appendChild(k);
          p.appendChild(v);
          tipEl.appendChild(p);
        });
        tipEl.hidden = false;
      }
      placeTip(px, py);
    }
    // Beside the cursor, flipped to stay inside the stage, and away from
    // the middle of a reach in 3D: the line to it stays in sight.
    function placeTip(px, py) {
      var w = tipEl.offsetWidth, h = tipEl.offsetHeight, gap = 14;
      var x = px + gap, y = py + gap, o = reach3();
      if (x + w > cw - 6 || (o && px - gap - w > 6 && (wx(o.at) - cam.x) * cam.k + cw / 2 > px)) x = px - gap - w;
      if (y + h > ch - 6 || (o && py - gap - h > 6 && (wy(o.at) - cam.y) * cam.k + ch / 2 > py)) y = py - gap - h;
      tipEl.style.transform = "translate(" + Math.max(6, x) + "px," + Math.max(6, y) + "px)";
    }

    function agoShort(unix) {
      var m = Math.max(0, Math.round((Date.now() / 1000 - unix) / 60));
      return m < 1 ? "just now" : m < 60 ? m + " min ago" : Math.round(m / 60) + " h ago";
    }

    // The card's live figures for one system, every layer at once.
    // Tactical constellation names: a faint backdrop drawn before
    // the systems, so they never take a system name's place.
    function drawConstellations(k, ox, oy) {
      if (sparse()) return;
      var cr = projOn ? G.consP : G.consU, size = Math.min(13 + (closeness() - 1) * 2, 20);
      ctx.font = "600 " + size + "px " + font;
      ctx.fillStyle = colors.cons;
      ctx.textAlign = "center";
      for (var i = 0; i < P.cons.length; i++) {
        if (P.cons[i].r !== region) continue;
        ctx.fillText(P.cons[i].name.toUpperCase(), cr[i][0] * k + ox, cr[i][1] * k + oy);
      }
      ctx.textAlign = "start";
    }

    // --- Picking ---
    function toWorld(px, py) { return [(px - cw / 2) / cam.k + cam.x, (py - ch / 2) / cam.k + cam.y]; }

    // How much a system has on it right now, 0 to 1: a fresh intel
    // report, one of your pins, or a hot spot on the heat showing.
    function interest(i) {
      var w = 0, dk = dataHeat();
      if (IN && intelOn && IN.bySys[i] && intelFresh(IN.bySys[i][0].at, intelNow()) > 0) return 1;
      if (MINE) {
        for (var name in dataOn) if (dataOn[name] && !DATA_HEAT[name] && MINE[name] && MINE[name][i]) return 1;
        var H = dk && MINE.heat[dk];
        if (H && H.vals[i] > 0) w = 0.4 + 0.6 * heatT(H.vals[i], heatMax(dk));
      }
      if (!dk && LY && HEAT[layer]) {
        if (layer === "threat" && LY.campOf[i] >= 0) return 1;
        if (LY[layer][i] > 0) w = Math.max(w, 0.2 + 0.8 * heatT(LY[layer][i], heatMax(layer)));
      }
      if (!dk && LY && layer === "battles") w = Math.max(w, battleHeat(i));
      return w;
    }
    // The system under the pointer. Zoomed out, systems crowd
    // together; one with something on it reaches a little farther and
    // wins over a bare neighbour at a similar distance, so the pointer
    // finds what the reader is most likely after. One right under the
    // pointer still wins.
    function pick(px, py) {
      var k = cam.k, ox = cw / 2 - cam.x * k, oy = ch / 2 - cam.y * k;
      // Around a jump route in 3D the faint backdrop is not a target.
      var F = focus3(), best = -1, bs = Infinity, list = F ? F.list : visible(), n = list ? list.length : G.n;
      var dot = radius() + 1;
      for (var m = 0; m < n; m++) {
        var i = list ? list[m] : m;
        var dx = wx(i) * k + ox - px, dy = wy(i) * k + oy - py, d = dx * dx + dy * dy;
        if (d >= 24 * 24) continue;
        var w = interest(i), reach = pickReach(w);
        if (d >= reach * reach) continue;
        var s = pickScore(d, w, dot);
        if (s < bs) { bs = s; best = i; }
      }
      return best;
    }
    function pickGhost(px, py) {
      if (mode === "universe") return -1;
      var k = cam.k, ox = cw / 2 - cam.x * k, oy = ch / 2 - cam.y * k;
      var best = -1, bd = 14 * 14, ex = G.exits[region];
      for (var i = 0; i < ex.length; i++) {
        var g = ghost(ex[i][0], ex[i][1]);
        var dx = g[0] * k + ox - px, dy = g[1] * k + oy - py, d = dx * dx + dy * dy;
        if (d < bd) { bd = d; best = ex[i][1]; }
      }
      return best;
    }
    function pickRegionLabel(px, py) {
      for (var i = 0; i < labelBoxes.length; i++) {
        var b = labelBoxes[i].b;
        if (px >= b[0] - 4 && px <= b[0] + b[2] + 4 && py >= b[1] - 4 && py <= b[1] + b[3] + 4) return labelBoxes[i].r;
      }
      return -1;
    }

    // --- Camera ---
    // Far out of a region always leaves it. Deep into one enters
    // it only under the "Zoom to tactical" preference; clicking
    // the region's name is the default way in. The entry and exit
    // thresholds sit apart, so the views never flicker.
    // dir is the zoom's direction (+1 in, -1 out): each threshold
    // fires only its own way, so zooming in while a region's fly-in
    // still sits below the exit scale never throws you back out.
    // Under the same preference a region's closest zoom goes on into
    // the system it points at (px, py).
    function afterZoom(dir, px, py) {
      if (v3.anim) return;
      if (dir < 0) {
        // At the closest zoom a wheel turned further in moves nothing and
        // reads as out: only a real step out calls off the system.
        if (cam.k < maxK() * 0.97) solar.want = -1;
        if (mode !== "universe" && cam.k < fitK() * 0.7) leaveRegion();
      } else if (mode === "universe" && zoomTactical) {
        var s = nearestUniverse(cam.x, cam.y);
        if (s < 0) return;
        var ms = G.members[S.r[s]], xs = ms.map(wx), ys = ms.map(wy);
        var ext = Math.max(Math.max.apply(null, xs) - Math.min.apply(null, xs), Math.max.apply(null, ys) - Math.min.apply(null, ys)) * cam.k;
        if (ext >= Math.min(cw, ch) * 1.25) enterRegion(S.r[s], s, true);
      } else if (cam.k > maxK() * 0.97) enterSolar(nearestTo(px, py));
    }
    function nearestUniverse(x, y) {
      var best = -1, bd = Infinity;
      for (var i = 0; i < G.n; i++) {
        var dx = wx(i) - x, dy = wy(i) - y, d = dx * dx + dy * dy;
        if (d < bd) { bd = d; best = i; }
      }
      return best;
    }

    // The system nearest a point on the screen, of those showing.
    function nearestTo(px, py) {
      var at = toWorld(px, py), best = -1, bd = Infinity;
      for (var i = 0; i < G.n; i++) {
        if (mode !== "universe" && S.r[i] !== region) continue;
        var d = Math.hypot(wx(i) - at[0], wy(i) - at[1]);
        if (d < bd) { bd = d; best = i; }
      }
      return best;
    }

    // --- The solar system ---
    // The last level in: the map of one system (systemmap.js) over the
    // canvas. i is the system open, want the one still loading; both
    // are -1 when the canvas is the map.
    var solarBox = compact ? null : el.querySelector(".map-solar"), solar = { i: -1, want: -1, map: null };
    function enterSolar(i) {
      if (!solarBox || i < 0 || solar.i === i || solar.want === i) return;
      solar.want = i;
      Promise.all([
        fetch("/map/solar.json?system=" + S.id[i], { credentials: "same-origin" }).then(function (r) { if (!r.ok) throw new Error("no map"); return r.json(); }),
        window.EveSynapseContent.loadScript(solarBox.getAttribute("data-script"))
      ]).then(function (got) {
        if (solar.want !== i) return;
        stopMotion();
        spinWake();
        solar.want = -1;
        solar.i = sel = i;
        cardWaits = true;
        solarBox.textContent = "";
        solarBox.hidden = false;
        solar.map = window.SystemMap(solarBox, got[0], leaveSolar, zoomTactical, false, ctx !== plain);
        crumbs();
        hint("Inside " + S.n[i] + ". Zoom out to return to " + (mode === "universe" ? "New Eden" : P.regions[region].name) + ".");
        syncURL();
      }).catch(function () {
        if (solar.want !== i) return;
        solar.want = -1;
        hint("The map of " + S.n[i] + " did not load.");
      });
    }
    // Closes it, or calls it off while it still loads.
    function closeSolar() {
      solar.want = -1;
      if (solar.i < 0) return;
      solar.i = -1;
      solar.map.close();
      solar.map = null;
      solarBox.hidden = true;
      solarBox.textContent = "";
    }
    // Back to the map it was opened from, on that system and far enough
    // out that the next zoom step does not go straight in again.
    function leaveSolar() {
      var i = solar.i;
      closeSolar();
      if (i < 0) return;
      stopMotion();
      v3.hold = v3.glide = null;
      cam.x = wx(i);
      cam.y = wy(i);
      cam.k = maxK() * 0.75;
      flyTo(cam.x, cam.y, maxK() * 0.44, 300);
      crumbs();
      canvas.focus({ preventScroll: true });
      hint(S.n[i] + " in " + P.regions[S.r[i]].name + ".");
      syncURL();
    }

    // Entering flies in: the region opens from a little farther out
    // (just past the exit threshold when the zoom brought us here,
    // so the glide carries on) to its fit, or to the focus system.
    function enterRegion(ri, focus, byZoom) {
      if (ri < 0) return;
      closeSolar();
      // A region's tactical view is its own 2D layout. New Eden in 3D
      // comes back after it, unless zooming keeps to 2D.
      if (v3.on) v3.back = !zoomTactical;
      v3.pending = false;
      exit3D(true);
      stopMotion();
      mode = "region";
      region = ri;
      fit();
      cam.k = fitK() * (byZoom ? 0.75 : 0.55);
      if (focus >= 0 && S.r[focus] === ri && !byZoom) flyTo(wx(focus), wy(focus), fitK() * 1.6, 420);
      else frame(whole, byZoom ? 260 : 420);
      crumbs();
      if (byZoom) hint("Tactical view of " + P.regions[ri].name + ". Zoom out to return to New Eden.");
      syncURL();
      schedule();
    }
    function leaveRegion() {
      if (mode === "universe") return;
      closeSolar();
      var rg = P.regions[region], bb = uBounds(region);
      stopMotion();
      mode = "universe";
      region = -1;
      // Out to just below the entry threshold, centered where we
      // were, gliding back from a little closer in. The start
      // stays below that threshold too (0.95 x 1.15 < 1.25), so
      // the next zoom step cannot re-enter the region at once.
      var tk = clampK(Math.min(cw, ch) * 0.95 / Math.max(bb[2] - bb[0], bb[3] - bb[1], 1));
      cam.x = (bb[0] + bb[2]) / 2;
      cam.y = (bb[1] + bb[3]) / 2;
      cam.k = tk * 1.15;
      flyTo(cam.x, cam.y, tk, 300);
      crumbs();
      hint(rg.name + " in New Eden.");
      syncURL();
      schedule();
      if (v3.back) enter3D();
    }

    // --- Chrome: crumbs, hint, card, URL ---
    function crumbs() {
      showTip(-1);
      var inRegion = mode !== "universe";
      crumbSep.hidden = !inRegion;
      crumbRegion.hidden = !inRegion;
      crumbRegion.textContent = inRegion ? P.regions[region].name : "";
      crumbSystem.hidden = solar.i < 0;
      crumbSystem.textContent = solar.i < 0 ? "" : S.n[solar.i];
      el.classList.toggle("map-tactical", inRegion);
      el.classList.toggle("map-inside", solar.i >= 0);
      [].forEach.call(el.querySelectorAll(".map-layers, .map-intel-toggle, .map-mine"), function (b) { b.inert = solar.i >= 0; });
      updateCard();
    }
    function hint(text) {
      hintEl.textContent = text;
      hintEl.hidden = false;
      clearTimeout(hintTimer);
      hintTimer = setTimeout(function () { hintEl.hidden = true; }, 3200);
    }
    // ownURL is the address as this map left it, at first the one it was
    // opened with. When it reads otherwise the reader is on the way to
    // another page, whose address it is already, and what this map still
    // had under way must not write over it.
    function syncURL() {
      if (compact || location.pathname + location.search !== ownURL) return;
      // Not before the first draw has read the URL (restore): the
      // layers can arrive first, and would wipe what it asked for.
      if (!fitted || !window.history || !history.replaceState) return;
      var q = [];
      if (mode !== "universe") q.push("region=" + P.regions[region].id);
      if (sel >= 0) q.push("system=" + S.id[sel]);
      if (solar.i >= 0) q.push("inside=1");
      q.push("view=" + formatView(cam.x, cam.y, cam.k / fitK()));
      var shownLayer = LY ? layer : wantLayer || layer;
      if (shownLayer && shownLayer !== "security") q.push("layer=" + encodeURIComponent(shownLayer));
      if (shownLayer === "sov" && sovView === "territory") q.push("sov=territory");
      if (shownLayer === "sov" && sovView === "territory" && !sovNPC) q.push("npc=0");
      if (shownLayer === "zones" && zonesID) q.push("zones=" + zonesID);
      if (projOn || (v3.on && v3.wasProj)) q.push("proj=1");
      if (v3.on) q.push("3d=1");
      if (routeFrom >= 0) q.push("from=" + S.id[routeFrom]);
      if (routeTo >= 0) q.push("to=" + S.id[routeTo]);
      if ((routeFrom >= 0 || routeTo >= 0) && routeMode !== "short") q.push("route=" + routeMode);
      if (routeStops.length) q.push("stops=" + routeStops.map(function (i) { return S.id[i]; }).join(","));
      if ((routeFrom >= 0 || routeTo >= 0) && avoid.length) q.push("avoid=" + avoid.join(","));
      if (routeLock && travel === "jump") q.push("via=" + routeLock.slice(1, -1).map(function (i) { return S.id[i]; }).join(","));
      var dk = Object.keys(dataOn).filter(function (k) { return dataOn[k]; });
      if (dk.length) q.push("data=" + dk.join(","));
      if ((routeFrom >= 0 || routeTo >= 0) && travel === "jump") {
        q.push("travel=jump");
        var sh = jumpShip();
        if (sh) q.push("ship=" + sh.t);
        var jl = /^jdc:(\d)$/.exec(jumpPilot);
        if (jl && jl[1] !== "5") q.push("jdc=" + jl[1]);
      }
      var url = location.pathname + (q.length ? "?" + q.join("&") : "") + location.hash;
      try { history.replaceState(history.state, "", url); } catch (e) { /* sandboxed */ }
      ownURL = location.pathname + location.search;
    }

    function select(i, follow) {
      sel = i;
      cardWaits = false;
      var inside = solar.i >= 0;
      closeSolar();
      if (inside) crumbs();
      if (i >= 0 && follow && mode !== "universe" && S.r[i] !== region) {
        enterRegion(S.r[i], i);
      }
      // In 3D a selected system comes to the middle, so the view turns
      // about it and it can always be found again.
      if (i >= 0 && v3.on && !v3.anim) { framed = null; glide3(i); }
      updateCard();
      syncURL();
      schedule();
      el.dispatchEvent(new CustomEvent("evesynapse:map-select", { detail: { system: i >= 0 ? S.id[i] : 0 } }));
    }

    var cardWaits = false;
    function updateCard() {
      if (sel < 0 || cardWaits) { card.hidden = true; return; }
      var i = sel, rg = P.regions[S.r[i]];
      card.hidden = false;
      card.querySelector(".map-card-system").textContent = S.n[i];
      var sec = card.querySelector(".map-card-sec");
      sec.className = "map-card-sec sec sec-" + G.tier[i];
      sec.textContent = secText(S.s[i]);
      var c = S.c[i];
      card.querySelector(".map-card-path").textContent = (c >= 0 ? P.cons[c].name + " · " : "") + rg.name;
      var nb = G.adj[i].slice().sort(function (a, b) { return S.n[a] < S.n[b] ? -1 : 1; });
      card.querySelector(".map-card-gates").textContent = nb.length === 1 ? "1 stargate" : nb.length + " stargates";
      var ul = card.querySelector(".map-card-links");
      ul.textContent = "";
      nb.forEach(function (b) {
        var li = root.createElement("li");
        var btn = root.createElement("button");
        btn.type = "button";
        btn.className = "map-card-link";
        btn.setAttribute("data-map-sys", String(b));
        var s = root.createElement("span");
        s.className = "sec sec-" + G.tier[b];
        s.textContent = secText(S.s[b]);
        btn.appendChild(s);
        btn.appendChild(root.createTextNode(" " + S.n[b] + (S.r[b] !== S.r[i] ? " · " + P.regions[S.r[b]].name : "")));
        li.appendChild(btn);
        ul.appendChild(li);
      });
      card.querySelector("[data-map-system-page]").href = "/system/?system=" + S.id[i];
      card.querySelector("[data-map-enter]").hidden = mode !== "universe";
      var live = card.querySelector(".map-card-live"), rows = liveRows(i);
      live.textContent = "";
      live.hidden = !rows.length;
      rows.forEach(function (rw) {
        var d = root.createElement("div"), dt = root.createElement("dt"), dd = root.createElement("dd");
        dt.textContent = rw[0];
        // A row with a source opens it: the killboard, the channel,
        // the alliance, the warzone or incursion page.
        if (rw[2]) {
          var a = root.createElement("a");
          a.href = rw[2];
          a.textContent = rw[1];
          dd.appendChild(a);
        } else {
          dd.textContent = rw[1];
        }
        d.appendChild(dt);
        d.appendChild(dd);
        live.appendChild(d);
      });
      card.querySelector('[data-route-set="from"]').hidden = i === routeFrom;
      card.querySelector('[data-route-set="to"]').hidden = i === routeTo;
      var isStop = routeStops.indexOf(i) >= 0, stopBtn = card.querySelector("[data-route-stop]"), avoidBtn = card.querySelector("[data-map-avoid]");
      stopBtn.hidden = !isStop && !canStop(i);
      stopBtn.textContent = isStop ? "Remove this stop" : "Add as a stop";
      avoidBtn.textContent = avoidOn && avoidOn[i] ? "Avoided…" : "Avoid…";
      card.querySelector("[data-map-scan]").href = "/intel/scan/?system=" + S.id[i];
      cardScans(i);
      cardKills(i);
      cardReport(i);
    }

    function killsHref(i) { return "/intel/kills/?system=" + S.id[i]; }

    // The data behind the kills and threat layers for the card's
    // system (/map/system.json): its newest battle reports, its latest
    // kills, each opening on the killboard, and the camp report when
    // one is on. Shown with those
    // layers, or wherever there is a camp or a kill in the last hour.
    var systemFor = {};
    function cardKills(i) {
      var kbox = card.querySelector(".map-card-kills"), cbox = card.querySelector(".map-card-camp"), bbox = card.querySelector(".map-card-battles");
      var hot = LY && (LY.campOf[i] >= 0 || LY.threatHour[i] > 0 || LY.battleOf[i] >= 0);
      if (!(hot || layer === "kills" || layer === "threat")) {
        kbox.hidden = cbox.hidden = bbox.hidden = true;
        return;
      }
      function killItem(k) {
        var li = root.createElement("li"), a = root.createElement("a");
        a.href = "/intel/kill/" + k.id + "/";
        a.textContent = k.ship + " · " + k.victim + (k.group ? " (" + k.group + ")" : "");
        li.appendChild(a);
        var m = root.createElement("small");
        m.className = "muted";
        m.textContent = " " + (k.value ? k.value + " · " : "") + agoShort(k.at) + (k.solo ? " · solo" : "") + (k.npc ? " · NPC" : "");
        li.appendChild(m);
        return li;
      }
      function show(d) {
        if (sel !== i) return;
        var ul = kbox.querySelector("ul");
        ul.textContent = "";
        d.kills.forEach(function (k) { ul.appendChild(killItem(k)); });
        kbox.hidden = !d.kills.length;
        var more = kbox.querySelector("[data-map-kills-more]");
        more.href = d.more;
        more.textContent = "All kills in " + S.n[i] + " on the killboard";
        var bl = bbox.querySelector("ul"), battles = d.battles || [];
        bl.textContent = "";
        battles.forEach(function (b) {
          var li = root.createElement("li"), a = root.createElement("a"), m = root.createElement("small");
          a.href = b.href;
          a.textContent = b.text;
          m.className = "muted";
          m.textContent = " " + b.value + " ISK · " + agoShort(b.at);
          li.appendChild(a);
          li.appendChild(m);
          bl.appendChild(li);
        });
        bbox.hidden = !battles.length;
        cbox.hidden = !d.camp;
        if (!d.camp) return;
        var c = d.camp, who = cbox.querySelector("[data-map-camp-who]");
        who.textContent = "";
        var ga = root.createElement("a");
        ga.href = c.href;
        ga.textContent = c.group || "Unknown " + c.kind;
        who.appendChild(ga);
        who.appendChild(root.createTextNode(" · " + plural(c.n, "kill") + " since " + agoShort(c.since) + " · " + plural(c.pilots, "pilot")
          + (c.cel ? " · on the " + c.cel : c.spread ? " · spread across the system" : "")));
        cbox.querySelector("[data-map-camp-ships]").textContent = (c.ships.length
          ? "Flying " + c.ships.map(function (s) { return s.name + (s.n > 1 ? " ×" + s.n : ""); }).join(", ")
          : "") + (c.crew && c.crew.length ? (c.ships.length ? " · " : "") + "Crew: " + c.crew.join(", ") : "");
        var vl = cbox.querySelector("ul");
        vl.textContent = "";
        c.victims.forEach(function (k) { vl.appendChild(killItem(k)); });
      }
      var id = S.id[i], cached = systemFor[id];
      if (cached && Date.now() - cached.at < 60000) { show(cached.d); return; }
      kbox.hidden = cbox.hidden = bbox.hidden = true;
      fetch("/map/system.json?system=" + id, { credentials: "same-origin" }).then(function (r) {
        return r.ok ? r.json() : null;
      }).then(function (d) {
        if (!d || !el.isConnected) return;
        systemFor[id] = { at: Date.now(), d: d };
        show(d);
      }).catch(function () { /* the card stands without them */ });
    }

    // The reader's own scans of the card's system: fetched once per
    // system while the page lives (a new scan comes back through a
    // page load anyway), shown only when there are some.
    var scansFor = {};
    function cardScans(i) {
      var box = card.querySelector(".map-card-scans");
      function show(list) {
        if (sel !== i) return;
        var ul = box.querySelector("ul");
        ul.textContent = "";
        box.hidden = !list.length;
        list.slice(0, 5).forEach(function (s) {
          var li = root.createElement("li"), a = root.createElement("a");
          a.href = "/intel/scan/" + encodeURIComponent(s.id) + "/";
          a.textContent = s.title + " · " + agoShort(s.at);
          li.appendChild(a);
          ul.appendChild(li);
        });
      }
      var id = S.id[i];
      if (scansFor[id]) { show(scansFor[id]); return; }
      box.hidden = true;
      fetch("/map/scans.json?system=" + id, { credentials: "same-origin" }).then(function (r) {
        return r.ok ? r.json() : [];
      }).then(function (list) {
        scansFor[id] = Array.isArray(list) ? list : [];
        if (el.isConnected) show(scansFor[id]);
      }).catch(function () { /* the card stands without them */ });
    }

    // --- Routes ---
    // A route is two ends and a preference; the path is replanned
    // whenever one changes, and again when the threat layer
    // refreshes. Picking a destination with no start set starts
    // from where the reader's character last was, when we know.
    var routeEl = el.querySelector(".map-route");
    var routeFrom = -1, routeTo = -1, routeMode = "short", routePath = null, routeSum = null;
    // The stops between the two ends, in the order they are visited,
    // and where the last plan broke off (planTrip's gap).
    var routeStops = [], routeGap = 0;
    // The places routes go round: IDs, remembered in this browser. A
    // shared link's avoid= holds for the visit and leaves the reader's
    // own list as it was.
    var AVOID_KEY = "evesynapse-map-avoid", avoid = [], avoidOn = null, avoidOwn = true;
    (function () {
      function read(text) {
        return (text || "").split(",").map(Number).filter(function (id, at, all) { return placeOf(id) && all.indexOf(id) === at; });
      }
      try { avoid = read(localStorage.getItem(AVOID_KEY)); } catch (e) { /* private mode */ }
      if (startQuery.has("avoid")) {
        var link = read(startQuery.get("avoid"));
        avoidOwn = link.join() === avoid.join();
        avoid = link;
      }
      avoidOn = avoidMask(P, G, avoid);
    })();
    // placeOf names what an avoided ID stands for; null when it is
    // nothing on this map.
    function placeOf(id) {
      if (G.byID[id] !== undefined) return { name: S.n[G.byID[id]], kind: "", sys: G.byID[id] };
      if (G.regionByID[id] !== undefined) return { name: P.regions[G.regionByID[id]].name, kind: "region", sys: -1 };
      for (var c = 0; c < P.cons.length; c++) if (P.cons[c].id === id) return { name: P.cons[c].name, kind: "constellation", sys: -1 };
      return null;
    }
    function setAvoid(id, on) {
      avoid = avoid.filter(function (a) { return a !== id; });
      if (on) avoid.push(id);
      avoidOn = avoidMask(P, G, avoid);
      if (avoidOwn) { try { localStorage.setItem(AVOID_KEY, avoid.join(",")); } catch (e) { /* private mode */ } }
      var at = placeOf(id), name = at.name + (at.kind ? " " + at.kind : "");
      routeLock = null;
      routeNote("");
      hint(on ? "Routes now go around " + name + "." : "Routes may pass through " + name + " again.");
      if (routeFrom >= 0 || routeTo >= 0) replan(); else { updateCard(); schedule(); }
    }
    var here = G.byID[+el.getAttribute("data-route-here")];
    if (here === undefined) here = -1;
    var canSend = el.hasAttribute("data-route-can-send"), signedIn = el.hasAttribute("data-route-signed-in");
    var sending = false;

    // After the reader sets or changes a route, the view flies to show
    // all of it (fitNext), in the part of the map the route panel
    // leaves free. Re-plans of their own (fresh intel, the layers
    // arriving) leave the view where it is.
    var fitNext = false;
    function routeKey() { return routePath ? routePath.join(",") : ""; }
    // freeStage: the part of the canvas the side column leaves free,
    // left of it, or above it where it is a sheet rising from the
    // bottom (phones). panel is the part of the column that is showing.
    function freeStage(panel) {
      var f = { w: cw, h: ch }, side = el.querySelector(".map-side");
      if (!side || panel.hidden) return f;
      var cr = canvas.getBoundingClientRect(), sr = side.getBoundingClientRect();
      if (sr.top > cr.top + ch * 0.3) f.h = Math.max(ch * 0.4, sr.top - cr.top);
      else f.w = Math.max(cw * 0.4, sr.left - cr.left);
      return f;
    }
    // routeView: the centre and zoom that show the planned route, or without
    // one the reach showing in 3D.
    function routeView() {
      var routed = routePath && routePath.length > 1, near = routed ? null : reach3(), stops = routed ? routePath : near ? [near.at] : [];
      if (!stops.length || !cw) return null;
      if (mode !== "universe" && stops.some(function (i) { return S.r[i] !== region; })) leaveRegion();
      var x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
      stops.forEach(function (i) {
        x0 = Math.min(x0, wx(i)); x1 = Math.max(x1, wx(i));
        y0 = Math.min(y0, wy(i)); y1 = Math.max(y1, wy(i));
      });
      // In 3D the globe round the start, or the capital, is part of the picture.
      var rb = near ? near.ly * frameLY() : V3 && travel === "jump" ? jumpRangeNow() * frameLY() : 0;
      if (rb > 0) {
        x0 = Math.min(x0, wx(stops[0]) - rb); x1 = Math.max(x1, wx(stops[0]) + rb);
        y0 = Math.min(y0, wy(stops[0]) - rb); y1 = Math.max(y1, wy(stops[0]) + rb);
      }
      var free = freeStage(routeEl), pad = 48;
      // On a phone the legend takes the lower part: the globe goes above it.
      var key = near && el.querySelector(".map-layer-legend"), kb = key && !key.hidden && key.getBoundingClientRect();
      if (kb && kb.width > cw / 2) { free.h = Math.max(ch * 0.4, Math.min(free.h, kb.top - canvas.getBoundingClientRect().top)); pad = 16; }
      var k = routeFitScale(x1 - x0, y1 - y0, free.w, free.h, pad);
      k = clampK(Math.min(k, fitK() * (mode === "universe" ? 12 : 3)));
      return { x: (x0 + x1) / 2 - (free.w - cw) / 2 / k, y: (y0 + y1) / 2 - (free.h - ch) / 2 / k, k: k };
    }
    function fitRoute() { frame(routeView, 420); }
    // frameReach brings the globe showing in 3D into view, unless a system
    // or a route holds it.
    function frameReach() { if (v3.on && !v3.anim && sel < 0 && !routePath && reach3()) fitRoute(); }
    function setRouteEnd(which, i) {
      if (i < 0) return;
      fitNext = true;
      routeLock = null;
      routeStops = routeStops.filter(function (s) { return s !== i; });
      if (which === "to") {
        routeTo = i;
        if (routeFrom < 0 && here >= 0) routeFrom = here;
      } else routeFrom = i;
      // With stops on the way a route may end where it starts.
      if (routeFrom === routeTo && !routeStops.length) { if (which === "to") routeFrom = -1; else routeTo = -1; }
      routeNote("");
      replan();
    }
    // The route's points in order: the start, the stops, the end.
    function routePoints() { return [routeFrom].concat(routeStops, [routeTo]); }
    // canStop: whether i can be added as a stop.
    function canStop(i) {
      return i >= 0 && routeFrom >= 0 && routeTo >= 0 && i !== routeFrom && i !== routeTo && routeStops.indexOf(i) < 0 && routeStops.length < ROUTE_STOPS_MAX;
    }
    function setStops(stops) {
      routeStops = stops;
      if (!stops.length && routeFrom === routeTo) routeTo = -1;
      routeLock = null;
      routeNote("");
      replan();
    }
    function addStop(i) {
      if (!canStop(i)) return;
      fitNext = true;
      setStops(routeStops.concat(i));
    }
    function dropStop(i) { setStops(routeStops.filter(function (s) { return s !== i; })); }
    // Best order: the stops in the order that costs least by the
    // route's own preference; the two ends stay where they are.
    function orderStops() {
      var how = routeCosts();
      if (!how || routeStops.length < 2) return;
      var pts = routePoints(), was = routeSum ? routeSum.jumps : 0;
      var order = bestOrder(tripCosts(G, pts, how.cost, how.next)).map(function (k) { return pts[k]; });
      if (order.join() === routeStops.join()) { routeNote("These stops are already in the best order."); return; }
      fitNext = true;
      setStops(order);
      var saved = routeSum ? was - routeSum.jumps : 0;
      routeNote(saved > 0 ? "The best order saves " + plural(saved, "jump") + "." : "The stops are now in the best order.");
    }
    function clearRoute() {
      fitNext = false;
      routeFrom = routeTo = -1;
      routeStops = [];
      routePath = routeSum = routeLock = routeSwaps = null;
      routeNote("");
      renderRoute();
      updateCard();
      syncURL();
      schedule();
    }
    // How to travel: "gates" (with the corporation's Ansiblex bridges
    // when known and wanted) or "jump" (a jump drive, cyno to cyno).
    // In jump mode the preferences read as fewest jumps (short), least
    // fatigue -- the shortest total distance (safe) -- and avoid danger
    // at the cyno points (calm). routeLegs holds each jump's light years.
    var travel = startQuery.get("travel") === "jump" ? "jump" : "gates";
    var JUMP = null, jumpLoading = false, routeLegs = null, bridgeLegs = 0, bridgeZones = [];
    // A jump route the pilot made their own by taking a stand-in for
    // a stop (routeLock, the whole path), and the stand-ins on offer
    // for each stop of the route showing (routeSwaps, bestSwaps).
    var routeLock = null, routeSwaps = null, stepsTouched = false;
    (function () {
      var via = (startQuery.get("via") || "").split(",").map(function (v) { return G.byID[+v]; });
      var rf = G.byID[+startQuery.get("from")], rt = G.byID[+startQuery.get("to")];
      if (travel === "jump" && rf !== undefined && rt !== undefined && via.length && via.every(function (v) { return v !== undefined; })) {
        routeLock = [rf].concat(via, [rt]);
      }
    })();
    var jumpShipID = +startQuery.get("ship") || 0, jumpPilot = startQuery.get("jdc") ? "jdc:" + startQuery.get("jdc") : "";
    try {
      if (!jumpShipID) jumpShipID = +localStorage.getItem("evesynapse-map-jump-ship") || 0;
      if (!jumpPilot) jumpPilot = localStorage.getItem("evesynapse-map-jump-pilot") || "jdc:5";
    } catch (e) { if (!jumpPilot) jumpPilot = "jdc:5"; }
    var bridgesOn = true;
    function jumpShip() {
      if (!JUMP) return null;
      var pick = null;
      JUMP.ships.forEach(function (s) { if (s.t === jumpShipID) pick = s; });
      return pick || JUMP.ships.filter(function (s) { return s.g === "Jump Freighter"; })[0] || JUMP.ships[0] || null;
    }
    function jumpPilotInfo() {
      var m = /^p:(\d+)$/.exec(jumpPilot);
      if (m && MINE && MINE.jumpers) {
        for (var k = 0; k < MINE.jumpers.length; k++) if (MINE.jumpers[k].id === +m[1]) return MINE.jumpers[k];
      }
      var lv = /^jdc:(\d)$/.exec(jumpPilot);
      return { jdc: lv ? +lv[1] : 5 };
    }
    function jumpRangeNow() {
      var s = jumpShip();
      return s ? jumpRange(s.r, jumpPilotInfo().jdc) : 0;
    }
    function loadJump() {
      if (JUMP || jumpLoading) return;
      jumpLoading = true;
      fetch("/map/jump.json", { credentials: "same-origin" }).then(function (r) { return r.ok ? r.json() : null; }).then(function (J) {
        jumpLoading = false;
        if (!J || !el.isConnected) return;
        JUMP = joinJump(G, J);
        fillJumpControls();
        if (layer === "zones") renderLegend();
        if (v3.pending) { v3.pending = false; enter3D(); }
        replan();
      }).catch(function () { jumpLoading = false; });
    }
    // The jump bridges known, as extra one-way edges by system index.
    function bridgeEdges() {
      if (!MINE || !MINE.bridges || !MINE.bridges.length) return null;
      var out = {};
      MINE.bridges.forEach(function (b) {
        var a = G.byID[b.from], c = G.byID[b.to];
        if (a === undefined || c === undefined) return;
        (out[a] = out[a] || []).push(c);
      });
      return out;
    }
    // bridgeLegZone: the cost zone of a bridge jump from u to v. Only
    // the holder of the start system may use its bridge, so the cost
    // counts from that alliance's capital to where the jump lands.
    // Null while the holder or the distances are unknown.
    function bridgeLegZone(u, v) {
      var owner = LY ? LY.sovA[u] : -1;
      if (owner < 0) return null;
      var cap = LY.capOf[owner];
      if (cap < 0) return BRIDGE_ZONES[4];
      if (!JUMP) { loadJump(); return null; }
      return bridgeZone(lyBetween(JUMP, cap, v));
    }
    // lockFits: whether a chosen path still runs between the route's
    // ends by way of its stops, with every leg in range R and every
    // system on it able to take a cyno.
    function lockFits(path, R) {
      if (path[0] !== routeFrom || path[path.length - 1] !== routeTo || !pointsAt(path, routePoints())) return false;
      for (var k = 1; k < path.length; k++) {
        if (!JUMP.dest[path[k]] || !(lyBetween(JUMP, path[k - 1], path[k]) <= R)) return false;
      }
      return true;
    }
    // routeCosts is how the route is planned as things are set now: the
    // price of each step, and what a system leads to when that is more
    // than its gates. Null while a jump route has no data or no range.
    function routeCosts() {
      if (travel !== "jump") {
        var BR = bridgesOn ? bridgeEdges() : null;
        return { cost: avoidCost(routeCost(G, LY, routeMode), avoidOn), bridges: !!BR,
          next: BR ? function (u) { return BR[u] ? G.adj[u].concat(BR[u]) : G.adj[u]; } : null };
      }
      var R = jumpRangeNow();
      if (!JUMP || !(R > 0)) return null;
      var danger = routeCost(G, LY, "calm");
      return { R: R, danger: danger, next: function (u) { return jumpNeighbours(JUMP, u, R); },
        cost: avoidCost(routeMode === "safe" ? function (v, u) { return lyBetween(JUMP, u, v) + 0.01; }
          : routeMode === "calm" ? function (v) { return danger(v); }
          : function () { return 1; }, avoidOn) };
    }
    // noLanding: the first stop or end a jump cannot land in, or -1.
    function noLanding() {
      var bad = routePoints().slice(1).filter(function (i) { return !JUMP.dest[i]; });
      return bad.length ? bad[0] : -1;
    }
    function replan() {
      if (signedIn && !MINE) fetchMine();
      var prices = IN && intelOn ? IN.prices : null;
      routeLegs = null;
      bridgeLegs = 0;
      bridgeZones = [];
      routePath = null;
      routeSwaps = null;
      if (routeFrom >= 0 && routeTo >= 0) {
        if (travel === "jump" && !JUMP) loadJump();
        var how = routeCosts(), pts = routePoints(), trip = null;
        routeGap = 0;
        if (how && travel === "jump") {
          if (noLanding() < 0) {
            if (routeLock && !lockFits(routeLock, how.R)) {
              routeLock = null;
              routeNote("Your chosen cynos are out of this ship's range: this is the planned route.");
            }
            trip = routeLock ? { path: routeLock.slice(), gap: 0 } : planTrip(G, pts, how.cost, how.next);
            routePath = trip.path;
          }
          if (routePath) {
            routeLegs = [];
            for (var m = 1; m < routePath.length; m++) routeLegs.push(lyBetween(JUMP, routePath[m - 1], routePath[m]));
            // Stand-ins only for the systems the planner chose: a stop
            // is the pilot's own, and a place to avoid is no offer.
            var fixed = pointsAt(routePath, pts);
            routeSwaps = bestSwaps(routePath, swapStops(routePath, function (u) {
              return avoidOn ? how.next(u).filter(function (v) { return !avoidOn[v]; }) : how.next(u);
            }), routeMode, function (p, c, n) { return lyBetween(JUMP, p, c) + lyBetween(JUMP, c, n); }, how.danger)
              .map(function (alts, k) { return fixed.indexOf(k + 1) >= 0 ? [] : alts; });
          }
        } else if (how) {
          trip = planTrip(G, pts, how.cost, how.next);
          routePath = trip.path;
          if (routePath && how.bridges) {
            for (var b = 1; b < routePath.length; b++) {
              if (G.adj[routePath[b - 1]].indexOf(routePath[b]) >= 0) continue;
              bridgeLegs++;
              bridgeZones.push(bridgeLegZone(routePath[b - 1], routePath[b]));
            }
          }
        }
        if (trip) routeGap = trip.gap;
      }
      routeSum = routePath ? routeSummary(G, LY, routePath, prices) : null;
      renderRoute();
      if (fitNext && routePath) { fitNext = false; fitRoute(); }
      updateCard();
      syncURL();
      schedule();
    }
    // The ship and pilot pickers, once the jump data (and the reader's
    // pilots) are in.
    function fillJumpControls() {
      var shipSel = routeEl.querySelector("[data-route-ship]"), pilotSel = routeEl.querySelector("[data-route-pilot]");
      if (JUMP && !shipSel.options.length) {
        var groups = {};
        JUMP.ships.forEach(function (s) {
          if (!groups[s.g]) {
            groups[s.g] = root.createElement("optgroup");
            groups[s.g].label = s.g;
            shipSel.appendChild(groups[s.g]);
          }
          var o = root.createElement("option");
          o.value = String(s.t);
          o.textContent = s.n + " · " + s.r.toFixed(2).replace(/\.?0+$/, "") + " LY base";
          groups[s.g].appendChild(o);
        });
      }
      var ship = jumpShip();
      if (ship) shipSel.value = String(ship.t);
      if (MINE && MINE.jumpers && MINE.jumpers.length && !pilotSel.querySelector("[data-pilots]")) {
        var og = root.createElement("optgroup");
        og.label = "Your pilots";
        og.setAttribute("data-pilots", "");
        MINE.jumpers.forEach(function (j) {
          var o = root.createElement("option");
          o.value = "p:" + j.id;
          o.textContent = j.name + (j.known ? " · JDC " + j.jdc : "");
          og.appendChild(o);
        });
        pilotSel.insertBefore(og, pilotSel.firstChild);
      }
      if ([].some.call(pilotSel.options, function (o) { return o.value === jumpPilot; })) pilotSel.value = jumpPilot;
    }
    function routeNote(text) { routeEl.querySelector(".map-route-note").textContent = text; }

    function secBadge(i) {
      var s = root.createElement("span");
      s.className = "sec sec-" + G.tier[i];
      s.textContent = secText(S.s[i]);
      return s;
    }
    function sysButton(i) {
      var b = root.createElement("button");
      b.type = "button";
      b.className = "map-route-sys";
      b.setAttribute("data-map-sys", String(i));
      b.appendChild(secBadge(i));
      b.appendChild(root.createTextNode(" " + S.n[i]));
      return b;
    }
    function modeLabel(mk) {
      return (travel === "jump" ? { short: "Fewest jumps", safe: "Least fatigue", calm: "Avoid danger" }
        : { short: "Shortest", safe: "Safer", calm: "Avoid danger" })[mk];
    }
    // The stops between From and To, each with its place in the order.
    // The list is rebuilt whenever the route is planned again, so the
    // button in use keeps the focus (stopFocus after a move).
    var stopFocus = null;
    function renderStops() {
      var ol = routeEl.querySelector(".map-route-stops"), on = root.activeElement;
      if (!stopFocus && on && ol.contains(on) && on.hasAttribute("data-stop")) stopFocus = [on.getAttribute("data-stop"), +on.getAttribute("data-stop-at")];
      ol.textContent = "";
      ol.hidden = !routeStops.length;
      var at = routePath ? pointsAt(routePath, routePoints()) : null;
      routeStops.forEach(function (i, k) {
        var li = root.createElement("li"), who = root.createElement("span"), leg = root.createElement("span"), btns = root.createElement("span");
        who.className = "map-route-end";
        who.appendChild(sysButton(i));
        leg.className = "map-route-leg";
        if (at) {
          leg.textContent = String(at[k + 1] - at[k]);
          leg.title = plural(at[k + 1] - at[k], "jump") + " from " + S.n[k ? routeStops[k - 1] : routeFrom];
        }
        btns.className = "map-route-stop-btns";
        [["up", "↑", "Move " + S.n[i] + " up", k === 0], ["down", "↓", "Move " + S.n[i] + " down", k === routeStops.length - 1], ["drop", "×", "Remove " + S.n[i], false]].forEach(function (b) {
          var btn = root.createElement("button");
          btn.type = "button";
          btn.setAttribute("data-stop", b[0]);
          btn.setAttribute("data-stop-at", String(k));
          btn.setAttribute("aria-label", b[2]);
          btn.title = b[2];
          btn.textContent = b[1];
          btn.disabled = b[3];
          btns.appendChild(btn);
        });
        li.appendChild(who);
        li.appendChild(leg);
        li.appendChild(btns);
        ol.appendChild(li);
      });
      routeEl.querySelector('[data-route-find="stop"]').hidden = routeFrom < 0 || routeTo < 0 || routeStops.length >= ROUTE_STOPS_MAX;
      routeEl.querySelector("[data-route-order]").hidden = routeStops.length < 2;
      if (stopFocus && routeStops.length) {
        var row = ol.children[Math.min(stopFocus[1], routeStops.length - 1)];
        var to = row.querySelector('[data-stop="' + stopFocus[0] + '"]:not(:disabled)') || row.querySelector('[data-stop="drop"]');
        to.focus({ preventScroll: true });
      }
      stopFocus = null;
    }
    function moveStop(how, k) {
      if (how === "drop") { stopFocus = ["drop", k]; dropStop(routeStops[k]); return; }
      var to = k + (how === "up" ? -1 : 1), stops = routeStops.slice();
      if (to < 0 || to >= stops.length) return;
      stops.splice(to, 0, stops.splice(k, 1)[0]);
      stopFocus = [how, to];
      setStops(stops);
    }
    // The places routes go round, each with its way out of the list.
    function renderAvoid() {
      var box = routeEl.querySelector(".map-route-avoid"), ul = box.querySelector("ul");
      box.hidden = !avoid.length;
      ul.textContent = "";
      avoid.forEach(function (id) {
        var at = placeOf(id), li = root.createElement("li"), b = root.createElement("button"), x = root.createElement("span");
        b.type = "button";
        b.setAttribute("data-avoid-drop", String(id));
        b.title = "Stop avoiding " + at.name;
        b.setAttribute("aria-label", "Stop avoiding " + at.name + (at.kind ? " " + at.kind : ""));
        b.appendChild(root.createTextNode(at.name));
        if (at.kind) { var sm = root.createElement("small"); sm.textContent = at.kind; b.appendChild(sm); }
        x.setAttribute("aria-hidden", "true");
        x.textContent = "×";
        b.appendChild(x);
        li.appendChild(b);
        ul.appendChild(li);
      });
    }
    // routeCrossed: the avoided systems the route goes through all the
    // same, its own points aside.
    function routeCrossed() {
      if (!avoidOn || !routePath) return [];
      var pts = routePoints();
      return routePath.filter(function (i, at, all) { return avoidOn[i] && pts.indexOf(i) < 0 && all.indexOf(i) === at; });
    }
    function renderRoute() {
      routeEl.hidden = routeFrom < 0 && routeTo < 0;
      el.classList.toggle("map-routing", !routeEl.hidden);
      if (routeEl.hidden) return;
      ["from", "to"].forEach(function (w) {
        var at = w === "from" ? routeFrom : routeTo, box = routeEl.querySelector('[data-route-end="' + w + '"]');
        box.textContent = "";
        if (at >= 0) box.appendChild(sysButton(at));
        var m = root.createElement("button"), end = w === "from" ? "start" : "destination";
        m.type = "button";
        m.className = "map-route-alt";
        m.setAttribute("data-route-find", w);
        m.textContent = at >= 0 ? "Change" : "Pick a " + end;
        if (at >= 0) m.setAttribute("aria-label", "Change the " + end);
        box.appendChild(m);
      });
      renderStops();
      renderAvoid();
      routeEl.querySelectorAll("[data-route-mode]").forEach(function (b) {
        var mk = b.getAttribute("data-route-mode");
        b.setAttribute("aria-checked", mk === routeMode && !routeLock ? "true" : "false");
        b.textContent = modeLabel(mk);
      });
      routeEl.querySelector("[data-route-copy]").disabled = !routePath || !routeSum || routeSum.jumps < 1;
      routeEl.querySelectorAll("[data-route-travel]").forEach(function (b) {
        b.setAttribute("aria-checked", b.getAttribute("data-route-travel") === travel ? "true" : "false");
      });
      routeEl.querySelector(".map-route-jump").hidden = travel !== "jump";
      var nBridges = MINE && MINE.bridges ? MINE.bridges.length : 0, bridgesBox = routeEl.querySelector("[data-route-bridges]");
      bridgesBox.hidden = travel !== "gates" || !nBridges;
      bridgesBox.querySelector("input").checked = bridgesOn;
      bridgesBox.querySelector("[data-route-bridges-n]").textContent = nBridges ? "(" + nBridges + " known)" : "";
      if (travel === "jump") {
        fillJumpControls();
        var rr = jumpRangeNow(), ship = jumpShip();
        routeEl.querySelector("[data-route-range]").textContent = !JUMP ? "Loading jump data…"
          : ship ? ship.n + " jumps " + rr.toFixed(2) + " LY" : "No jump-capable ships in the data.";
      }
      var sum = routeEl.querySelector(".map-route-sum"), warn = routeEl.querySelector(".map-route-warn");
      var list = routeEl.querySelector(".map-route-list");
      var strip = routeEl.querySelector(".map-route-strip");
      warn.textContent = "";
      list.textContent = "";
      sum.textContent = "";
      strip.textContent = "";
      strip.hidden = true;
      routeEl.querySelector(".map-route-steps").hidden = !routePath;
      if (routeFrom < 0 || routeTo < 0) {
        sum.textContent = "Select a system, then “Route " + (routeFrom < 0 ? "from" : "to") + " here”.";
      } else if (!routePath) {
        // With stops, the leg that cannot be made is named.
        var gapTo = S.n[routePoints()[routeGap || 1]], gapFrom = S.n[routePoints()[(routeGap || 1) - 1]];
        var shut = travel === "jump" && JUMP ? noLanding() : -1;
        sum.textContent = travel !== "jump" ? (routeStops.length ? "No stargates join " + gapFrom + " and " + gapTo + "." : "No stargates join these systems.")
          : !JUMP ? "Loading jump data…"
          : shut === routeTo ? "A jump can't land in high-sec, Pochven or Zarzakh: pick a destination in low-sec or null."
          : shut >= 0 ? "A jump can't land in " + S.n[shut] + ": remove that stop, or travel by gates."
          : "No chain of cynos within " + jumpRangeNow().toFixed(2) + " LY reaches " + (routeStops.length ? gapTo : "there") + ": try another ship, or more Jump Drive Calibration.";
      } else {
        var s = routeSum;
        var j = root.createElement("strong");
        j.textContent = s.jumps === 1 ? "1 jump" : s.jumps + " jumps";
        sum.appendChild(j);
        if (routeLegs) {
          // Jump drive: the distance, the longest leg, and the fatigue
          // it comes to (an estimate, by CCP's published rules).
          var total = routeLegs.reduce(function (a, b) { return a + b; }, 0), longest = Math.max.apply(null, routeLegs);
          var ly = root.createElement("span");
          ly.className = "map-route-band";
          ly.textContent = total.toFixed(1) + " LY · longest " + longest.toFixed(2);
          sum.appendChild(ly);
          var pi = jumpPilotInfo(), shipNow = jumpShip(), held = pi.fatigue ? Math.max(0, (pi.fatigue - Date.now() / 1000) / 60) : 0;
          var est = jumpFatigue(routeLegs, shipNow ? shipNow.f : 1, held);
          var fat = root.createElement("li");
          fat.className = "map-route-fatigue";
          fat.textContent = "Fatigue after ≈ " + minutesShort(est.fatigue) + (est.waits >= 1 ? " · waits between jumps ≈ " + minutesShort(est.waits) : "") +
            (held ? " · " + (pi.name || "Pilot") + " holds " + minutesShort(held) + " now" : "") + " (estimate)";
          warn.appendChild(fat);
        } else if (bridgeLegs) {
          var br = root.createElement("span");
          br.className = "map-route-band";
          br.textContent = plural(bridgeLegs, "jump bridge");
          if (bridgeZones.length && bridgeZones.every(function (z) { return z; })) {
            var worst = Math.max.apply(null, bridgeZones.map(function (z) { return z.mult; }));
            br.textContent += worst ? " · up to " + worst + "x cost" : " · free, zone 1";
            br.title = bridgeZones.map(function (z) { return "Zone " + z.zone + (z.mult ? " " + z.mult + "x" : " free"); }).join(", ");
          }
          sum.appendChild(br);
        }
        [[s.high, "high", 10], [s.low, "low", 3], [s.nul, "null", 0]].forEach(function (b) {
          if (!b[0]) return;
          var sp = root.createElement("span");
          sp.className = "map-route-band sec sec-" + b[2];
          sp.textContent = b[0] + " " + b[1];
          sum.appendChild(sp);
        });
        // The route at a glance: one segment a system, in its
        // security color, camps and hot systems marked.
        strip.hidden = false;
        routePath.forEach(function (i, at) {
          if (!at) return;
          var seg = root.createElement("span");
          seg.className = "sec-" + G.tier[i] + (LY && LY.campOf[i] >= 0 ? " camp" : LY && threatLevel(LY.threat[i]) >= 2 ? " hot" : "");
          seg.title = S.n[i] + " " + secText(S.s[i]);
          strip.appendChild(seg);
        });
        if (routeLock) {
          var own = root.createElement("li");
          own.className = "map-route-chosen";
          own.appendChild(root.createTextNode("You picked the cynos on this route. "));
          var back = root.createElement("button");
          back.type = "button";
          back.className = "map-route-alt";
          back.setAttribute("data-route-unlock", "");
          back.textContent = "Use the planned route";
          own.appendChild(back);
          warn.appendChild(own);
        }
        var crossed = routeCrossed();
        if (crossed.length) {
          var cl = root.createElement("li");
          cl.className = "map-route-crossed";
          cl.appendChild(root.createTextNode("Goes through "));
          if (crossed.length > 3) cl.appendChild(root.createTextNode(crossed.length + " systems"));
          else crossed.forEach(function (i, n) {
            if (n) cl.appendChild(root.createTextNode(n === crossed.length - 1 ? " and " : ", "));
            cl.appendChild(sysButton(i));
          });
          cl.appendChild(root.createTextNode(routeLock ? " you avoid." : " you avoid: there is no other way."));
          warn.appendChild(cl);
        }
        s.camps.forEach(function (i) {
          var c = LY.camps[LY.campOf[i]], li = root.createElement("li");
          li.className = "map-route-camp";
          li.appendChild(root.createTextNode("Gate camp in "));
          li.appendChild(sysButton(i));
          li.appendChild(root.createTextNode(" · " + c.n + " kills" + (c.group ? " by " + c.group : "")));
          warn.appendChild(li);
        });
        s.reported.slice(0, 4).forEach(function (i) {
          var last = IN.bySys[i][0], li = root.createElement("li");
          li.className = "map-route-intel";
          li.appendChild(root.createTextNode((last.n ? last.n + " hostiles" : "Hostiles") + " reported in "));
          li.appendChild(sysButton(i));
          li.appendChild(root.createTextNode(" · " + agoShort(last.at - intelSkew)));
          warn.appendChild(li);
        });
        s.hot.slice(0, 3).forEach(function (i) {
          if (LY.campOf[i] >= 0) return;
          var li = root.createElement("li");
          li.appendChild(root.createTextNode(THREAT_LEVELS[threatLevel(LY.threat[i])].name + " threat in "));
          li.appendChild(sysButton(i));
          warn.appendChild(li);
        });
        var own = pointsAt(routePath, routePoints()) || [];
        routePath.forEach(function (i, at) {
          var li = root.createElement("li"), stopN = own.indexOf(at);
          li.appendChild(sysButton(i));
          if (stopN > 0 && stopN < own.length - 1) {
            var sn = root.createElement("span");
            sn.className = "map-route-leg";
            sn.textContent = " stop " + stopN;
            li.appendChild(sn);
          }
          if (routeLegs && at > 0) {
            var legLY = root.createElement("span");
            legLY.className = "map-route-leg";
            legLY.textContent = " " + routeLegs[at - 1].toFixed(2) + " LY";
            li.appendChild(legLY);
          } else if (at > 0 && G.adj[routePath[at - 1]].indexOf(i) < 0) {
            var via = root.createElement("span");
            via.className = "map-route-leg";
            via.textContent = " bridge";
            li.appendChild(via);
          }
          if (LY && LY.campOf[i] >= 0) li.className = "camp";
          else if (LY && threatLevel(LY.threat[i]) >= 2) li.className = "hot";
          // The cyno systems that could stand in for this stop.
          var alts = routeSwaps && at > 0 && at < routePath.length - 1 ? routeSwaps[at - 1] : null;
          if (alts && alts.length) {
            var box = root.createElement("span");
            box.className = "map-route-alts";
            box.appendChild(root.createTextNode("or "));
            alts.forEach(function (c, n) {
              if (n) box.appendChild(root.createTextNode(", "));
              var ab = root.createElement("button");
              ab.type = "button";
              ab.className = "map-route-alt";
              ab.setAttribute("data-route-alt", String(c));
              ab.setAttribute("data-route-at", String(at));
              ab.title = "Jump through " + S.n[c] + " instead";
              ab.appendChild(secBadge(c));
              ab.appendChild(root.createTextNode(" " + S.n[c]));
              box.appendChild(ab);
            });
            li.appendChild(box);
          }
          list.appendChild(li);
        });
        list.classList.toggle("map-route-list-alts", !!routeSwaps);
        // A jump route's stops, and what could stand in for them, show
        // unless the pilot has folded them away.
        if (routeSwaps && !stepsTouched) routeEl.querySelector(".map-route-steps").open = true;
      }
      var acts = routeEl.querySelector(".map-route-actions");
      acts.hidden = !signedIn;
      acts.querySelectorAll("[data-route-send]").forEach(function (b) {
        b.disabled = sending || !canSend || (b.getAttribute("data-route-send") === "route" ? !routePath || routeSum.jumps < 1 : routeTo < 0);
        // The autopilot follows gates: a cyno route is not one.
        if (b.getAttribute("data-route-send") === "route") b.hidden = travel === "jump";
      });
      var note = routeEl.querySelector(".map-route-note");
      if (!note.textContent) {
        // Outside the site there is no signing in from here.
        note.textContent = el.hasAttribute("data-map-home") ? "" : !signedIn ? "Sign in to send routes to your game client."
          : !canSend ? "To send routes to your game client, sign in again and allow EveSynapse to set autopilot waypoints." : "";
      }
    }
    // The game takes a route of up to SEND_MAX systems, one waypoint a
    // jump; a longer trip sends its stops and lets the game fill in.
    var SEND_MAX = 100;
    function sendRoute(kind) {
      if (sending || routeTo < 0) return;
      var go = kind === "dest" ? [routeTo] : (routePath || []).slice(1);
      if (go.length > SEND_MAX) { kind = "stops"; go = routeStops.concat(routeTo); }
      sendSystems(kind, go, routeNote);
    }
    // sendSystems hands systems to the game's autopilot; say shows how
    // it went.
    function sendSystems(kind, go, say) {
      var systems = go.map(function (i) { return S.id[i]; });
      if (sending || !systems.length) return;
      sending = true;
      say(kind === "dest" ? "Setting your destination…" : "Sending " + systems.length + " waypoints…");
      renderRoute();
      fetch("/map/route", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json", "X-Requested-With": "XMLHttpRequest" },
        body: JSON.stringify({ mode: kind, systems: systems })
      }).then(function (r) {
        return r.json().catch(function () { return { ok: false, message: "The server did not answer. Try again." }; });
      }).then(function (res) {
        say(res.message || (res.ok ? "Sent." : "That did not go through."));
      }).catch(function () {
        say("The server could not be reached. Try again.");
      }).then(function () {
        sending = false;
        if (el.isConnected) renderRoute();
      });
    }

    // drawRoute: the path as a lit line, in screen space, under the
    // systems; in a tactical view the legs that leave the region run
    // out along their stubs.
    function drawRoute(k, ox, oy) {
      if (!routePath || routePath.length < 2) return;
      ctx.beginPath();
      for (var m = 1; m < routePath.length; m++) {
        var a = routePath[m - 1], b = routePath[m], pa, pb;
        if (mode === "universe") { pa = [wx(a), wy(a)]; pb = [wx(b), wy(b)]; }
        else {
          var ina = S.r[a] === region, inb = S.r[b] === region;
          if (!ina && !inb) continue;
          pa = ina ? [wx(a), wy(a)] : ghost(b, a);
          pb = inb ? [wx(b), wy(b)] : ghost(a, b);
        }
        ctx.moveTo(pa[0] * k + ox, pa[1] * k + oy);
        ctx.lineTo(pb[0] * k + ox, pb[1] * k + oy);
      }
      ctx.lineCap = "round";
      ctx.lineJoin = "round";
      ctx.lineWidth = mode === "universe" ? 5 : 7;
      ctx.strokeStyle = colors.routeHalo;
      ctx.stroke();
      ctx.lineWidth = mode === "universe" ? 2.2 : 3;
      ctx.strokeStyle = colors.route;
      // A jump leg is no gate: drawn dashed, cyno to cyno.
      if (routeLegs) ctx.setLineDash([9, 6]);
      ctx.stroke();
      ctx.setLineDash([]);
    }
    function drawRouteEnds(k, ox, oy, r) {
      [routeFrom, routeTo].forEach(function (s, idx) {
        if (s < 0 || (mode !== "universe" && S.r[s] !== region)) return;
        var x = wx(s) * k + ox, y = wy(s) * k + oy;
        ctx.beginPath();
        ctx.arc(x, y, r + (idx ? 6 : 5), 0, Math.PI * 2);
        ctx.lineWidth = idx ? 2.5 : 1.5;
        ctx.strokeStyle = colors.route;
        ctx.stroke();
      });
      if (!routeStops.length) return;
      // Each stop wears its number, up and left of its dot.
      ctx.save();
      ctx.font = "700 11px " + font;
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      routeStops.forEach(function (s, n) {
        if (mode !== "universe" && S.r[s] !== region) return;
        var x = wx(s) * k + ox, y = wy(s) * k + oy, bx = x - r - 7, by = y - r - 7;
        ctx.beginPath();
        ctx.arc(x, y, r + 4, 0, Math.PI * 2);
        ctx.lineWidth = 1.5;
        ctx.strokeStyle = colors.route;
        ctx.stroke();
        ctx.beginPath();
        ctx.arc(bx, by, 8, 0, Math.PI * 2);
        ctx.fillStyle = colors.route;
        ctx.fill();
        ctx.fillStyle = "#140a04";
        ctx.fillText(String(n + 1), bx, by + 0.5);
      });
      ctx.restore();
    }
    // With a route open, the systems it goes around are crossed out:
    // one avoided by itself clearly, a whole constellation's or
    // region's faintly and only once the view is close enough to tell
    // them apart.
    function drawAvoided(k, ox, oy, r) {
      if (!avoidOn || (routeFrom < 0 && routeTo < 0)) return;
      var close = mode !== "universe" || closeness() >= 2.5, one = newPath(), area = newPath();
      for (var i = 0; i < G.n; i++) {
        if (!avoidOn[i] || (mode !== "universe" && S.r[i] !== region)) continue;
        var own = avoid.indexOf(S.id[i]) >= 0, path = own ? one : area, d = own ? r + 2 : r;
        if (!own && !close) continue;
        var x = wx(i) * k + ox, y = wy(i) * k + oy;
        if (x < -9 || y < -9 || x > cw + 9 || y > ch + 9) continue;
        path.moveTo(x - d, y - d); path.lineTo(x + d, y + d);
        path.moveTo(x + d, y - d); path.lineTo(x - d, y + d);
      }
      ctx.save();
      ctx.lineCap = "round";
      ctx.strokeStyle = colors.camp;
      ctx.lineWidth = 1.75;
      ctx.stroke(one);
      ctx.lineWidth = 1;
      ctx.globalAlpha = 0.55;
      ctx.stroke(area);
      ctx.restore();
    }

    // --- The menu on a system or a region name ---
    // Right-click, a long press, or M for the selected system; the
    // system card opens its avoid part. menuEl is a plain ARIA menu in
    // the stage: arrows move, Enter picks, Esc or a press elsewhere
    // closes, and the focus goes back to where it was.
    var menuEl = el.querySelector(".map-menu"), menuBack = null;
    // x, y are stage pixels; from is the button that opened it, if one
    // did. only "avoid" shows that part alone.
    function openMenu(at, x, y, from, only, byKey) {
      if (!menuEl) return;
      closeMenu();
      var i = at.s === undefined ? -1 : at.s, c = i >= 0 ? S.c[i] : -1, ri = i >= 0 ? S.r[i] : at.r;
      var name = i >= 0 ? S.n[i] : P.regions[ri].name, group = null;
      menuEl.textContent = "";
      menuEl.setAttribute("aria-label", name);
      var head = root.createElement("p");
      head.className = "map-menu-head";
      if (i >= 0) { head.appendChild(secBadge(i)); head.appendChild(root.createTextNode(" ")); }
      head.appendChild(root.createTextNode(name));
      menuEl.appendChild(head);
      function part() {
        group = root.createElement("div");
        group.setAttribute("role", "group");
        menuEl.appendChild(group);
      }
      function item(text, fn, href) {
        var b = root.createElement(href ? "a" : "button");
        if (href) b.href = href; else b.type = "button";
        b.setAttribute("role", "menuitem");
        b.tabIndex = -1;
        b.textContent = text;
        b.addEventListener("click", function (e) {
          e.stopPropagation();
          closeMenu(true);
          if (fn) fn();
        });
        group.appendChild(b);
      }
      function avoidItem(id, what) {
        var on = avoid.indexOf(id) >= 0;
        item((on ? "Stop avoiding " : "Avoid ") + what, function () { setAvoid(id, !on); });
      }
      if (i >= 0 && only !== "avoid") {
        part();
        if (i !== routeFrom) item("Route from here", function () { setRouteEnd("from", i); });
        if (i !== routeTo) item("Route to here", function () { setRouteEnd("to", i); });
        if (canStop(i)) item("Add as a stop", function () { addStop(i); });
        if (routeStops.indexOf(i) >= 0) item("Remove this stop", function () { dropStop(i); });
        if (canSend) item("Set autopilot destination", function () { sendSystems("dest", [i], hint); });
      }
      part();
      if (i >= 0) avoidItem(S.id[i], name);
      if (c >= 0) avoidItem(P.cons[c].id, P.cons[c].name + " constellation");
      avoidItem(P.regions[ri].id, P.regions[ri].name + " region");
      if (only !== "avoid") {
        part();
        if (mode === "universe" || S.r[i] !== region) item("Tactical view", function () { if (i >= 0) { sel = i; cardWaits = false; } enterRegion(ri, i); });
        if (i >= 0) item("System page", null, "/system/?system=" + S.id[i]);
      }
      menuBack = from || root.activeElement;
      menuEl.hidden = false;
      // Beside the point, turned back in where it would leave the stage
      // or the part of it on screen; over its button when that is low.
      var box = stage.getBoundingClientRect(), bar = root.querySelector(".phone-bar");
      var barTop = bar && bar.offsetHeight ? bar.getBoundingClientRect().top : window.innerHeight;
      var low = Math.min(ch, barTop - box.top) - 6;
      menuEl.style.maxHeight = Math.max(160, low - 6) + "px";
      var w = menuEl.offsetWidth, h = menuEl.offsetHeight;
      if (x + w > cw - 6) x = Math.max(6, from ? cw - 6 - w : x - w);
      if (y + h > low) y = Math.max(6, from ? y - h - from.offsetHeight - 8 : low - h);
      menuEl.style.transform = "translate(" + Math.round(x) + "px," + Math.round(y) + "px)";
      showTip(-1);
      (byKey && menuEl.querySelector('[role="menuitem"]') || menuEl).focus({ preventScroll: true });
    }
    function closeMenu(refocus) {
      if (!menuEl || menuEl.hidden) return false;
      menuEl.hidden = true;
      if (refocus && menuBack && menuBack.isConnected) menuBack.focus({ preventScroll: true });
      menuBack = null;
      return true;
    }
    function onMenuKey(e) {
      var all = [].slice.call(menuEl.querySelectorAll('[role="menuitem"]')), at = all.indexOf(root.activeElement), to = -1;
      if (e.key === "ArrowDown") to = (at + 1) % all.length;
      else if (e.key === "ArrowUp") to = (at < 0 ? all.length : at + all.length) - 1;
      else if (e.key === "Home") to = 0;
      else if (e.key === "End") to = all.length - 1;
      else if (e.key === "Escape") closeMenu(true);
      else if (e.key === "Tab") { closeMenu(true); return; }
      else { e.stopPropagation(); return; }
      if (to >= 0) all[to % all.length].focus({ preventScroll: true });
      e.preventDefault();
      e.stopPropagation();
    }
    // What a menu at these canvas pixels would be for: a system, one of
    // a tactical view's neighbours, or a region by its name.
    function menuTarget(px, py) {
      var s = pick(px, py);
      if (s < 0) s = pickGhost(px, py);
      if (s >= 0) return { s: s };
      var r = mode === "universe" ? pickRegionLabel(px, py) : -1;
      return r >= 0 ? { r: r } : null;
    }
    function menuAtPoint(px, py) {
      var at = compact ? null : menuTarget(px, py);
      if (at) openMenu(at, px + 2, py + 2);
      return !!at;
    }
    function menuAtSelected() {
      if (compact || sel < 0) return false;
      var x = (wx(sel) - cam.x) * cam.k + cw / 2, y = (wy(sel) - cam.y) * cam.k + ch / 2;
      openMenu({ s: sel }, Math.min(Math.max(6, x + 10), cw - 6), Math.min(Math.max(6, y + 10), ch - 6), null, "", true);
      return true;
    }

    // --- Intel channels ---
    // A signed-in reader's channels feed an overlay drawn over any
    // layer: every system with a report in the last 30 minutes wears
    // a cold ring (green for a clear), fading as the report ages. The
    // overlay polls every 20 seconds while the page is in view; the
    // card lists a system's latest reports and, where the reader may
    // post, reports straight from the map. Routes price fresh
    // hostiles (joinIntel).
    var IN = null, intelOn = true, intelTimer = 0, intelSkew = 0, intelKey = "";
    var intelBtn = el.querySelector("[data-map-intel]");
    var reportForm = card.querySelector("[data-map-report]");
    try { intelOn = localStorage.getItem("evesynapse-map-intel") !== "0"; } catch (e) { /* private mode */ }
    function intelNow() { return Date.now() / 1000 + intelSkew; }
    function fetchIntel(always) {
      if (!signedIn || (!always && document.visibilityState === "hidden")) return;
      fetch(el.getAttribute("data-map-reports") || "/map/intel.json", { credentials: "same-origin" }).then(function (r) {
        return r.ok ? r.json() : null;
      }).then(function (D) {
        if (!D || !el.isConnected) return;
        if (D.now) intelSkew = D.now - Date.now() / 1000;
        IN = joinIntel(G, D, intelNow());
        intelSync();
      }).catch(function () { /* the map stands without intel */ });
    }
    // A page that has the reports itself (Axon's map window) hands
    // them over, in /map/intel.json's shape: evesynapse:map-intel.
    el.addEventListener("evesynapse:map-intel", function (e) {
      IN = joinIntel(G, e.detail || {}, intelNow());
      intelSync();
    });
    function intelSync() {
      if (intelBtn) {
        intelBtn.hidden = !IN || !IN.channels.length;
        intelBtn.setAttribute("aria-pressed", intelOn ? "true" : "false");
        var n = intelBtn.querySelector("[data-map-intel-n]");
        if (n) n.textContent = IN && IN.hostile ? String(IN.hostile) : "";
      }
      if (routeFrom >= 0 && routeTo >= 0) replan();
      else { updateCard(); schedule(); }
    }
    function intelList(i) {
      if (!IN || !intelOn || !IN.bySys[i]) return [];
      var now = intelNow();
      return IN.bySys[i].filter(function (r) { return intelFresh(r.at, now) > 0; });
    }
    function intelSaid(r) { return r.said ? r.said : r.clear ? "Clear" : r.calm ? "Friendly" : r.n ? plural(r.n, "hostile") : "Hostiles"; }
    function intelRows(i, max) {
      return intelList(i).slice(0, max).map(function (r) {
        return [IN.names[r.ch] || "Intel", intelSaid(r) + (r.text ? " · " + r.text : "") + " · " + agoShort(r.at - intelSkew), r.href || "/intel/channels/" + r.ch + "/"];
      });
    }
    function intelRGBA(c, a) { return "rgba(" + c[0] + "," + c[1] + "," + c[2] + "," + a.toFixed(3) + ")"; }
    function drawIntel(k, ox, oy, r) {
      if (!IN || !intelOn) return;
      var now = intelNow();
      IN.systems.forEach(function (i) {
        if (mode !== "universe" && S.r[i] !== region) return;
        var last = IN.bySys[i][0], f = intelFresh(last.at, now);
        if (f <= 0) return;
        var x = wx(i) * k + ox, y = wy(i) * k + oy;
        if (x < -40 || y < -40 || x > cw + 40 || y > ch + 40) return;
        var calm = last.clear || last.calm;
        var c = calm ? colors.intelClear : colors.intel;
        var rr = r + 6 + (calm ? 0 : Math.min(8, Math.log(1 + (last.n || 1)) * 3));
        ctx.beginPath();
        ctx.arc(x, y, rr, 0, Math.PI * 2);
        ctx.lineWidth = 2.2;
        ctx.strokeStyle = intelRGBA(c, 0.35 + 0.65 * f);
        ctx.stroke();
        if (!calm) {
          ctx.beginPath();
          ctx.arc(x, y, rr + 4, 0, Math.PI * 2);
          ctx.lineWidth = 1;
          ctx.strokeStyle = intelRGBA(c, 0.3 * f);
          ctx.stroke();
        }
      });
    }
    // --- Pings (the intel dashboard) ---
    // A report's system gets a ping when the report arrives: one
    // plain echo, five softer pulses, then a slow faint breath
    // while the report is recent (pingRing). It goes quiet when the
    // report is viewed or stops being recent. The dashboard sends
    // evesynapse:map-ping {system, id, at, recent, fresh} and
    // evesynapse:map-viewed {id} to this element. The other way, the
    // map says evesynapse:map-select {system} when the reader picks a
    // system on it (0 when they let go of it).
    var pings = [], pingTimer = 0;
    var reduceMotion = !!(window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches);
    function drawPings(k, ox, oy, r) {
      clearTimeout(pingTimer);
      if (!pings.length) return;
      var now = Date.now(), live = false, fast = false;
      pings = pings.filter(function (p) { return !p.viewed && now / 1000 - p.at < p.recent; });
      pings.forEach(function (p) {
        live = true;
        if (now - p.t0 < PING_SETTLE_MS) fast = true;
        if (mode !== "universe" && S.r[p.i] !== region) return;
        var x = wx(p.i) * k + ox, y = wy(p.i) * k + oy;
        if (x < -60 || y < -60 || x > cw + 60 || y > ch + 60) return;
        var g = pingRing(now - p.t0, reduceMotion);
        ctx.beginPath();
        ctx.arc(x, y, r + 2 + g.size * g.grow, 0, Math.PI * 2);
        ctx.lineWidth = 2;
        ctx.strokeStyle = intelRGBA(colors.intel, g.alpha);
        ctx.stroke();
        ctx.beginPath();
        ctx.arc(x, y, r + 1.5, 0, Math.PI * 2);
        ctx.fillStyle = intelRGBA(colors.intel, 0.9);
        ctx.fill();
      });
      // The plain echo and the pulses run at frame rate; the slow
      // breath needs far fewer frames.
      if (live && !reduceMotion) pingTimer = setTimeout(schedule, fast ? 16 : 80);
    }
    el.addEventListener("evesynapse:map-ping", function (e) {
      var d = e.detail || {}, i = G.byID[+d.system];
      if (i === undefined) return;
      pings = pings.filter(function (p) { return p.id !== d.id; });
      // A ping for a report already on the page when it loaded
      // starts at the slow breath: only an arrival echoes.
      var now = Date.now();
      pings.push({ i: i, id: d.id, at: +d.at || now / 1000, recent: +d.recent || 1800,
        t0: d.fresh === false ? now - PING_SETTLE_MS : now, viewed: false });
      schedule();
    });
    el.addEventListener("evesynapse:map-viewed", function (e) {
      var id = e.detail && e.detail.id;
      pings.forEach(function (p) { if (p.id === id) p.viewed = true; });
      schedule();
    });
    // The dashboard's open thread: its system, with its region
    // around it. A focus that arrives before the map's first fit
    // waits for it: the fit would put the camera back on New Eden.
    // With card false the map moves there and the card waits until the
    // reader picks a system.
    var pendingFocus = -1;
    function focusOn(i) {
      sel = i;
      enterRegion(S.r[i], i);
      updateCard();
      schedule();
    }
    el.addEventListener("evesynapse:map-focus", function (e) {
      var i = G.byID[+((e.detail || {}).system)];
      if (i === undefined) return;
      cardWaits = (e.detail || {}).card === false;
      if (!fitted) { pendingFocus = i; return; }
      focusOn(i);
    });
    // Every thread on the dashboard marks its system, recent or
    // not: a steady ring, where pings are the news. The dashboard
    // sends the whole set (evesynapse:map-marks {systems: [id]}).
    var marks = [];
    el.addEventListener("evesynapse:map-marks", function (e) {
      marks = [];
      ((e.detail || {}).systems || []).forEach(function (id) {
        var i = G.byID[+id];
        if (i !== undefined && marks.indexOf(i) < 0) marks.push(i);
      });
      schedule();
    });
    function drawMarks(k, ox, oy, r) {
      marks.forEach(function (i) {
        if (mode !== "universe" && S.r[i] !== region) return;
        var x = wx(i) * k + ox, y = wy(i) * k + oy;
        if (x < -40 || y < -40 || x > cw + 40 || y > ch + 40) return;
        ctx.beginPath();
        ctx.arc(x, y, r + 4, 0, Math.PI * 2);
        ctx.lineWidth = 1.6;
        ctx.strokeStyle = intelRGBA(colors.intel, i === sel ? 0.95 : 0.55);
        ctx.stroke();
      });
    }

    // A report's count and age beside its system, once the view is
    // close enough to read it.
    function intelLabels(k, ox, oy, label, inPlaceFirst) {
      if (!IN || !intelOn || (mode === "universe" && closeness() < 2)) return;
      var now = intelNow(), r = radius();
      inPlaceFirst(IN.systems, function (i) { return "N" + i; }, function (i) {
        if (mode !== "universe" && S.r[i] !== region) return;
        var last = IN.bySys[i][0], f = intelFresh(last.at, now);
        if (f <= 0) return;
        var m = Math.max(1, Math.round((now - last.at) / 60)) + "m";
        var text = last.clear ? "clear · " + m : last.calm ? "friendly · " + m : last.said ? last.said + " · " + m : (last.n ? last.n + " · " : "") + m;
        label(text, wx(i) * k + ox, wy(i) * k + oy - r - 25, 13, intelRGBA(last.clear || last.calm ? colors.intelClear : colors.intel, 1), "700", false, "N" + i);
      });
    }
    // The card's quick report: the channels the reader may post to,
    // the last one used chosen.
    function cardReport(i) {
      if (!reportForm) return;
      var posts = IN ? IN.channels.filter(function (c) { return c.post; }) : [];
      reportForm.hidden = !posts.length;
      if (!posts.length) return;
      var key = posts.map(function (c) { return c.id + ":" + c.name; }).join("|");
      var select = reportForm.querySelector("select");
      if (key !== intelKey) {
        intelKey = key;
        var want = "";
        try { want = localStorage.getItem("evesynapse-map-report-channel") || ""; } catch (e) { /* private mode */ }
        select.textContent = "";
        posts.forEach(function (c) {
          var o = root.createElement("option");
          o.value = String(c.id);
          o.textContent = c.name;
          if (String(c.id) === want) o.selected = true;
          select.appendChild(o);
        });
      }
      select.closest(".map-card-intel-ch").hidden = posts.length < 2;
      reportForm.setAttribute("data-sys", String(S.id[i]));
    }
    function onReport(e) {
      e.preventDefault();
      var f = reportForm, kind = e.submitter && e.submitter.value === "clear" ? "clear" : "hostile";
      var chID = f.querySelector("select").value, msg = f.querySelector(".map-card-intel-msg");
      var body = new URLSearchParams();
      body.set("system_id", f.getAttribute("data-sys"));
      body.set("text", f.elements.text.value);
      body.set("hostiles", f.elements.hostiles.value);
      if (kind === "clear") body.set("clear", "1");
      try { localStorage.setItem("evesynapse-map-report-channel", chID); } catch (err) { /* private mode */ }
      msg.textContent = "Reporting…";
      fetch("/intel/channels/" + encodeURIComponent(chID) + "/report", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/x-www-form-urlencoded", "X-Requested-With": "XMLHttpRequest" },
        body: body.toString()
      }).then(function (r) { return r.json(); }).then(function (res) {
        msg.textContent = res.message || "";
        if (res.ok) { f.elements.text.value = ""; f.elements.hostiles.value = ""; fetchIntel(); }
      }).catch(function () { msg.textContent = "That did not go through. Try again."; });
    }
    if (reportForm) reportForm.addEventListener("submit", onReport);

    // --- Your data (map_mine.go) ---
    // The Data menu turns on layers of the reader's own data. Pins
    // (pilots, fleet, clones, market, industry, structures, posted)
    // draw over everything and combine freely. Heat layers (assets,
    // PvP, mining) color the systems themselves, so one at a time, and
    // while one is on the layer picker's colorings stand down: the
    // menu greys out the other heats, the picker greys out its chips.
    var DATA_ALL = ["pilots", "fleet", "clones", "assets", "market", "industry", "structures", "pvp", "mining", "posted", "watched"];
    var DATA_HEAT = {
      assets: { title: "Your assets, estimated ISK", isk: true },
      pvp: { title: "Your kills and losses, 30 days" },
      mining: { title: "Your mining, 30 days, units" }
    };
    var DATA_KEY = "evesynapse-map-data";
    var dataOn = {}, MINE = null, mineTimer = 0;
    var dataBtn = el.querySelector("[data-map-data]"), dataMenu = el.querySelector(".map-mine .map-data-menu");
    var viewBtn = el.querySelector("[data-map-view]"), viewMenu = el.querySelector(".map-view-menu");
    (function () {
      var want = startQuery.get("data");
      if (want === null) { try { want = localStorage.getItem(DATA_KEY) || ""; } catch (e) { want = ""; } }
      want.split(",").forEach(function (k) { if (DATA_ALL.indexOf(k) >= 0) dataOn[k] = true; });
      // One heat at most, whatever was stored.
      var heat = "";
      DATA_ALL.forEach(function (k) { if (DATA_HEAT[k] && dataOn[k]) { if (heat) delete dataOn[k]; else heat = k; } });
      if (!signedIn) dataOn = {};
    })();
    function dataHeat() {
      for (var k in DATA_HEAT) if (dataOn[k]) return k;
      return "";
    }
    function dataAny() { for (var k in dataOn) if (dataOn[k]) return true; return false; }

    function untilShort(unix) {
      var s = unix - Date.now() / 1000;
      if (s <= 0) return "now";
      if (s < 3600) return Math.ceil(s / 60) + " min";
      if (s < 172800) return Math.round(s / 3600) + " h";
      return Math.round(s / 86400) + " d";
    }

    // joinMine indexes /map/mine.json by system index.
    function joinMine(D) {
      var M = { pilots: {}, fleet: {}, clones: {}, market: {}, industry: {}, structures: {}, posted: {}, watched: {}, heat: {}, max: {}, fleets: D.fleets || [], jumpers: D.jumpers || [], bridges: D.bridges || [] };
      function at(map, sys) {
        var i = G.byID[sys];
        if (i === undefined) return null;
        return map[i] || (map[i] = []);
      }
      function one(map, sys, v) { var i = G.byID[sys]; if (i !== undefined) map[i] = v; }
      (D.pilots || []).forEach(function (p) { var a = at(M.pilots, p.sys); if (a) a.push(p); });
      M.fleets.forEach(function (f) {
        (f.members || []).forEach(function (m) { var a = at(M.fleet, m.sys); if (a) a.push(m); });
      });
      (D.clones || []).forEach(function (c) { var a = at(M.clones, c.sys); if (a) a.push(c); });
      (D.market || []).forEach(function (m) { one(M.market, m.sys, m); });
      (D.industry || []).forEach(function (m) { one(M.industry, m.sys, m); });
      (D.structures || []).forEach(function (s) { var a = at(M.structures, s.sys); if (a) a.push(s); });
      (D.posted || []).forEach(function (p) { one(M.posted, p.sys, p); });
      (D.watched || []).forEach(function (w) { var a = at(M.watched, w.sys); if (a) a.push(w); });
      ["assets", "pvp", "mining"].forEach(function (k) {
        var vals = new Float64Array(G.n), rows = {}, top = 0;
        (D[k] || []).forEach(function (h) {
          var i = G.byID[h.sys];
          if (i === undefined) return;
          vals[i] = h.v;
          rows[i] = h;
          if (h.v > top) top = h.v;
        });
        M.heat[k] = { vals: vals, rows: rows };
        M.max[k] = top || 1;
      });
      return M;
    }
    function fetchMine(fresh) {
      // Wanted by the data layers on, by an open route (its jump
      // bridges, its pilots' jump skills), or by the Zones layer (the
      // alliance's bridges over the bands).
      if (!signedIn || (!dataAny() && routeFrom < 0 && routeTo < 0 && layer !== "zones") || mineLoading) return;
      mineLoading = true;
      fetch("/map/mine.json" + (fresh ? "?fresh=1" : ""), { credentials: "same-origin" }).then(function (r) {
        return r.ok ? r.json() : null;
      }).then(function (D) {
        mineLoading = false;
        if (!D || !el.isConnected) return;
        MINE = joinMine(D);
        syncDataMenu();
        renderLegend();
        // Bridges and pilots may change the route.
        if (routeFrom >= 0 && routeTo >= 0) replan(); else updateCard();
        schedule();
      }).catch(function () { mineLoading = false; });
    }
    var mineLoading = false;

    function minutesShort(min) {
      min = Math.round(min);
      if (min < 60) return min + " min";
      return Math.floor(min / 60) + " h " + ("0" + (min % 60)).slice(-2) + " min";
    }
    // In jump mode, the systems a jump from the start can reach are
    // ringed, over whatever layer is showing.
    function drawJumpRange(k, ox, oy, r) {
      if (travel !== "jump" || !JUMP || routeFrom < 0) return;
      var R = jumpRangeNow();
      if (!(R > 0)) return;
      if (V3) { draw3DRange(k, ox, oy, r); return; }
      ctx.beginPath();
      jumpNeighbours(JUMP, routeFrom, R).forEach(function (i) {
        if (mode !== "universe" && S.r[i] !== region) return;
        var x = wx(i) * k + ox, y = wy(i) * k + oy;
        if (x < -20 || y < -20 || x > cw + 20 || y > ch + 20) return;
        ctx.moveTo(x + r + 3, y);
        ctx.arc(x, y, r + 3, 0, Math.PI * 2);
      });
      ctx.lineWidth = 1.2;
      ctx.strokeStyle = colors.route;
      ctx.globalAlpha = 0.55;
      ctx.stroke();
      ctx.globalAlpha = 1;
    }

    function dataRGBA(name, a) {
      var c = colors.data[name];
      return "rgba(" + c[0] + "," + c[1] + "," + c[2] + "," + a + ")";
    }
    // drawData: the pins, each kind its own shape and place around
    // the system so several read at once. Every pin is drawn solid
    // over a dark outline, and the map under the pins fades a little
    // while any are on, so they stay readable over any layer and
    // over each other.
    function drawData(k, ox, oy, r) {
      if (!MINE) return;
      var pins = false;
      for (var name in dataOn) if (dataOn[name] && !DATA_HEAT[name]) pins = true;
      if (!pins) return;
      ctx.fillStyle = colors.halo;
      ctx.globalAlpha = 0.25;
      ctx.fillRect(0, 0, cw, ch);
      ctx.globalAlpha = 1;
      function each(name, fn) {
        if (!dataOn[name]) return;
        var map = MINE[name];
        for (var key in map) {
          var i = +key;
          if (mode !== "universe" && S.r[i] !== region) continue;
          var x = wx(i) * k + ox, y = wy(i) * k + oy;
          if (x < -30 || y < -30 || x > cw + 30 || y > ch + 30) continue;
          ctx.globalAlpha = name === "watched" ? 1 : fadeOf(i);
          fn(i, x, y, map[key]);
        }
        ctx.globalAlpha = 1;
      }
      // The current path, outlined and then drawn in its color.
      function stroke(color, w) {
        ctx.lineWidth = w + 2.5;
        ctx.strokeStyle = colors.halo;
        ctx.stroke();
        ctx.lineWidth = w;
        ctx.strokeStyle = color;
        ctx.stroke();
      }
      function fill(color) {
        ctx.lineWidth = 2;
        ctx.strokeStyle = colors.halo;
        ctx.stroke();
        ctx.fillStyle = color;
        ctx.fill();
      }
      each("posted", function (i, x, y) {
        ctx.beginPath();
        ctx.arc(x, y, r + 13, 0, Math.PI * 2);
        ctx.setLineDash([4, 3]);
        stroke(dataRGBA("posted", 1), 1.8);
        ctx.setLineDash([]);
      });
      each("industry", function (i, x, y, v) {
        ctx.beginPath();
        ctx.arc(x, y, r + 9, 0, Math.PI * 2);
        stroke(dataRGBA("industry", 1), v.ready ? 2.8 : 1.8);
      });
      each("clones", function (i, x, y) {
        var s = r + 5;
        ctx.beginPath();
        ctx.rect(x - s, y - s, 2 * s, 2 * s);
        stroke(dataRGBA("clones", 1), 1.8);
      });
      each("fleet", function (i, x, y, list) {
        ctx.beginPath();
        ctx.arc(x, y, r + 3 + Math.min(6, Math.log(1 + list.length) * 2.5), 0, Math.PI * 2);
        ctx.fillStyle = dataRGBA("fleet", 0.35);
        ctx.fill();
        stroke(dataRGBA("fleet", 1), 1.6);
      });
      // A watched hostile: a red crosshair.
      each("watched", function (i, x, y) {
        var s = r + 7;
        ctx.beginPath();
        ctx.arc(x, y, s, 0, Math.PI * 2);
        ctx.moveTo(x - s - 4, y); ctx.lineTo(x - s + 3, y);
        ctx.moveTo(x + s - 3, y); ctx.lineTo(x + s + 4, y);
        ctx.moveTo(x, y - s - 4); ctx.lineTo(x, y - s + 3);
        ctx.moveTo(x, y + s - 3); ctx.lineTo(x, y + s + 4);
        stroke(colors.camp, 2);
      });
      each("market", function (i, x, y) {
        ctx.beginPath();
        ctx.arc(x + r + 5, y - r - 5, 3.6, 0, Math.PI * 2);
        fill(dataRGBA("market", 1));
      });
      each("structures", function (i, x, y, list) {
        var low = list.some(function (s) { return (s.fuel && s.fuel - Date.now() / 1000 < 3 * 86400) || /reinforce|armor|hull/.test(s.state); });
        ctx.beginPath();
        ctx.rect(x - r - 9.5, y - r - 9.5, 7, 7);
        fill(dataRGBA("structures", 1));
        if (low) {
          ctx.beginPath();
          ctx.rect(x - r - 11.5, y - r - 11.5, 11, 11);
          stroke(colors.camp, 1.6);
        }
      });
      each("pilots", function (i, x, y, list) {
        var on = list.some(function (p) { return p.online; }), s = r + 4;
        if (on) {
          ctx.beginPath();
          ctx.arc(x, y, s + 4, 0, Math.PI * 2);
          stroke(dataRGBA("pilots", 0.8), 1.4);
        }
        ctx.beginPath();
        ctx.moveTo(x, y - s); ctx.lineTo(x + s, y); ctx.lineTo(x, y + s); ctx.lineTo(x - s, y); ctx.closePath();
        fill(dataRGBA("pilots", on ? 1 : 0.6));
      });
    }
    // Pilots are named where they are; a fleet's count shows up close.
    function dataLabels(k, ox, oy, label, inPlaceFirst) {
      if (!MINE) return;
      var r = radius(), close = mode !== "universe" || closeness() >= 2.5;
      if (dataOn.pilots) {
        var keys = Object.keys(MINE.pilots).map(Number);
        inPlaceFirst(keys, function (i) { return "D" + i; }, function (i) {
          if (mode !== "universe" && S.r[i] !== region) return;
          var list = MINE.pilots[i], text = list[0].name + (list.length > 1 ? " +" + (list.length - 1) : "");
          label(text, wx(i) * k + ox, wy(i) * k + oy - r - 22, 11, dataRGBA("pilots", 1), "700", false, "D" + i);
        });
      }
      if (dataOn.watched) {
        var wk = Object.keys(MINE.watched).map(Number);
        inPlaceFirst(wk, function (i) { return "W" + i; }, function (i) {
          if (mode !== "universe" && S.r[i] !== region) return;
          var list = MINE.watched[i], text = list[0].name + (list.length > 1 ? " +" + (list.length - 1) : "");
          label(text, wx(i) * k + ox, wy(i) * k + oy + r + 14, 11, colors.camp, "700", false, "W" + i);
        });
      }
      if (dataOn.fleet && close) {
        var fk = Object.keys(MINE.fleet).map(Number);
        inPlaceFirst(fk, function (i) { return "F" + i; }, function (i) {
          if (mode !== "universe" && S.r[i] !== region) return;
          label(MINE.fleet[i].length + " in fleet", wx(i) * k + ox, wy(i) * k + oy + r + 16, 10.5, dataRGBA("fleet", 1), "700", false, "F" + i);
        });
      }
    }
    function drawDataHeat(k, ox, oy, r, list, n, pad) {
      var dk = dataHeat(), H = MINE && MINE.heat[dk];
      ctx.beginPath();
      for (var m = 0; m < n; m++) {
        var i = list ? list[m] : m;
        if (H && H.vals[i] > 0) continue;
        var sx = wx(i) * k + ox, sy = wy(i) * k + oy;
        if (sx < -pad || sy < -pad || sx > cw + pad || sy > ch + pad) continue;
        ctx.moveTo(sx + r * 0.8, sy);
        ctx.arc(sx, sy, r * 0.8, 0, Math.PI * 2);
      }
      ctx.fillStyle = colors.dim;
      ctx.fill();
      if (!H) return;
      // Ranked like the live heat layers, on the same scale.
      var rk = heatRanked("data:" + dk, H.vals, Object.keys(H.rows).map(Number)), gain = +heatGain[dk] || 0;
      drawHeat(k, ox, oy, r, list, rk.order, function (i) { return heatCurve(rk.pct[i], gain); }, null, pad);
    }
    function renderDataLegend(box, dk) {
      box.textContent = "";
      var h = root.createElement("p");
      h.className = "map-layer-title";
      h.textContent = DATA_HEAT[dk].title;
      box.appendChild(h);
      var bar = root.createElement("p");
      bar.className = "map-heat";
      var g = root.createElement("span");
      g.className = "map-heat-bar";
      heatBar(g);
      bar.appendChild(root.createTextNode(DATA_HEAT[dk].isk ? "0 " : "1 "));
      bar.appendChild(g);
      var top = root.createElement("span");
      top.className = "map-heat-top";
      top.textContent = " " + (MINE ? heatTop(dk) : "…");
      bar.appendChild(top);
      box.appendChild(bar);
      var dh = MINE && MINE.heat[dk];
      if (dh) heatNote(box, dk, heatRanked("data:" + dk, dh.vals, Object.keys(dh.rows).map(Number)));
      var sc = root.createElement("label");
      sc.className = "map-layer-ctl map-scale";
      var lo = root.createElement("span");
      lo.textContent = "Biggest";
      var rng = root.createElement("input");
      rng.type = "range";
      rng.min = "-3"; rng.max = "5"; rng.step = "0.5";
      rng.value = String(+heatGain[dk] || 0);
      rng.setAttribute("data-map-gain", "");
      rng.setAttribute("aria-label", "Layer scale");
      var hi = root.createElement("span");
      hi.textContent = "All of it";
      sc.appendChild(lo); sc.appendChild(rng); sc.appendChild(hi);
      box.appendChild(sc);
    }
    // dataRows: what the data layers on say about system i.
    function dataRows(i) {
      if (!MINE) return [];
      var rows = [];
      if (dataOn.pilots && MINE.pilots[i]) {
        rows.push(["Your pilots", MINE.pilots[i].map(function (p) {
          return p.name + (p.ship ? " (" + p.ship + ")" : "") + (p.online ? ", online" : "") + (Date.now() / 1000 - p.at > 3600 ? ", as of " + agoShort(p.at) : "");
        }).join(" · ")]);
      }
      if (dataOn.fleet && MINE.fleet[i]) {
        var fl = MINE.fleet[i];
        rows.push(["Fleet", fl.length + " here: " + fl.slice(0, 6).map(function (m) { return m.name + (m.ship ? " (" + m.ship + ")" : ""); }).join(", ") + (fl.length > 6 ? "…" : "")]);
      }
      if (dataOn.clones && MINE.clones[i]) {
        var cl = MINE.clones[i], homes = cl.filter(function (c) { return c.home; }), jumps = cl.filter(function (c) { return !c.home; });
        var parts = [];
        if (homes.length) parts.push("home of " + homes.map(function (c) { return c.char; }).join(", "));
        if (jumps.length) parts.push(plural(jumps.length, "jump clone") + " (" + jumps.map(function (c) { return c.char; }).join(", ") + ")");
        rows.push(["Clones", parts.join(" · ")]);
      }
      if (dataOn.market && MINE.market[i]) {
        var mk = MINE.market[i], mp = [];
        if (mk.sell) mp.push(mk.sell + " sell · " + window.EveSynapseContent.iskCompact(mk.iskSell));
        if (mk.buy) mp.push(mk.buy + " buy · " + window.EveSynapseContent.iskCompact(mk.iskBuy));
        if (mk.contracts) mp.push(plural(mk.contracts, "contract"));
        rows.push(["Orders", mp.join("; ")]);
      }
      if (dataOn.industry && MINE.industry[i]) {
        var ind = MINE.industry[i], ip = [];
        if (ind.jobs) ip.push(plural(ind.jobs, "job") + (ind.ready ? ", " + ind.ready + " ready" : "") + (ind.next ? " · next " + untilShort(ind.next) : ""));
        if (ind.colonies) ip.push(plural(ind.colonies, "colony").replace("colonys", "colonies"));
        rows.push(["Industry", ip.join("; ")]);
      }
      if (dataOn.structures && MINE.structures[i]) {
        MINE.structures[i].forEach(function (s) {
          rows.push([s.type || "Structure", s.name + " · " + s.state.replace(/_/g, " ") + (s.fuel ? " · fuel " + untilShort(s.fuel) : "") + (s.timer && s.timer > Date.now() / 1000 ? " · timer " + untilShort(s.timer) : "")]);
        });
      }
      var dk = dataHeat(), hr = dk && MINE.heat[dk].rows[i];
      if (hr) {
        if (dk === "assets") rows.push(["Your assets", "≈" + window.EveSynapseContent.iskCompact(hr.v) + " ISK"]);
        if (dk === "pvp") rows.push(["Your PvP, 30 days", plural(hr.a, "kill") + " · " + plural(hr.b, "loss").replace("losss", "losses") + " · " + window.EveSynapseContent.iskCompact(hr.c) + " ISK"]);
        if (dk === "mining") rows.push(["Your mining, 30 days", Math.round(hr.v).toLocaleString() + " units" + (hr.a ? " · " + window.EveSynapseContent.iskCompact(hr.a) + " ISK" : "")]);
      }
      if (dataOn.watched && MINE.watched[i]) {
        rows.push(["Watched", MINE.watched[i].map(function (w) {
          return w.name + (w.note ? " (" + w.note + ")" : "") + " · " + agoShort(w.at);
        }).join(" · ")]);
      }
      if (dataOn.posted && MINE.posted[i]) {
        var po = MINE.posted[i], pp = [];
        if (po.reports) pp.push(plural(po.reports, "report"));
        if (po.scans) pp.push(plural(po.scans, "scan"));
        rows.push(["You posted", pp.join(" · ") + " · " + agoShort(po.last)]);
      }
      return rows;
    }
    function plural(n, w) { return n === 1 ? "1 " + w : n + " " + w + "s"; }

    // The menu: what is on, what would conflict, and the badge.
    function syncDataMenu() {
      if (!dataMenu) return;
      var heat = dataHeat();
      dataMenu.querySelectorAll("input[type=checkbox]").forEach(function (cb) {
        var k = cb.value, lab = cb.closest("label");
        cb.checked = !!dataOn[k];
        var off = !!(DATA_HEAT[k] && heat && heat !== k);
        cb.disabled = off;
        lab.classList.toggle("off", off);
        lab.title = off ? "One heat layer at a time: turn off " + DATA_HEAT[heat].title.toLowerCase() + " first" : "";
      });
      var fleetSmall = dataMenu.querySelector('input[value="fleet"]').closest("label");
      if (MINE && dataOn.fleet) {
        var note = !MINE.fleets.length ? "Not in a fleet" : MINE.fleets.some(function (f) { return f.boss; }) ? "" : "Members show to the fleet boss only";
        fleetSmall.title = note;
      }
      var n = 0;
      for (var k2 in dataOn) if (dataOn[k2]) n++;
      dataBtn.querySelector("[data-map-data-n]").textContent = n ? String(n) : "";
      dataBtn.classList.toggle("on", n > 0);
      // The picker's colorings stand down under a data heat layer.
      el.querySelectorAll("[data-map-layer]").forEach(function (b) {
        var off = !!heat && b.getAttribute("data-map-layer") !== "security";
        b.classList.toggle("off", off);
        b.title = off ? "A data heat layer is on: turn it off in Data to use this layer" : "";
      });
    }
    // The layer a heat layer replaced, put back when the heat goes off.
    var layerBeforeHeat = "";
    function setData(k, on) {
      if (on && DATA_HEAT[k]) {
        var heat = dataHeat();
        if (heat && heat !== k) return;
        if (!heat) layerBeforeHeat = layer;
        if (layer !== "security") setLayer("security", true);
      }
      if (on) dataOn[k] = true; else delete dataOn[k];
      if (!on && DATA_HEAT[k] && layerBeforeHeat) {
        var back = layerBeforeHeat;
        layerBeforeHeat = "";
        if (back !== layer) setLayer(back, true);
      }
      try { localStorage.setItem(DATA_KEY, Object.keys(dataOn).join(",")); } catch (e) { /* private mode */ }
      syncDataMenu();
      renderLegend();
      syncURL();
      clearInterval(mineTimer);
      if (dataAny()) {
        if (!MINE) fetchMine(); else { updateCard(); schedule(); }
        mineTimer = setInterval(function () { if (document.visibilityState === "visible") fetchMine(); }, 60000);
      } else {
        updateCard();
        schedule();
      }
    }
    // The bar's drop-down menus (Data, View): one open at a time.
    // The map box clips what spills past it, so a menu opens toward
    // the side with room (leftward when its button sits at the right
    // end of the bar), and is never taller than the room left below
    // its button; it scrolls instead.
    function toggleMenu(btn, menu, open) {
      if (!menu || !btn) return;
      var show = open === undefined ? menu.hidden : open;
      if (show) {
        if (menu !== dataMenu) toggleDataMenu(false);
        if (menu !== viewMenu) toggleViewMenu(false);
      }
      menu.hidden = !show;
      btn.setAttribute("aria-expanded", show ? "true" : "false");
      if (show) {
        var box = el.getBoundingClientRect();
        menu.style.left = "0";
        menu.style.right = "auto";
        if (menu.getBoundingClientRect().right > box.right - 8) {
          menu.style.left = "auto";
          menu.style.right = "0";
        }
        var room = Math.min(el.getBoundingClientRect().bottom, window.innerHeight) - menu.getBoundingClientRect().top - 8;
        menu.style.maxHeight = Math.max(160, room) + "px";
      }
    }
    function toggleDataMenu(open) { toggleMenu(dataBtn, dataMenu, open); }
    function toggleViewMenu(open) { toggleMenu(viewBtn, viewMenu, open); }
    function onDataOutside(e) {
      if (dataMenu && !dataMenu.hidden && !e.target.closest(".map-mine")) toggleDataMenu(false);
      if (viewMenu && !viewMenu.hidden && !e.target.closest(".map-view")) toggleViewMenu(false);
    }
    // The route panel's pickers: ship, pilot, jump bridges.
    routeEl.addEventListener("change", function (e) {
      var tg = e.target;
      if (tg.hasAttribute("data-route-ship")) {
        jumpShipID = +tg.value;
        try { localStorage.setItem("evesynapse-map-jump-ship", String(jumpShipID)); } catch (err) { /* private mode */ }
      } else if (tg.hasAttribute("data-route-pilot")) {
        jumpPilot = tg.value;
        try { localStorage.setItem("evesynapse-map-jump-pilot", jumpPilot); } catch (err) { /* private mode */ }
      } else if (tg.closest("[data-route-bridges]")) {
        bridgesOn = tg.checked;
      } else {
        return;
      }
      routeNote("");
      replan();
    });
    if (dataMenu) {
      dataMenu.addEventListener("change", function (e) {
        if (e.target.type === "checkbox") setData(e.target.value, e.target.checked);
      });
    }
    if (dataMenu || viewMenu) root.addEventListener("click", onDataOutside);

    // --- Search ---
    var hits = [], hitAt = -1;
    // The route panel's "Pick a start", "Pick a destination", "Add a
    // stop" and "Avoid a place" borrow the find box: the next place
    // found goes into the route (findFor). Stops and places to avoid
    // keep coming until the box is left.
    var findFor = "", findText = findInput ? findInput.placeholder : "";
    function findForRoute(what) {
      findFor = what;
      if (!findInput) return;
      findInput.placeholder = { from: "Find a start", to: "Find a destination", stop: "Find a stop to add", avoid: "Find a region or system to avoid" }[what] || findText;
      if (what) { findInput.value = ""; hits = []; renderHits(); findInput.focus(); }
    }
    function onFindLeave(e) {
      if (findFor && e.relatedTarget && !e.relatedTarget.closest(".map-find")) findForRoute("");
    }
    function onPressElsewhere(e) {
      if (menuEl && !menuEl.contains(e.target)) closeMenu();
      if (findFor && !e.target.closest(".map-find")) findForRoute("");
    }
    function search(q) {
      q = q.trim().toLowerCase();
      hits = [];
      if (q.length < 2) return renderHits();
      var i, pre = [], mid = [];
      for (i = 0; (!findFor || findFor === "avoid") && i < P.regions.length; i++) {
        var rl = G.regionLower[i], p = rl.indexOf(q);
        if (p === 0) pre.push({ r: i }); else if (p > 0) mid.push({ r: i });
      }
      for (i = 0; i < G.n && pre.length + mid.length < 200; i++) {
        var at = G.lower[i].indexOf(q);
        if (at === 0) pre.push({ s: i }); else if (at > 0) mid.push({ s: i });
      }
      hits = pre.concat(mid).slice(0, 8);
      hitAt = hits.length ? 0 : -1;
      renderHits();
    }
    function renderHits() {
      findList.textContent = "";
      findList.hidden = !hits.length;
      findInput.setAttribute("aria-expanded", hits.length ? "true" : "false");
      hits.forEach(function (h, idx) {
        var li = root.createElement("li");
        li.setAttribute("role", "option");
        li.id = "map-find-opt-" + idx;
        li.setAttribute("data-hit", String(idx));
        if (idx === hitAt) { li.className = "active"; li.setAttribute("aria-selected", "true"); }
        if (h.r !== undefined) {
          li.appendChild(root.createTextNode(P.regions[h.r].name));
          var k = root.createElement("small");
          k.textContent = " Region";
          li.appendChild(k);
        } else {
          var s = root.createElement("span");
          s.className = "sec sec-" + G.tier[h.s];
          s.textContent = secText(S.s[h.s]);
          li.appendChild(s);
          li.appendChild(root.createTextNode(" " + S.n[h.s]));
          var sm = root.createElement("small");
          sm.textContent = " " + P.regions[S.r[h.s]].name;
          li.appendChild(sm);
        }
        findList.appendChild(li);
      });
      if (hitAt >= 0) findInput.setAttribute("aria-activedescendant", "map-find-opt-" + hitAt);
      else findInput.removeAttribute("aria-activedescendant");
    }
    function choose(h) {
      if (!h) return;
      hits = [];
      renderHits();
      findInput.value = "";
      if (findFor) {
        var into = findFor;
        if (into === "avoid") { setAvoid(h.r !== undefined ? P.regions[h.r].id : S.id[h.s], true); return; }
        if (into !== "stop") findForRoute("");
        if (into !== "stop") setRouteEnd(into, h.s);
        else if (canStop(h.s)) addStop(h.s);
        else routeNote(S.n[h.s] + " is already on this route.");
        return;
      }
      if (h.r !== undefined) { sel = -1; enterRegion(h.r, -1); return; }
      // In 3D a found system is brought to the middle, still in 3D.
      if (v3.on && V3) { select(h.s); return; }
      sel = h.s;
      cardWaits = false;
      enterRegion(S.r[h.s], h.s);
    }

    // --- Input ---
    var pointers = {}, gesture = null, lastTap = null;
    function pt(e) { var b = canvas.getBoundingClientRect(); return [e.clientX - b.left, e.clientY - b.top]; }

    // A press held still on a system opens its menu (holdMenu); the
    // lift that ends it is then no tap.
    var HOLD_MS = 500, holdTimer = 0;
    function holdMenu() {
      var g = gesture;
      if (g && !g.moved && !g.pinch && !g.held) g.held = menuAtPoint(g.start[0], g.start[1]);
    }
    function onPointerDown(e) {
      showTip(-1);
      stopMotion();
      tourHold();
      canvas.setPointerCapture(e.pointerId);
      var p = pt(e);
      pointers[e.pointerId] = p;
      var ids = Object.keys(pointers);
      // In 3D a drag turns the view; Shift or the right button pans.
      clearTimeout(holdTimer);
      if (ids.length === 1) {
        gesture = { start: p, last: p, t: Date.now(), moved: false, pan: e.shiftKey || e.button === 2, menu: e.button === 2 || (e.button === 0 && e.ctrlKey) };
        if (e.pointerType !== "mouse") holdTimer = setTimeout(holdMenu, HOLD_MS);
      }
      else if (ids.length === 2) {
        var a = pointers[ids[0]], b = pointers[ids[1]];
        gesture = { pinch: true, d: Math.hypot(a[0] - b[0], a[1] - b[1]), mid: [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2], moved: true };
      }
    }
    function onPointerMove(e) {
      var p = pt(e);
      if (!pointers[e.pointerId]) {
        if (e.pointerType === "mouse") {
          var kb = pickKill(p[0], p[1]);
          if (kb) {
            if (hover >= 0) { hover = -1; schedule(); }
            showKillTip(kb, p[0], p[1]);
            canvas.style.cursor = "pointer";
            return;
          }
          var h = pick(p[0], p[1]);
          if (h !== hover) { hover = h; schedule(); }
          showTip(h, p[0], p[1]);
          canvas.style.cursor = h >= 0 || pickGhost(p[0], p[1]) >= 0 || (mode === "universe" && pickRegionLabel(p[0], p[1]) >= 0) ? "pointer" : "";
        }
        return;
      }
      pointers[e.pointerId] = p;
      var ids = Object.keys(pointers);
      if (gesture && gesture.pinch && ids.length >= 2) {
        var a = pointers[ids[0]], b = pointers[ids[1]];
        var d = Math.hypot(a[0] - b[0], a[1] - b[1]), mid = [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2];
        // Fingers track exactly: no easing under a pinch.
        cam.x -= (mid[0] - gesture.mid[0]) / cam.k;
        cam.y -= (mid[1] - gesture.mid[1]) / cam.k;
        if (gesture.d > 0) { setZoomAt(mid[0], mid[1], cam.k * d / gesture.d); recentre(d > gesture.d ? 1 : -1); afterZoom(d > gesture.d ? 1 : -1, mid[0], mid[1]); }
        gesture.d = d;
        gesture.mid = mid;
        schedule();
        return;
      }
      if (!gesture || gesture.held) return;
      var dx = p[0] - gesture.last[0], dy = p[1] - gesture.last[1];
      if (!gesture.moved && Math.hypot(p[0] - gesture.start[0], p[1] - gesture.start[1]) > 6) gesture.moved = true;
      if (gesture.moved && v3.on && !v3.anim && !gesture.pan) {
        if (!gesture.orbit) { gesture.orbit = true; repivot3(); }
        v3.yaw += dx * 0.005;
        v3.pitch = Math.max(0, Math.min(1.5, v3.pitch - dy * 0.005));
        canvas.classList.add("dragging");
        schedule();
      } else if (gesture.moved) {
        framed = null;
        cam.x -= dx / cam.k;
        cam.y -= dy / cam.k;
        canvas.classList.add("dragging");
        schedule();
      }
      gesture.last = p;
    }
    function onPointerUp(e) {
      var p = pt(e);
      var g = gesture;
      delete pointers[e.pointerId];
      canvas.classList.remove("dragging");
      if (Object.keys(pointers).length) return;
      gesture = null;
      clearTimeout(holdTimer);
      if (g && g.orbit) { v3.hold = null; syncURL(); }
      if (!g || g.moved || g.pinch || g.held) return;
      if (g.menu) { menuAtPoint(p[0], p[1]); return; }
      // A tap: double-tap zooms, a single tap picks.
      var now = Date.now();
      if (lastTap && now - lastTap.t < 320 && Math.hypot(p[0] - lastTap.p[0], p[1] - lastTap.p[1]) < 24) {
        lastTap = null;
        glideZoom(p[0], p[1], 2);
        return;
      }
      lastTap = { t: now, p: p };
      tap(p[0], p[1]);
    }
    // The browser's own menu stays shut where the map has one, and in
    // 3D, where the right button pans.
    function onContextMenu(e) {
      var p = pt(e);
      if (v3.on || (menuEl && !menuEl.hidden) || e.pointerType === "touch" || (!compact && menuTarget(p[0], p[1]))) e.preventDefault();
    }
    function onPointerCancel(e) {
      clearTimeout(holdTimer);
      delete pointers[e.pointerId];
      if (!Object.keys(pointers).length) { if (gesture && gesture.orbit) v3.hold = null; gesture = null; }
      canvas.classList.remove("dragging");
    }
    function tap(px, py) {
      var kb = pickKill(px, py);
      if (kb) { openKill(kb); return; }
      closeKill();
      var s = pick(px, py);
      if (s >= 0) { select(s); return; }
      var g = pickGhost(px, py);
      if (g >= 0) { sel = g; enterRegion(S.r[g], g); return; }
      if (mode === "universe") {
        var r = pickRegionLabel(px, py);
        if (r >= 0) {
          enterRegion(r, -1);
          hint("Tactical view of " + P.regions[r].name + ". Zoom out to return to New Eden.");
          return;
        }
      }
      if (sel >= 0) select(-1);
    }
    // The wheel always zooms about the cursor (wheelZoomFactor);
    // it never pans. The delta cannot tell a smooth-scroll mouse
    // from a touchpad, so nothing here tries to.
    function onWheel(e) {
      e.preventDefault();
      closeMenu();
      tourHold();
      var p = pt(e);
      var dy = e.deltaY;
      if (e.deltaMode === 1) { dy *= 16; } else if (e.deltaMode === 2) { dy *= ch; }
      chaseZoom(p[0], p[1], wheelZoomFactor(dy, e.ctrlKey));
    }
    // Safari sends its trackpad pinch as gesture events.
    var gestureScale = 1;
    function onGestureStart(e) { e.preventDefault(); gestureScale = 1; }
    function onGestureChange(e) {
      e.preventDefault();
      var p = typeof e.clientX === "number" ? pt(e) : [cw / 2, ch / 2];
      chaseZoom(p[0], p[1], e.scale / gestureScale);
      gestureScale = e.scale;
    }

    // whole: the centre and zoom that show all of what is on the map:
    // in 3D the systems where the turn puts them, else the frame's
    // bounds.
    function whole() {
      if (v3.on && V3) {
        var x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
        for (var i = 0; i < G.n; i++) {
          if (V3.x[i] < x0) x0 = V3.x[i]; if (V3.x[i] > x1) x1 = V3.x[i];
          if (V3.y[i] < y0) y0 = V3.y[i]; if (V3.y[i] > y1) y1 = V3.y[i];
        }
        if (x1 > x0) return { x: (x0 + x1) / 2, y: (y0 + y1) / 2, k: clampK(Math.min(cw / (x1 - x0), ch / Math.max(y1 - y0, 1)) * 0.92) };
      }
      var b = viewBounds();
      return { x: (b[0] + b[2]) / 2, y: (b[1] + b[3]) / 2, k: fitK() };
    }
    function flyFit() {
      closeSolar();
      v3.hold = null;
      frame(whole, 360);
    }
    // Zooming out past the zoom that shows everything eases the view
    // back to the middle of New Eden, so however far it was panned,
    // zooming out ends with all of it in view.
    function recentre(dir) {
      if (dir >= 0 || mode !== "universe" || v3.hold) return;
      var w = whole();
      if (cam.k >= w.k) return;
      var s = Math.min(1, (w.k / cam.k - 1) * 2.5);
      cam.x += (w.x - cam.x) * s;
      cam.y += (w.y - cam.y) * s;
    }
    function pan(dx, dy) {
      tourHold();
      var base = anim && anim.kind === "fly" ? anim : null;
      flyTo((base ? base.x1 : cam.x) + dx / cam.k, (base ? base.y1 : cam.y) + dy / cam.k,
        base ? Math.exp(base.l1) : cam.k, 180);
    }
    // The keys that mean something inside a system; the region under it
    // must not move meanwhile.
    function solarKey(key) {
      if (key === "Escape") { if (keysPanel.hidden) leaveSolar(); else toggleKeys(false); return true; }
      return solar.map.key(key) || ["F", "/", "?"].indexOf(key) < 0;
    }
    // Keys work anywhere in the map frame but the search box.
    function onKey(e) {
      if (e.altKey || e.ctrlKey || e.metaKey || e.defaultPrevented) return;
      var t = e.target;
      if (t && (t.tagName === "INPUT" || t.tagName === "TEXTAREA" || t.tagName === "SELECT")) return;
      if (solar.i >= 0 && solarKey(e.key)) { e.preventDefault(); return; }
      switch (e.key) {
        case "ArrowLeft": case "a": pan(-90, 0); break;
        case "ArrowRight": case "d": pan(90, 0); break;
        case "ArrowUp": case "w": pan(0, -90); break;
        case "ArrowDown": case "s": pan(0, 90); break;
        case "+": case "=": case "e": glideZoom(cw / 2, ch / 2, 1.5); break;
        case "-": case "_": case "q": glideZoom(cw / 2, ch / 2, 1 / 1.5); break;
        case "0": case "f": flyFit(); break;
        case "F": toggleFull(); break;
        case "3": if (compact) return; toggle3D(); break;
        case "/": findInput.focus(); break;
        case "?": toggleKeys(); break;
        case "l": case "L": {
          // Cycle through the layers the payload unlocked.
          var opts = [].filter.call(el.querySelectorAll("[data-map-layer]"), function (b) { return !b.disabled && !b.classList.contains("off"); })
            .map(function (b) { return b.getAttribute("data-map-layer"); });
          var at = opts.indexOf(layer);
          setLayer(opts[(at + (e.key === "L" ? opts.length - 1 : 1)) % opts.length]);
          break;
        }
        case "Enter":
          if (sel >= 0 && mode === "universe") enterRegion(S.r[sel], sel);
          else return;
          break;
        case "r":
          if (sel >= 0) setRouteEnd("to", sel); else return;
          break;
        case "R":
          if (sel >= 0) setRouteEnd("from", sel); else return;
          break;
        case "m": case "ContextMenu":
          if (!menuAtSelected()) return;
          break;
        case "F10":
          if (!e.shiftKey || !menuAtSelected()) return;
          break;
        case "Escape":
          if (!keysPanel.hidden) toggleKeys(false);
          else if (KF.open) closeKill();
          // The card lies over the route, so it goes first. A route with
          // stops took work: only its own button clears it.
          else if (sel >= 0) select(-1);
          else if (solar.want >= 0) closeSolar();
          else if ((routeFrom >= 0 || routeTo >= 0) && !routeStops.length) clearRoute();
          else if (mode !== "universe" || !el.classList.contains("map-full")) leaveRegion();
          else toggleFull(false);
          break;
        default: return;
      }
      e.preventDefault();
    }
    var keysPanel = el.querySelector(".map-keys"), keysBtn = el.querySelector("[data-map-keys]");
    function toggleKeys(open) {
      keysPanel.hidden = open === undefined ? !keysPanel.hidden : !open;
      keysBtn.setAttribute("aria-expanded", keysPanel.hidden ? "false" : "true");
    }

    // --- Full screen ---
    // The map frame takes the whole screen: through the Fullscreen
    // API where the browser has it for an element, and where it does
    // not (iPhone Safari), as a manual popover in the top layer over
    // the page. The page is a size container, so a fixed frame inside
    // it would cover the page, not the screen. Either way the frame
    // wears .map-full, and the canvas follows its size.
    var fullBtn = el.querySelector("[data-map-full]"), fullViaAPI = false;
    function fullscreenElement() { return root.fullscreenElement || root.webkitFullscreenElement || null; }
    function setFullClass(on) {
      el.classList.toggle("map-full", on);
      root.documentElement.classList.toggle("map-full-open", on);
      if (fullBtn) {
        fullBtn.setAttribute("aria-pressed", on ? "true" : "false");
        fullBtn.setAttribute("aria-label", on ? "Leave full screen" : "Full screen");
        fullBtn.title = on ? "Leave full screen (Shift F)" : "Full screen (Shift F)";
      }
    }
    function topLayer(on) {
      if (on) {
        if (!el.classList.contains("map-full") || !el.showPopover) return;
        el.setAttribute("popover", "manual");
        try { el.showPopover(); } catch (e) {
          // Never leave a closed popover wearing map-full: it paints
          // as a blank frame. Without the attribute the fixed
          // map-full box still covers the page.
          el.removeAttribute("popover");
        }
      } else if (el.hasAttribute("popover")) {
        try { el.hidePopover(); } catch (e) { /* already hidden */ }
        el.removeAttribute("popover");
      }
    }
    function toggleFull(force) {
      var on = force === undefined ? !el.classList.contains("map-full") : force;
      setFullClass(on);
      if (on) {
        var req = el.requestFullscreen || el.webkitRequestFullscreen;
        if (!req) { topLayer(true); return; }
        try {
          var pr = req.call(el);
          if (pr && pr.catch) pr.catch(function () { topLayer(true); });
          else if (!pr) {
            // The prefixed call returns nothing and can fail without
            // a word (Samsung Internet); if full screen never lands,
            // fall back to the popover.
            setTimeout(function () {
              if (el.classList.contains("map-full") && fullscreenElement() !== el) topLayer(true);
            }, 600);
          }
        } catch (e) { topLayer(true); }
      } else {
        topLayer(false);
        if (fullscreenElement() === el) (root.exitFullscreen || root.webkitExitFullscreen).call(root);
      }
    }
    function onFullChange() {
      if (fullscreenElement() === el) { fullViaAPI = true; return; }
      if (fullViaAPI) { fullViaAPI = false; setFullClass(false); }
    }

    // --- Screenshot ---
    // The map as it is drawn, at the screen's full resolution, over
    // the stage's own background, with the brand in the bottom-right
    // corner and a caption (layer, place, EVE time) in the bottom-left.
    // Saved as a PNG; on a phone it goes to the share sheet when the
    // browser has one for files.
    var shotBtn = el.querySelector("[data-map-shot]");
    function loadImage(src) {
      return new Promise(function (ok, fail) {
        var img = new Image();
        img.onload = function () { ok(img); };
        img.onerror = fail;
        img.src = src;
      });
    }
    // The wordmark as a self-contained image: its letters' colors come
    // from the stylesheet, so they are written into the copy.
    function glyphImage() {
      var glyph = el.querySelector(".map-mark-glyph");
      if (!glyph) return Promise.reject(new Error("no glyph"));
      if (!glyph.tagName || glyph.tagName.toLowerCase() !== "svg") return loadImage(glyph.src);
      var copy = glyph.cloneNode(true);
      copy.setAttribute("xmlns", "http://www.w3.org/2000/svg");
      var from = glyph.querySelectorAll("stop"), to = copy.querySelectorAll("stop");
      for (var i = 0; i < from.length; i++) to[i].setAttribute("stop-color", getComputedStyle(from[i]).stopColor);
      return loadImage("data:image/svg+xml;charset=utf-8," + encodeURIComponent(new XMLSerializer().serializeToString(copy)));
    }
    function wordmarkImage() {
      var svg = el.querySelector(".map-mark .wordmark-svg");
      if (!svg) return Promise.reject(new Error("no wordmark"));
      var copy = svg.cloneNode(true);
      copy.setAttribute("xmlns", "http://www.w3.org/2000/svg");
      var from = svg.querySelectorAll("path"), to = copy.querySelectorAll("path");
      for (var i = 0; i < from.length; i++) to[i].setAttribute("fill", getComputedStyle(from[i]).fill);
      return loadImage("data:image/svg+xml;charset=utf-8," + encodeURIComponent(new XMLSerializer().serializeToString(copy)));
    }
    function shotName() {
      var d = new Date(), p = function (n) { return ("0" + n).slice(-2); };
      var where = mode === "universe" ? "new-eden" : P.regions[region].name.toLowerCase().replace(/[^a-z0-9]+/g, "-");
      return "evesynapse-map-" + where + "-" + d.getUTCFullYear() + p(d.getUTCMonth() + 1) + p(d.getUTCDate()) + "-" + p(d.getUTCHours()) + p(d.getUTCMinutes()) + ".png";
    }
    function takeShot() {
      if (!cw || shotBtn.classList.contains("busy")) return;
      shotBtn.classList.add("busy");
      draw();
      var out = root.createElement("canvas");
      out.width = face.width;
      out.height = face.height;
      var o = out.getContext("2d"), s = dpr;
      o.fillStyle = getComputedStyle(stage).backgroundColor || "#070504";
      o.fillRect(0, 0, out.width, out.height);
      o.drawImage(face, 0, 0);
      var fonts = root.fonts && root.fonts.load ? root.fonts.load("600 12px \"Eve Sans Neue\"").catch(function () {}) : Promise.resolve();
      Promise.all([glyphImage().catch(function () { return null; }), wordmarkImage().catch(function () { return null; }), fonts]).then(function (got) {
        var logo = got[0], word = got[1], pad = 14 * s, h = 18 * s;
        // The brand: glyph, wordmark, ".APP", right-aligned.
        o.save();
        o.globalAlpha = 0.6;
        o.font = "600 " + Math.round(h * 0.7) + "px \"Eve Sans Neue\", sans-serif";
        o.textBaseline = "alphabetic";
        var tld = ".APP", tw = o.measureText(tld).width;
        var ww = word ? h * (word.naturalWidth / word.naturalHeight || 4.9) : 0;
        var x = out.width - pad - tw, base = out.height - pad - h * 0.18;
        o.fillStyle = colors.label;
        o.fillText(tld, x, base);
        x -= ww + 2 * s;
        if (word) o.drawImage(word, x, out.height - pad - h, ww, h);
        if (logo) o.drawImage(logo, x - h * 1.35 - 6 * s, out.height - pad - h * 1.3, h * 1.35, h * 1.35);
        // The caption: what the map shows, where, when.
        var place = mode === "universe" ? "New Eden" : P.regions[region].name;
        var what = layer === "security" ? "Security" : LAYER_TITLES[layer] || layer;
        var d = new Date(), p2 = function (n) { return ("0" + n).slice(-2); };
        var when = d.getUTCFullYear() + "-" + p2(d.getUTCMonth() + 1) + "-" + p2(d.getUTCDate()) + " " + p2(d.getUTCHours()) + ":" + p2(d.getUTCMinutes()) + " EVE";
        o.globalAlpha = 0.75;
        o.font = "500 " + Math.round(12 * s) + "px " + font;
        o.fillStyle = colors.labelDim;
        o.fillText(place + " · " + what + " · " + when, pad, out.height - pad);
        o.restore();
        return new Promise(function (ok) { out.toBlob(ok, "image/png"); });
      }).then(function (blob) {
        if (!blob) throw new Error("no image");
        var name = shotName();
        var file = typeof File === "function" ? new File([blob], name, { type: "image/png" }) : null;
        var coarse = window.matchMedia && window.matchMedia("(pointer: coarse)").matches;
        if (coarse && file && navigator.canShare && navigator.canShare({ files: [file] })) {
          return navigator.share({ files: [file], title: "EveSynapse map" }).catch(function () { /* dismissed */ });
        }
        var a = root.createElement("a");
        a.href = URL.createObjectURL(blob);
        a.download = name;
        root.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(function () { URL.revokeObjectURL(a.href); }, 4000);
        hint("Screenshot saved.");
      }).catch(function () {
        hint("The screenshot could not be made.");
      }).then(function () { shotBtn.classList.remove("busy"); });
    }

    // The Share button: copy a link to the map exactly as it
    // stands -- layer and filters, route, selected system, and
    // the centre and zoom on screen (syncURL writes them all).
    // Nothing is stripped at copy time: data that is not public
    // is checked when the link is opened, as it already is (your
    // data and intel are only ever served to readers entitled to
    // them), so alliancemates opening the same link see their
    // own view of it while anyone else sees the public map.
    function shareMap() {
      syncURL();
      copyText(mapLink(), "Map link copied.", "Copy this map link:");
    }
    // copyText puts text on the clipboard and says so in the hint;
    // where the clipboard is shut it offers the text to copy by hand.
    function copyText(text, said, ask) {
      function done() { hint(said); }
      function fallback() {
        var ta = root.createElement("textarea");
        ta.value = text;
        ta.setAttribute("readonly", "");
        ta.style.position = "absolute";
        ta.style.opacity = "0";
        root.body.appendChild(ta);
        ta.select();
        var ok = false;
        try { ok = root.execCommand && root.execCommand("copy"); } catch (e) { /* no clipboard */ }
        ta.remove();
        if (ok) done(); else window.prompt(ask, text);
      }
      if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(text).then(done, fallback);
      else fallback();
    }
    // mapLink is the address of this view. Where the map runs in a
    // page of its own (Axon's window), data-map-home is the site's.
    function mapLink() {
      var home = el.getAttribute("data-map-home");
      return home ? home + location.search : location.href;
    }
    // The route's copy button: the route as text for chat (routeText),
    // with the stand-ins for each jump stop and the link to this map.
    // Channel intel stays out: the text is for pasting anywhere.
    function copyRoute() {
      if (!routePath || !routeSum || routeSum.jumps < 1) return;
      var s = routeSum, sub = [routeLock ? "Cynos picked by hand" : modeLabel(routeMode), plural(s.jumps, "jump")], own = pointsAt(routePath, routePoints()) || [];
      if (routeLegs) {
        var ship = jumpShip(), pi = jumpPilotInfo();
        sub.push(routeLegs.reduce(function (a, b) { return a + b; }, 0).toFixed(1) + " LY");
        if (ship) sub.push(ship.n + ", JDC " + pi.jdc);
        var est = jumpFatigue(routeLegs, ship ? ship.f : 1, 0);
        sub.push("fatigue after ≈ " + minutesShort(est.fatigue) + " (estimate)");
      } else {
        sub.push([[s.high, "high"], [s.low, "low"], [s.nul, "null"]].filter(function (b) { return b[0]; })
          .map(function (b) { return b[0] + " " + b[1]; }).join(", "));
        if (bridgeLegs) sub.push(plural(bridgeLegs, "jump bridge"));
      }
      var stops = routePath.map(function (i, at) {
        var leg = "";
        if (routeLegs && at > 0) leg = routeLegs[at - 1].toFixed(2) + " LY";
        else if (at > 0 && G.adj[routePath[at - 1]].indexOf(i) < 0) leg = "bridge";
        var mark = LY && LY.campOf[i] >= 0 ? "gate camp" : LY && threatLevel(LY.threat[i]) >= 2 ? THREAT_LEVELS[threatLevel(LY.threat[i])].name.toLowerCase() + " threat" : "";
        var stopN = own.indexOf(at);
        if (stopN > 0 && stopN < own.length - 1) mark = "stop " + stopN + (mark ? ", " + mark : "");
        var alts = routeSwaps && at > 0 && at < routePath.length - 1 ? routeSwaps[at - 1] : [];
        return { name: S.n[i], sec: secText(S.s[i]), region: P.regions[S.r[i]].name, leg: leg, mark: mark,
          alts: alts.map(function (c) { return S.n[c] + " " + secText(S.s[c]); }) };
      });
      var notes = s.camps.map(function (i) {
        var c = LY.camps[LY.campOf[i]];
        return "Gate camp in " + S.n[i] + ": " + plural(c.n, "kill") + (c.group ? " by " + c.group : "");
      });
      var url = "";
      if (!compact) { syncURL(); url = mapLink(); }
      if (avoid.length) notes.push("Avoiding " + (avoid.length > 5 ? plural(avoid.length, "place") : avoid.map(function (id) { return placeOf(id).name; }).join(", ")));
      var text = routeText({ head: (routeLegs ? "Jump route: " : "Route: ") + S.n[routeFrom] + " to " + S.n[routeTo],
        sub: sub.join(" · "), stops: stops, notes: notes, url: url });
      copyText(text, "Route copied. Paste it in chat.", "Copy this route:");
    }

    function onClick(e) {
      var t = e.target;
      var b = t.closest("[data-map-sys]");
      if (b && el.contains(b)) {
        select(+b.getAttribute("data-map-sys"), true);
        // Picked in a route that folds away for the card: the map
        // takes the keyboard.
        if (!b.offsetHeight) canvas.focus({ preventScroll: true });
        return;
      }
      if (t.closest("[data-map-close]") || t.closest("[data-route-show]")) { select(-1); return; }
      if (t.closest("[data-map-enter]")) { if (sel >= 0) enterRegion(S.r[sel], sel); return; }
      if (t.closest("[data-map-universe]")) { if (mode === "universe") leaveSolar(); else leaveRegion(); return; }
      if (t.closest("[data-map-crumb-region]")) { if (solar.i >= 0) leaveSolar(); else flyFit(); return; }
      var z = t.closest("[data-map-zoom]");
      if (z) {
        var how = z.getAttribute("data-map-zoom");
        if (solar.i >= 0) { if (how === "fit") solar.map.fit(); else solar.map.zoomBy(how === "in" ? 1.6 : 1 / 1.6); return; }
        if (how === "fit") flyFit(); else glideZoom(cw / 2, ch / 2, how === "in" ? 1.6 : 1 / 1.6);
        return;
      }
      if (t.closest("[data-map-keys]")) { toggleKeys(); return; }
      if (t.closest(".map-route-steps > summary")) stepsTouched = true;
      var rs = t.closest("[data-route-set]");
      if (rs) { if (sel >= 0) setRouteEnd(rs.getAttribute("data-route-set"), sel); return; }
      if (t.closest("[data-route-stop]")) { if (sel >= 0) { if (routeStops.indexOf(sel) >= 0) dropStop(sel); else addStop(sel); } return; }
      var av = t.closest("[data-map-avoid]");
      if (av) {
        var ab = av.getBoundingClientRect(), sb = stage.getBoundingClientRect();
        if (sel >= 0) openMenu({ s: sel }, ab.left - sb.left, ab.bottom - sb.top + 4, av, "avoid");
        return;
      }
      var mv = t.closest("[data-stop]");
      if (mv) { moveStop(mv.getAttribute("data-stop"), +mv.getAttribute("data-stop-at")); return; }
      var ad = t.closest("[data-avoid-drop]");
      if (ad) { setAvoid(+ad.getAttribute("data-avoid-drop"), false); return; }
      var ff = t.closest("[data-route-find]");
      if (ff) { findForRoute(ff.getAttribute("data-route-find")); return; }
      if (t.closest("[data-route-order]")) { orderStops(); return; }
      if (t.closest("[data-route-close]")) { clearRoute(); return; }
      if (t.closest("[data-route-swap]")) {
        var tmp = routeFrom; routeFrom = routeTo; routeTo = tmp;
        routeStops.reverse();
        routeLock = null;
        routeNote("");
        fitNext = true;
        replan();
        return;
      }
      var tv = t.closest("[data-route-travel]");
      if (tv) {
        travel = tv.getAttribute("data-route-travel") === "jump" ? "jump" : "gates";
        routeLock = null;
        if (travel === "jump") loadJump();
        routeNote("");
        fitNext = true;
        replan();
        return;
      }
      // A route choice that finds no better way says so, or the
      // button would seem to do nothing.
      var rm = t.closest("[data-route-mode]");
      if (rm && ROUTE_MODES[rm.getAttribute("data-route-mode")]) {
        var was = routeKey(), wasMode = routeMode, wasLocked = !!routeLock;
        routeMode = rm.getAttribute("data-route-mode");
        routeLock = null;
        routeNote("");
        fitNext = true;
        replan();
        if (routeMode !== wasMode && was && routeKey() === was && !wasLocked) {
          routeNote("Same route: this is already the best way for that choice.");
        }
        return;
      }
      var rd = t.closest("[data-route-send]");
      if (rd && !rd.disabled) { sendRoute(rd.getAttribute("data-route-send")); return; }
      // Taking a stand-in for a stop makes the route the pilot's own:
      // it holds through ship and pilot changes while it stays in
      // range, until a new plan is asked for.
      var ra = t.closest("[data-route-alt]");
      if (ra && routePath) {
        var at = +ra.getAttribute("data-route-at"), alt = +ra.getAttribute("data-route-alt");
        if (at > 0 && at < routePath.length - 1) {
          routeLock = routePath.slice();
          routeLock[at] = alt;
          routeNote("");
          replan();
        }
        return;
      }
      if (t.closest("[data-route-unlock]")) { routeLock = null; routeNote(""); replan(); return; }
      if (t.closest("[data-route-copy]")) { copyRoute(); return; }
      var npcT = t.closest("[data-map-sov-npc]");
      if (npcT) {
        sovNPC = npcT.checked;
        try { localStorage.setItem("evesynapse-map-sov-npc", sovNPC ? "1" : "0"); } catch (err) { /* private mode */ }
        // No cache clear: each NPC setting is its own cached
        // field (see sovKey), the other built while idle, so the
        // toggle is instant.
        syncURL();
        schedule();
        return;
      }
      if (t.closest("[data-map-zones-cap]")) {
        var zc = zoneData();
        if (zc && zc.cap >= 0) focusOn(zc.cap);
        return;
      }
      var sv = t.closest("[data-map-sov]");
      if (sv) {
        sovView = sv.getAttribute("data-map-sov");
        if (!V3) namesAfresh();
        try { localStorage.setItem(SOV_KEY, sovView); } catch (err) { /* private mode */ }
        renderLegend();
        syncURL();
        schedule();
        return;
      }
      if (t.closest("[data-map-full]")) { toggleFull(); return; }
      if (t.closest("[data-map-3d]")) { toggle3D(); return; }
      if (t.closest("[data-map-kill-close]")) { closeKill(); tourHold(); return; }
      var kl = t.closest("[data-map-kill]");
      if (kl) {
        var kb = KF.byID[kl.getAttribute("data-map-kill")];
        if (kb) {
          if (mode !== "universe" && S.r[kb.s] !== region) leaveRegion();
          flyTo(wx(kb.s), wy(kb.s), Math.max(cam.k, fitK() * 4), 380);
          openKill(kb);
        }
        return;
      }
      var bb = t.closest("[data-map-battle]");
      if (bb) {
        var bs = +bb.getAttribute("data-map-battle");
        if (mode !== "universe" && S.r[bs] !== region) leaveRegion();
        select(bs);
        if (!v3.on) {
          var bk = Math.max(cam.k, fitK() * 4), bf = freeStage(card);
          flyTo(wx(bs) - (bf.w - cw) / 2 / bk, wy(bs) - (bf.h - ch) / 2 / bk, bk, 380);
        }
        return;
      }
      if (t.closest("[data-map-data]")) { toggleDataMenu(); return; }
      if (t.closest("[data-map-view]")) { toggleViewMenu(); return; }
      if (t.closest(".map-data-menu")) return;
      if (t.closest("[data-map-shot]")) { takeShot(); return; }
      if (t.closest("[data-map-share]")) { shareMap(); return; }
      if (t.closest("[data-map-intel]")) {
        intelOn = !intelOn;
        try { localStorage.setItem("evesynapse-map-intel", intelOn ? "1" : "0"); } catch (err) { /* private mode */ }
        intelSync();
        return;
      }
      var lb = t.closest("[data-map-layer]");
      if (lb && lb.classList.contains("off")) { hint("A data heat layer is on: turn it off under Data to use this layer."); return; }
      if (lb && !lb.disabled) { setLayer(lb.getAttribute("data-map-layer")); return; }
      var hit = t.closest("[data-hit]");
      if (hit && findList.contains(hit)) { choose(hits[+hit.getAttribute("data-hit")]); }
    }
    // The region index sits outside the map frame.
    function onIndexClick(e) {
      var a = e.target.closest("[data-map-region]");
      if (!a) return;
      var ri = G.regionByID[+a.getAttribute("data-map-region")];
      if (ri === undefined) return;
      e.preventDefault();
      sel = -1;
      enterRegion(ri, -1);
      el.scrollIntoView({ block: "start", behavior: "smooth" });
    }
    function onFindKey(e) {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        if (!hits.length) return;
        hitAt = (hitAt + (e.key === "ArrowDown" ? 1 : hits.length - 1)) % hits.length;
        renderHits();
        e.preventDefault();
      } else if (e.key === "Enter") {
        // The map takes the keyboard with the place found, so its
        // own keys work on it at once; adding stops keeps the box.
        if (hitAt >= 0) { choose(hits[hitAt]); e.preventDefault(); if (!findFor) canvas.focus({ preventScroll: true }); }
      } else if (e.key === "Escape") {
        hits = []; renderHits();
        findForRoute("");
        canvas.focus({ preventScroll: true });
        e.stopPropagation();
      }
    }

    // --- Size ---
    var resizeSync = 0;
    function resize() {
      var b = stage.getBoundingClientRect();
      var w = Math.max(1, Math.round(b.width)), h = Math.max(1, Math.round(b.height));
      dpr = Math.min(window.devicePixelRatio || 1, 2.5);
      if (w === cw && h === ch && face.width === Math.round(w * dpr)) return;
      // The slow turn starts over, and a system held in place in 3D stays
      // as far from the middle.
      if (spin.on) spinWake();
      if (v3.hold) { v3.hold[0] += (w - cw) / 2; v3.hold[1] += (h - ch) / 2; }
      cw = w; ch = h;
      face.width = Math.round(w * dpr);
      face.height = Math.round(h * dpr);
      if (!fitted) {
        fit();
        fitted = true;
        restore();
        if (pendingFocus >= 0) { focusOn(pendingFocus); pendingFocus = -1; }
        // A link's own view stands. Without one New Eden opens as the
        // reader last had it, now or on the way out of a region.
        var last3D = !compact && universe3D && !zoomTactical && !startQuery.has("view");
        if (!compact && startQuery.get("3d") === "1" || last3D && mode === "universe") enter3D();
        else v3.back = last3D;
      }
      else {
        // What was framed is framed anew. Any other view keeps its scale,
        // so a larger stage shows more around it.
        var v = framed && framed();
        if (v) { anim = null; cam.x = v.x; cam.y = v.y; cam.k = v.k; }
        else cam.k = clampK(cam.k);
        clearTimeout(resizeSync);
        resizeSync = setTimeout(syncURL, 250);
      }
      draw();
    }

    // The URL's ?region= / ?system= on first draw.
    function restore() {
      var qs = startQuery;
      var sys = G.byID[+qs.get("system")];
      var ri = G.regionByID[+qs.get("region")];
      if (sys !== undefined) sel = sys;
      var inside = sys !== undefined && qs.get("inside") === "1";
      if (ri !== undefined) enterRegion(ri, sys !== undefined ? sys : -1);
      else if (inside) { framed = null; cam.x = wx(sys); cam.y = wy(sys); cam.k = maxK() * 0.44; }
      else if (sys !== undefined) enterRegion(S.r[sys], sys);
      // A shared view: the exact centre and zoom it was copied at.
      // A shared route that will fly to fit itself (below) wins.
      // One whose centre lies outside what is showing (a New Eden
      // view under a region's name) would open on empty space: it is
      // ignored, and the region or system opens as it would without.
      var vw = parseView(qs.get("view"));
      if (vw && viewFits(vw, viewBounds())) { stopMotion(); framed = null; cam.x = vw.x; cam.y = vw.y; cam.k = clampK(fitK() * vw.f); }
      // A shared route: its ends, stops and preference.
      var rf = G.byID[+qs.get("from")], rt = G.byID[+qs.get("to")];
      if (ROUTE_MODES[qs.get("route")]) routeMode = qs.get("route");
      if (rf !== undefined) routeFrom = rf;
      (qs.get("stops") || "").split(",").forEach(function (v) {
        var s = G.byID[+v];
        if (s !== undefined && s !== rf && s !== rt && routeStops.indexOf(s) < 0 && routeStops.length < ROUTE_STOPS_MAX) routeStops.push(s);
      });
      if (rt !== undefined && (rt !== rf || routeStops.length)) routeTo = rt;
      // A shared route with no system asked for opens showing all of it.
      fitNext = sys === undefined && ri === undefined;
      if (routeFrom >= 0 || routeTo >= 0) replan();
      updateCard();
      if (inside) enterSolar(sys);
    }

    // --- Wiring and teardown ---
    readColors();
    statusEl.hidden = true;
    findInput.disabled = false;
    el.querySelectorAll("[data-map-zoom], [data-map-keys], [data-map-full], [data-map-shot], [data-map-share], [data-map-3d]").forEach(function (b) { b.disabled = false; });
    root.addEventListener("fullscreenchange", onFullChange);
    root.addEventListener("webkitfullscreenchange", onFullChange);
    // The layer scale: the map follows the slider as it moves; the
    // legend redraws (threat's level swatches) once it is let go.
    el.addEventListener("input", function (e) {
      if (!e.target.hasAttribute || !e.target.hasAttribute("data-map-gain")) return;
      var gk = dataHeat() || layer;
      if (!DATA_HEAT[gk] && !LY) return;
      heatGain[gk] = +e.target.value;
      try { localStorage.setItem(GAIN_KEY, JSON.stringify(heatGain)); } catch (err) { /* private mode */ }
      var top = el.querySelector(".map-heat-top");
      if (top) top.textContent = " " + heatTop(gk);
      schedule();
    });
    el.addEventListener("change", function (e) {
      if (e.target.hasAttribute && e.target.hasAttribute("data-map-follow-kills")) { tourSet(e.target.checked); return; }
      if (e.target.hasAttribute && e.target.hasAttribute("data-map-zones")) {
        zonesID = +e.target.value || 0;
        try { localStorage.setItem(ZONES_KEY, String(zonesID)); } catch (err) { /* private mode */ }
        renderLegend();
        updateCard();
        syncURL();
        frameReach();
        schedule();
        return;
      }
      // The legend redraws once the scale is let go: threat's level
      // swatches, the others' "brightest from" line.
      if (e.target.hasAttribute && e.target.hasAttribute("data-map-gain")) renderLegend();
    });
    // WebGL unless the reader chose the canvas (the View menu).
    var RENDERER_KEY = "evesynapse-map-renderer", webglPref = el.querySelector("[data-map-webgl]"), webglOn = true;
    try { webglOn = localStorage.getItem(RENDERER_KEY) !== "canvas"; } catch (e) { /* private mode */ }
    if (webglPref) {
      webglPref.disabled = !window.MapGL;
      webglPref.checked = webglOn;
      webglPref.addEventListener("change", function () {
        try { localStorage.setItem(RENDERER_KEY, webglPref.checked ? "webgl" : "canvas"); } catch (e) { /* private mode */ }
        drawAllWith(webglPref.checked);
      });
    }
    drawWith(webglOn);
    if (zoomPref) {
      zoomPref.disabled = false;
      zoomPref.checked = zoomTactical;
      zoomPref.addEventListener("change", function () {
        zoomTactical = zoomPref.checked;
        try { window.localStorage.setItem(ZOOM_TACTICAL_KEY, zoomTactical ? "1" : "0"); } catch (e) { /* private mode */ }
        if (zoomTactical) { v3.back = false; exit3D(); }
        hint(zoomTactical
          ? "Zoom to tactical is on: zooming in opens a region's tactical view, then a system, in 2D."
          : "Zoom to tactical is off: zooming in goes straight to a system. Click a region's name for its tactical view.");
      });
    }
    if (projPref) {
      projPref.disabled = false;
      projPref.checked = projOn;
      projPref.addEventListener("change", function () {
        projOn = projPref.checked;
        // The one place the preference itself changes: it is
        // remembered from here, across sessions, until the
        // reader changes it again.
        try { window.localStorage.setItem(PROJ_KEY, projOn ? "1" : "0"); } catch (e) { /* private mode */ }
        // In a region the frame swap moves the ground itself:
        // refit, so the region stays in view in the new frame.
        // The territory fields and the gate paths are keyed by
        // frame, so the redraw picks the ones built for it.
        if (mode === "region") { stopMotion(); fit(); }
        syncURL();
        schedule();
        hint(projOn
          ? "Improved projection is on: the universe in the game's own 2D layout. It stays on until you turn it off."
          : "Improved projection is off: the universe at its true positions. It stays off until you turn it on.");
      });
    }
    var index = root.querySelector(".map-index");
    canvas.addEventListener("pointerdown", onPointerDown);
    canvas.addEventListener("pointermove", onPointerMove);
    // Any hand on the map stops the idle spin and restarts its wait;
    // a press, wheel or key also stops a glide to the middle and lets
    // go of the view, so it is the reader's again.
    function handsOn() { if (v3.glide) { v3.glide = null; v3.hold = null; } }
    ["pointerdown", "wheel"].forEach(function (ev) { canvas.addEventListener(ev, handsOn, { passive: true }); });
    el.addEventListener("keydown", handsOn);
    ["pointerdown", "pointermove", "wheel"].forEach(function (ev) { canvas.addEventListener(ev, spinWake, { passive: true }); });
    el.addEventListener("keydown", spinWake);
    canvas.addEventListener("pointerup", onPointerUp);
    canvas.addEventListener("pointercancel", onPointerCancel);
    canvas.addEventListener("contextmenu", onContextMenu);
    canvas.addEventListener("pointerleave", function () { showTip(-1); if (hover >= 0) { hover = -1; schedule(); } });
    canvas.addEventListener("wheel", onWheel, { passive: false });
    canvas.addEventListener("gesturestart", onGestureStart);
    canvas.addEventListener("gesturechange", onGestureChange);
    el.addEventListener("keydown", onKey);
    el.addEventListener("click", onClick);
    findInput.addEventListener("input", function () { search(findInput.value); });
    findInput.addEventListener("keydown", onFindKey);
    findInput.addEventListener("focusout", onFindLeave);
    if (menuEl) menuEl.addEventListener("keydown", onMenuKey);
    root.addEventListener("pointerdown", onPressElsewhere);
    if (index) index.addEventListener("click", onIndexClick);

    var ro = new ResizeObserver(resize);
    ro.observe(stage);
    // The theme, the scheme and the color-blind mode recolor the
    // page; the canvas follows. Other classes come and go on the
    // root too (full screen, the nav); only a real change of colors
    // throws the territory away.
    function colorSig() { return JSON.stringify(colors); }
    var lastColors = colorSig();
    var mo = new MutationObserver(function () {
      readColors();
      var sig = colorSig();
      if (sig === lastColors) return;
      lastColors = sig;
      sovFields = {};
      renderLegend();
      schedule();
    });
    mo.observe(root.documentElement, { attributes: true, attributeFilter: ["data-scheme", "data-vision", "class"] });

    // --- Live layers: loading, the picker, refresh ---
    // The page names the payload it rendered with (hashed, cached for
    // good); every two minutes while the page is in view the map
    // asks for the current one, and redraws only when its ETag moved.
    var layersEtag = "", layersTimer = 0, firstLayers = true;
    function fetchLayers(url) {
      return fetch(url, { credentials: "same-origin" }).then(function (r) {
        if (!r.ok) throw new Error("HTTP " + r.status);
        var et = r.headers.get("ETag") || "";
        if (et && et === layersEtag) return null;
        layersEtag = et;
        return r.json();
      }).then(function (L) {
        if (!L || !el.isConnected) return;
        LY = joinLayers(P, L);
        heatOrder = {};
        sovFields = {};
        showTip(-1);
        el.querySelectorAll("[data-map-layer]").forEach(function (b) { b.disabled = false; });
        if (firstLayers) {
          firstLayers = false;
          var want = wantLayer;
          if (!want) { try { want = localStorage.getItem("evesynapse-map-layer"); } catch (e) { /* private mode */ } }
          setLayer(want || "security");
          if (routeFrom >= 0 || routeTo >= 0) replan();
        } else if (routeFrom >= 0 || routeTo >= 0) {
          // A calmer (or hotter) picture can bend the route.
          renderLegend();
          replan();
        } else {
          renderLegend();
          updateCard();
          schedule();
        }
      }).catch(function () { /* the map stands without its layers */ });
    }
    // Your data: what the URL or last visit had on.
    syncDataMenu();
    if (signedIn && dataAny()) {
      fetchMine();
      mineTimer = setInterval(function () { if (document.visibilityState === "visible") fetchMine(); }, 60000);
    }
    if (signedIn) {
      fetchIntel(true);
      intelTimer = setInterval(fetchIntel, 20000);
      root.addEventListener("visibilitychange", onIntelVisible);
    }
    // Back from another tab: catch up at once, not at the next tick.
    function onIntelVisible() { if (document.visibilityState === "visible") fetchIntel(); }
    var layersURL = el.getAttribute("data-layers");
    if (layersURL) {
      fetchLayers(layersURL);
      layersTimer = setInterval(function () {
        if (document.visibilityState === "visible") fetchLayers("/map/layers.json");
      }, 120000);
    }

    function teardown() {
      ownURL = null;
      solar.want = -1;
      drawWith(false);
      clearTimeout(spin.timer);
      feedStop();
      if (root.fonts && root.fonts.removeEventListener) root.fonts.removeEventListener("loadingdone", onFonts);
      ro.disconnect();
      mo.disconnect();
      clearInterval(layersTimer);
      clearInterval(intelTimer);
      clearInterval(mineTimer);
      root.removeEventListener("click", onDataOutside);
      root.removeEventListener("pointerdown", onPressElsewhere);
      clearTimeout(holdTimer);
      root.removeEventListener("visibilitychange", onIntelVisible);
      if (raf) cancelAnimationFrame(raf);
      clearTimeout(hintTimer);
      clearTimeout(pingTimer);
      root.removeEventListener("fullscreenchange", onFullChange);
      root.removeEventListener("webkitfullscreenchange", onFullChange);
      if (el.classList.contains("map-full")) toggleFull(false);
      root.removeEventListener("evesynapse:content-will-swap", teardown);
    }
    root.addEventListener("evesynapse:content-will-swap", teardown);
    // Ready for the dashboard's events (pings, focus).
    el.setAttribute("data-map-ready", "1");
    el.dispatchEvent(new CustomEvent("evesynapse:map-ready"));
  }

  // pingRing is a ping's ring t ms after it arrived: how far out
  // it reaches (size, in px, times grow) and how strongly it shows.
  // One plain echo (PING_ECHO_MS), five softer pulses, then a slow
  // faint breath for as long as the report stays recent. Reduced
  // motion holds one still, faint ring instead.
  var PING_ECHO_MS = 1600, PING_PULSE_MS = 1800, PING_PULSES = 5, PING_BREATH_MS = 6000;
  var PING_SETTLE_MS = PING_ECHO_MS + PING_PULSES * PING_PULSE_MS;
  function pingRing(t, still) {
    if (still) return { size: 6, grow: 1, alpha: 0.35 };
    var g;
    if (t < PING_ECHO_MS) {
      g = t / PING_ECHO_MS;
      return { size: 26, grow: g, alpha: 0.9 * (1 - g) };
    }
    if (t < PING_SETTLE_MS) {
      g = ((t - PING_ECHO_MS) % PING_PULSE_MS) / PING_PULSE_MS;
      return { size: 14, grow: g, alpha: 0.45 * (1 - g) };
    }
    g = ((t - PING_SETTLE_MS) % PING_BREATH_MS) / PING_BREATH_MS;
    return { size: 10, grow: g, alpha: 0.16 * (1 - g) };
  }

  function init(rootEl) {
    var el = rootEl.querySelector && rootEl.querySelector("[data-map]");
    if (!el || el.getAttribute("data-map-bound")) return;
    el.setAttribute("data-map-bound", "1");
    var src = el.getAttribute("data-src");
    if (!src || !window.fetch || !window.Path2D || !window.ResizeObserver) return;
    var url = location.pathname + location.search;
    loadPayload(src).then(function (P) {
      if (!el.isConnected) return;
      mount(el, P, url);
    }).catch(function () {
      var st = el.querySelector(".map-status");
      if (st) st.textContent = "The map could not be loaded. Reload the page to try again.";
    });
  }

  // This script loads only with the map page, after the shell's
  // first content-ready has fired: run for the document as it
  // stands, then for every swap that brings a map back.
  if (typeof window !== "undefined") {
    if (document.readyState === "loading") {
      document.addEventListener("DOMContentLoaded", function () { init(document); });
    } else {
      init(document);
    }
    if (window.EveSynapseContent && window.EveSynapseContent.onReady) {
      window.EveSynapseContent.onReady(init);
    }
  }

  // Exposed for the node tests only (jstest/map_test.js).
  if (typeof module !== "undefined" && module.exports) {
    module.exports = { bridgeZone: bridgeZone, orbit3: orbit3, swapStops: swapStops, secRounded: secRounded, secTier: secTier, secText: secText, gateClass: gateClass, gateBatch: gateBatch, prepare: prepare, regionLabelAlpha: regionLabelAlpha, labelTier: labelTier, boxesOverlap: boxesOverlap, wheelZoomFactor: wheelZoomFactor, pickReach: pickReach, pickScore: pickScore, routeFitScale: routeFitScale, formatView: formatView, parseView: parseView, viewFits: viewFits, sovPalette: sovPalette, territoryField: territoryField, territoryPieces: territoryPieces, territoryLoops: territoryLoops,
      frameX: frameX, frameY: frameY, sovFieldKey: sovFieldKey, resolveProj: resolveProj, PROJ_PREF_KEY: PROJ_PREF_KEY,
      joinLayers: joinLayers, heatT: heatT, allianceHue: allianceHue, threatLevel: threatLevel,
      routeCost: routeCost, planRoute: planRoute, planTrip: planTrip, pointsAt: pointsAt, tripCosts: tripCosts, bestOrder: bestOrder, avoidMask: avoidMask, avoidCost: avoidCost, routeSummary: routeSummary, joinIntel: joinIntel,
      jumpRange: jumpRange, joinJump: joinJump, jumpNeighbours: jumpNeighbours, jumpFatigue: jumpFatigue,
      pingRing: pingRing, PING_SETTLE_MS: PING_SETTLE_MS };
  }
})();
