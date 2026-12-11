# Docker 启动台 for fnOS

[中文](#中文) · [English](#english)

## 中文

Docker 启动台是飞牛 fnOS 的原生应用。它发现 NAS 上的 Docker 容器，按映射端口生成访问地址，并将常用服务添加到飞牛桌面。

### 功能

- **浏览容器**。支持平铺、分组和列表视图，按运行状态筛选，并可搜索、置顶或隐藏服务。Compose 容器按项目分组，常见依赖容器可在「全部」中查看。使用 host 网络的容器若无法识别端口，可在「编辑配置」中填写。
- **配置访问地址**。默认使用局域网 IP 或域名与识别到的端口。每个服务可以单独设置协议、端口、子路径或完整 URL。端口留空时使用识别结果。修改全局地址后，沿用全局配置的桌面快捷方式会更新跳转目标。
- **管理桌面快捷方式**。右键添加容器服务后，安装会在后台进行，服务图标显示进度。点击顶栏「+」可添加自定义链接。在「桌面管理」中可对账、编辑、同步、移除或重新加回缺失的快捷方式。
- **设置图标**。容器图标可使用网站 favicon、dashboard-icons 图标库、上传图片或名称首字。自定义链接可上传图片或使用名称首字，支持中文。
- **显示与帮助**。支持移动端布局和亮色、暗色、跟随系统三种主题。使用指南和常见问题位于「设置 → 关于与帮助」。

### 安装

安装包声明最低系统版本为 fnOS 0.9.0。要发现容器，请启动飞牛的 Docker 服务。

1. 从 [GitHub Releases](https://github.com/charce526/fnos-docker-launchpad/releases) 按 NAS 架构下载安装包。x86_64 使用 `fnos-docker-launchpad-1.0.0-x86.fpk`，ARM64 使用 `fnos-docker-launchpad-1.0.0-arm.fpk`。
2. 在飞牛应用中心选择「手动安装」，选中下载的 `.fpk`。
3. 从飞牛桌面打开「Docker 启动台」。

### 卸载与数据清理

| 卸载选项 | 数据处理 |
| --- | --- |
| 只移除桌面快捷方式，保留启动台配置（默认） | 移除飞牛桌面快捷方式、对应记录和跳转目标。保留全局设置和容器配置。 |
| 保留桌面快捷方式和启动台配置 | 保留已有配置和快捷方式。卸载后，保留的快捷方式可能无法打开。 |
| 移除桌面快捷方式并重置启动台 | 同时清除全局设置、隐藏与置顶状态、子路径、自定义链接和图标数据。 |

主应用卸载后，所选清理在后台完成。重装前请等待清理结束。清理结果记录在应用运行目录的 `info.log` 中。

卸载不会删除 Docker 容器、镜像或卷。主题和视图样式由浏览器保存。

### 权限与网络

应用以 Root 权限运行，通过 Docker Socket（默认 `/var/run/docker.sock`）读取容器列表，并通过飞牛应用中心管理 `fdl.*` 快捷方式。Web 界面通过飞牛网关访问，无需单独开放监听端口。设置中可以关闭公网图标库匹配。

### 从源码构建

需要 Go 1.27.4 或更高版本，以及 Python 3.10 或更高版本。

```sh
go test ./...
python scripts/build-fpk.py --arch x86
python scripts/build-fpk.py --arch arm
python scripts/verify-fpk.py --fpk fnos-docker-launchpad-1.0.0-x86.fpk
python scripts/verify-fpk.py --fpk fnos-docker-launchpad-1.0.0-arm.fpk
```

### 致谢

- 飞牛桌面快捷方式与 CGI 跳转参考 [QLink2Desktop](https://github.com/MisiteQ/QLink2Desktop)。
- 容器标签发现参考 [WatchCow](https://github.com/tf4fun/watchcow)。
- 服务图标来自 [dashboard-icons](https://github.com/homarr-labs/dashboard-icons)。
- 中文首字图标由 [Noto Sans SC](https://github.com/google/fonts/tree/main/ofl/notosanssc) 生成，字形数据随包提供，遵循 [SIL Open Font License](internal/icons/fonts/OFL-NotoSansSC.txt)。

## English

Docker Launchpad is a native fnOS app that discovers Docker containers, builds service URLs from published ports, and adds shortcuts to the fnOS desktop. It supports grid, group, and list views, custom URLs, icon uploads, and light and dark themes.

### Install

Download the `x86` or `arm` package for your NAS from [GitHub Releases](https://github.com/charce526/fnos-docker-launchpad/releases). In fnOS App Center, select **Manual Install** and choose the `.fpk` file. Start Docker on fnOS to discover containers.

### Uninstall

The uninstall wizard can keep shortcuts and configuration, remove desktop shortcuts while keeping configuration, or remove shortcuts and reset the app. The selected cleanup runs in the background after fnOS removes the main app. Wait for it to finish before reinstalling. Reset clears saved app settings, service overrides, custom links, and icons. Docker containers, images, and volumes are preserved. The browser stores appearance and view preferences.

### Build and license

See [Build from source](#从源码构建) for build and verification commands. The application uses the [MIT License](LICENSE). The embedded Han glyphs are provided under the [SIL Open Font License](internal/icons/fonts/OFL-NotoSansSC.txt).
