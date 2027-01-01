// A static projection of known space. Both files are content-addressed.
// System IDs, not row positions, connect the independent snapshots.
(function () {
  "use strict";
  if (window.esTerritory) return;
  window.esTerritory = true;

  function expand(column, stride) {
    for (let i = stride; i < column.length; i++) column[i] += column[i - stride];
  }

  async function load(url) {
    const response = await fetch(url);
    if (!response.ok) throw new Error("Territory unavailable");
    return response.json();
  }

  function mount(host, map, holders) {
    const canvas = host.querySelector("canvas");
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    const readout = host.querySelector("[data-readout]");
    const hint = readout.textContent;
    const selected = Number(host.dataset.alliance);
    const names = new Map();
    document.querySelectorAll(".sov-filters select[name=alliance] option").forEach(option => {
      names.set(Number(option.value), option.textContent);
    });
    expand(map.id, 1);
    expand(map.x, 1);
    expand(map.y, 1);
    expand(map.g || [], 2);
    expand(holders.id || [], 1);
    const owner = new Map((holders.id || []).map((id, i) => [id, holders.a[i]]));
    const groups = new Map();
    const points = map.id.map((id, i) => {
      const alliance = owner.get(id) || 0;
      const point = { name: map.n[i], alliance, x: 0, y: 0 };
      if (!groups.has(alliance)) groups.set(alliance, []);
      groups.get(alliance).push(point);
      return point;
    });
    const left = Math.min(...map.x), top = Math.min(...map.y);
    const width = Math.max(...map.x) - left, height = Math.max(...map.y) - top;
    let target = null;
    // Keep the gates and dim stars off the pointer-move path.
    const backdrop = document.createElement("canvas");
    let radius, accent, ink;
    function dots(list, size, color, opacity) {
      ctx.fillStyle = color;
      ctx.globalAlpha = opacity;
      ctx.beginPath();
      for (const p of list) {
        ctx.moveTo(p.x + size, p.y);
        ctx.arc(p.x, p.y, size, 0, Math.PI * 2);
      }
      ctx.fill();
    }

    function rebuild() {
      const w = canvas.clientWidth, h = canvas.clientHeight;
      if (!w || !h) return;
      const density = window.devicePixelRatio || 1;
      canvas.width = Math.round(w * density);
      canvas.height = Math.round(h * density);
      ctx.scale(density, density);
      const scale = Math.min((w - 24) / width, (h - 24) / height);
      points.forEach((p, i) => {
        p.x = (map.x[i] - left - width / 2) * scale + w / 2;
        p.y = (map.y[i] - top - height / 2) * scale + h / 2;
      });
      const style = getComputedStyle(canvas);
      const muted = style.getPropertyValue("--muted");
      accent = style.getPropertyValue("--accent");
      ink = style.getPropertyValue("--text");
      ctx.strokeStyle = muted;
      ctx.globalAlpha = 0.22;
      ctx.lineWidth = 0.6;
      ctx.beginPath();
      const gates = map.g || [];
      for (let i = 0; i < gates.length; i += 2) {
        const a = points[gates[i]], b = points[gates[i + 1]];
        ctx.moveTo(a.x, a.y);
        ctx.lineTo(b.x, b.y);
      }
      ctx.stroke();
      radius = Math.max(1, Math.min(2, scale * 24));
      for (const [id, list] of groups) {
        dots(list, radius * 0.7, muted, id ? 0.55 : 0.32);
      }
      backdrop.width = canvas.width;
      backdrop.height = canvas.height;
      backdrop.getContext("2d").drawImage(canvas, 0, 0);
      draw();
    }

    function draw() {
      if (!radius) return;
      const focus = target ? target.alliance : selected;
      ctx.globalAlpha = 1;
      ctx.clearRect(0, 0, canvas.clientWidth, canvas.clientHeight);
      ctx.drawImage(backdrop, 0, 0, canvas.clientWidth, canvas.clientHeight);
      if (!focus) {
        for (const [id, list] of groups) {
          if (!id) continue;
          const color = "hsl(" + (id * 137.508 % 360) + " 73% 67%)";
          dots(list, radius * 3, color, 0.15);
          dots(list, radius, color, 1);
        }
      }
      if (focus && groups.has(focus)) {
        const list = groups.get(focus);
        dots(list, radius * 4, accent, 0.22);
        dots(list, radius * 1.3, accent, 1);
      }
      if (target) {
        ctx.globalAlpha = 1;
        ctx.strokeStyle = ink;
        ctx.lineWidth = 1.5;
        ctx.beginPath();
        ctx.arc(target.x, target.y, 6, 0, Math.PI * 2);
        ctx.stroke();
      }
    }

    function pick(event) {
      let best = null, distance = 100;
      for (const p of points) {
        if (!p.alliance) continue;
        const d = (p.x - event.offsetX) ** 2 + (p.y - event.offsetY) ** 2;
        if (d < distance) {
          best = p;
          distance = d;
        }
      }
      return best;
    }
    let frame = 0;
    function schedule() {
      if (frame) return;
      frame = requestAnimationFrame(() => { frame = 0; draw(); });
    }
    function highlight(p) {
      if (p === target) return;
      target = p;
      canvas.classList.toggle("can-pick", !!p);
      readout.textContent = p ? p.name + " · " + (names.get(p.alliance) || "Alliance #" + p.alliance) +
        " · " + groups.get(p.alliance).length + " systems" : hint;
      schedule();
    }
    canvas.addEventListener("pointermove", event => highlight(pick(event)));
    canvas.addEventListener("pointerleave", () => highlight(null));
    canvas.addEventListener("click", event => {
      const p = pick(event);
      if (p) location.assign("/intel/sov/?alliance=" + p.alliance);
    });
    host.hidden = false;
    const resize = new ResizeObserver(rebuild);
    resize.observe(canvas);
    const theme = new MutationObserver(rebuild);
    theme.observe(document.documentElement, { attributes: true, attributeFilter: ["data-scheme", "data-vision"] });
    dispose = () => {
      resize.disconnect();
      theme.disconnect();
      cancelAnimationFrame(frame);
    };
  }

  let current, dispose;
  function init() {
    const host = document.querySelector("[data-territory]");
    if (host === current) return;
    if (dispose) dispose();
    current = host;
    if (!host) return;
    Promise.all([load(host.dataset.geometry), load(host.dataset.holders)])
      .then(([map, holders]) => {
        if (host === current && host.isConnected) mount(host, map, holders);
      })
      .catch(() => { host.hidden = true; });
  }
  document.addEventListener("evesynapse:content-ready", init);
  init();
})();
