// Theme manager: persists the UI color mode ("auto" | "light" | "dark") in
// localStorage under fnos-dl.theme and applies it as data-theme + color-scheme
// on <html>. The inline script in index.html runs the same logic before first
// paint; this module owns the mode from app startup onwards.

const STORAGE_KEY = "fnos-dl.theme";
const MODES = ["auto", "light", "dark"];
// Public key list matching MODES order, for settings UIs that build their
// own segmented control and need to map child index -> mode.
export const MODE_KEYS = MODES;

// Stroke-path icon geometry (viewBox 0 0 24 24) for the three modes.
export const THEME_ICONS = {
  system: ["M3 5h18v10H3z", "M8 19h8", "M12 15v4"],
  sun: [
    "M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8z",
    "M12 2v2",
    "M12 20v2",
    "M4.93 4.93l1.41 1.41",
    "M17.66 17.66l1.41 1.41",
    "M2 12h2",
    "M20 12h2",
    "M6.34 17.66l-1.41 1.41",
    "M19.07 4.93l-1.41 1.41",
  ],
  moon: ["M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"],
};

const LABELS = { auto: "跟随系统", light: "亮色", dark: "暗色" };

let mode = "auto";
let systemDark = null;
let changeListeners = [];

function readStoredMode() {
  try {
    const stored = localStorage.getItem(STORAGE_KEY);
    if (MODES.indexOf(stored) !== -1) return stored;
  } catch (err) {}
  return "auto";
}

function resolveTheme() {
  if (mode === "auto") return systemDark && systemDark.matches ? "dark" : "light";
  return mode;
}

// apply mirrors the inline head script so CSS :root[data-theme=...] rules
// always drive the palette, even while the mode itself is "auto".
function apply() {
  const resolved = resolveTheme();
  const root = document.documentElement;
  root.dataset.theme = resolved;
  root.style.colorScheme = resolved;
}

function notify() {
  for (const listener of changeListeners.slice()) listener(mode);
}

export function init() {
  mode = readStoredMode();
  systemDark = window.matchMedia ? window.matchMedia("(prefers-color-scheme: dark)") : null;
  if (systemDark) {
    const onSystemChange = () => { if (mode === "auto") apply(); };
    if (typeof systemDark.addEventListener === "function") {
      systemDark.addEventListener("change", onSystemChange);
    } else if (typeof systemDark.addListener === "function") {
      systemDark.addListener(onSystemChange);
    }
  }
  apply();
}

export function getMode() { return mode; }

export function getIcon() {
  return mode === "light" ? "sun" : mode === "dark" ? "moon" : "system";
}

export function getLabel(value) {
  return LABELS[value || mode] || LABELS.auto;
}

export function setMode(next) {
  if (MODES.indexOf(next) === -1 || next === mode) return mode;
  mode = next;
  try { localStorage.setItem(STORAGE_KEY, mode); } catch (err) {}
  apply();
  notify();
  return mode;
}

export function cycle() {
  const next = mode === "auto" ? "light" : mode === "dark" ? "auto" : "dark";
  return setMode(next);
}

// onChange registers a listener called with the new mode after every change;
// the returned function unregisters it.
export function onChange(listener) {
  changeListeners.push(listener);
  return () => {
    changeListeners = changeListeners.filter((item) => item !== listener);
  };
}