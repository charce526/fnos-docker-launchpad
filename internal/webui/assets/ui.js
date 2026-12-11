// Shared DOM and interaction helpers. All dynamic text goes through
// textContent / el(); every asset reference is a relative path.

export function el(tag, props, ...children) {
  const node = document.createElement(tag);
  if (props) {
    for (const key of Object.keys(props)) {
      const value = props[key];
      if (value === null || value === undefined || value === false) continue;
      if (key === "class") node.className = value;
      else if (key === "text") node.textContent = value;
      else if (key === "dataset") Object.assign(node.dataset, value);
      else if (key === "value" || key === "checked" || key === "disabled" || key === "selected") node[key] = value;
      else node.setAttribute(key, value === true ? "" : String(value));
    }
  }
  for (const child of children) appendChild(node, child);
  return node;
}

function appendChild(node, child) {
  if (child === null || child === undefined || child === false) return;
  if (Array.isArray(child)) {
    for (const item of child) appendChild(node, item);
    return;
  }
  node.appendChild(typeof child === "string" ? document.createTextNode(child) : child);
}

export function svgIcon(paths, size, cls) {
  const svgNS = "http://www.w3.org/2000/svg";
  const node = document.createElementNS(svgNS, "svg");
  node.setAttribute("viewBox", "0 0 24 24");
  node.setAttribute("width", String(size || 16));
  node.setAttribute("height", String(size || 16));
  node.setAttribute("fill", "none");
  node.setAttribute("stroke", "currentColor");
  node.setAttribute("stroke-width", "2");
  node.setAttribute("stroke-linecap", "round");
  node.setAttribute("stroke-linejoin", "round");
  node.setAttribute("aria-hidden", "true");
  if (cls) node.setAttribute("class", cls);
  for (const d of paths) {
    const shape = document.createElementNS(svgNS, "path");
    shape.setAttribute("d", d);
    node.appendChild(shape);
  }
  return node;
}

// Tiny on-desktop marker shared by cards, list rows and group items:
// a 22px rounded chip with a 13px monitor glyph, tooltip + aria-label only.
export function desktopBadge(missing) {
  const label = missing ? "桌面图标已缺失，可在桌面管理中重新加回" : "已添加到飞牛桌面";
  const badge = el("span", { class: missing ? "badge-icon desktop-missing" : "badge-icon", title: label });
  badge.setAttribute("role", "img");
  badge.setAttribute("aria-label", label);
  const paths = ["M3 5h18v10H3z", "M8 19h8", "M12 15v4"];
  if (missing) paths.push("M2 2l20 20");
  badge.appendChild(svgIcon(paths, 13));
  return badge;
}

export function pinBadge() {
  const badge = el("span", { class: "badge-icon pin", title: "已置顶" });
  badge.setAttribute("role", "img");
  badge.setAttribute("aria-label", "已置顶");
  badge.appendChild(svgIcon(["M12 17v5", "M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16h14v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 1 1 0 0 0 0-2H8a1 1 0 0 0 0 2 1 1 0 0 1 1 1z"], 13));
  return badge;
}

export function debounce(fn, ms) {
  let timer = 0;
  return function debounced(...args) {
    clearTimeout(timer);
    timer = setTimeout(() => fn.apply(this, args), ms);
  };
}

export function toast(message, type) {
  const box = document.getElementById("toasts");
  if (!box) return;
  const item = el("div", { class: "toast " + (type || "info"), text: message });
  box.appendChild(item);
  requestAnimationFrame(() => item.classList.add("show"));
  setTimeout(() => {
    item.classList.remove("show");
    setTimeout(() => item.remove(), 350);
  }, 3200);
}

let menuTeardown = null;

export function closeContextMenu() {
  if (menuTeardown) menuTeardown();
}

export function contextMenu(x, y, items) {
  closeContextMenu();
  const menu = el("div", { class: "context-menu", role: "menu" });
  for (const item of items) {
    if (item.sep) {
      menu.appendChild(el("div", { class: "menu-sep" }));
      continue;
    }
    const btn = el("button", {
      class: "menu-item" + (item.danger ? " danger" : ""),
      type: "button",
      role: "menuitem",
      disabled: item.disabled,
      text: item.label,
    });
    btn.addEventListener("click", () => {
      closeContextMenu();
      if (item.action) item.action();
    });
    menu.appendChild(btn);
  }
  document.body.appendChild(menu);
  const rect = menu.getBoundingClientRect();
  menu.style.left = Math.max(8, Math.min(x, window.innerWidth - rect.width - 8)) + "px";
  menu.style.top = Math.max(8, Math.min(y, window.innerHeight - rect.height - 8)) + "px";

  const onPointerDown = (event) => {
    if (!menu.contains(event.target)) closeContextMenu();
  };
  const onKey = (event) => {
    if (event.key === "Escape") {
      event.stopPropagation();
      closeContextMenu();
    }
  };
  const teardowns = [];
  const add = (target, type, fn, capture) => {
    target.addEventListener(type, fn, capture);
    teardowns.push(() => target.removeEventListener(type, fn, capture));
  };
  menuTeardown = () => {
    menu.remove();
    for (const off of teardowns) off();
    menuTeardown = null;
  };
  setTimeout(() => {
    add(document, "pointerdown", onPointerDown, true);
    add(document, "keydown", onKey, true);
    add(document, "scroll", menuTeardown, true);
    add(window, "resize", menuTeardown);
    add(window, "blur", menuTeardown);
  }, 0);
}

export function modal(opts) {
  const overlay = el("div", { class: "overlay" });
  const box = el("div", { class: "modal" + (opts.width ? " modal-" + opts.width : ""), role: "dialog", "aria-modal": "true" });
  const head = el("div", { class: "modal-head" }, el("h3", { text: opts.title || "" }));
  const closeBtn = el("button", { class: "icon-btn", type: "button", text: "×", "aria-label": "关闭" });
  head.appendChild(closeBtn);
  box.appendChild(head);
  // The body content lives in .modal-body so head and footer stay pinned
  // while long forms scroll in the middle on small windows.
  const body = el("div", { class: "modal-body" });
  if (opts.body) body.appendChild(opts.body);
  box.appendChild(body);
  const foot = el("div", { class: "modal-foot" });
  for (const action of opts.actions || []) {
    const btn = el("button", {
      class: "btn" + (action.primary ? " primary" : "") + (action.danger ? " danger" : ""),
      type: "button",
      text: action.label,
    });
    btn.addEventListener("click", async () => {
      if (action.action) {
        const keepOpen = await action.action();
        if (keepOpen === false) return;
      }
      close();
    });
    foot.appendChild(btn);
  }
  if (foot.children.length > 0) box.appendChild(foot);
  overlay.appendChild(box);

  function close() {
    overlay.remove();
    document.removeEventListener("keydown", onKey, true);
    if (opts.onClose) opts.onClose();
  }
  const onKey = (event) => {
    if (event.key === "Escape") {
      event.stopPropagation();
      close();
    }
  };
  overlay.addEventListener("pointerdown", (event) => {
    if (event.target === overlay) close();
  });
  closeBtn.addEventListener("click", close);
  document.addEventListener("keydown", onKey, true);
  document.getElementById("overlay-root").appendChild(overlay);
  const focusTarget = box.querySelector("input, select, textarea");
  if (focusTarget) focusTarget.focus();
  return { close: close, overlay: overlay };
}

export function confirmModal(title, message, confirmLabel) {
  return new Promise((resolve) => {
    let settled = false;
    const finish = (value) => {
      if (!settled) {
        settled = true;
        resolve(value);
      }
    };
    modal({
      title: title,
      body: el("p", { class: "modal-text", text: message }),
      onClose: () => finish(false),
      actions: [
        { label: "取消", action: () => finish(false) },
        { label: confirmLabel || "确定", primary: true, danger: true, action: () => finish(true) },
      ],
    });
  });
}

export async function copyText(text) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch (err) {
  }
  try {
    const area = document.createElement("textarea");
    area.value = text;
    area.setAttribute("readonly", "");
    area.style.position = "fixed";
    area.style.opacity = "0";
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand("copy");
    area.remove();
    return ok;
  } catch (err) {
    return false;
  }
}

const tileColors = ["#2563eb", "#7c3aed", "#db2777", "#ea580c", "#16a34a", "#0891b2"];
export function letterTile(name) {
  const tile = el("div", { class: "tile" });
  const firstCodePoint = (name || "").trim().codePointAt(0);
  tile.textContent = firstCodePoint === undefined ? "?" : String.fromCodePoint(firstCodePoint).toUpperCase();
  let hash = 0;
  for (let i = 0; i < (name || "").length; i++) hash = (hash * 31 + name.charCodeAt(i)) >>> 0;
  tile.style.background = tileColors[hash % tileColors.length];
  return tile;
}
