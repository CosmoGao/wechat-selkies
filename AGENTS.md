# WeChat Selkies 维护指南

本项目基于 Selkies 官方 `main-ubuntu26.04` 镜像（上游源自 `nickrunning/wechat-selkies`，MIT 许可），支持 AMD64 和 ARM64。桌面使用 Selkies 内置的 X11 窗口管理器，内置 Go 1.24 零依赖飞书 OAuth 2.0 鉴权反代网关（默认关闭，保持原版 Basic Auth 向后兼容）。外部 AI Agent 通过 `/api/pelorus/` 调用内置 Pelorus（支持独立的 `PELORUS_API_TOKEN` Bearer Token 或 HTTP Basic 认证），`/pelorus/` 是浏览器中的 Agent 界面。

## 代码入口

| 修改内容 | 从哪里开始 |
| --- | --- |
| 镜像与依赖 | `Dockerfile` 采用多阶段构建：先用 `golang:1.24-alpine` 交叉编译静态网关二进制 `/usr/local/bin/wechat-auth-gateway`，再基于 `ghcr.io/selkies-project/selkies/base:main-ubuntu26.04` 按架构安装微信并默认内置 PCManFM 文件管理器，收敛为单一标准镜像。`root/` 中的内容会复制到镜像根目录，只放容器运行所需文件。 |
| 飞书鉴权网关 | `auth-gateway/` 使用 Go 1.24 标准库（零第三方依赖）实现飞书 OAuth 2.0 + PKCE S256 鉴权、强制白名单 Fail-Closed 校验、`/api/pelorus/*` Token 作用域隔离、HTTP/HTTPS 双监听与 WebSocket 透传，附完整 `-race` 单元测试。 |
| 容器启动与 s6 服务 | `root/wechat-container-start` 处理身份、卷权限和旧配置迁移，生成初始菜单；开启 `FEISHU_AUTH_ENABLED=true` 时还会生成每启动随机内部 Basic Auth 密钥并执行 `wechat-auth-gateway --check-config`（Fail-Closed）。`root/etc/service/selkies/run` 在飞书模式下强制 Selkies 仅监听 `127.0.0.1:18080` 并启用内部 Basic Auth；`root/etc/service/auth-gateway/run` 在未启用飞书模式时自动下线不驻留。入口保持在 `/scripts` 之外，兼容已有脚本挂载。 |
| 桌面自启动 | 窗口管理器通过 `root/defaults/autostart` 调用 `root/scripts/start.sh`。应用和定时任务在后台运行。`root/scripts/window_switcher.py` 已停用，保留文件。 |
| 微信自动登录 | `root/scripts/wechat/wechat-start.sh` 将本次启动的微信 PID 传给 `root/scripts/wechat/wechat-auto-login.py`。修改 AT-SPI 点击逻辑时，保留对目标进程和登录窗口的校验。 |
| 右键菜单 | 编辑 Openbox 格式的 `root/defaults/menu.xml`。`root/scripts/refresh-menu.sh` 合并桌面的 `.desktop` 快捷方式，仅在内容变化时写入 `/config/.config/openbox/menu.xml`。 |
| 上游检测与 CI 发布 | `.github/workflows/detect-upstream.yml` 与 `.github/scripts/detect-upstream.sh` 定时检测官方 WeChat `.deb` 更新；`.github/workflows/docker.yml` 统一构建并推送单一多架构标准镜像至 GHCR（`ghcr.io/cosmogao/wechat-selkies`，`linux/amd64,linux/arm64`）：PR 仅执行门禁与校验不推送，`master` 过测试后推 `latest` + `<short-sha>`，`v*` 推语义版本（及稳定版 `latest`）。发布前必须通过单测、AMD64 卷迁移测试与鉴权冒烟测试。 |

## 配置与迁移

- 仓库的 `config/` 是用户挂载到 `/config` 的运行数据。改菜单或启动配置时编辑 `root/` 下的源码，迁移测试与冒烟测试一律使用临时卷。
- 升级沿用原容器的 `PUID` 和 `PGID`。省略时，仓库 Compose 的默认值为 `1000:100`，直接以 root 启动镜像的默认值为 `911:911`。同一卷可有多种属主，禁止从数据目录推断身份或递归修改卷内属主。
- **默认 Basic Auth 模式**（`FEISHU_AUTH_ENABLED=false`）：在 `.env` 中设置 `PASSWORD`。文件密码沿用 Selkies 原生的 `SELKIES_BASIC_AUTH_PASSWORD_FILE`，旧 LinuxServer 部署兼容 `FILE__PASSWORD`。
- **飞书 OAuth 2.0 模式**（`FEISHU_AUTH_ENABLED=true`）：必须提供 `FEISHU_APP_ID`、`FEISHU_APP_SECRET`（或 `_FILE`）及至少一项白名单（`FEISHU_ALLOWED_OPEN_IDS` / `FEISHU_ALLOWED_UNION_IDS` / `FEISHU_ALLOWED_EMAILS`，禁止 `*`）；`PASSWORD` 变为可选（仅在显式启用 `FEISHU_ALLOW_PASSWORD_FALLBACK=true` 时必填）；建议为 AI Agent 配置独立的 `PELORUS_API_TOKEN`（仅限 `/api/pelorus/*`）。
- 严禁提交真实 `PASSWORD`、飞书 App Secret、Session Secret、Pelorus Token、微信登录态或 `/config` 运行数据。
- 修改用户可见配置时，核对 `Dockerfile` 的镜像默认值和 `docker-compose.yml` 的部署默认值，两者可以不同。例如微信自动登录在镜像中默认开启，仓库 Compose 默认关闭。按需同步 `.env.example`、[中文 README](README.md) 和 [英文 README](README_en.md)。

## 本地验证

```bash
# 1. 检查 Compose 配置
docker compose config -q

# 2. 运行上游 WeChat 检测脚本单测
python3 -m unittest discover -s .github/tests -v

# 3. 运行飞书鉴权网关 Go 单元测试（含竞态检测）
cd auth-gateway && go test -race -v ./... && cd ..

# 4. 检查关键 Shell 脚本语法
bash -n \
  root/wechat-container-start \
  root/etc/service/selkies/run \
  root/etc/service/auth-gateway/run \
  root/scripts/start.sh \
  root/scripts/refresh-menu.sh \
  .github/scripts/detect-upstream.sh \
  .github/tests/test-volume-migration.sh \
  .github/tests/test-auth-gateway-smoke.sh

# 5. 修改镜像、启动、卷迁移或鉴权逻辑后，构建本地镜像并用临时卷执行容器级测试
docker compose build wechat-selkies
bash .github/tests/test-volume-migration.sh ghcr.io/cosmogao/wechat-selkies:latest
bash .github/tests/test-auth-gateway-smoke.sh ghcr.io/cosmogao/wechat-selkies:latest
```

首次启动桌面前，复制 `.env.example` 为 `.env` 并设置 `PASSWORD`（或配置飞书 OAuth 2.0 环境变量与白名单），然后运行 `docker compose up -d --build`。已有部署保留原 `.env` 和挂载路径，升级与回滚步骤见 [README](README.md#从旧版升级或回滚)。
