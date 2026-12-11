// App entry: state, tabs, refresh loop and window.__docklaunch.

import { api } from "./api.js";
import * as theme from "./theme.js";
import { debounce, toast } from "./ui.js";
import {
  initServiceView, openDesktopModal, renderLaunchpad, setDesktopStatuses, setSearch, setServices,
  setSettings as setServicesSettings,
} from "./views/launchpad.js";
import { initDesktopView, openCustomDesktopModal, renderDesktop, setShortcuts } from "./views/desktop.js";
import { initSettingsView, renderSettings, setSettings } from "./views/settings.js";

const REFRESH_MS = 15000;

const state = {
  services: [],
  settings: null,
  settingsLoadError: "",
  shortcuts: [],
  health: null,
  currentTab: "launchpad",
  loading: false,
  fetchSeq: 0,
};

// Set by every settings save; the next switch to launchpad/desktop does a
// full silent refresh so URLs reflect the new host / port immediately.
let settingsDirty = false;
let activeRefresh = 0;

// The search box only makes sense on the launchpad tab.
function updateHeaderVisibility() {
  const search = document.getElementById("search");
  const launchpad = state.currentTab === "launchpad";
  if (search) search.hidden = !launchpad;
}

function refreshBtn(setBusy) {
  const btn = document.getElementById("refresh-btn");
  if (btn) btn.classList.toggle("spinning", setBusy);
}

function applyShortcuts(list) {
  setShortcuts(list);
  if (setDesktopStatuses(list) && state.currentTab === "launchpad") render();
}

async function fetchAll(silent) {
  const mySeq = state.fetchSeq;
  const load = async (path, field, tab, label, apply) => {
    try {
      const response = await api("GET", path);
      if (state.fetchSeq !== mySeq) return;
      if (!response || !response[field]) throw new Error("服务返回的数据不完整");
      state[field] = response[field];
      if (tab === "settings") state.settingsLoadError = "";
      apply(response[field]);
      if (state.currentTab === tab) render();
    } catch (err) {
      if (state.fetchSeq !== mySeq) return;
      if (tab === "settings" && !state.settings) {
        state.settingsLoadError = "设置加载失败，请点击顶部的刷新按钮重试。";
        if (state.currentTab === "settings") render();
      }
      if (!silent) toast(label + "加载失败: " + err.message, "error");
    }
  };
  await Promise.all([
    load("api/services", "services", "launchpad", "服务列表", setServices),
    load("api/settings", "settings", "settings", "设置", (settings) => {
      setServicesSettings(settings);
      setSettings(settings);
    }),
    load("api/desktop", "shortcuts", "desktop", "桌面列表", applyShortcuts),
  ]);
}

// Lists-only background fetch: updates shared state without rendering, so
// the settings tab keeps its form (and its input focus) untouched.
async function fetchListsSilently() {
  state.fetchSeq += 1;
  const mySeq = state.fetchSeq;
  const [servicesRes, desktopRes] = await Promise.allSettled([
    api("GET", "api/services"),
    api("GET", "api/desktop"),
  ]);
  if (state.fetchSeq !== mySeq) return;
  if (servicesRes.status === "fulfilled" && servicesRes.value && servicesRes.value.services) {
    state.services = servicesRes.value.services;
    setServices(state.services);
  }
  if (desktopRes.status === "fulfilled" && desktopRes.value && desktopRes.value.shortcuts) {
    state.shortcuts = desktopRes.value.shortcuts;
    applyShortcuts(state.shortcuts);
  }
}

function render() {
  const view = document.getElementById("view");
  if (!view) return;
  if (state.currentTab === "launchpad") renderLaunchpad();
  else if (state.currentTab === "desktop") renderDesktop();
  else renderSettings();
}

async function refresh(opts) {
  state.fetchSeq += 1;
  const mySeq = state.fetchSeq;
  activeRefresh = mySeq;
  state.loading = true;
  refreshBtn(true);
  try {
    await fetchAll(!!(opts && opts.silent));
  } finally {
    if (activeRefresh === mySeq) {
      state.loading = false;
      refreshBtn(false);
    }
  }
}

// applySettings is the settings-view save hook: it updates shared state,
// keeps the launchpad/desktop caches fresh in the background, and marks the
// change dirty so the first switch back re-checks without blocking render.
async function applySettings(newSettings) {
  if (newSettings) {
    state.settings = newSettings;
    setServicesSettings(state.settings);
    setSettings(state.settings);
  }
  settingsDirty = true;
  if (state.currentTab === "settings") {
    fetchListsSilently();
    return;
  }
  await refresh();
}

function switchTab(tab) {
  state.currentTab = tab;
  document.querySelectorAll("#tabs .tab").forEach((node) => {
    node.classList.toggle("active", node.dataset.tab === tab);
  });
  updateHeaderVisibility();
  // A pending settings change invalidates the service URLs: quietly pull a
  // fresh full snapshot before rendering the target tab.
  if ((tab === "launchpad" || tab === "desktop") && settingsDirty) {
    settingsDirty = false;
    refresh({ silent: true });
  }
  render();
}

function startAutoRefresh() {
  setInterval(() => {
    if (state.currentTab !== "launchpad") return;
    if (document.visibilityState !== "visible") return;
    if (state.loading) return;
    refresh({ silent: true });
  }, REFRESH_MS);
}

function init() {
  theme.init();
  initServiceView({ services: state.services, settings: state.settings, render: refresh, openCustomDesktopModal: openCustomDesktopModal });
  initDesktopView({ shortcuts: state.shortcuts, render: refresh, getServices: () => state.services, getSettings: () => state.settings, openDesktopModal });
  initSettingsView({ settings: state.settings, render: refresh, applySettings: applySettings, state: state });

  // Defensive bindings: a missing element must never abort init() and leave
  // the remaining header controls and the first render unbound.
  const bind = (id, type, handler) => {
    const node = document.getElementById(id);
    if (node) node.addEventListener(type, handler);
  };
  bind("search", "input", debounce((event) => {
    setSearch(event.target.value);
  }, 250));
  bind("refresh-btn", "click", () => refresh());
  bind("custom-btn", "click", () => openCustomDesktopModal(null));
  bind("tabs", "click", (event) => {
    const tab = event.target.closest(".tab");
    if (tab) switchTab(tab.dataset.tab);
  });

  updateHeaderVisibility();
  render();
  refresh();
  api("GET", "api/health").then((health) => {
    state.health = health;
  }).catch((err) => {
    toast("服务健康检查失败: " + err.message, "error");
  });
  startAutoRefresh();
}

window.__docklaunch = {
  state: state,
  refresh: refresh,
  switchTab: switchTab,
  applySettings: applySettings,
  theme: { getMode: theme.getMode, setMode: theme.setMode, cycle: theme.cycle },
  version: "2",
};

init();
