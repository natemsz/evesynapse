// EveSynapse head bootstrap: a plain <script> in <head>, not
// deferred, so it runs before first paint and a saved nav state or
// theme applies without flashing the default first. Keep it
// dependency-free and tiny: every byte here delays first paint.
try {
  document.documentElement.classList.add("js");
  // Text renders differently per desktop system, and style.css
  // evens it out from this mark: Windows draws the same weight
  // heavier, so the display and figure faces go one weight lighter
  // there (--fw-display, --fw-num); Linux snaps glyphs to the pixel
  // grid, so it renders them unhinted.
  var platform = (navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || "";
  if (/^win/i.test(platform)) {
    document.documentElement.setAttribute("data-os", "windows");
  } else if (/linux/i.test(platform) && !/android/i.test(navigator.userAgent)) {
    document.documentElement.setAttribute("data-os", "linux");
  }
  var savedNav = window.localStorage.getItem("evesynapse-nav");
  if (savedNav === "rail" || savedNav === "hidden" || savedNav === "expanded") {
    document.documentElement.setAttribute("data-nav", savedNav);
    // The server renders the saved layout from a cookie (ui_navstate.go),
    // so the page arrives right even when this script runs late.
    // Readers whose choice predates the cookie get it written here.
    var navCookie = document.cookie.match(/(?:^|; )evesynapse-nav=([^;]*)/);
    if (!navCookie || navCookie[1] !== savedNav) {
      document.cookie = "evesynapse-nav=" + savedNav + "; path=/; max-age=31536000; samesite=lax" +
        (window.location.protocol === "https:" ? "; secure" : "");
    }
  } else if (!document.documentElement.hasAttribute("data-nav")) {
    // No saved preference anywhere and the server rendered no
    // layout: the default is the icon rail, applied here so it
    // still paints right on shell-less responses.
    document.documentElement.setAttribute("data-nav", "rail");
  }
  // The theme is an account setting (Settings, Interface tab):
  // on a signed-in load the server renders the account's saved
  // theme onto <html> itself, and the meta tag rendered just
  // before this script says so ("stored"). That render wins over
  // anything this browser has saved, so the local choices below
  // are skipped; app.js mirrors the account's values back into
  // localStorage for the next signed-out paint. When the account
  // has nothing saved ("none") the local choice applies and is
  // adopted, unless it is itself the mirrored copy of another
  // account's theme (evesynapse-theme-src), which is not this
  // account's to paint or adopt. Signed-out loads carry no meta
  // tag and take the local path exactly as they always have.
  var acctMeta = document.querySelector('meta[name="es-theme-account"]');
  var acctTheme = acctMeta ? acctMeta.getAttribute("content") : "";
  var staleMirror = acctTheme === "none" &&
    window.localStorage.getItem("evesynapse-theme-src") === "account";
  if (acctTheme !== "stored" && !staleMirror) {
    var fullOK = !!document.querySelector('meta[name="es-assets"]');
    var savedBackdrop = window.localStorage.getItem("evesynapse-backdrop");
    var savedScheme = window.localStorage.getItem("evesynapse-scheme");
    var savedTier = window.localStorage.getItem("evesynapse-tier");
    // Local choices can predate the account setting.
    if (savedScheme === "minmatar-v3") {
      savedScheme = "";
      savedBackdrop = savedTier === "minimalistic" ? "glow" : savedTier === "full" ? "full" : "muted";
    }
    if (savedBackdrop === "full" && !fullOK) savedBackdrop = "muted";
    if (savedBackdrop === "muted" || savedBackdrop === "glow" || savedBackdrop === "full") {
      document.documentElement.setAttribute("data-backdrop", savedBackdrop);
    }
    var schemeMeta = document.querySelector('meta[name="es-schemes"]');
    var schemes = schemeMeta ? schemeMeta.content : "";
    if (savedScheme && schemes.split(" ").indexOf(savedScheme) !== -1) {
      document.documentElement.setAttribute("data-scheme", savedScheme);
      document.documentElement.removeAttribute("data-backdrop");
      document.documentElement.setAttribute("data-tier",
        savedTier === "minimalistic" ? "minimalistic" : savedTier === "full" && fullOK ? "full" : "muted");
    }
    // The color-blind mode retunes the status colors of any
    // scheme, so it applies on its own, beside the scheme.
    if (window.localStorage.getItem("evesynapse-contrast") === "1") {
      document.documentElement.setAttribute("data-contrast", "high");
    }
    var palette = window.localStorage.getItem("evesynapse-custom");
    if (palette) document.documentElement.setAttribute("data-palette", palette);
    var savedVision = window.localStorage.getItem("evesynapse-vision");
    if (savedVision === "redgreen" || savedVision === "blueyellow") {
      document.documentElement.setAttribute("data-vision", savedVision);
    }
    var isMinimal = document.documentElement.getAttribute("data-tier") === "minimalistic" ||
      document.documentElement.getAttribute("data-backdrop") === "glow";
    if (!isMinimal && window.localStorage.getItem("evesynapse-stars-only") === "1") {
      document.documentElement.setAttribute("data-stars-only", "1");
    }
  }
} catch (e) {}

// Shared by first paint and the picker. Only bounded numbers become
// CSS values. An inactive palette keeps the user's last four choices.
window.EveSynapsePalette = function (value) {
  var root = document.documentElement;
  var parts = (value || "").split(",");
  var valid = parts.length === 5 && [1, 359, 359, 359, 100].every(function (max, i) {
    var n = Number(parts[i]);
    return Number.isInteger(n) && n >= 0 && n <= max && String(n) === parts[i];
  });
  var on = valid && parts[0] === "1";
  if (valid) root.setAttribute("data-palette", value);
  else root.removeAttribute("data-palette");
  root.toggleAttribute("data-custom", on);
  ["--custom-accent", "--custom-link", "--custom-sky", "--custom-strength"].forEach(function (key, i) {
    if (on) root.style.setProperty(key, parts[i + 1] + (i === 3 ? "%" : ""));
    else root.style.removeProperty(key);
  });
};
window.EveSynapsePalette(document.documentElement.getAttribute("data-palette"));

// Tags a cross-document view transition with the direction of
// travel between a console's directory and its picked place or
// group, read from the depth this page renders at (layout.css). The slide itself is CSS (style.css); browsers without
// cross-document transitions ignore this and swap instantly.
// Runs from boot.js so the hook is registered before reveal.
window.addEventListener('pagereveal', function (e) {
  if (!e.viewTransition) return;
  var c = document.querySelector('.l-console[data-depth]');
  if (!c) return;
  var deep = c.getAttribute('data-depth') !== '0';
  e.viewTransition.types.add(deep ? 'vt-deep' : 'vt-list');
  document.documentElement.dataset.vt = deep ? 'vt-deep' : 'vt-list';
});
