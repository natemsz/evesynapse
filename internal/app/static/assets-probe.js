// When the asset CDN can't be reached, the page returns to the
// wallpapers built into the app.
(function () {
  var meta = document.querySelector('meta[name="es-assets"]');
  if (!meta) return;
  var probe = new Image();
  probe.onerror = function () {
    document.documentElement.setAttribute("data-assets-off", "");
  };
  probe.src = meta.getAttribute("content") + "/static/bg-calm-muted-thumb.jpg";
})();
