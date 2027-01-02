// Start before the hero paints. The dialog stays closed without JS, on
// deep links and repeat visits, or when motion or data is limited.
(function () {
  "use strict";
  // Flip to true to re-enable the WebGL map zoom-in intro and its Replay control.
  const mapIntroEnabled = false;
  if (!window.matchMedia || !window.EveSynapseLandingMotion) return;
  const motion = matchMedia("(prefers-reduced-motion: no-preference)");

  function arrive() {
    document.body.classList.remove("ld-departure");
    if (motion.matches && !document.hidden) document.body.classList.add("ld-arrival");
  }

  if (!mapIntroEnabled) {
    if (location.hash || document.hidden || !motion.matches) return;
    if (window.EveSynapseLandingMotion.read() === "off") return;
    arrive();
    return;
  }

  const dialog = document.querySelector(".ld-intro");
  if (!dialog || !dialog.showModal || !window.WebGL2RenderingContext) return;
  const link = navigator.connection;
  const canvas = dialog.querySelector("canvas");
  let frame, timeout, replay, scene, generation = 0;

  function allowed() {
    return motion.matches && !(link && (link.saveData || link.metered ||
      /^(slow-2g|2g|3g)$/.test(link.effectiveType)));
  }

  async function loadMap() {
    const url = new URL(dialog.dataset.renderer, location.href);
    url.pathname = "/static/landing-map.bin";
    const response = await fetch(url);
    if (!response.ok) throw new Error("Map unavailable");
    return response.arrayBuffer();
  }

  function stop() {
    generation++;
    clearTimeout(timeout);
    cancelAnimationFrame(frame);
    if (dialog.open) {
      dialog.close();
      arrive();
    }
    if (scene) scene.dispose();
    scene = null;
    dialog.classList.remove("loading", "arriving");
  }

  async function play() {
    if (dialog.open || !allowed()) return;
    document.body.classList.remove("ld-arrival");
    document.body.classList.add("ld-departure");
    dialog.classList.add("loading");
    dialog.showModal();
    dialog.dispatchEvent(new Event("departure"));
    const run = ++generation;
    timeout = setTimeout(stop, 2500);
    try {
      const [renderer, map] = await Promise.all([import(dialog.dataset.renderer), loadMap()]);
      if (run !== generation || !dialog.open) return;
      const view = scene = renderer.createMap(canvas,map);
      clearTimeout(timeout);
      const start = performance.now();
      function tick(now) {
        if (scene !== view) return;
        const t = Math.max(0, (now - start) / 1000);
        try {
          if (t >= 7.65) return stop();
          view.draw(t);
          dialog.classList.remove("loading");
          if (t >= 5.35 && !dialog.classList.contains("arriving")) {
            dialog.classList.add("arriving");
            dialog.dispatchEvent(new Event("sunrise"));
          }
          if (t >= 6.75) arrive();
          frame = requestAnimationFrame(tick);
        } catch (_) { stop(); }
      }
      frame = requestAnimationFrame(tick);
    } catch (_) { if (run === generation) stop(); }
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
    replay.addEventListener("click", () => {
      // The map and wallpaper share the document's top-left origin.
      window.scrollTo({ top: 0, behavior: "instant" });
      play();
    });
    update();
  });
  if (location.hash || document.hidden || !allowed()) return;
  try {
    if (window.EveSynapseLandingMotion.read() === "off") return;
    if (sessionStorage.getItem("landing-intro")) return arrive();
    sessionStorage.setItem("landing-intro", "seen");
  } catch (_) {}
  play();
})();
