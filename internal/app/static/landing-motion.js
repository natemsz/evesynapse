// Shared by Settings and the signed-out landing page. Read the cookie
// first so an older local choice cannot override a more recent one.
(function () {
  "use strict";
  var key = "landing-motion";
  function read() {
    try {
      var value = document.cookie.match(/(?:^|;\s*)landing-motion=(on|off)(?:;|$)/);
      if (value) return value[1];
    } catch (_) {}
    try { if (localStorage.getItem(key) === "off") return "off"; } catch (_) {}
    return "on";
  }
  function write(value) {
    if (value !== "on" && value !== "off") return;
    try {
      document.cookie = key + "=" + value + "; path=/; max-age=31536000; samesite=lax" +
        (location.protocol === "https:" ? "; secure" : "");
    } catch (_) {}
    try { localStorage.setItem(key, value); } catch (_) {}
  }
  window.EveSynapseLandingMotion = { read: read, write: write };
})();
