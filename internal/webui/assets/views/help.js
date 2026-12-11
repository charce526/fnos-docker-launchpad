// Help and about panels in Settings.

import { el } from "../ui.js";

const REPO_URL = "https://github.com/charce526/fnos-docker-launchpad";

function guideStep(num, title, desc) {
  return el("div", { class: "guide-step" },
    el("span", { class: "guide-num", text: String(num) }),
    el("div", { class: "guide-content" },
      el("div", { class: "guide-title", text: title }),
      el("p", { class: "guide-desc", text: desc })));
}

function faqItem(question, answer, open) {
  const details = el("details", { class: "faq-item" },
    el("summary", { class: "faq-q", text: question }),
    el("div", { class: "faq-a", text: answer }));
  if (open) details.setAttribute("open", "");
  return details;
}

function metaRow(label, valueNode) {
  return el("div", { class: "about-row" },
    el("span", { class: "about-label", text: label }),
    el("span", { class: "about-val" }, valueNode));
}

export function buildGuidePanel() {
  return el("div", { class: "guide-list" },
    guideStep(1, "确认访问地址",
      "在「设置 → 访问地址」中确认局域网 IP（支持自动探测多网卡）或域名。未单独配置的服务会沿用全局地址，所有修改实时自动保存。"),
    guideStep(2, "管理与打开服务",
      "在「启动台」点击卡片即可访问；右键卡片或点击右上角 ⋯ 可添加到飞牛桌面、进入「编辑配置」（修改端口、子路径与图标），以及置顶或隐藏。顶部支持平铺 / 分组 / 列表视图及运行状态筛选。"),
    guideStep(3, "维护桌面图标与外部链接",
      "点击顶栏「+」可将路由器、PVE 等外部链接添加到飞牛桌面。在「桌面管理」点击「全部对账」检查快捷方式状态，图标缺失时可点击「重新加回桌面」。"));
}

export function buildFaqPanel() {
  return el("div", { class: "faq-list" },
    faqItem("通过 HTTPS 访问飞牛时，打开 HTTP 服务失败或被自动跳转到 HTTPS？",
      "如果全局域名与飞牛管理面板域名相同，浏览器会因 HSTS 策略强制把同域名的 HTTP 请求升级为 HTTPS。建议在「设置 → 访问地址」改用局域网 IP，或为该服务单独选择 HTTPS 协议。", true),
    faqItem("修改了 IP 或域名后，已添加到桌面的图标需要重新添加吗？",
      "不需要。桌面快捷方式通过动态跳转读取最新地址，修改 IP、域名或端口后会立即生效。只有在修改了显示名称、图标或可见范围时，才需要执行「编辑桌面图标」。"),
    faqItem("使用 host 网络的容器（如 Home Assistant、Jellyfin）未识别到端口？",
      "host 网络模式不会向 Docker 暴露端口映射信息。点击该服务卡片，或右键选择「编辑配置」，手动填入服务端口并保存即可。"),
    faqItem("为什么部分服务显示名称首字，或抓取的图标不准确？",
      "应用会优先获取容器站点自身的 favicon，其次按应用名匹配开源图标库，均未命中时生成名称首字图标。在「编辑配置」中可以上传图片、重抓或恢复默认图标。自定义链接可以上传图片或使用名称首字。"),
    faqItem("从飞牛桌面直接删掉了快捷图标，如何恢复或清理记录？",
      "切换到「桌面管理」并点击「全部对账」，被删除的条目会标记为「桌面已缺失」。点击「重新加回桌面」可一键恢复，不再需要时点击「移除」即可。"),
    faqItem("怎样卸载后重新开始配置？",
      "在卸载向导中选择「移除桌面快捷方式并重置启动台」。这样会清除以前保存的隐藏、置顶、子路径、自定义链接、全局设置和图标数据。只移除桌面快捷方式时，容器配置仍会在重装后恢复。"));
}

export function buildAboutPanel(version, dockerSocket) {
  const repoLink = el("a", {
    class: "about-link",
    href: REPO_URL,
    target: "_blank",
    rel: "noopener noreferrer",
    text: "github.com/charce526/fnos-docker-launchpad ↗",
  });

  const hero = el("div", { class: "about-hero" },
    el("div", { class: "about-head" },
      el("span", { class: "about-name", text: "Docker 启动台" }),
      el("span", { class: "badge accent", text: "v" + version })),
    el("p", { class: "about-tagline", text: "面向飞牛 fnOS 的 Docker 服务导航与桌面快捷方式管理工具" }));

  const meta = el("div", { class: "about-meta" },
    metaRow("开发者", "charce526"),
    metaRow("项目仓库", repoLink),
    metaRow("开源协议", "MIT License"),
    metaRow("应用包名", "fnos-docker-launchpad"));
  if (dockerSocket !== undefined) {
    meta.appendChild(metaRow("Docker Socket",
      el("code", { class: "settings-code", text: dockerSocket || "（未配置）" })));
  }

  const note = el("div", { class: "about-note" },
    el("div", { class: "about-note-title", text: "权限说明" }),
    el("p", {
      class: "about-note-text",
      text: "本应用以 Root 权限运行，仅用于读取本机 Docker Socket 容器列表，以及调用系统 appcenter-cli 管理 fdl.* 桌面快捷方式，不会修改容器配置，也不会收集或上传任何用户数据。",
    }));

  return el("div", { class: "about-panel" }, hero, meta, note);
}

// buildHelpTabs builds the about, guide and FAQ tabs.
export function buildHelpTabs(options) {
  const opts = options || {};
  const version = opts.version ? String(opts.version) : "1.0.0";
  const panels = {
    about: buildAboutPanel(version, opts.dockerSocket),
    guide: buildGuidePanel(),
    faq: buildFaqPanel(),
  };

  const tabBar = el("div", { class: "seg help-tabs", role: "tablist" });
  const content = el("div", { class: "help-panel-host" });
  const tabs = [
    ["about", "关于应用"],
    ["guide", "使用指南"],
    ["faq", "常见问题"],
  ];

  let activeKey = opts.initialTab && panels[opts.initialTab] ? opts.initialTab : "about";
  const buttons = new Map();

  function selectTab(key) {
    activeKey = key;
    for (const [k, btn] of buttons) {
      const on = k === key;
      btn.classList.toggle("active", on);
      btn.setAttribute("aria-selected", on ? "true" : "false");
    }
    content.replaceChildren(panels[key]);
  }

  for (const [key, label] of tabs) {
    const btn = el("button", {
      type: "button",
      role: "tab",
      text: label,
      "aria-selected": key === activeKey ? "true" : "false",
    });
    btn.addEventListener("click", () => selectTab(key));
    buttons.set(key, btn);
    tabBar.appendChild(btn);
  }
  selectTab(activeKey);

  return el("div", { class: "help-body" }, tabBar, content);
}

