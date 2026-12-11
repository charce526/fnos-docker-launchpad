// Settings: left-sidebar sectioned layout + right single-column form,
// instant auto-save with live status pill, and full mobile fallback.

import { api, bumpIcons } from "../api.js";
import * as theme from "../theme.js";
import { el, svgIcon, toast } from "../ui.js";
import { buildHelpTabs } from "./help.js";

let state = null;

let settings = null;
let renderFn = null;
let applySettingsFn = null;
let appVersion = "1.0.0";
let activeSection = "network";
let unsubTheme = null;
let savingCount = 0;
let saveQueue = Promise.resolve();
const queuedValues = new Map();
let lastError = "";
let lastSavedAt = 0;
let savedTimer = 0;
const pending = {};
// Set when the user picks the domain mode before typing one; the mode switch is
// applied together with the domain in a single PUT once it is non-empty.
let pendingDomainMode = false;

const SECTIONS = [
  {
    key: "network",
    label: "访问地址",
    icon: ["M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20z", "M2 12h20", "M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z"],
  },
  {
    key: "desktop",
    label: "桌面图标",
    icon: ["M3 5h18v10H3z", "M8 19h8", "M12 15v4"],
  },
  {
    key: "appearance",
    label: "外观主题",
    icon: ["M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9z"],
  },
  {
    key: "icons",
    label: "图标缓存",
    icon: ["M4 5h16a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1z", "M8.5 10.5a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3z", "M21 15l-5-5L5 19"],
  },
  {
    key: "about",
    label: "关于与帮助",
    icon: ["M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20z", "M12 16v-4", "M12 8h.01"],
  },
];

export function initSettingsView(options) {
  settings = options.settings || null;
  renderFn = options.render;
  state = options.state || null;
  applySettingsFn = options.applySettings || null;
  appVersion = options.version || appVersion;
}
export function setSettings(value) { settings = value || null; }

function effectiveSetting(key) {
  const queued = queuedValues.get(key);
  return queued ? queued.value : settings[key];
}

async function saveSettings(fields) {
  if (!settings) return false;
  if (!fields || Object.keys(fields).length === 0) {
    return true;
  }
  const focus = captureFocus();
  for (const [key, value] of Object.entries(fields)) queuedValues.set(key, { fields, value });
  savingCount += 1;
  setStatus("保存中…", "saving");
  const request = saveQueue.then(() => api("PUT", "api/settings", fields));
  saveQueue = request.catch(() => {});
  try {
    const data = await request;
    lastError = "";
    settings = data.settings;
    for (const key of Object.keys(fields)) {
      if (pending[key] === fields[key]) delete pending[key];
    }
    await applySettingsFn(settings);
    return true;
  } catch (err) {
    lastError = err.message;
    toast("设置保存失败: " + err.message, "error");
    return false;
  } finally {
    savingCount -= 1;
    for (const key of Object.keys(fields)) {
      if (queuedValues.get(key)?.fields === fields) queuedValues.delete(key);
    }
    if (savingCount === 0) {
      if (lastError) setStatus("保存失败: " + lastError, "error");
      else markSaved();
      restoreFocus(focus);
    }
  }
}

function markSaved() {
  lastSavedAt = Date.now();
  setStatus("✓ 已保存", "saved");
  clearTimeout(savedTimer);
  savedTimer = setTimeout(() => {
    lastSavedAt = 0;
    const node = document.querySelector(".settings-status");
    if (node && node.classList.contains("saved")) {
      node.classList.remove("saved");
      node.textContent = "自动保存";
    }
  }, 2500);
}

function setStatus(text, cls) {
  const node = document.querySelector(".settings-status");
  if (!node) return;
  node.textContent = text;
  node.className = "settings-status" + (cls ? " " + cls : "");
}

function captureFocus() {
  const active = document.activeElement;
  if (!active || !active.dataset || !active.dataset.dk) return null;
  let caret = null;
  if (active.tagName === "INPUT" && typeof active.selectionStart === "number") {
    caret = active.selectionStart;
  }
  return { key: active.dataset.dk, caret: caret };
}

function restoreFocus(focus) {
  if (!focus || !focus.key) return;
  const next = document.querySelector('[data-dk="' + focus.key + '"]');
  if (!next) return;
  next.focus();
  if (focus.caret !== null && typeof next.setSelectionRange === "function") {
    try { next.setSelectionRange(focus.caret, focus.caret); } catch (err) {}
  }
}

function keepUnsavedValues() {
  if (!settings) return;
  for (const input of document.querySelectorAll("#view [data-dk]")) {
    const key = input.dataset.dk;
    if (key === "host-ip" && input.value.trim() !== (settings.host_ip || "")) {
      pending.host_ip = input.value.trim();
    } else if (key === "host-domain" && input.value.trim() !== (settings.host_domain || "")) {
      pending.host_domain = input.value.trim();
    }
  }
}

function field(label, control, hint) {
  return el("div", { class: "field" },
    el("label", { text: label }),
    control,
    hint ? el("span", { class: "hint", text: hint }) : null);
}

function paneHeader(title, sub) {
  return el("div", { class: "settings-pane-head" },
    el("div", { class: "settings-pane-title", text: title }),
    el("div", { class: "settings-pane-sub", text: sub }));
}

const TOGGLE_FIELDS = {
  "auto-follow": "auto_follow_port",
  "allow-remote": "allow_remote_icon",
  "ignore-tls": "ignore_tls_error",
};

function toggleRow(key, checked, title, desc) {
  const box = el("input", { type: "checkbox", dataset: { dk: key } });
  box.checked = !!(queuedValues.has(TOGGLE_FIELDS[key]) ? effectiveSetting(TOGGLE_FIELDS[key]) : checked);
  box.addEventListener("change", () => saveSettings({ [TOGGLE_FIELDS[key]]: box.checked }));
  return el("label", { class: "setting-toggle-row" },
    el("span", { class: "setting-toggle-text" },
      el("span", { class: "setting-toggle-title", text: title }),
      desc ? el("span", { class: "setting-toggle-desc", text: desc }) : null),
    el("span", { class: "switch" }, box, el("span", { class: "track" })));
}

function seg2(aLabel, bLabel, aActive, onA, onB) {
  const seg = el("div", { class: "seg" });
  const a = el("button", { type: "button", class: aActive ? "active" : "", text: aLabel });
  const b = el("button", { type: "button", class: aActive ? "" : "active", text: bLabel });
  const setActive = (aOn) => {
    a.classList.toggle("active", aOn);
    b.classList.toggle("active", !aOn);
  };
  a.addEventListener("click", () => { onA(setActive); });
  b.addEventListener("click", () => { onB(setActive); });
  seg.appendChild(a);
  seg.appendChild(b);
  return seg;
}

function buildNetworkPane(s) {
  const hostIpInput = el("input", {
    type: "text",
    value: pending.host_ip !== undefined ? pending.host_ip : (s.host_ip || ""),
    placeholder: "例如 192.168.1.10",
    dataset: { dk: "host-ip" },
  });
  const ipSelect = el("select");
  const detectBtn = el("button", { class: "btn sm", type: "button", text: "重新探测" });
  const ipControl = el("div", { class: "ip-stack" },
    hostIpInput,
    el("div", { class: "ip-detect-row" }, ipSelect, detectBtn));

  async function refreshDetect() {
    ipSelect.replaceChildren(el("option", { value: "", text: "选择探测到的本机 IP" }));
    ipSelect.disabled = true;
    try {
      const data = await api("GET", "api/network/detect-ip");
      const interfaces = (data && data.interfaces) || [];
      const ips = (data && data.ips) || [];
      ipSelect.replaceChildren(el("option", { value: "", text: "选择探测到的本机 IP" }));
      const seen = new Set();
      const entries = interfaces.length > 0 ? interfaces : ips.map((ip) => ({ ip: ip, iface: "接口" }));
      for (const entry of entries) {
        if (!entry.ip || seen.has(entry.ip)) continue;
        seen.add(entry.ip);
        ipSelect.appendChild(el("option", { value: entry.ip, text: entry.ip + " (" + entry.iface + ")" }));
      }
      ipSelect.disabled = entries.length === 0;
      const current = (hostIpInput.value || "").trim();
      if (current && seen.has(current)) ipSelect.value = current;
    } catch (err) {
      ipSelect.disabled = true;
      toast("探测失败: " + err.message, "error");
    }
  }
  refreshDetect();

  detectBtn.addEventListener("click", async () => {
    detectBtn.disabled = true;
    await refreshDetect();
    detectBtn.disabled = false;
  });

  function saveIp() {
    if (hostIpInput.value.trim() !== (effectiveSetting("host_ip") || "")) saveSettings({ host_ip: hostIpInput.value.trim() });
  }
  hostIpInput.addEventListener("blur", saveIp);
  hostIpInput.addEventListener("input", debounceInput(saveIp, 500));
  ipSelect.addEventListener("change", () => {
    if (ipSelect.value) {
      hostIpInput.value = ipSelect.value;
      saveSettings({ host_ip: ipSelect.value });
    }
  });

  const hostDomainInput = el("input", {
    type: "text",
    value: pending.host_domain !== undefined ? pending.host_domain : (s.host_domain || ""),
    placeholder: "例如 nas.example.com",
    dataset: { dk: "host-domain" },
  });
  function commitDomain() {
    const value = hostDomainInput.value.trim();
    if (pendingDomainMode) {
      if (!value) return;
      pendingDomainMode = false;
      saveSettings({ host_domain: value, default_mode: "domain" });
      return;
    }
    if (value !== (effectiveSetting("host_domain") || "")) {
      saveSettings({ host_domain: value });
    }
  }
  hostDomainInput.addEventListener("blur", commitDomain);
  hostDomainInput.addEventListener("input", debounceInput(commitDomain, 500));
  hostDomainInput.addEventListener("input", () => {
    if (pendingDomainMode) hostDomainInput.classList.remove("invalid");
  });

  const modeSeg = seg2("固定内网 IP", "固定域名", effectiveSetting("default_mode") !== "domain",
    (setActive) => {
      pendingDomainMode = false;
      hostDomainInput.classList.remove("invalid");
      if (effectiveSetting("default_mode") === "domain") saveSettings({ default_mode: "ip" });
      setActive(true);
    },
    (setActive) => {
      if (effectiveSetting("default_mode") === "domain") { setActive(false); return; }
      if (!hostDomainInput.value.trim()) {
        pendingDomainMode = true;
        hostDomainInput.classList.add("invalid");
        hostDomainInput.focus();
        toast("请填写固定域名，填完自动生效", "error");
        return;
      }
      pendingDomainMode = false;
      saveSettings({ default_mode: "domain", host_domain: hostDomainInput.value.trim() });
      setActive(false);
    });

  const hstsBox = el("div", { class: "hsts-warning", hidden: true });
  hstsBox.textContent = "提示：当前页面通过 HTTPS 访问且主机域名相同，使用 HTTP 协议时浏览器可能因 HSTS 强制升级为 HTTPS 导致端口无法打开。";
  const updateHsts = (targetScheme) => {
    const domain = hostDomainInput.value.trim().toLowerCase();
    const scheme = targetScheme !== undefined && targetScheme !== null ? targetScheme : ((settings && settings.default_scheme) || "http");
    const httpScheme = scheme !== "https";
    hstsBox.hidden = !(location.protocol === "https:" && domain === location.hostname.toLowerCase() && httpScheme);
  };

  const schemeSeg = seg2("http", "https", effectiveSetting("default_scheme") !== "https",
    (setActive) => {
      if (effectiveSetting("default_scheme") !== "https") { setActive(true); return; }
      saveSettings({ default_scheme: "http" });
      setActive(true);
      updateHsts("http");
    },
    (setActive) => {
      if (effectiveSetting("default_scheme") === "https") { setActive(false); return; }
      saveSettings({ default_scheme: "https" });
      setActive(false);
      updateHsts("https");
    });
  hostDomainInput.addEventListener("input", () => updateHsts());
  updateHsts();

  return el("div", { class: "settings-pane-body" },
    paneHeader("访问地址", "新服务和未单独配置的服务默认沿用这里的访问方式与地址"),
    el("div", { class: "settings-row-2" },
      field("全局访问方式", modeSeg),
      field("默认协议", schemeSeg)),
    field("局域网 IP", ipControl, "固定内网 IP 模式使用，可从下方列表快速选取本机网卡"),
    field("主机域名", hostDomainInput, "固定域名模式使用，无需填写 http:// 或端口"),
    hstsBox);
}

function buildDesktopPane(s) {
  const openTypeSeg = seg2("新标签页", "飞牛窗口", (effectiveSetting("default_open_type") || "url") !== "iframe",
    (setActive) => {
      if (effectiveSetting("default_open_type") !== "iframe") { setActive(true); return; }
      saveSettings({ default_open_type: "url" });
      setActive(true);
    },
    (setActive) => {
      if (effectiveSetting("default_open_type") === "iframe") { setActive(false); return; }
      saveSettings({ default_open_type: "iframe" });
      setActive(false);
    });

  const allUsersSeg = seg2("仅管理员", "所有用户", !effectiveSetting("default_all_users"),
    (setActive) => {
      if (!effectiveSetting("default_all_users")) { setActive(true); return; }
      saveSettings({ default_all_users: false });
      setActive(true);
    },
    (setActive) => {
      if (effectiveSetting("default_all_users")) { setActive(false); return; }
      saveSettings({ default_all_users: true });
      setActive(false);
    });

  return el("div", { class: "settings-pane-body" },
    paneHeader("桌面图标", "配置添加到飞牛桌面时的默认行为与同步策略"),
    field("默认打开方式", openTypeSeg, "使用新标签页可避免 HTTPS 面板内嵌 HTTP 页面被拦截"),
    field("默认可见范围", allUsersSeg, "单条快捷方式可在添加或编辑时单独覆盖"),
    toggleRow("auto-follow", s.auto_follow_port, "跟随容器映射端口", "开启后，保存地址设置或同步桌面快捷方式时会使用当前映射端口。关闭后沿用快捷方式原来的端口。"));
}

function buildAppearancePane() {
  const themeSeg = el("div", { class: "seg" });
  for (const def of [["auto", "跟随系统"], ["light", "亮色"], ["dark", "暗色"]]) {
    const btn = el("button", { type: "button", class: theme.getMode() === def[0] ? "active" : "", text: def[1] });
    btn.addEventListener("click", () => {
      if (theme.getMode() !== def[0]) theme.setMode(def[0]);
    });
    themeSeg.appendChild(btn);
  }
  const updateThemeSeg = (mode) => {
    for (let i = 0; i < themeSeg.children.length; i++) {
      const btn = themeSeg.children[i];
      btn.classList.toggle("active", theme.MODE_KEYS[i] === mode);
    }
  };
  if (unsubTheme) unsubTheme();
  unsubTheme = theme.onChange(updateThemeSeg);

  return el("div", { class: "settings-pane-body" },
    paneHeader("外观主题", "控制启动台的色彩主题与明暗模式"),
    field("显示模式", themeSeg, "选择「跟随系统」时，将随系统或浏览器深浅色自动切换"));
}

function buildIconsPane(s) {
  const clearAutoBtn = el("button", { class: "btn sm", type: "button", text: "重抓全部自动图标" });
  clearAutoBtn.addEventListener("click", async () => {
    clearAutoBtn.disabled = true;
    try {
      const data = await api("POST", "api/icons/clear-auto");
      const removed = data && data.removed ? data.removed : 0;
      bumpIcons();
      toast("已重抓 " + removed + " 个自动图标（上传与默认图标不受影响）", "success");
      renderFn();
    } catch (err) {
      toast("重抓失败: " + err.message, "error");
    } finally {
      clearAutoBtn.disabled = false;
    }
  });

  return el("div", { class: "settings-pane-body" },
    paneHeader("图标缓存", "配置自动抓取图标的策略并管理本地图标缓存"),
    toggleRow("allow-remote", s.allow_remote_icon, "允许从公网图标库匹配", "本地未获取到 favicon 时，按服务名查询开源图标库"),
    toggleRow("ignore-tls", s.ignore_tls_error, "忽略 HTTPS 证书错误", "抓取自签名 HTTPS 服务图标时跳过证书校验"),
    el("div", { class: "settings-action-row" },
      el("span", { class: "hint", text: "清空自动抓取缓存并重新获取，手动上传与恢复默认的图标不受影响" }),
      clearAutoBtn));
}

function buildAboutPane(s) {
  const liveVersion = (state && state.health && state.health.version) || appVersion;
  return el("div", { class: "settings-pane-body settings-pane-wide" },
    paneHeader("关于与帮助", "应用信息、快速使用指南与常见问题解答"),
    buildHelpTabs({
      version: liveVersion,
      dockerSocket: s.docker_socket || "",
      initialTab: "about",
    }));
}

export function renderSettings() {
  const view = document.getElementById("view");
  if (!view) return;
  keepUnsavedValues();
  view.replaceChildren();
  if (!settings) {
    view.appendChild(el("div", { class: "empty", text: (state && state.settingsLoadError) || "设置加载中…" }));
    return;
  }

  const status = el("div", { class: "settings-status" });
  if (savingCount > 0) {
    status.textContent = "保存中…";
    status.classList.add("saving");
  } else if (lastError) {
    status.textContent = "保存失败: " + lastError;
    status.classList.add("error");
  } else if (lastSavedAt) {
    status.textContent = "✓ 已保存";
    status.classList.add("saved");
  } else {
    status.textContent = "自动保存";
  }

  const form = el("div", { class: "settings-form" });
  form.appendChild(el("div", { class: "settings-head" },
    el("div", {},
      el("div", { class: "settings-page-title", text: "系统设置" }),
      el("div", { class: "settings-pane-sub", text: "所有更改自动保存并即时生效" })),
    status));

  const sidebar = el("nav", { class: "settings-sidebar", role: "tablist", "aria-label": "设置分类" });
  const pane = el("section", { class: "settings-pane" });
  const navBtns = new Map();

  function renderPane() {
    if (unsubTheme) { unsubTheme(); unsubTheme = null; }
    const s = settings;
    let body;
    if (activeSection === "desktop") body = buildDesktopPane(s);
    else if (activeSection === "appearance") body = buildAppearancePane();
    else if (activeSection === "icons") body = buildIconsPane(s);
    else if (activeSection === "about") body = buildAboutPane(s);
    else body = buildNetworkPane(s);
    pane.replaceChildren(body);
    for (const [k, btn] of navBtns) {
      const on = k === activeSection;
      btn.classList.toggle("active", on);
      btn.setAttribute("aria-selected", on ? "true" : "false");
    }
  }

  for (const sec of SECTIONS) {
    const btn = el("button", {
      type: "button",
      role: "tab",
      class: "settings-nav-btn",
      "aria-selected": sec.key === activeSection ? "true" : "false",
    }, svgIcon(sec.icon, 16), el("span", { text: sec.label }));
    btn.addEventListener("click", () => {
      if (activeSection === sec.key) return;
      keepUnsavedValues();
      activeSection = sec.key;
      renderPane();
    });
    navBtns.set(sec.key, btn);
    sidebar.appendChild(btn);
  }

  renderPane();

  const shell = el("div", { class: "settings-shell" }, sidebar, pane);
  form.appendChild(shell);
  view.appendChild(form);
}

const inputTimers = new WeakMap();
function debounceInput(fn, ms) {
  return function debounced(event) {
    const input = event.target;
    let timers = inputTimers.get(input);
    if (!timers) {
      timers = {};
      inputTimers.set(input, timers);
    }
    clearTimeout(timers[fn]);
    timers[fn] = setTimeout(() => fn.call(this, event), ms);
  };
}
