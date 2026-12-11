// Desktop tab: shortcut list with status, per-row actions, reconcile and
// standalone custom external-URL desktop shortcuts.

import { api, customIconSrc, iconSrc } from "../api.js";
import { confirmModal, el, letterTile, modal, toast } from "../ui.js";

let shortcuts = [];
let renderFn = null;
let getServices = null;
let getSettings = null;
let openDesktopModal = null;

export function initDesktopView(options) {
  shortcuts = options.shortcuts || [];
  renderFn = options.render;
  getServices = options.getServices || null;
  getSettings = options.getSettings || null;
  openDesktopModal = options.openDesktopModal || null;
}
export function setShortcuts(list) { shortcuts = list || []; }

const statusMeta = {
  ok: { label: "正常", cls: "success" },
  out_of_sync: { label: "待同步", cls: "warning" },
  source_missing: { label: "源容器已移除", cls: "danger" },
  desktop_missing: { label: "桌面已缺失", cls: "muted" },
  unknown: { label: "状态未知", cls: "warning" },
};

export function renderDesktop() {
  const view = document.getElementById("view");
  if (!view) return;
  view.replaceChildren();
  const reconcileBtn = el("button", { class: "btn sm", type: "button", text: "全部对账" });
  reconcileBtn.addEventListener("click", () => runReconcile());
  view.appendChild(el("div", { class: "group-head" },
    el("span", { class: "group-title", text: "桌面快捷方式" }),
    el("span", { class: "group-count", text: String(shortcuts.length) }),
    el("span", { class: "group-rule" }),
    reconcileBtn));
  if (shortcuts.length === 0) {
    view.appendChild(el("div", { class: "empty", text: "还没有桌面快捷方式。可在启动台右键添加服务，或点击顶栏「+」添加外部链接。" }));
    return;
  }
  const list = el("div", { class: "desktop-list" });
  for (const item of shortcuts) {
    list.appendChild(shortcutRow(item));
  }
  view.appendChild(list);
}

function shortcutRow(item) {
  const status = item.status || "ok";
  const desiredURL = item.desired_url || "";
  const detail = item.detail || "";
  const meta = statusMeta[status] || statusMeta.ok;
  const row = el("div", { class: "shortcut-row" });

  const iconBox = el("div", { class: "shortcut-icon" });
  const fallbackName = item.display_name || item.slug;
  const iconURL = item.key ? iconSrc(item.key, 64) : customIconSrc(item.icon_id, fallbackName, 64);
  const img = el("img", { loading: "lazy", alt: "", src: iconURL });
  img.addEventListener("error", () => img.replaceWith(letterTile(fallbackName)));
  iconBox.appendChild(img);
  row.appendChild(iconBox);

  const main = el("div", { class: "shortcut-main" });
  const nameLine = el("div", { class: "shortcut-name" }, el("span", { text: item.display_name || item.slug }));
  nameLine.appendChild(el("span", { class: "badge " + meta.cls, text: meta.label }));
  if (!item.key) nameLine.appendChild(el("span", { class: "badge muted", text: "自定义" }));
  main.appendChild(nameLine);
  main.appendChild(el("div", { class: "shortcut-url", text: item.url || "（无链接）" }));
  const bits = [];
  if (item.slug) bits.push("slug: " + item.slug);
  if (item.key) bits.push("key: " + item.key);
  bits.push(item.all_users ? "所有用户" : "仅管理员");
  if (item.open_type === "iframe") bits.push("飞牛窗口");
  main.appendChild(el("div", { class: "shortcut-meta", text: bits.join(" · ") }));
  if (status === "out_of_sync" && desiredURL) {
    main.appendChild(el("div", { class: "shortcut-url", text: "期望地址: " + desiredURL }));
  }
  row.appendChild(main);

  const actions = el("div", { class: "shortcut-actions" });
  if (item.url) {
    const openBtn = el("button", { class: "btn sm", type: "button", text: "打开" });
    openBtn.addEventListener("click", () => window.open(item.url, "_blank", "noopener"));
    actions.appendChild(openBtn);
  }
  const isMissing = status === "desktop_missing";
  const syncBtn = el("button", { class: isMissing ? "btn sm primary" : "btn sm", type: "button", text: isMissing ? "重新加回桌面" : "同步" });
  syncBtn.addEventListener("click", () => syncShortcut(item, status, desiredURL));
  actions.appendChild(syncBtn);
  const editBtn = el("button", { class: "btn sm", type: "button", text: "编辑" });
  editBtn.addEventListener("click", () => {
    const svc = item.key && getServices ? (getServices() || []).find((s) => s.key === item.key) : null;
    if (svc && openDesktopModal) {
      openDesktopModal(svc, item);
    } else {
      openCustomDesktopModal(item);
    }
  });
  actions.appendChild(editBtn);
  const removeBtn = el("button", { class: "btn sm danger", type: "button", text: "移除" });
  removeBtn.addEventListener("click", () => removeShortcut(item));
  actions.appendChild(removeBtn);
  row.appendChild(actions);

  if (status !== "ok" && detail) {
    row.appendChild(el("div", { class: "reconcile-report", text: detail }));
  }
  return row;
}

async function syncShortcut(item, status, desiredURL) {
  const body = {
    key: item.key,
    display_name: item.display_name,
    url: item.url,
    open_type: item.open_type,
    all_users: item.all_users,
    icon_id: item.icon_id,
  };
  if (status === "out_of_sync" && desiredURL) body.url = desiredURL;
  if (status === "desktop_missing") delete body.url;
  try {
    await api("PUT", "api/desktop/" + encodeURIComponent(item.slug), body);
    toast(status === "desktop_missing" ? "桌面图标已重新安装" : "已同步", "success");
    await renderFn();
  } catch (err) {
    toast("同步失败: " + err.message, "error");
  }
}

function isValidHttpURL(raw) {
  try {
    const u = new URL(raw);
    return (u.protocol === "http:" || u.protocol === "https:") && !!u.host;
  } catch (err) {
    return false;
  }
}

// Clean modal for creating or editing a custom external-URL desktop shortcut:
// no IP/domain mode, no separate port or subpath — just name, full URL, icon,
// open type and visibility.
export function openCustomDesktopModal(item) {
  const isEdit = !!item;
  const s = (getSettings && getSettings()) || {};
  let currentIconId = (item && item.icon_id) || "";

  const nameInput = el("input", {
    type: "text",
    value: item ? (item.display_name || "") : "",
    placeholder: "例如 路由器管理 / PVE / 群晖",
  });
  const urlInput = el("input", {
    type: "text",
    value: item ? (item.url || "") : "",
    placeholder: "https://example.com 或 http://192.168.1.1",
  });

  const openSelect = el("select");
  openSelect.appendChild(el("option", { value: "url", text: "新标签页" }));
  openSelect.appendChild(el("option", { value: "iframe", text: "飞牛窗口" }));
  openSelect.value = item
    ? (item.open_type === "iframe" ? "iframe" : "url")
    : (s.default_open_type === "iframe" ? "iframe" : "url");

  const allUsersSelect = el("select");
  allUsersSelect.appendChild(el("option", { value: "false", text: "仅管理员" }));
  allUsersSelect.appendChild(el("option", { value: "true", text: "所有用户" }));
  allUsersSelect.value = item
    ? (item.all_users ? "true" : "false")
    : (s.default_all_users ? "true" : "false");

  const uploadInput = el("input", { type: "file", accept: "image/png,image/jpeg,image/gif", hidden: true });
  const uploadBtn = el("button", { class: "btn sm", type: "button", text: "上传" });
  const resetBtn = el("button", { class: "btn sm", type: "button", text: "默认", title: "使用显示名称首字生成图标" });
  const previewBox = el("div", { class: "icon-preview" });

  function updatePreview() {
    const label = nameInput.value.trim() || (item && item.slug) || "?";
    const img = el("img", { alt: "", src: customIconSrc(currentIconId, label, 64) });
    img.addEventListener("error", () => img.replaceWith(letterTile(label)));
    previewBox.replaceChildren(img);
  }
  nameInput.addEventListener("input", () => { if (!currentIconId) updatePreview(); });
  updatePreview();

  uploadBtn.addEventListener("click", () => uploadInput.click());
  uploadInput.addEventListener("change", async () => {
    const file = uploadInput.files && uploadInput.files[0];
    if (!file) return;
    uploadBtn.disabled = true;
    try {
      const fd = new FormData();
      fd.append("icon", file);
      const data = await api("POST", "api/icons/upload", fd);
      if (data && data.id) currentIconId = data.id;
      updatePreview();
      toast("图标已上传", "success");
    } catch (err) {
      toast("上传失败: " + err.message, "error");
    } finally {
      uploadBtn.disabled = false;
      uploadInput.value = "";
    }
  });

  resetBtn.addEventListener("click", () => {
    currentIconId = "";
    updatePreview();
  });

  urlInput.addEventListener("input", () => urlInput.classList.remove("invalid"));
  nameInput.addEventListener("input", () => nameInput.classList.remove("invalid"));

  const form = el("form");
  form.addEventListener("submit", (event) => event.preventDefault());
  form.appendChild(el("div", { class: "modal-hero" },
    el("div", { class: "hero-icon-col" }, previewBox,
      el("div", { class: "hero-icon-actions" }, uploadBtn, resetBtn, uploadInput)),
    el("div", { class: "hero-main" },
      el("div", { class: "field hero-name-field" }, el("label", { text: "显示名称" }), nameInput),
      el("div", { class: "field hero-name-field" }, el("label", { text: "目标地址" }), urlInput))));
  form.appendChild(el("div", { class: "form-grid" },
    fieldRow("打开方式", openSelect),
    fieldRow("可见范围", allUsersSelect)));

  const confirmLabel = isEdit ? "确认更新" : "确认安装";
  const busyLabel = isEdit ? "正在更新…" : "正在安装到桌面…";

  modal({
    title: isEdit ? ("编辑自定义图标 - " + (item.display_name || item.slug)) : "添加自定义桌面图标",
    width: "wide",
    body: form,
    actions: [
      { label: "取消" },
      { label: confirmLabel, primary: true, action: async () => {
        const displayName = nameInput.value.trim();
        const targetURL = urlInput.value.trim();
        if (!displayName) {
          toast("请填写显示名称", "error");
          nameInput.classList.add("invalid");
          nameInput.focus();
          return false;
        }
        if (!isValidHttpURL(targetURL)) {
          toast("请填写有效的 http:// 或 https:// 地址", "error");
          urlInput.classList.add("invalid");
          urlInput.focus();
          return false;
        }
        const confirmBtn = document.querySelector(".modal-foot .btn.primary");
        if (confirmBtn) {
          confirmBtn.disabled = true;
          confirmBtn.textContent = busyLabel;
        }
        const payload = {
          display_name: displayName,
          url: targetURL,
          open_type: openSelect.value,
          all_users: allUsersSelect.value === "true",
          icon_id: currentIconId,
        };
        try {
          if (isEdit) {
            await api("PUT", "api/desktop/" + encodeURIComponent(item.slug), payload);
            toast("桌面图标已更新", "success");
          } else {
            await api("POST", "api/desktop", payload);
            toast("已添加到飞牛桌面", "success");
          }
          await renderFn();
        } catch (err) {
          if (confirmBtn) {
            confirmBtn.disabled = false;
            confirmBtn.textContent = confirmLabel;
          }
          toast((isEdit ? "更新失败: " : "安装失败: ") + err.message, "error");
          return false;
        }
      } },
    ],
  });
}

function fieldRow(label, control) {
  return el("div", { class: "field" }, el("label", { text: label }), control);
}

async function removeShortcut(item) {
  const confirmed = await confirmModal(
    "移除快捷方式",
    "确定从飞牛桌面移除「" + (item.display_name || item.slug) + "」吗？",
    "移除");
  if (!confirmed) return;
  try {
    await api("DELETE", "api/desktop/" + encodeURIComponent(item.slug));
    toast("已移除", "success");
    await renderFn();
  } catch (err) {
    toast("移除失败: " + err.message, "error");
  }
}

async function runReconcile() {
  try {
    const data = await api("POST", "api/desktop/reconcile");
    const reports = (data && data.reports) || [];
    const counts = { ok: 0, out_of_sync: 0, source_missing: 0, desktop_missing: 0, unknown: 0 };
    for (const rep of reports) counts[rep.status] = (counts[rep.status] || 0) + 1;
    const summary = "对账完成: 正常 " + (counts.ok || 0) +
      " · 待同步 " + (counts.out_of_sync || 0) +
      " · 源缺失 " + (counts.source_missing || 0) +
      " · 桌面缺失 " + (counts.desktop_missing || 0) +
      (counts.unknown ? " · 状态未知 " + counts.unknown : "");
    const problems = (counts.out_of_sync || 0) + (counts.source_missing || 0) + (counts.desktop_missing || 0) + (counts.unknown || 0);
    toast(summary, problems > 0 ? "error" : "success");
    await renderFn();
  } catch (err) {
    toast("对账失败: " + err.message, "error");
  }
}
