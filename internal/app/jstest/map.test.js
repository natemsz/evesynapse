"use strict";
// map.js's pure parts: security as EVE shows it (core_linkfuncs.go
// secRound, mirrored), and the graph the map derives from its payload
// -- adjacency, each region's exits to its neighbours, and region
// bounds -- on a three-region toy universe.
const assert = require("node:assert");
const test = require("node:test");
const path = require("node:path");

const map = require(path.join(__dirname, "..", "static", "map.js"));

test("security rounds and colors like the server", () => {
  const cases = [
    [1.0, "1.0", 10], [0.45, "0.5", 5], [0.449, "0.4", 4],
    [0.04, "0.1", 1], [0.0, "0.0", 0], [-0.04, "0.0", 0], [-0.05, "-0.1", 0], [-0.46, "-0.5", 0]
  ];
  for (const [s, text, tier] of cases) {
    assert.strictEqual(map.secText(s), text, "text for " + s);
    assert.strictEqual(map.secTier(s), tier, "tier for " + s);
  }
});

test("gate lines wear the lower end's class, dashed across a border", () => {
  // The class is the lower-security endpoint's: the dangerous
  // end of the jump decides.
  assert.strictEqual(map.gateClass(0.9, 0.5), 0, "both ends high");
  assert.strictEqual(map.gateClass(0.45, 1.0), 0, "0.45 is the high boundary");
  assert.strictEqual(map.gateClass(0.9, 0.44), 1, "a low end makes a low line");
  assert.strictEqual(map.gateClass(0.05, 0.3), 1, "0.05 is the low boundary");
  assert.strictEqual(map.gateClass(0.9, 0.049), 2, "below 0.05 is null");
  assert.strictEqual(map.gateClass(-0.3, 0.9), 2, "a null end makes a null line");
  // The batch is the class, plus 3 when the jump crosses a
  // region border (drawn dashed).
  assert.strictEqual(map.gateBatch(0.9, 0.8, 0, 0), 0, "in-region high: solid high");
  assert.strictEqual(map.gateBatch(0.9, 0.8, 0, 1), 3, "cross-region high: dashed high");
  assert.strictEqual(map.gateBatch(0.2, 0.9, 0, 0), 1, "in-region low: solid low");
  assert.strictEqual(map.gateBatch(0.2, 0.9, 0, 1), 4, "cross-region low: dashed low");
  assert.strictEqual(map.gateBatch(-0.1, 0.2, 2, 2), 2, "in-region null: solid null");
  assert.strictEqual(map.gateBatch(-0.1, 0.2, 2, 3), 5, "cross-region null: dashed null");
});

test("prepare derives adjacency, exits and bounds", () => {
  const P = {
    v: 1,
    regions: [
      { id: 10, name: "Alpha", x: 0, y: 0 },
      { id: 20, name: "Beta", x: 0, y: 0 },
      { id: 30, name: "Gamma", x: 0, y: 0 }
    ],
    cons: [{ id: 1, name: "A1", r: 0 }, { id: 2, name: "B1", r: 1 }, { id: 3, name: "G1", r: 2 }],
    sys: {
      id: [101, 102, 201, 301], n: ["Aone", "Atwo", "Bone", "Gone"],
      x: [0, 100, 500, 900], y: [0, 50, 500, 900], s: [0.9, 0.5, -0.2, 0.3],
      r: [0, 0, 1, 2], c: [0, 0, 1, 2],
      f: [0, 0, 0, 0]
    },
    gates: [0, 1, 1, 2, 2, 3]
  };
  const G = map.prepare(P);
  assert.deepStrictEqual(G.adj.map((a) => a.slice().sort()), [[1], [0, 2], [1, 3], [2]]);
  // Alpha leaves through Atwo to Bone; Beta both ways; Gamma back to Beta.
  assert.deepStrictEqual(G.exits[0], [[1, 2]]);
  assert.deepStrictEqual(G.exits[1].sort(), [[2, 1], [2, 3]]);
  assert.deepStrictEqual(G.exits[2], [[3, 2]]);
  assert.deepStrictEqual(G.bounds[0], [0, 0, 100, 50]);
  // Constellation label points are the member means, per frame;
  // a payload with no projected frame falls back to the true one.
  assert.deepStrictEqual(G.consU, [[50, 25], [500, 500], [900, 900]]);
  assert.deepStrictEqual(G.consP, [[50, 25], [500, 500], [900, 900]]);
  assert.strictEqual(G.byID[201], 2);
  assert.strictEqual(G.regionByID[30], 2);
  assert.strictEqual(map.prepare(P), G, "derived once per payload");
});

test("prepare carries the projected frame, falling back to the true one", () => {
  const base = {
    v: 2,
    regions: [{ id: 10, name: "Alpha", x: 50, y: 25, px: 60, py: 30 }],
    cons: [{ id: 1, name: "A1", r: 0 }],
    sys: {
      id: [101, 102], n: ["One", "Two"], x: [0, 100], y: [0, 50],
      px: [10, 130], py: [5, 80],
      s: [0.9, 0.5], r: [0, 0], c: [0, 0], f: [0, 0]
    },
    gates: [0, 1]
  };
  const G = map.prepare(base);
  assert.deepStrictEqual(G.px, [10, 130]);
  assert.deepStrictEqual(G.py, [5, 80]);
  assert.deepStrictEqual(G.pbounds[0], [10, 5, 130, 80], "projected region bounds");
  assert.deepStrictEqual(G.consU[0], [50, 25], "constellation point in the true frame");
  assert.deepStrictEqual(G.consP[0], [70, 42.5], "constellation point in the projected frame");
  assert.strictEqual(G.projW, 130);
  // An older payload without the projected frame: true positions stand in.
  const old = JSON.parse(JSON.stringify(base));
  delete old.sys.px; delete old.sys.py; delete old._g;
  const G2 = map.prepare(old);
  assert.deepStrictEqual(G2.px, [0, 100]);
  assert.deepStrictEqual(G2.pbounds[0], [0, 0, 100, 50]);
});

test("region names stay visible and zoom entry needs the preference", () => {
  // Full strength while region names are the picture, then a
  // floor: however deep the zoom, the name stays readable and
  // clickable.
  assert.strictEqual(map.regionLabelAlpha(1), 1);
  assert.strictEqual(map.regionLabelAlpha(6), 1);
  assert.ok(map.regionLabelAlpha(12) < 1 && map.regionLabelAlpha(12) >= 0.55,
    "thinned but present at f=12, got " + map.regionLabelAlpha(12));
  assert.strictEqual(map.regionLabelAlpha(60), 0.55, "floor at deep zoom");
});

test("system names are rationed by zoom tier", () => {
  // Tier 0: region names are the picture, no system names.
  assert.strictEqual(map.labelTier(1), 0);
  assert.strictEqual(map.labelTier(6), 0, "the widest tier runs to zoom 6");
  // Tier 1: a few regions fill the view, prominent systems only.
  assert.strictEqual(map.labelTier(6.5), 1);
  assert.strictEqual(map.labelTier(24), 1);
  // Tier 2: a single region or less, every system in view named.
  assert.strictEqual(map.labelTier(24.5), 2);
  assert.strictEqual(map.labelTier(60), 2, "the deepest universe zoom");
});

test("the middle tier names the front of the precedence line, capped", () => {
  const line = Array.from({ length: 300 }, (_, i) => i);
  const picked = map.midTierLabels(line, map.LABEL_MID_CAP);
  assert.strictEqual(picked.length, 120, "the cap is the tier's bound");
  assert.deepStrictEqual(picked, line.slice(0, 120), "best first, order kept");
  assert.deepStrictEqual(map.midTierLabels([5, 4], map.LABEL_MID_CAP), [5, 4],
    "under the cap the line passes through");
});

test("label collision: greedy in precedence order, touching is not overlap", () => {
  assert.strictEqual(map.boxesOverlap(0, 0, 50, 10, [25, 5, 50, 10]), true, "crossing boxes collide");
  assert.strictEqual(map.boxesOverlap(0, 0, 50, 10, [10, 2, 10, 4]), true, "a box inside another collides");
  assert.strictEqual(map.boxesOverlap(0, 0, 50, 10, [50, 0, 50, 10]), false, "edges that touch do not collide");
  assert.strictEqual(map.boxesOverlap(0, 0, 50, 10, [60, 30, 50, 10]), false, "apart is apart");
  // The placement rule itself: walk in precedence order, a name
  // is skipped when its box would land on one already placed.
  const placed = [], skipped = [];
  const greedy = (boxes) => {
    const kept = [];
    for (const b of boxes) {
      if (kept.some((o) => map.boxesOverlap(b[0], b[1], b[2], b[3], o))) skipped.push(b);
      else { kept.push(b); placed.push(b); }
    }
    return kept;
  };
  const order = [[0, 0, 50, 10], [25, 5, 50, 10], [100, 0, 50, 10], [110, 2, 50, 10]];
  assert.deepStrictEqual(greedy(order), [[0, 0, 50, 10], [100, 0, 50, 10]],
    "the first in line wins its ground; the overlapping later names skip");
  assert.strictEqual(skipped.length, 2);
});

test("label precedence follows the payload's prominence, degree before it", () => {
  const base = {
    v: 3,
    regions: [{ id: 10, name: "Alpha", x: 0, y: 0 }],
    cons: [],
    sys: {
      id: [101, 102, 103], n: ["Hub", "Quiet", "Junction"],
      x: [0, 10, 20], y: [0, 0, 0], s: [0.9, 0.9, 0.9],
      r: [0, 0, 0], c: [-1, -1, -1], f: [0, 0, 0]
    },
    gates: [0, 1, 0, 2]
  };
  // Degrees: Hub 2, Quiet 1, Junction 1 (Quiet first on the ID tie).
  assert.deepStrictEqual(map.prepare(base).prio, [0, 1, 2], "no prominence array: gate degree, then ID");
  const withProm = JSON.parse(JSON.stringify(base));
  withProm.sys.p = [0, 500, 130];
  delete withProm._g;
  assert.deepStrictEqual(map.prepare(withProm).prio, [1, 2, 0],
    "prominence outranks degree: the quiet station system leads, the bare hub of gates last");
});

test("live layers join onto the map's systems", () => {
  const P = {
    v: 1,
    regions: [{ id: 10, name: "Alpha", x: 0, y: 0 }],
    cons: [{ id: 1, name: "A1", r: 0 }],
    sys: {
      id: [101, 102, 103], n: ["One", "Two", "Three"], x: [0, 10, 20], y: [0, 0, 0],
      s: [0.9, -0.3, -0.5], r: [0, 0, 0], c: [0, 0, 0], f: [0, 0, 0]
    },
    gates: [0, 1, 1, 2]
  };
  const L = {
    kills: { at: 1, id: [102, 999], ship: [3, 9], pod: [1, 9], npc: [0, 9] },
    jumps: { at: 1, id: [101], n: [500] },
    sov: { at: 1, id: [102, 103], a: [0, -1], f: [0, 500010] },
    alliances: [{ id: 99003581, name: "Fraternity." }],
    fw: { at: 1, id: [101], occ: [500001], own: [500004], state: ["vulnerable"], pct: [100] },
    inc: { at: 1, list: [{ cons: 1, staging: 103, sys: [102, 103], state: "established", inf: 0.5, boss: false, f: 500019 }] },
    factions: [{ id: 500001, name: "Caldari State" }],
    battles: { at: 1, list: [
      { id: 9, sys: 103, who: "A vs B", pilots: 400, value: 4e11, isk: "400 B", at: 5 },
      { id: 8, sys: 102, who: "C vs D", pilots: 30, value: 1e11, isk: "100 B", at: 6 },
      { id: 7, sys: 103, who: "A vs D", pilots: 20, value: 1e9, isk: "1 B", at: 7 },
      { id: 6, sys: 999, who: "E vs F", pilots: 20, value: 1e9, isk: "1 B", at: 7 }] }
  };
  const J = map.joinLayers(P, L);
  assert.deepStrictEqual(Array.from(J.kills), [0, 4, 0], "ship + pod, unknown systems dropped");
  assert.strictEqual(J.max.kills, 4);
  assert.strictEqual(J.max.jumps, 500);
  assert.deepStrictEqual(Array.from(J.sovA), [-1, 0, -1]);
  assert.strictEqual(J.sovF[2], 500010);
  assert.deepStrictEqual(J.allianceMembers, [[1]]);
  assert.strictEqual(J.fwState[0], 3, "vulnerable");
  assert.deepStrictEqual(Array.from(J.inc), [0, 1, 2], "infested, and staging wins");
  assert.strictEqual(J.factions[500001], "Caldari State");
  assert.deepStrictEqual(J.battles.map((b) => [b.s, b.id, b.n, b.size]), [[2, 9, 2, 1], [1, 8, 1, 0.5]],
    "one battle a system, its costliest, sized by ISK against the top one");
  assert.deepStrictEqual(Array.from(J.battleOf), [-1, 1, 0]);
  assert.strictEqual(map.heatT(0, 10), 0);
  assert.strictEqual(map.heatT(10, 10), 1);
  assert.ok(map.heatT(1, 1000) > 0 && map.heatT(1, 1000) < 0.2, "log scale keeps a lone kill visible but faint");
  assert.notStrictEqual(map.allianceHue(99003581), map.allianceHue(99003582), "neighbouring IDs, different hues");
});

test("threat joins with levels, camps and spillover along the gates", () => {
  const P = {
    v: 1,
    regions: [{ id: 10, name: "Alpha", x: 0, y: 0 }],
    cons: [{ id: 1, name: "A1", r: 0 }],
    sys: {
      id: [101, 102, 103], n: ["One", "Two", "Three"], x: [0, 10, 20], y: [0, 0, 0],
      s: [0.9, -0.3, -0.5], r: [0, 0, 0], c: [0, 0, 0], f: [0, 0, 0]
    },
    gates: [0, 1, 1, 2]
  };
  const J = map.joinLayers(P, {
    threat: { at: 1, id: [102], s: [600], k1: [4], last: [1000],
      camps: [{ sys: 102, n: 3, kind: "alliance", gid: 99, group: "The Campers", since: 900 }] }
  });
  assert.strictEqual(J.threat[1], 6);
  assert.strictEqual(J.threatHour[1], 4);
  assert.strictEqual(J.camps.length, 1);
  assert.strictEqual(J.campOf[1], 0);
  assert.ok(Math.abs(J.spill[0] - 1.8) < 1e-6 && Math.abs(J.spill[2] - 1.8) < 1e-6, "neighbours carry 30%");
  assert.strictEqual(J.spill[1], 0, "the hot system's own neighbours are quiet");
  assert.deepStrictEqual([0, 0.4, 0.5, 2, 5, 10, 40].map(map.threatLevel), [0, 0, 1, 2, 3, 4, 4]);
});

test("best order finds the shortest way through the stops", () => {
  // Systems on a line, the stops given out of order: the start at 0,
  // the destination past the last stop.
  const line = (at) => at.map((a) => at.map((b) => Math.abs(a - b)));
  assert.deepStrictEqual(map.bestOrder(line([0, 3, 1, 2, 4])), [2, 3, 1]);
  assert.deepStrictEqual(map.bestOrder(line([0, 1, 2, 3])), [1, 2], "already best stays as it is");
  // Past the exact limit the search must still sort a line of 18.
  const far = [0, 11, 3, 17, 8, 1, 14, 6, 18, 10, 2, 16, 5, 13, 7, 12, 4, 15, 9, 19];
  assert.deepStrictEqual(map.bestOrder(line(far)).map((k) => far[k]), Array.from({ length: 18 }, (_, k) => k + 1));
  // A stop nothing reaches leaves the order alone.
  const cut = line([0, 2, 1, 3]).map((r) => r.map((v, k) => (k === 1 ? Infinity : v)));
  assert.deepStrictEqual(map.bestOrder(cut), [1, 2]);
});

test("routes plan shortest first and bend around danger when asked", () => {
  // A - B - C is the short way; A - D - E - C detours. B is camped.
  const P = {
    v: 1,
    regions: [{ id: 10, name: "Alpha", x: 0, y: 0 }],
    cons: [],
    sys: {
      id: [101, 102, 103, 104, 105], n: ["A", "B", "C", "D", "E"],
      x: [0, 10, 20, 0, 20], y: [0, 0, 0, 10, 10],
      s: [0.9, 0.9, 0.9, 0.9, 0.9], r: [0, 0, 0, 0, 0], c: [-1, -1, -1, -1, -1],
      f: [0, 0, 0, 0, 0]
    },
    gates: [0, 1, 1, 2, 0, 3, 3, 4, 4, 2]
  };
  const G = map.prepare(P);
  const LY = { threat: new Float64Array(5), spill: new Float64Array(5), campOf: new Int32Array(5).fill(-1), camps: [{}] };
  LY.campOf[1] = 0;

  assert.deepStrictEqual(map.planRoute(G, 0, 2, map.routeCost(G, LY, "short")), [0, 1, 2],
    "shortest takes the camped gate");
  assert.deepStrictEqual(map.planRoute(G, 0, 2, map.routeCost(G, LY, "calm")), [0, 3, 4, 2],
    "calm pays jumps to skirt the camp");
  assert.strictEqual(map.planRoute(G, 0, 2, map.routeCost(G, null, "short")).length, 3,
    "no layer loaded still plans");

  // A trip visits its stops in order; a place to avoid is gone round,
  // and crossed only when there is no other way.
  const flat = map.routeCost(G, LY, "short");
  assert.deepStrictEqual(map.planTrip(G, [0, 4, 2], flat).path, [0, 3, 4, 2], "by way of E");
  assert.deepStrictEqual(map.planTrip(G, [0, 1, 0], flat).path, [0, 1, 0], "there and back");
  assert.deepStrictEqual(map.pointsAt([0, 1, 0, 3], [0, 0, 3]), [0, 2, 3]);
  assert.strictEqual(map.pointsAt([0, 1, 2], [0, 4, 2]), null, "a path that misses a stop");
  const round = map.avoidCost(flat, map.avoidMask(P, G, [102]));
  assert.deepStrictEqual(map.planRoute(G, 0, 2, round), [0, 3, 4, 2], "round B");
  const shut = map.avoidCost(flat, map.avoidMask(P, G, [102, 104]));
  assert.deepStrictEqual(map.planRoute(G, 0, 2, shut), [0, 1, 2], "both ways are avoided: the shorter one");
  assert.deepStrictEqual(Array.from(map.avoidMask(P, G, [10])), [1, 1, 1, 1, 1], "a region covers its systems");
  assert.strictEqual(map.avoidMask(P, G, [999]), null);

  const sum = map.routeSummary(G, LY, [0, 1, 2]);
  assert.strictEqual(sum.jumps, 2);
  assert.deepStrictEqual(sum.camps, [1], "the camp on the way is named");
  const twice = map.routeSummary(G, LY, [0, 1, 0, 1, 2]);
  assert.deepStrictEqual([twice.jumps, twice.camps], [4, [1]], "a camp passed twice is named once");
  const calm = map.routeSummary(G, LY, [0, 3, 4, 2]);
  assert.strictEqual(calm.jumps, 3);
  assert.deepStrictEqual(calm.camps, []);

  // Intel: hostiles reported in B a minute ago, D reported then
  // cleared, E's report past its half hour.
  const now = 100000;
  const I = map.joinIntel(G, {
    channels: [{ id: 1, name: "Home", post: true }],
    reports: [
      { id: 1, ch: 1, sys: 102, n: 4, at: now - 60 },
      { id: 2, ch: 1, sys: 104, n: 2, at: now - 600 },
      { id: 3, ch: 1, sys: 104, n: 0, clear: true, at: now - 120 },
      { id: 4, ch: 1, sys: 105, n: 9, at: now - 4000 },
      { id: 5, ch: 1, sys: 999, n: 1, at: now }
    ]
  }, now);
  assert.strictEqual(I.hostile, 1, "one system with live hostiles");
  assert.strictEqual(I.clear, 1, "a newer clear clears a system");
  assert.ok(I.prices[1] > 150 && I.prices[3] === 0 && I.prices[4] === 0, "only fresh hostiles cost");
  assert.deepStrictEqual(I.bySys[3].map((r) => r.id), [3, 2], "a system's reports newest first");
  assert.deepStrictEqual(I.systems, [1, 3], "the newest report's system leads, so its words are placed first");
  assert.strictEqual(I.bySys[4], undefined, "a report past its half hour is gone");
  // A report is not danger: no route steers around it, but a route
  // through it names it.
  assert.deepStrictEqual(map.planRoute(G, 0, 2, map.routeCost(G, null, "calm")), [0, 1, 2], "calm does not skirt reported systems");
  assert.deepStrictEqual(map.planRoute(G, 0, 2, map.routeCost(G, null, "safe")), [0, 1, 2], "nor does safer");
  assert.deepStrictEqual(map.routeSummary(G, null, [0, 1, 2], I.prices).reported, [1], "the route names the reported system");
});

test("jump drives: range, cyno-legal landings, routes and fatigue", () => {
  // Five systems on a line, 3 LY apart: A (high-sec) B C D (null), E in Pochven.
  const P = {
    v: 1,
    regions: [{ id: 10, name: "Alpha", x: 0, y: 0 }, { id: 10000070, name: "Pochven", x: 0, y: 0 }],
    cons: [],
    sys: {
      id: [201, 202, 203, 204, 205], n: ["A", "B", "C", "D", "E"],
      x: [0, 10, 20, 30, 40], y: [0, 0, 0, 0, 0],
      s: [0.9, -0.2, -0.3, -0.4, -0.5], r: [0, 0, 0, 0, 1], c: [-1, -1, -1, -1, -1],
      f: [0, 0, 0, 0, 0]
    },
    gates: [0, 1, 1, 2, 2, 3]
  };
  const G = map.prepare(P);
  const J = map.joinJump(G, {
    ships: [{ t: 1, n: "Ark", g: "Jump Freighter", r: 5, f: 0.1 }],
    id: [201, 202, 203, 204, 205], region: [10, 10, 10, 10, 10000070],
    x: [0, 3, 6, 9, 12], y: [0, 0, 0, 0, 0], z: [0, 0, 0, 0, 0]
  });
  assert.strictEqual(map.jumpRange(5, 5), 10, "JDC V doubles the range");
  assert.strictEqual(map.jumpRange(3.5, 0), 3.5);
  assert.deepStrictEqual(Array.from(J.dest), [0, 1, 1, 1, 0], "no cyno in high-sec or Pochven");
  assert.deepStrictEqual(map.jumpNeighbours(J, 0, 6).sort(), [1, 2], "within 6 LY, landable");
  const hop = (R) => (u) => map.jumpNeighbours(J, u, R);
  const two = map.planRoute(G, 0, 3, () => 1, hop(6));
  assert.strictEqual(two.length, 3, "fewest jumps: two (A-B-D and A-C-D tie)");
  assert.ok(two[0] === 0 && two[2] === 3 && J.dest[two[1]] === 1, "through a cyno-legal system");
  assert.deepStrictEqual(map.planRoute(G, 0, 3, () => 1, hop(3)), [0, 1, 2, 3], "a shorter range takes more cynos");
  assert.strictEqual(map.planRoute(G, 0, 4, () => 1, hop(10)), null, "nothing lands in Pochven");
  // Gates plus a one-way bridge from A to D.
  const bridged = (u) => (u === 0 ? G.adj[0].concat([3]) : G.adj[u]);
  assert.deepStrictEqual(map.planRoute(G, 0, 3, () => 1, bridged), [0, 3], "a jump bridge is a shortcut");
  assert.deepStrictEqual(map.planRoute(G, 3, 0, () => 1, bridged), [3, 2, 1, 0], "and one-way");
  // Fatigue, by CCP's rules.
  assert.deepStrictEqual(map.jumpFatigue([5], 1, 0), { fatigue: 60, waits: 0 });
  assert.deepStrictEqual(map.jumpFatigue([5, 5], 1, 0), { fatigue: 300, waits: 6 }, "capped at 5 hours");
  assert.deepStrictEqual(map.jumpFatigue([10], 0.1, 0), { fatigue: 20, waits: 0 }, "a jump freighter counts a tenth of the distance");
});

test("bridge cost zones follow CCP's bands from the capital", () => {
  const z = (ly) => [map.bridgeZone(ly).zone, map.bridgeZone(ly).mult];
  assert.deepStrictEqual(z(0), [1, 0], "the capital itself is free");
  assert.deepStrictEqual(z(5.04), [1, 0], "counted to a tenth: 5.0 is still zone 1");
  assert.deepStrictEqual(z(5.1), [2, 2]);
  assert.deepStrictEqual(z(12), [3, 6]);
  assert.deepStrictEqual(z(20), [4, 9]);
  assert.deepStrictEqual(z(20.1), [5, 15]);
  assert.deepStrictEqual(z(NaN), [5, 15], "no known distance pays the full rate");
});

test("3D: straight down is the 2D map, tilting raises height on screen", () => {
  const o = [0, 0, 0];
  assert.deepStrictEqual(map.orbit3(3, 4, 7, 0, 0, o).slice(0, 2), [3, 4], "no tilt: height does not move a system");
  map.orbit3(0, 0, 10, 0, Math.PI / 2, o);
  assert.ok(Math.abs(o[1] + 10) < 1e-9, "edge on: 10 up is 10 up the screen");
  map.orbit3(5, 0, 0, Math.PI / 2, 0, o);
  assert.ok(Math.abs(o[0]) < 1e-9 && Math.abs(o[1] - 5) < 1e-9, "a quarter turn swings east to south");
  // A line A B C D: B can be swapped for anything both A and C reach.
  const near = { 0: [1, 4], 1: [0, 2, 4], 2: [1, 3, 4], 3: [2], 4: [0, 1, 2] };
  assert.deepStrictEqual(map.swapStops([0, 1, 2, 3], (u) => near[u]), [[4], []], "D reaches only C: C has no stand-in");
});

test("zoomed-out picking prefers the system with something on it", () => {
  // A bare system has a 14px reach; a hot one reaches 24px.
  assert.strictEqual(map.pickReach(0), 14);
  assert.strictEqual(map.pickReach(1), 24);
  const dot = 3;
  // At the same distance the hot system wins; a somewhat farther
  // hot system (12px) still beats a bare neighbour (10px).
  assert.ok(map.pickScore(100, 1, dot) < map.pickScore(100, 0, dot));
  assert.ok(map.pickScore(144, 1, dot) < map.pickScore(100, 0, dot));
  // A system right under the pointer beats a hot one nearby.
  assert.ok(map.pickScore(4, 0, dot) < map.pickScore(20, 1, dot));
});

test("route fit zooms to the route's span in the free canvas", () => {
  // 100x50 world span into 1000x500 free px with 48px pad: the
  // tighter (vertical) side decides.
  assert.strictEqual(map.routeFitScale(100, 50, 1000, 500, 48), (500 - 96) / 50);
  assert.strictEqual(map.routeFitScale(0, 0, 1000, 500, 48), 404, "a point route is not divided by zero");
});

test("sov palette keeps holders' colors apart", () => {
  const pal = map.sovPalette([300, 200, 100, 50, 10]);
  // Indexed like the input, largest holder first.
  assert.strictEqual(pal.length, 5);
  assert.strictEqual(pal[0][0], 0, "the largest holder takes the first hue");
  const hues = pal.map((p) => p[0]);
  for (let a = 0; a < hues.length; a++) for (let b = a + 1; b < hues.length; b++) {
    const d = Math.min(Math.abs(hues[a] - hues[b]), 360 - Math.abs(hues[a] - hues[b]));
    assert.ok(d >= 30, "hues " + hues[a] + " and " + hues[b] + " are " + d + "deg apart");
  }
  // A crowded map: no two of a dozen holders share a near hue,
  // and repeats at least differ in lightness.
  const many = map.sovPalette(Array.from({ length: 12 }, (_, i) => 100 - i));
  for (let a = 0; a < 12; a++) for (let b = a + 1; b < 12; b++) {
    const d = Math.min(Math.abs(many[a][0] - many[b][0]), 360 - Math.abs(many[a][0] - many[b][0]));
    assert.ok(d >= 15 || many[a][1] !== many[b][1], "holders " + a + " and " + b + " too similar");
  }
});

test("share views round-trip centre and zoom", () => {
  assert.strictEqual(map.formatView(1234.4, -56.6, 2.34567), "1234,-57,2.346");
  assert.deepStrictEqual(map.parseView("1234,-57,2.346"), { x: 1234, y: -57, f: 2.346 });
  assert.deepStrictEqual(map.parseView(map.formatView(0, 0, 1)), { x: 0, y: 0, f: 1 });
  assert.strictEqual(map.parseView(""), null);
  assert.strictEqual(map.parseView("1,2"), null);
  assert.strictEqual(map.parseView("a,b,c"), null);
  assert.strictEqual(map.parseView("1,2,0"), null, "no zoom, no view");
  assert.strictEqual(map.parseView(null), null);
});

test("a shared view outside what is showing is ignored", () => {
  var region = [-60, -60, 1060, 860];
  assert.ok(map.viewFits({ x: 500, y: 425, f: 1 }, region));
  assert.ok(map.viewFits({ x: -200, y: 900, f: 1 }, region), "a little past the edge is fine");
  assert.ok(!map.viewFits({ x: 4212, y: 5507, f: 4.221 }, region), "a New Eden view under a region's name");
});

test("mousewheel zooms, never pans", () => {
  // Wheel up zooms in, wheel down zooms out, whatever the notch
  // size -- including the small, fractional deltas a smooth-scroll
  // mouse sends, which must not be read as a touchpad and panned.
  assert.ok(map.wheelZoomFactor(-120, false) > 1, "wheel up zooms in");
  assert.ok(map.wheelZoomFactor(-33.3, false) > 1, "small wheel tick zooms in");
  assert.ok(map.wheelZoomFactor(120, false) < 1, "wheel down zooms out");
  assert.ok(map.wheelZoomFactor(33.3, false) < 1, "small wheel tick zooms out");
  assert.strictEqual(map.wheelZoomFactor(0, false), 1, "no delta, no zoom");
  // A pinch (ctrlKey wheel) zooms faster than a plain tick.
  assert.ok(map.wheelZoomFactor(-10, true) > map.wheelZoomFactor(-10, false), "pinch zooms faster");
});

test("territory: split between holders, one body where systems are near, each system on its own ground", () => {
  const src = (list) => ({ o: list.map((p) => p[0]), x: list.map((p) => p[1]), y: list.map((p) => p[2]), w: list.map(() => 1) });
  const B = [0, 0, 200, 100], field = (list, reach) => map.territoryField(src(list), B, 400, 10, reach);
  // One system: one closed, round outline.
  let F = field([[0, 50, 50]], 4);
  let loops = map.territoryLoops(F, 0, 0.6);
  assert.strictEqual(loops.length, 1);
  const r = loops[0].map((p) => Math.hypot(p[0] - 50, p[1] - 50));
  assert.ok(Math.max(...r) - Math.min(...r) < 1, "round: " + Math.min(...r) + ".." + Math.max(...r));
  // Two holders side by side: the border runs down the middle.
  F = field([[0, 80, 50], [1, 120, 50]], 15);
  const left = map.territoryLoops(F, 0, 0.1)[0], right = map.territoryLoops(F, 1, 0.1)[0];
  const atMid = (lp) => lp.filter((p) => Math.abs(p[1] - 50) < 2).map((p) => p[0]);
  assert.ok(Math.abs(Math.max(...atMid(left)) - 100) < 1.5, "left holder ends at the middle");
  assert.ok(Math.abs(Math.min(...atMid(right)) - 100) < 1.5, "right holder starts at the middle");
  // One holder's systems: apart when far, one body when near, and a
  // lone system among them keeps the ground it stands on.
  assert.strictEqual(map.territoryLoops(field([[0, 30, 50], [0, 170, 50]], 4), 0, 0.6).length, 2);
  assert.strictEqual(map.territoryLoops(field([[0, 90, 50], [0, 110, 50]], 4), 0, 0.6).length, 1);
  F = field([[1, 100, 50], [0, 90, 50], [0, 110, 50], [0, 100, 40], [0, 100, 60]], 15);
  assert.strictEqual(F.who[Math.floor(50 / F.cell) * F.gw + Math.floor(100 / F.cell)], 1);
  // Where three or four borders meet, no gap is left between them. (The
  // rounding at the edge of this small field reaches in to 0.69.)
  const inside = (loop, x, y) => loop.reduce((odd, [x1, y1], i) => {
    const [x2, y2] = loop[(i + 1) % loop.length];
    return (y1 > y) !== (y2 > y) && x < x1 + (y - y1) / (y2 - y1) * (x2 - x1) ? !odd : odd;
  }, false);
  for (const [holders, w] of [[[0, 0, 1, 2], [1, 1, 1, 1]], [[0, 1, 2, 0], [0.6, 1, 1, 0.6]], [[0, 1, 2, 3], [1, 0.7, 0.8, 0.9]], [[0, 1, 1, 0], [1, 1, 1, 1]]]) {
    F = map.territoryField({ o: holders, x: [0.5, 1.5, 0.5, 1.5], y: [0.5, 0.5, 1.5, 1.5], w: w }, [0, 0, 2, 2], 2, 1, 4);
    const loops = [0, 1, 2, 3].flatMap((o) => map.territoryLoops(F, o, 0.6));
    for (let y = 0.7; y < 1.3; y += 0.0271) for (let x = 0.7; x < 1.3; x += 0.0271) {
      assert(loops.some((loop) => inside(loop, x, y)), "gap at " + x + "," + y + " between " + holders);
    }
  }
  // Two holders across a square's corners: as many pieces as outlines.
  for (const [w0, w1] of [[1, 0.5], [0.5, 1], [0.5, 0.5]]) {
    const at = [[0, 0.5, 0.5, w0], [1, 1.5, 0.5, w1], [1, 0.5, 1.5, w1], [0, 1.5, 1.5, w0]];
    F = map.territoryField({ o: at.map((p) => p[0]), x: at.map((p) => p[1]), y: at.map((p) => p[2]), w: at.map((p) => p[3]) }, [0, 0, 2, 2], 2, 1, 4);
    const pieces = map.territoryPieces(F, 0.6);
    for (const o of [0, 1]) assert.strictEqual(new Set([...pieces].filter((p, q) => F.who[q] === o)).size, map.territoryLoops(F, o, 0.6).length, "holder " + o + " at " + w0 + " to " + w1);
  }
});

test("system coordinates follow the projection setting", () => {
  const P = {
    v: 6,
    regions: [{ id: 10, name: "Alpha", x: 0, y: 0, px: 0, py: 0 }],
    cons: [],
    sys: {
      id: [101, 102], n: ["One", "Two"],
      x: [0, 100], y: [0, 40], px: [9000, 9100], py: [500, 560],
      s: [-0.5, -0.5], r: [0, 0], c: [-1, -1], f: [0, 0]
    },
    gates: [0, 1]
  };
  const G = map.prepare(P), S = P.sys;
  // frameX/frameY are the choice wx/wy draw, pick and measure
  // with, in the universe and in a region alike: the projected
  // frame when the projection is on, the true frame when off.
  assert.strictEqual(map.frameX(G, S, 1, true), 9100);
  assert.strictEqual(map.frameY(G, S, 1, true), 560);
  assert.strictEqual(map.frameX(G, S, 1, false), 100);
  assert.strictEqual(map.frameY(G, S, 1, false), 40);
});

test("territory fields are cached per coordinate frame", () => {
  const P = {
    v: 6,
    regions: [{ id: 10, name: "Alpha", x: 0, y: 0, px: 0, py: 0 }],
    cons: [],
    sys: {
      id: [101, 102], n: ["One", "Two"],
      x: [0, 100], y: [0, 40], px: [9000, 9100], py: [500, 560],
      s: [-0.5, -0.5], r: [0, 0], c: [-1, -1], f: [0, 0]
    },
    gates: [0, 1]
  };
  const G = map.prepare(P), S = P.sys;
  // The view's field cache, kept the way sovField/sovBuild keep
  // it: a field is stored under its key and read back only under
  // the same key, so a frame change can never serve the field
  // traced from the other frame's ground.
  const fields = {};
  const fieldFor = (mode, region, projOn) => {
    const key = map.sovFieldKey(mode, region, true, projOn);
    if (!fields[key]) {
      // A stand-in field: one system's ground, sampled from the
      // frame in use the way sovBuild samples wx/wy.
      fields[key] = [map.frameX(G, S, 0, projOn), map.frameY(G, S, 0, projOn)];
    }
    return fields[key];
  };
  assert.deepStrictEqual(fieldFor("universe", -1, true), [9000, 500], "built from the projected frame");
  assert.deepStrictEqual(fieldFor("universe", -1, false), [0, 0], "toggling the projection builds from the true frame, not the cached projected field");
  assert.deepStrictEqual(fieldFor("universe", -1, true), [9000, 500], "toggling back returns the projected field, still cached");
  assert.deepStrictEqual(fieldFor("region", 0, true), [9000, 500], "a region's field follows the frame too");
  assert.deepStrictEqual(fieldFor("region", 0, false), [0, 0]);
  // The view, the region and the NPC setting still split the key.
  assert.notStrictEqual(map.sovFieldKey("region", 0, true, true), map.sovFieldKey("region", 1, true, true));
  assert.notStrictEqual(map.sovFieldKey("universe", -1, true, true), map.sovFieldKey("universe", -1, false, true));
  assert.strictEqual(map.sovFieldKey("region", 0, true, true), map.sovFieldKey("region", 0, true, true), "stable for the same state");
});

test("the projection resolves on unless a current choice or a link says off", () => {
  // The key the view reads is not the pre-default one: an off
  // stored back when off was the default is never read, so it
  // cannot keep the projection off now.
  assert.notStrictEqual(map.PROJ_PREF_KEY, "evesynapse-map-projection");
  const legacyOnly = { "evesynapse-map-projection": "0" };
  const stored = legacyOnly[map.PROJ_PREF_KEY] ?? null;
  assert.strictEqual(map.resolveProj(stored, null), true, "a legacy off does not carry over");
  assert.strictEqual(map.resolveProj(null, null), true, "nothing remembered: on");
  assert.strictEqual(map.resolveProj("1", null), true, "remembered on: on");
  assert.strictEqual(map.resolveProj("0", null), false, "an explicit off under the current key persists");
  // A link's proj= settles the visit, over any remembered choice.
  assert.strictEqual(map.resolveProj("0", "1"), true, "proj=1 wins over a remembered off");
  assert.strictEqual(map.resolveProj("1", "0"), false, "proj=0 wins over a remembered on");
  assert.strictEqual(map.resolveProj(null, "0"), false, "proj=0 wins with nothing remembered");
});
