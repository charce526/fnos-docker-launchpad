// Launchpad: flat/group/list views, search + state filtering, context
// menu actions and the desktop / config modals.

import { api, bumpIcon, customIconSrc, iconSrc, servicePath } from "../api.js";
import { contextMenu, copyText, desktopBadge, el, letterTile, modal, pinBadge, toast } from "../ui.js";

const VIEW_MODE_KEY = "fdl.view-mode";
// The backend only serves icon PNGs at 64 or 256 px; every request below
// asks for 64 and CSS decides the displayed size.
const ICON_SIZE = 64;
let services = [];
let settings = null;
let searchQuery = "";
let renderFn = null;
let viewMode = "flat";
let openCustomDesktopModal = null;
let missingShortcuts = new Set();
let shortcutRecords = new Map();
const installingServices = new Set();

export function initServiceView(options) {
  services = options.services || [];
  settings = options.settings || null;
  searchQuery = "";
  renderFn = options.render;
  openCustomDesktopModal = options.openCustomDesktopModal || null;
  viewMode = loadViewMode();
}
export function setServices(list) { services = list || []; }
export function setDesktopStatuses(shortcuts) {
  const list = Array.isArray(shortcuts) ? shortcuts : [];
  shortcutRecords = new Map(list.filter((item) => item && item.slug).map((item) => [item.slug, item]));
  const missing = new Set(list.filter((item) => item && item.status === "desktop_missing").map((item) => item.slug));
  const changed = missing.size !== missingShortcuts.size || [...missing].some((slug) => !missingShortcuts.has(slug));
  missingShortcuts = missing;
  return changed;
}
// A synthetic custom service carries the "custom:<slug>" key and has no
// Docker source; the whole UI keys off this predicate.
export function isCustomService(service) {
  return !!service && String(service.key || "").startsWith("custom:");
}
export function setSettings(value) { settings = value || null; }
export function setSearch(query) {
  searchQuery = (query || "").toLowerCase();
  renderLaunchpad();
}

function loadViewMode() {
  try {
    const stored = localStorage.getItem(VIEW_MODE_KEY);
    if (stored === "group" || stored === "list") return stored;
  } catch (err) {}
  return "flat";
}

function saveViewMode(mode) {
  viewMode = mode;
  try { localStorage.setItem(VIEW_MODE_KEY, mode); } catch (err) {}
}

export function renderLaunchpad() {
  const view = document.getElementById("view");
  if (!view) return;
  view.replaceChildren();
  // View toolbar: display-mode segment on the left, Docker state filter
  // segment on the right.
  const head = el("div", { class: "view-head" });
  const seg = el("div", { class: "seg view-seg" });
  for (const def of [["flat", "平铺"], ["group", "分组"], ["list", "列表"]]) {
    const btn = el("button", { type: "button", class: viewMode === def[0] ? "active" : "", text: def[1] });
    btn.addEventListener("click", () => {
      if (viewMode !== def[0]) { saveViewMode(def[0]); renderLaunchpad(); }
    });
    seg.appendChild(btn);
  }
  head.appendChild(seg);
  const stateSeg = el("div", { class: "seg view-seg" });
  for (const def of [["running", "运行中"], ["stopped", "已停止"], ["hidden", "已隐藏"], ["all", "全部"]]) {
    const btn = el("button", { type: "button", class: stateFilter === def[0] ? "active" : "", text: def[1] });
    btn.addEventListener("click", () => {
      if (stateFilter !== def[0]) {
        stateFilter = def[0];
        renderLaunchpad(); // pure client-side filter: no extra API calls
      }
    });
    stateSeg.appendChild(btn);
  }
  head.appendChild(stateSeg);
  view.appendChild(head);
  const visible = visibleServices();
  if (visible.length === 0) {
    view.appendChild(el("div", {
      class: "empty",
      text: searchQuery ? "没有匹配的服务" : (stateFilter === "hidden" ? "暂无已隐藏的服务" : "暂无服务（容器发现不可用或无可显示容器）"),
    }));
    return;
  }
  if (viewMode === "list") {
    const list = el("div", { class: "service-list" });
    for (const service of visible) list.appendChild(serviceItem(service, "service-row"));
    view.appendChild(list);
    return;
  }
  if (viewMode === "group") {
    const board = el("div", { class: "group-board" });
    for (const group of groupServices(visible)) board.appendChild(groupBox(group));
    view.appendChild(board);
    return;
  }
  const grid = el("div", { class: "card-grid" });
  for (const service of visible) grid.appendChild(serviceItem(service, "card"));
  view.appendChild(grid);
}

// stateFilter: "running" | "stopped" | "hidden" | "all" - controlled solely
// by the header state segment.
let stateFilter = "running";

function visibleServices() {
  let list = services;
  if (stateFilter === "running") {
    list = list.filter((s) => s.state === "running" && !s.hidden && (!s.is_infra || s.pinned || s.on_desktop));
  } else if (stateFilter === "stopped") {
    list = list.filter((s) => s.state !== "running" && !s.hidden && (!s.is_infra || s.pinned || s.on_desktop));
  } else if (stateFilter === "hidden") {
    list = list.filter((s) => !!s.hidden);
  }
  // stateFilter === all: no filtering
  if (searchQuery) {
    list = list.filter((s) => {
      const ports = (s.ports || []).map((p) => String(p.port)).join(" ");
      const haystack = [s.display_name, s.container_name, s.service, s.project, s.image, ports]
        .filter(Boolean).join(" ").toLowerCase();
      return haystack.includes(searchQuery);
    });
  }
  return sortForFlat(list);
}

function sortForFlat(list) {
  return list.slice().sort((a, b) => {
    if (!!b.pinned !== !!a.pinned) return b.pinned ? 1 : -1;
    const an = (a.display_name || a.service || a.key || "").toLowerCase();
    const bn = (b.display_name || b.service || b.key || "").toLowerCase();
    return an.localeCompare(bn, "zh-CN");
  });
}

function groupServices(list) {
  const pinned = [];
  const byProject = new Map();
  for (const service of list) {
    if (service.pinned) { pinned.push(service); continue; }
    const project = isCustomService(service) ? "自定义" : (service.project || "独立容器");
    if (!byProject.has(project)) byProject.set(project, []);
    byProject.get(project).push(service);
  }
  const groups = [];
  if (pinned.length > 0) groups.push({ label: "置顶", items: pinned });
  const projects = Array.from(byProject.keys());
  const rest = projects.map((project) => ({ label: project, items: byProject.get(project) }));
  // Multi-service (compound) projects first so they are seen immediately;
  // single-service projects then pack densely side by side.
  rest.sort((a, b) => {
    if ((b.items.length > 1) !== (a.items.length > 1)) return b.items.length > 1 ? 1 : -1;
    return a.label.localeCompare(b.label, "zh-CN");
  });
  return groups.concat(rest);
}

// Group view: every project is one rounded box on a multi-column board;
// wide boxes (4+ services) span two board columns and lay their items in
// two columns on desktop.
function groupBox(group) {
  const box = el("div", { class: "group-box" + (group.items.length >= 4 ? " wide" : "") });
  box.appendChild(el("div", { class: "group-box-head" },
    el("span", { class: "group-box-name", text: group.label }),
    el("span", { class: "group-box-count", text: String(group.items.length) })));
  const items = el("div", { class: "group-box-items" });
  for (const service of group.items) items.appendChild(groupItem(service));
  box.appendChild(items);
  return box;
}

function groupItem(service) {
  const key = service.key || "";
  const name = service.display_name || service.service || key;
  const row = el("div", { class: "group-item" + (service.hidden ? " group-item-hidden" : "") + (service.pinned ? " group-item-pinned" : ""), tabindex: "0", role: "button" });
  row.appendChild(iconNode(service, name, 36));
  row.appendChild(el("span", { class: "group-item-name", text: name, title: name }));
  row.appendChild(el("span", {
    class: "group-item-url",
    text: service.url ? previewUrl(service.url) : "（未配置地址）",
    title: service.url || "",
  }));
  if (service.pinned) row.appendChild(pinBadge());
  if (service.on_desktop) row.appendChild(desktopBadge(missingShortcuts.has(service.shortcut_slug)));
  if (service.state !== "running") {
    row.appendChild(el("span", { class: "group-item-state" },
      el("span", { class: "dot stopped" }), el("span", { text: "已停止" })));
  }
  const kebab = el("button", { class: "kebab", type: "button", text: "⋯", "aria-label": "更多操作" });
  const openMenu = (event) => {
    event.preventDefault();
    event.stopPropagation();
    const [x, y] = menuPosition(event);
    contextMenu(x, y, menuItems(service));
  };
  kebab.addEventListener("click", openMenu);
  row.appendChild(kebab);
  row.addEventListener("click", () => activateService(service));
  row.addEventListener("keydown", (event) => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      activateService(service);
    }
  });
  row.addEventListener("contextmenu", openMenu);
  return row;
}

// Icon requests always use the backend-supported size; the size argument
// only sizes the CSS box of the image and of the fallback letter tile.
// Custom services (key "custom:<slug>") fetch their pinned icon by id; the
// deterministic letter tile via /api/icons/preview matches the deployed
// fallback byte for byte.
function iconNode(service, name, size) {
  const key = service.key || "";
  const src = isCustomService(service) ? customIconSrc(service.icon_id, name, ICON_SIZE) : iconSrc(key, ICON_SIZE);
  const img = el("img", { loading: "lazy", alt: "", src: src });
  img.style.width = size + "px";
  img.style.height = size + "px";
  img.addEventListener("error", () => {
    const tile = letterTile(name);
    tile.style.width = size + "px";
    tile.style.height = size + "px";
    img.replaceWith(tile);
  });
  const label = "正在添加「" + name + "」到飞牛桌面";
  const spinner = el("span", {
    class: "service-install-spinner",
    role: "status",
    title: label,
    "aria-label": label,
  });
  spinner.hidden = !installingServices.has(key);
  return el("div", { class: "service-icon", dataset: { serviceKey: key } }, img, spinner);
}

function showInstallProgress(key, installing) {
  if (installing) installingServices.add(key);
  else installingServices.delete(key);
  for (const icon of document.querySelectorAll("#view .service-icon")) {
    if (icon.dataset.serviceKey === key) {
      icon.querySelector(".service-install-spinner").hidden = !installing;
    }
  }
}

function serviceItem(service, kind) {
  const key = service.key || "";
  const running = service.state === "running";
  const name = service.display_name || service.service || key;
  const node = el("div", {
    class: kind + (service.hidden ? " hidden-service" : "") + (service.pinned ? " pinned-service" : ""),
    tabindex: "0",
    role: "button",
  });
  node.appendChild(iconNode(service, name, kind === "card" ? 56 : 32));
  node.appendChild(el(kind === "card" ? "div" : "span", { class: "name", text: name }));
  // Show the project tag only when it differs from the label, otherwise
  // rows like "duplicati (duplicati)" repeat the same word twice.
  const label = service.display_name || service.service || "";
  if (kind === "service-row" && service.project && service.project !== label) {
    node.appendChild(el("span", { class: "project-tag", text: service.project }));
  }
  // Running containers get no state line at all - the icons read cleaner
  // and the state filter segment already communicates liveness. Only a
  // stopped container earns a muted dot + label.
  if (!running) {
    node.appendChild(el("span", { class: "state-line" },
      el("span", { class: "dot stopped" }),
      el("span", { text: "已停止" })));
  }
  node.appendChild(el(kind === "card" ? "div" : "span", {
    class: "url-preview",
    text: service.url ? previewUrl(service.url) : "（未配置地址）",
    title: service.url || "",
  }));
  const badges = el("div", { class: "card-badges" });
  if (service.pinned) badges.appendChild(pinBadge());
  if (service.on_desktop) badges.appendChild(desktopBadge(missingShortcuts.has(service.shortcut_slug)));
  if (service.hidden) badges.appendChild(el("span", { class: "badge muted", text: "已隐藏" }));
  if (badges.children.length > 0) node.appendChild(badges);
  const kebab = el("button", { class: "kebab", type: "button", text: "⋯", "aria-label": "更多操作" });
  const openMenu = (event) => {
    event.preventDefault();
    event.stopPropagation();
    const [x, y] = menuPosition(event);
    contextMenu(x, y, menuItems(service));
  };
  kebab.addEventListener("click", openMenu);
  node.appendChild(kebab);
  node.addEventListener("click", () => activateService(service));
  node.addEventListener("keydown", (event) => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      activateService(service);
    }
  });
  node.addEventListener("contextmenu", openMenu);
  return node;
}

// Context menu placement: right-click opens at the pointer, the ⋯ button
// opens just below the button itself.
function menuPosition(event) {
  if (event.type === "contextmenu") {
    return [event.clientX, event.clientY];
  }
  const rect = event.currentTarget.getBoundingClientRect();
  return [rect.left, rect.bottom + 4];
}

function activateService(service) {
  if (service.url) {
    window.open(service.url, "_blank", "noopener");
    return;
  }
  if (isCustomService(service)) {
    if (openCustomDesktopModal) openCustomDesktopModal(shortcutForCustom(service));
    return;
  }
  if (!service.port && (service.ports || []).length === 0) {
    openConfigModal(service, { focusPort: true });
    return;
  }
  toast("暂无可打开的地址，请检查主机地址或端口", "error");
}

function menuItems(service) {
  const items = [];
  if (isCustomService(service)) {
    items.push({ label: "编辑自定义图标", action: () => {
      if (openCustomDesktopModal) openCustomDesktopModal(shortcutForCustom(service));
    } });
    if (service.shortcut_slug) {
      items.push({ label: "从桌面移除", danger: true, action: () => removeFromDesktop(service) });
    }
    if (service.url) {
      items.push({ sep: true });
      items.push({ label: "在浏览器打开", action: () => window.open(service.url, "_blank", "noopener") });
      items.push({ label: "复制链接", action: async () => {
        const ok = await copyText(service.url);
        toast(ok ? "链接已复制" : "复制失败", ok ? "success" : "error");
      } });
    }
    return items;
  }
  items.push({
    label: installingServices.has(service.key) ? "正在添加到飞牛桌面…" : (service.on_desktop ? "编辑桌面图标" : "添加到飞牛桌面"),
    disabled: installingServices.has(service.key),
    action: () => openDesktopModal(service, service.shortcut_slug ? shortcutRecords.get(service.shortcut_slug) : null),
  });
  if (service.on_desktop) {
    items.push({ label: "从桌面移除", danger: true, action: () => removeFromDesktop(service) });
  }
  if (service.url) {
    items.push({ sep: true });
    items.push({ label: "在浏览器打开", action: () => window.open(service.url, "_blank", "noopener") });
    items.push({ label: "复制链接", action: async () => {
      const ok = await copyText(service.url);
      toast(ok ? "链接已复制" : "复制失败", ok ? "success" : "error");
    } });
  }
  items.push({ sep: true });
  items.push({ label: "编辑配置", action: () => openConfigModal(service) });
  items.push({ sep: true });
  items.push({ label: service.pinned ? "取消置顶" : "置顶到最前", action: () => togglePinned(service) });
  items.push({ label: service.hidden ? "取消隐藏" : "隐藏此项", action: () => toggleHidden(service) });
  return items;
}

// Rebuild the record-shaped object openCustomDesktopModal expects from a
// synthetic custom service view, preserving open_type and all_users from
// the cached desktop shortcut record when available.
function shortcutForCustom(service) {
  const slug = service.shortcut_slug || String(service.key || "").slice("custom:".length);
  const stored = shortcutRecords.get(slug);
  return {
    slug: slug,
    display_name: (stored && stored.display_name) || service.display_name,
    url: (stored && stored.url) || service.url,
    open_type: stored ? stored.open_type : undefined,
    all_users: stored ? stored.all_users : undefined,
    icon_id: (stored && stored.icon_id !== undefined) ? stored.icon_id : (service.icon_id || ""),
  };
}

async function removeFromDesktop(service) {
  if (!service.shortcut_slug) {
    toast("未找到桌面快捷方式", "error");
    return;
  }
  try {
    await api("DELETE", "api/desktop/" + encodeURIComponent(service.shortcut_slug));
    toast("已从桌面移除", "success");
    await renderFn();
  } catch (err) {
    toast("移除失败: " + err.message, "error");
  }
}

// The backend replaces the whole override on PUT, so carry over every
// existing field (display_name, mode, scheme, port, path, custom_url,
// all_users, icon_id, hidden, pinned) and apply only the requested changes.
function overrideBody(service, extra) {
  const ov = service.override || {};
  const body = Object.assign({
    display_name: ov.display_name || "",
    mode: ov.mode || "",
    scheme: ov.scheme || "",
    port: ov.port || 0,
    path: ov.path || "",
    custom_url: ov.custom_url || "",
    hidden: !!service.hidden,
    pinned: !!service.pinned,
  }, extra || {});
  if (ov.icon_id) body.icon_id = ov.icon_id;
  if (ov.all_users !== null && ov.all_users !== undefined) body.all_users = ov.all_users;
  return body;
}

async function toggleHidden(service) {
  try {
    await api("PUT", servicePath(service.key), overrideBody(service, { hidden: !service.hidden }));
    toast(service.hidden ? "已取消隐藏" : "已隐藏", "success");
    await renderFn();
  } catch (err) {
    toast("操作失败: " + err.message, "error");
  }
}

async function togglePinned(service) {
  try {
    await api("PUT", servicePath(service.key), overrideBody(service, { pinned: !service.pinned }));
    toast(service.pinned ? "已取消置顶" : "已置顶到最前", "success");
    await renderFn();
  } catch (err) {
    toast("操作失败: " + err.message, "error");
  }
}

function computePreviewURL(service, mode, scheme, port, path) {
  const s = settings || {};
  let host = "";
  if (mode === "ip") host = (s.host_ip || "").trim();
  else if (mode === "domain") host = (s.host_domain || "").trim();
  else host = s.default_mode === "domain" ? (s.host_domain || "").trim() : (s.host_ip || "").trim();
  if (!host) return "";
  const useScheme = scheme || s.default_scheme || "http";
  const usePort = port > 0 ? port : (service.port || 0);
  const usePath = path || "/";
  const withPath = usePath.startsWith("/") ? usePath : "/" + usePath;
  let url = useScheme + "://" + host;
  if (usePort > 0 && !isDefaultPort(useScheme, usePort)) url += ":" + usePort;
  return url + withPath;
}

// Mode select + custom URL field shared by the desktop and config modals:
// "custom" swaps the scheme/port/path fields for one full-address input and
// re-renders the URL preview. Returns helpers so callers can wire the rest.
function modeField(service, ov, opts) {
  const o = opts || {};
  const s = settings || {};
  const select = el("select");
  select.appendChild(el("option", { value: "global", text: "跟随全局 (" + (s.default_mode === "domain" ? "固定域名" : "固定 IP") + ")" }));
  select.appendChild(el("option", { value: "ip", text: "固定 IP" }));
  const hasDomain = !!(s.host_domain || "").trim();
  select.appendChild(el("option", {
    value: "domain",
    text: "固定域名" + (hasDomain ? "" : " (未配置域名)"),
    disabled: !hasDomain,
  }));
  select.appendChild(el("option", { value: "custom", text: "自定义 (完整地址)" }));
  const currentMode = ov.mode && ov.mode !== "global" ? ov.mode : "global";
  select.value = currentMode;

  const customInput = el("input", {
    type: "text",
    value: ov.custom_url || "",
    placeholder: "完整地址，如 https://nas.example.com:5001/web",
  });

  const wrap = el("div", { class: "custom-url-field", hidden: currentMode !== "custom" },
    el("div", { class: "field" }, el("label", { text: "完整地址" }), customInput));

  let hiddenNodes = o.hideWhenCustom || [];
  let quiet = true; // suppress onChange while wiring: the caller's preview
  // updater and preview line may not exist yet.
  function update() {
    const isCustom = select.value === "custom";
    wrap.hidden = !isCustom;
    for (const node of hiddenNodes) {
      if (node) node.hidden = isCustom;
    }
    customInput.classList.remove("invalid");
    if (!quiet && o.onChange) o.onChange();
  }
  select.addEventListener("change", update);
  customInput.addEventListener("input", () => {
    customInput.classList.remove("invalid");
    if (o.onChange) o.onChange();
  });

  update();
  return {
    select: select,
    wrap: wrap,
    mode: () => select.value,
    customURL: () => customInput.value.trim(),
    setHiddenNodes: (nodes) => {
      hiddenNodes = nodes || [];
      quiet = true;
      update();
      quiet = false;
    },
    // Callers invoke this once their preview wiring is complete.
    arm: () => { quiet = false; },
  };
}

function isDefaultPort(scheme, port) {
  if (scheme === "https") return port === 443;
  if (scheme === "http") return port === 80;
  return false;
}

function listModal(title, fields, actions, width) {
  const form = el("form");
  form.addEventListener("submit", (event) => event.preventDefault());
  for (const child of fields) form.appendChild(child);
  modal({ title: title, body: form, actions: actions, width: width });
  return form;
}

function fieldRow(label, control) {
  return el("div", { class: "field" }, el("label", { text: label }), control);
}

// Hero identity card shared by the desktop and config modals: icon preview
// with upload / refresh / reset-default, the display-name input and live URL.
function heroCard(service, nameInput, uploadBtn, refreshBtn, resetBtn, uploadInput, previewBox, previewLine) {
  return el("div", { class: "modal-hero" },
    el("div", { class: "hero-icon-col" }, previewBox,
      el("div", { class: "hero-icon-actions" }, uploadBtn, refreshBtn, resetBtn, uploadInput)),
    el("div", { class: "hero-main" },
      el("div", { class: "field hero-name-field" }, el("label", { text: "名称" }), nameInput),
      previewLine));
}

// Port field: one numeric input with the candidate chips tucked directly
// below it inside the same .field - never two separate port fields.
function portField(service, portInput, onInput) {
  const chips = el("div", { class: "port-row" });
  const seen = new Set();
  const candidates = [];
  if (service.port) { candidates.push(service.port + " (推断)"); seen.add(service.port); }
  for (const p of service.ports || []) {
    if (!seen.has(p.port)) { seen.add(p.port); candidates.push(String(p.port)); }
  }
  const updateSelection = () => {
    portInput.classList.remove("invalid");
    for (const chip of chips.children) {
      chip.classList.toggle("active", portInput.value.trim() === chip.dataset.port);
    }
    onInput();
  };
  portInput.addEventListener("input", updateSelection);
  for (const label of candidates) {
    const port = label.split(" ")[0];
    const chip = el("button", { type: "button", class: "port-chip", text: label });
    chip.dataset.port = port;
    chip.addEventListener("click", () => {
      portInput.value = port;
      updateSelection();
    });
    if (portInput.value === port) chip.classList.add("active");
    chips.appendChild(chip);
  }
  return el("div", { class: "field" }, el("label", { text: "端口" }), portInput, chips);
}

function readPort(portInput, automaticAllowed) {
  const value = portInput.value.trim();
  if (!value && automaticAllowed) return 0;
  const port = Number(value);
  if (!/^\d+$/.test(value) || port < 1 || port > 65535) {
    toast("请填写 1–65535 之间的端口", "error");
    portInput.classList.add("invalid");
    portInput.focus();
    return null;
  }
  return port;
}

// Icon upload / refresh / reset-default wiring shared by the desktop and
// config modals: updates preview, currentIconId and the background list.
function bindIconButtons(service, uploadBtn, refreshBtn, resetBtn, uploadInput, updatePreview, getSetIconId) {
  uploadBtn.addEventListener("click", () => uploadInput.click());
  uploadInput.addEventListener("change", async () => {
    const file = uploadInput.files && uploadInput.files[0];
    if (!file) return;
    uploadBtn.disabled = true;
    try {
      const fd = new FormData();
      fd.append("icon", file);
      const data = await api("POST", servicePath(service.key) + "/icon", fd);
      if (data && data.id) getSetIconId(data.id);
      bumpIcon(service.key);
      updatePreview();
      if (renderFn) renderFn();
      toast("图标已上传", "success");
    } catch (err) {
      toast("上传失败: " + err.message, "error");
    } finally {
      uploadBtn.disabled = false;
      uploadInput.value = "";
    }
  });
  refreshBtn.addEventListener("click", async () => {
    refreshBtn.disabled = true;
    try {
      const data = await api("POST", servicePath(service.key) + "/icon/refresh");
      if (data && data.id) getSetIconId(data.id);
      bumpIcon(service.key);
      updatePreview();
      if (renderFn) renderFn();
      toast("图标已重抓", "success");
    } catch (err) {
      toast("重抓失败: " + err.message, "error");
    } finally {
      refreshBtn.disabled = false;
    }
  });
  resetBtn.addEventListener("click", async () => {
    resetBtn.disabled = true;
    try {
      const data = await api("POST", servicePath(service.key) + "/icon/default");
      if (data && data.id) getSetIconId(data.id);
      bumpIcon(service.key);
      updatePreview();
      if (renderFn) renderFn();
      toast("已恢复默认图标", "success");
    } catch (err) {
      toast("恢复失败: " + err.message, "error");
    } finally {
      resetBtn.disabled = false;
    }
  });
}

// Live URL line: strips a lone trailing root slash like the cards, keeps
// the full URL in the title attribute, and shows a red hint when no host
// is configured.
function previewLineEl() {
  const line = el("div", { class: "url-preview-line" });
  line.update = (url) => {
    if (url) {
      line.textContent = previewUrl(url);
      line.title = url;
      line.classList.remove("no-host");
    } else {
      line.textContent = "未配置主机地址，请先在设置页填写";
      line.title = "";
      line.classList.add("no-host");
    }
  };
  return line;
}

export function openDesktopModal(service, shortcutRecord) {
  if (installingServices.has(service.key)) return;
  const s = settings || {};
  const ov = service.override || {};
  const isUpdate = !!service.on_desktop || !!shortcutRecord;
  let currentIconId = (service.override && service.override.icon_id) || service.icon_id || "";

  const nameValue = shortcutRecord ? shortcutRecord.display_name : (service.display_name || service.service);
  const nameInput = el("input", { type: "text", value: nameValue, placeholder: "桌面显示名称" });
  const uploadInput = el("input", { type: "file", accept: "image/png,image/jpeg,image/gif", hidden: true });
  const uploadBtn = el("button", { class: "btn sm", type: "button", text: "上传" });
  const refreshBtn = el("button", { class: "btn sm", type: "button", text: "重抓" });
  const resetBtn = el("button", { class: "btn sm", type: "button", text: "默认", title: "恢复名称首字图标" });
  const previewBox = el("div", { class: "icon-preview" });
  function updatePreview() {
    const img = el("img", { alt: "", src: iconSrc(service.key, ICON_SIZE) });
    img.addEventListener("error", () => img.replaceWith(letterTile(nameInput.value || service.service)));
    previewBox.replaceChildren(img);
  }
  bindIconButtons(service, uploadBtn, refreshBtn, resetBtn, uploadInput, updatePreview, (id) => { currentIconId = id; });

  const portInput = el("input", {
    type: "text",
    inputmode: "numeric",
    value: ov.port > 0 ? String(ov.port) : "",
    placeholder: service.port ? "自动（" + service.port + "）" : "端口",
  });

  const pathInput = el("input", { type: "text", value: ov.path || "", placeholder: "默认 /，如 /web" });

  const mode = modeField(service, ov, {
    hideWhenCustom: [],
    onChange: () => updateLine(),
  });

  const schemeSelect = el("select");
  schemeSelect.appendChild(el("option", { value: "", text: "跟随全局 (" + ((s.default_scheme || "http") === "https" ? "https" : "http") + ")" }));
  schemeSelect.appendChild(el("option", { value: "http", text: "http" }));
  schemeSelect.appendChild(el("option", { value: "https", text: "https" }));
  schemeSelect.value = ov.scheme || "";

  const portFieldNode = portField(service, portInput, updateLine);
  const schemeFieldNode = fieldRow("协议", schemeSelect);
  const pathFieldNode = fieldRow("子路径", pathInput);
  mode.setHiddenNodes([schemeFieldNode, portFieldNode, pathFieldNode]);

  const openTypeSelect = el("select");
  openTypeSelect.appendChild(el("option", { value: "", text: "跟随全局 (" + (s.default_open_type === "iframe" ? "飞牛窗口" : "新标签页") + ")" }));
  openTypeSelect.appendChild(el("option", { value: "url", text: "新标签页" }));
  openTypeSelect.appendChild(el("option", { value: "iframe", text: "飞牛窗口" }));
  openTypeSelect.value = shortcutRecord ? (shortcutRecord.open_type || "") : "";
  const allUsersSelect = el("select");
  allUsersSelect.appendChild(el("option", { value: "null", text: "跟随全局 (" + (s.default_all_users ? "所有用户" : "仅管理员") + ")" }));
  allUsersSelect.appendChild(el("option", { value: "false", text: "仅管理员" }));
  allUsersSelect.appendChild(el("option", { value: "true", text: "所有用户" }));
  allUsersSelect.value = shortcutRecord
    ? String(!!shortcutRecord.all_users)
    : (ov.all_users === null || ov.all_users === undefined ? "null" : String(ov.all_users));

  const previewLine = previewLineEl();
  function updateLine() {
    if (mode.mode() === "custom") {
      previewLine.update(mode.customURL());
      return;
    }
    const port = parseInt(portInput.value, 10);
    previewLine.update(computePreviewURL(service, mode.mode(), schemeSelect.value, isNaN(port) ? 0 : port, pathInput.value.trim()));
  }
  schemeSelect.addEventListener("change", updateLine);
  schemeSelect.addEventListener("input", updateLine);
  pathInput.addEventListener("input", updateLine);
  updateLine();
  mode.arm();
  updatePreview();

  const confirmLabel = isUpdate ? "确认更新" : "确认安装";
  listModal((isUpdate ? "编辑桌面图标 - " : "添加到飞牛桌面 - ") + (service.display_name || service.service), [
    heroCard(service, nameInput, uploadBtn, refreshBtn, resetBtn, uploadInput, previewBox, previewLine),
    el("div", { class: "form-grid" },
      fieldRow("访问方式", mode.select),
      mode.wrap,
      schemeFieldNode,
      portFieldNode,
      pathFieldNode,
      fieldRow("打开方式", openTypeSelect),
      fieldRow("可见范围", allUsersSelect)),
  ], [
    { label: "取消" },
    { label: confirmLabel, primary: true, action: async () => {
      const isCustomMode = mode.mode() === "custom";
      let usePort = 0;
      let customURL = "";
      if (isCustomMode) {
        customURL = mode.customURL();
        try {
          const u = new URL(customURL);
          if ((u.protocol !== "http:" && u.protocol !== "https:") || !u.host) throw new Error("bad url");
        } catch (err) {
          toast("请填写有效的 http:// 或 https:// 完整地址", "error");
          mode.wrap.querySelector("input").classList.add("invalid");
          mode.wrap.querySelector("input").focus();
          return false;
        }
      } else {
        usePort = readPort(portInput, service.port > 0);
        if (usePort === null) return false;
        if (!computePreviewURL(service, mode.mode(), schemeSelect.value, usePort, pathInput.value.trim())) {
          toast("主机地址未配置，请先在设置里填写 IP 或域名", "error");
          return false;
        }
      }
      const name = nameInput.value.trim();
      const allUsersValue = allUsersSelect.value;
      const body = overrideBody(service, {
        display_name: name,
        mode: mode.mode(),
        scheme: isCustomMode ? "" : schemeSelect.value,
        port: usePort,
        path: isCustomMode ? "" : pathInput.value.trim(),
        custom_url: isCustomMode ? customURL : "",
      });
      if (allUsersValue !== "null") body.all_users = allUsersValue === "true";
      else delete body.all_users;
      if (currentIconId) body.icon_id = currentIconId;
      const deskBody = { display_name: name, open_type: openTypeSelect.value };
      if (allUsersValue !== "null") {
        deskBody.all_users = allUsersValue === "true";
      } else if (isUpdate) {
        deskBody.all_users = !!(settings && settings.default_all_users);
      }
      if (!isUpdate) {
        if (installingServices.has(service.key)) return;
        deskBody.key = service.key;
        installInBackground(service.key, name || service.display_name || service.service, body, deskBody);
        return;
      }

      const slug = (shortcutRecord && shortcutRecord.slug) || service.shortcut_slug;
      if (!slug) {
        toast("未找到快捷方式 slug，无法更新", "error");
        return false;
      }
      const confirmBtn = document.querySelector(".modal-foot .btn.primary");
      if (confirmBtn) {
        confirmBtn.disabled = true;
        confirmBtn.textContent = "正在更新…";
      }
      try {
        await api("PUT", servicePath(service.key), body);
        await api("PUT", "api/desktop/" + encodeURIComponent(slug), deskBody);
        toast("桌面图标已更新", "success");
        await renderFn();
      } catch (err) {
        if (confirmBtn) {
          confirmBtn.disabled = false;
          confirmBtn.textContent = confirmLabel;
        }
        toast("更新失败: " + err.message, "error");
        return false;
      }
    } },
  ], "wide");
}

async function installInBackground(key, name, override, shortcut) {
  showInstallProgress(key, true);
  try {
    await api("PUT", servicePath(key), override);
    await api("POST", "api/desktop", shortcut);
    toast("已将「" + name + "」添加到飞牛桌面", "success");
    await renderFn();
  } catch (err) {
    toast("「" + name + "」添加失败：" + err.message, "error");
  } finally {
    showInstallProgress(key, false);
  }
}

function openConfigModal(service, opts) {
  const s = settings || {};
  const ov = service.override || {};

  const nameInput = el("input", { type: "text", value: service.display_name || "", placeholder: "显示名称" });
  const uploadInput = el("input", { type: "file", accept: "image/png,image/jpeg,image/gif", hidden: true });
  const uploadBtn = el("button", { class: "btn sm", type: "button", text: "上传" });
  const refreshBtn = el("button", { class: "btn sm", type: "button", text: "重抓" });
  const resetBtn = el("button", { class: "btn sm", type: "button", text: "默认", title: "恢复名称首字图标" });
  const previewBox = el("div", { class: "icon-preview" });
  let currentIconId = (service.override && service.override.icon_id) || service.icon_id || "";
  function updatePreview() {
    const img = el("img", { alt: "", src: iconSrc(service.key, ICON_SIZE) });
    img.addEventListener("error", () => img.replaceWith(letterTile(nameInput.value || service.service)));
    previewBox.replaceChildren(img);
  }
  bindIconButtons(service, uploadBtn, refreshBtn, resetBtn, uploadInput, updatePreview, (id) => { currentIconId = id; });

  const portInput = el("input", {
    type: "text",
    inputmode: "numeric",
    value: ov.port > 0 ? String(ov.port) : "",
    placeholder: service.port ? "自动（" + service.port + "）" : "端口",
  });

  const pathInput = el("input", { type: "text", value: ov.path || "", placeholder: "默认 /，如 /web" });

  const mode = modeField(service, ov, {
    hideWhenCustom: [],
    onChange: () => updateLine(),
  });

  const schemeSelect = el("select");
  schemeSelect.appendChild(el("option", { value: "", text: "跟随全局 (" + ((s.default_scheme || "http") === "https" ? "https" : "http") + ")" }));
  schemeSelect.appendChild(el("option", { value: "http", text: "http" }));
  schemeSelect.appendChild(el("option", { value: "https", text: "https" }));
  schemeSelect.value = ov.scheme || "";

  const portFieldNode = portField(service, portInput, updateLine);
  const schemeFieldNode = fieldRow("协议", schemeSelect);
  const pathFieldNode = fieldRow("子路径", pathInput);
  mode.setHiddenNodes([schemeFieldNode, portFieldNode, pathFieldNode]);

  const allUsersSelect = el("select");
  allUsersSelect.appendChild(el("option", { value: "null", text: "跟随全局 (" + (s.default_all_users ? "所有用户" : "仅管理员") + ")" }));
  allUsersSelect.appendChild(el("option", { value: "false", text: "仅管理员" }));
  allUsersSelect.appendChild(el("option", { value: "true", text: "所有用户" }));
  allUsersSelect.value = ov.all_users === null || ov.all_users === undefined ? "null" : String(ov.all_users);

  const pinnedBox = el("input", { type: "checkbox" });
  pinnedBox.checked = !!(ov.pinned || service.pinned);
  const pinnedSwitch = el("label", { class: "switch" },
    pinnedBox, el("span", { class: "track" }), el("span", { text: "置顶到启动台最前" }));
  const pinnedField = el("div", { class: "field pinned-field" },
    el("label", { text: "置顶" }), pinnedSwitch);

  const previewLine = previewLineEl();
  function updateLine() {
    if (mode.mode() === "custom") {
      previewLine.update(mode.customURL());
      return;
    }
    const port = parseInt(portInput.value, 10);
    previewLine.update(computePreviewURL(service, mode.mode(), schemeSelect.value, isNaN(port) ? 0 : port, pathInput.value.trim()));
  }
  schemeSelect.addEventListener("change", updateLine);
  schemeSelect.addEventListener("input", updateLine);
  pathInput.addEventListener("input", updateLine);
  updateLine();
  mode.arm();
  updatePreview();

  listModal("编辑配置 - " + (service.display_name || service.service), [
    heroCard(service, nameInput, uploadBtn, refreshBtn, resetBtn, uploadInput, previewBox, previewLine),
    el("div", { class: "form-grid" },
      fieldRow("访问方式", mode.select),
      mode.wrap,
      schemeFieldNode,
      portFieldNode,
      pathFieldNode,
      fieldRow("桌面可见范围", allUsersSelect),
      pinnedField),
  ], [
    { label: "取消" },
    { label: "保存", primary: true, action: async () => {
      const isCustomMode = mode.mode() === "custom";
      let usePort = 0;
      let customURL = "";
      if (isCustomMode) {
        customURL = mode.customURL();
        try {
          const u = new URL(customURL);
          if ((u.protocol !== "http:" && u.protocol !== "https:") || !u.host) throw new Error("bad url");
        } catch (err) {
          toast("请填写有效的 http:// 或 https:// 完整地址", "error");
          mode.wrap.querySelector("input").classList.add("invalid");
          mode.wrap.querySelector("input").focus();
          return false;
        }
      } else {
        usePort = readPort(portInput, true);
        if (usePort === null) return false;
      }
      try {
        const body = overrideBody(service, {
          display_name: nameInput.value.trim(),
          mode: mode.mode(),
          scheme: isCustomMode ? "" : schemeSelect.value,
          port: usePort,
          path: isCustomMode ? "" : pathInput.value.trim(),
          custom_url: isCustomMode ? customURL : "",
          pinned: pinnedBox.checked,
        });
        if (allUsersSelect.value === "null") {
          delete body.all_users;
        } else {
          body.all_users = allUsersSelect.value === "true";
        }
        if (currentIconId) body.icon_id = currentIconId;
        else if (!body.icon_id && service.icon_id) body.icon_id = service.icon_id;
        await api("PUT", servicePath(service.key), body);
        toast("配置已保存", "success");
        await renderFn();
      } catch (err) {
        toast("保存失败: " + err.message, "error");
        return false;
      }
    } },
  ], "wide");
  if (opts && opts.focusPort) portInput.focus();
}

function previewUrl(url) {
  if (!url) return "";
  try {
    const u = new URL(url);
    if (u.pathname === "/" && !u.search && !u.hash) return url.slice(0, -1);
  } catch (err) {}
  return url;
}
