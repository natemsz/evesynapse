// Start before the hero paints. The dialog stays closed without JS, on
// deep links and repeat visits, or when motion or data is limited.
(function () {
  "use strict";
  const dialog = document.querySelector(".ld-intro");
  if (!dialog.showModal || !window.WebGL2RenderingContext) return;
  const motion = matchMedia("(prefers-reduced-motion: no-preference)");
  const link = navigator.connection;
  const canvas = dialog.querySelector("canvas");
  let frame, timeout, replay, decoder, scene;

  function allowed() {
    return motion.matches && !(link && (link.saveData || link.metered ||
      /^(slow-2g|2g|3g)$/.test(link.effectiveType)));
  }

  function meshes() {
    if (!decoder) decoder = new Promise((resolve, reject) => {
      const script = document.createElement("script");
      script.src = dialog.dataset.meshes;
      script.onload = () => resolve(window.FitHolo.loadMesh);
      script.onerror = reject;
      document.head.append(script);
    });
    return decoder;
  }

  function stop() {
    clearTimeout(timeout);
    cancelAnimationFrame(frame);
    if (dialog.open) dialog.close();
    if (scene) scene.dispose();
    scene = null;
    dialog.classList.remove("in-flight", "arriving");
  }

  async function play() {
    if (dialog.open || !allowed()) return;
    document.body.classList.remove("ld-arrival");
    dialog.showModal();
    dialog.dispatchEvent(new Event("flyby"));
    timeout = setTimeout(stop, 8000);
    try {
      const renderer = await import(dialog.dataset.renderer);
      if (!dialog.open) return;
      const view = scene = renderer.createFleet(canvas);
      let start = performance.now();
      function tick(now) {
        if (scene !== view) return;
        if (!view.ready && now - start > 3000) start = now - 3000;
        const t = Math.max(0, (now - start) / 1000);
        try {
          if (t >= 26) return stop();
          view.draw(t);
          if (t >= 4) dialog.classList.add("in-flight");
          if (t >= 24.2 && !dialog.classList.contains("arriving")) {
            document.body.classList.add("ld-arrival");
            dialog.classList.add("arriving");
          }
          frame = requestAnimationFrame(tick);
        } catch (_) { stop(); }
      }
      // Keep the map moving until the meshes are ready, even on a cold cache.
      frame = requestAnimationFrame(tick);
      const load = await meshes();
      const models = await Promise.all(Object.entries(canvas.dataset).map(async ([name, url]) =>
        [name, await load(url)]));
      if (scene !== view) return;
      view.upload(models);
      start = Math.max(start, performance.now() - 3000);
      clearTimeout(timeout);
    } catch (_) { stop(); }
  }

  dialog.querySelector("button").addEventListener("click", stop);
  dialog.addEventListener("cancel", stop);
  dialog.addEventListener("wheel", stop, { passive: true });
  dialog.addEventListener("touchmove", stop, { passive: true });
  canvas.addEventListener("webglcontextlost", stop);
  document.addEventListener("visibilitychange", () => { if (document.hidden) stop(); });
  function update() {
    if (!allowed()) stop();
    if (replay) replay.hidden = !allowed();
  }
  motion.addEventListener("change", update);
  if (link && link.addEventListener) link.addEventListener("change", update);
  document.addEventListener("DOMContentLoaded", () => {
    replay = document.querySelector(".ld-replay");
    replay.addEventListener("click", play);
    update();
  });
  if (location.hash || document.hidden || !allowed()) return;
  try {
    if (localStorage.getItem("landing-motion") === "off" || sessionStorage.getItem("landing-intro")) return;
    sessionStorage.setItem("landing-intro", "seen");
  } catch (_) {}
  play();
})();
