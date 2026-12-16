# WeChat Selkies

[![GitHub Stars](https://img.shields.io/github/stars/CosmoGao/wechat-selkies?style=flat-square&logo=github&color=yellow)](https://github.com/CosmoGao/wechat-selkies/stargazers)
[![GitHub Forks](https://img.shields.io/github/forks/CosmoGao/wechat-selkies?style=flat-square&logo=github&color=blue)](https://github.com/CosmoGao/wechat-selkies/network/members)
[![GitHub Issues](https://img.shields.io/github/issues/CosmoGao/wechat-selkies?style=flat-square&logo=github&color=red)](https://github.com/CosmoGao/wechat-selkies/issues)
[![GitHub License](https://img.shields.io/github/license/CosmoGao/wechat-selkies?style=flat-square&color=green)](https://github.com/CosmoGao/wechat-selkies/blob/master/LICENSE)
[![GitHub Workflow Status](https://img.shields.io/github/actions/workflow/status/CosmoGao/wechat-selkies/docker.yml?style=flat-square&logo=github-actions&label=build)](https://github.com/CosmoGao/wechat-selkies/actions)
[![GitHub Last Commit](https://img.shields.io/github/last-commit/CosmoGao/wechat-selkies?style=flat-square&logo=github&color=purple)](https://github.com/CosmoGao/wechat-selkies/commits)

中文 | [English](README_en.md)

基于 Docker 的微信 Linux 客户端（单一标准镜像，内置 PCManFM 文件管理器与可选飞书 OAuth 2.0 鉴权网关），使用 Selkies WebRTC 技术提供浏览器访问支持，镜像统一托管于 GitHub Container Registry（`ghcr.io/cosmogao/wechat-selkies`）。同时支持 AI Agent 通过 Pelorus API 操作微信，并提供可安装的 [Agent Skill](#ai-agent-通过-api-操作微信)。

> 本仓库基于上游开源项目 [nickrunning/wechat-selkies](https://github.com/nickrunning/wechat-selkies)（MIT 许可）Fork 定制改造，移除 QQ 并收敛为单一标准镜像，新增内置飞书 OAuth 2.0 鉴权网关并统一通过 GHCR 发布多架构镜像。感谢上游作者及社区贡献者。

## 项目简介

本项目将官方微信 Linux 客户端、PCManFM 文件管理器与轻量级 Go 鉴权反代网关封装在单一标准 Docker 镜像中，通过 Selkies WebRTC 技术实现在浏览器中直接使用微信，无需在本地安装微信客户端。适用于服务器部署、远程办公、个人私有化微信桌面与 AI Agent 自动化等场景。

## 升级注意事项

从旧版切换到新版 `latest` 前，请先备份 `/config`，并保留原 Compose 中的 `PUID` 和 `PGID`。微信更新后可能需要重新扫码或在手机上确认。[升级与回滚步骤](#从旧版升级或回滚)

> 仓库内置了上游微信版本自动检测机制：GitHub Actions 会定时检查官方 `.deb` 包版本，检测到变化后自动更新 `versions/upstream.env` 并触发多架构镜像构建与验证。

## 功能特性

- 🌐 **浏览器访问**：通过 Web 浏览器直接使用微信，无需本地安装
- 🔐 **内置飞书 OAuth 2.0 鉴权登录（可选）**：启用后支持飞书 OAuth 2.0 + PKCE S256 登录、强制白名单门禁（Fail-Closed）、应急密码兜底开关（默认关闭）与内部回环隔离；未启用时 100% 兼容原版 HTTP Basic 认证
- 🤖 **AI Agent API 支持**：内置 Pelorus `/api/pelorus/` 接口，支持作用域隔离的独立 `PELORUS_API_TOKEN`（Bearer Token）及兼容 HTTP Basic 认证
- 🐳 **Docker 化单一标准镜像**：统一托管于 GHCR（`ghcr.io/cosmogao/wechat-selkies`），不再区分变体
- 🔒 **数据持久化**：支持配置和聊天记录持久化存储，严格保持既有 `PUID`/`PGID` 卷迁移兼容
- 🎨 **中文支持**：完整的中文字体和本地化支持，支持本地中文输入法
- 📁 **文件传输**：在浏览器侧栏的“文件”面板上传和下载文件，默认目录为容器内的 `/config/Desktop`
- 🖥️ **AMD64 和 ARM64 架构支持**：兼容主流 x86_64 与 ARM64 平台
- 🔧 **硬件加速**：可选的 GPU 硬件加速支持
- ⏰ **自动启动与定时重启**：支持配置自动启动微信客户端、自动点击登录按钮及凌晨定时重启
- 📋 **桌面快捷方式集成**：自动将 `~/Desktop/` 下的 `.desktop` 快捷方式添加到右键菜单，也可选择 **Reload Menu** 手动刷新
- 📂 **文件管理器**：内置 PCManFM 轻量文件管理器，右键菜单即可启动，方便管理容器内文件

## 截图展示

![微信截图](./docs/images/wechat-selkies-1.jpg)

## 快速开始

### 环境要求

- Docker
- Docker Compose
- 支持 WebRTC 的现代浏览器（Chrome、Firefox、Safari 等）

### 快速部署（默认 Basic Auth 模式）

创建 `.env` 文件并设置非空的 `PASSWORD`，可通过 `CUSTOM_USER` 指定用户名（默认 `abc`）。如需使用飞书扫码/授权登录，请参阅 [飞书 OAuth 2.0 鉴权登录](#飞书-oauth-20-鉴权登录)。

1. **直接拉取 GHCR 镜像运行**

   ```bash
   docker run -it --env-file .env -p 3001:3001 -v ./config:/config ghcr.io/cosmogao/wechat-selkies:latest
   ```

2. **访问微信**

   在浏览器中访问：`https://localhost:3001` 或 `https://<服务器IP>:3001`

   > **注意：** `3000` 端口用于 HTTP 访问，`3001` 端口用于 HTTPS 访问，生产环境建议通过 HTTPS 或反向代理 TLS 访问。

### Docker Compose 部署

以下示例用于首次部署。升级时请沿用原 Compose 文件和 `.env`。[升级与回滚步骤](#从旧版升级或回滚)

1. **创建项目目录并进入**

   ```bash
   mkdir wechat-selkies
   cd wechat-selkies
   ```

2. **创建 `docker-compose.yml` 文件**

   ```yaml
   services:
     wechat-selkies:
       image: ghcr.io/cosmogao/wechat-selkies:latest
       container_name: wechat-selkies
       hostname: ${WECHAT_HOSTNAME:-}
       volumes:
         - ./config:/config
       ports:
         - "${HTTP_PORT:-3000}:3000"
         - "${HTTPS_PORT:-3001}:3001"
       restart: unless-stopped
       environment:
         - PUID=${PUID:-1000}
         - PGID=${PGID:-100}
         - CUSTOM_USER=${CUSTOM_USER:-abc}
         - PASSWORD=${PASSWORD:-}
         - ENABLE_WECHAT_AUTO_LOGIN=${ENABLE_WECHAT_AUTO_LOGIN:-false}
       shm_size: "${SHM_SIZE:-1gb}"
   ```

   如需开启飞书 OAuth 2.0 登录或更多自定义变量，建议直接使用本仓库完整的 [docker-compose.yml](docker-compose.yml) 与 [.env.example](.env.example)。

3. **在 `.env` 中设置访问密码**

   ```dotenv
   PASSWORD=replace-with-your-password
   ```

4. **启动服务**

   ```bash
   docker compose up -d
   ```

### 源码部署

1. **克隆项目**

   ```bash
   git clone https://github.com/CosmoGao/wechat-selkies.git
   cd wechat-selkies
   ```

2. **复制配置，编辑 `.env`（设置 `PASSWORD` 或配置飞书 OAuth 2.0），然后构建并启动**

   ```bash
   cp .env.example .env
   # 先编辑 .env 并设置密码或飞书鉴权配置，再执行下一条命令。
   docker compose up -d --build
   ```

3. **访问微信**

   在浏览器中访问：`https://localhost:3001` 或 `https://<服务器IP>:3001`

---

## 飞书 OAuth 2.0 鉴权登录

默认情况下 `FEISHU_AUTH_ENABLED=false`，容器直接沿用原版 Selkies HTTP Basic 认证，保持 100% 向后兼容。

启用 `FEISHU_AUTH_ENABLED=true` 后，容器会启动内置的零依赖 Go 鉴权网关（`wechat-auth-gateway`）接管对外 `3000`/`3001` 端口，并将 Selkies 隔离在容器回环地址 `127.0.0.1:18080`（默认）且叠加每启动随机 256-bit 内部 Basic Auth 密钥，外部无法绕过网关直接访问桌面或 API。`/api/health` 保持免鉴权以兼容容器健康检查。

### 1. 飞书开放平台应用创建与重定向 URL 配置

1. 登录 [飞书开放平台](https://open.feishu.cn/app)（国际版 Lark 请将 `FEISHU_OAUTH_BASE_URL` / `FEISHU_API_BASE_URL` 分别调整为 `https://accounts.larksuite.com` 与 `https://open.larksuite.com`），创建一个**企业自建应用**。
2. 在**凭证与基础信息**页面记录 **App ID**（`cli_...`）和 **App Secret**。
3. 在**应用能力**中启用**网页应用**。
4. 在**安全设置 → 重定向 URL** 中添加精确的回调地址（须与实际浏览器访问地址完全一致）：
   - 通过反向代理公网/内网域名访问（推荐）：`https://wechat.example.com/auth/feishu/callback`
   - 若设置了 `SUBFOLDER=/wechat`（或 `SELKIES_SUBFOLDER=/wechat`）：`https://wechat.example.com/wechat/auth/feishu/callback`
   - 仅本机直连测试：`https://localhost:3001/auth/feishu/callback`
5. 在**权限管理**中确认用户身份信息相关权限：
   - 仅使用 `FEISHU_ALLOWED_OPEN_IDS` 或 `FEISHU_ALLOWED_UNION_IDS` 时，OAuth 基础授权即可返回 `open_id` 与 `union_id`。
   - 若使用 `FEISHU_ALLOWED_EMAILS` 按邮箱匹配，需为应用开通读取用户邮箱的权限（如 `contact:user.email:readonly`），并在需要时通过 `FEISHU_OAUTH_SCOPE` 显式追加所需 scope。
6. 创建版本并**发布应用**（至少对你自己可见），否则 OAuth 授权页面无法正常放行。

### 2. 配置 `.env`（强制白名单与 Fail-Closed）

将 `.env.example` 复制为 `.env` 后，参考以下最小可用配置：

```dotenv
FEISHU_AUTH_ENABLED=true
FEISHU_APP_ID=cli_your_app_id
FEISHU_APP_SECRET=your_app_secret

# 强制白名单（三选一或组合配置，逗号分隔；严禁使用 '*'，全部留空时容器会立即报错退出）
FEISHU_ALLOWED_OPEN_IDS=ou_your_open_id
# FEISHU_ALLOWED_UNION_IDS=on_your_union_id
# FEISHU_ALLOWED_EMAILS=you@example.com

# 飞书模式下 PASSWORD 默认可留空（仅在开启应急密码回退或使用 Basic Auth 调用 Pelorus 时需要）
PASSWORD=
FEISHU_ALLOW_PASSWORD_FALLBACK=false

# 建议为 AI Agent 配置独立 Bearer Token（仅限 /api/pelorus/*）
PELORUS_API_TOKEN=replace-with-random-pelorus-token

# 反向代理场景推荐显式指定公网基础地址或完整回调地址
PUBLIC_BASE_URL=https://wechat.example.com
# FEISHU_REDIRECT_URI=https://wechat.example.com/auth/feishu/callback
SELKIES_ALLOWED_ORIGINS=https://wechat.example.com
```

> **安全红线（Fail-Closed）**：
> - 启用 `FEISHU_AUTH_ENABLED=true` 时，**必须至少配置一项白名单**（`FEISHU_ALLOWED_OPEN_IDS`、`FEISHU_ALLOWED_UNION_IDS` 或 `FEISHU_ALLOWED_EMAILS`），且禁止任何包含 `*` 的通配符。未配置白名单、缺少 App ID/Secret 或配置冲突时，启动前预检（`wechat-auth-gateway --check-config`）会直接以非零状态退出，防止同飞书租户内的其他成员进入你的个人微信桌面。
> - 如需通过 Docker Secrets 传入敏感信息，可使用 `FEISHU_APP_SECRET_FILE`、`FEISHU_SESSION_SECRET_FILE`、`PELORUS_API_TOKEN_FILE` 替代明文环境变量。

### 3. 应急密码登录开关（默认关闭）

- `FEISHU_ALLOW_PASSWORD_FALLBACK` 默认为 `false`：
  - 登录页 `/auth/login` 仅展示**使用飞书登录**按钮，不渲染密码表单；
  - 直接请求 `POST /auth/password` 会返回 `403 Forbidden`。
- 仅在飞书服务不可用等应急场景下，可将 `FEISHU_ALLOW_PASSWORD_FALLBACK=true` 并同时提供非空 `PASSWORD`（或 `SELKIES_BASIC_AUTH_PASSWORD_FILE` / `FILE__PASSWORD`）。开启后未提供有效密码会触发启动 Fail-Closed 报错；密码登录接口内置同源校验与每 IP 频率限制。
- 浏览器会话默认有效期为 `12h`（可通过 `FEISHU_SESSION_TTL` 调整），访问 `/auth/logout` 可主动登出。若希望容器重启后保留已有登录态，可显式设置 `FEISHU_SESSION_SECRET`（或 `FEISHU_SESSION_SECRET_FILE`）；留空时每次启动自动生成随机 32 字节密钥。

### 4. 反向代理配置要点

将容器部署在 Nginx / Caddy / Traefik / SWAG 等反向代理后方时，请注意以下三项配置：

1. **回调地址**：推荐设置 `PUBLIC_BASE_URL=https://wechat.example.com`（网关自动拼接 `<PUBLIC_BASE_URL><SUBFOLDER>/auth/feishu/callback`），或直接用 `FEISHU_REDIRECT_URI` 指定完整回调 URL（优先级最高），并确保与飞书开放平台后台登记的重定向 URL 一字不差。
2. **WebSocket 与转发头**：反代必须透传 `Upgrade`、`Connection` 头以支持 Selkies WebRTC 信令 WebSocket，并传递 `Host`、`X-Forwarded-Proto`、`X-Forwarded-Host`。
3. **Origin 同源校验**：如果飞书登录成功但浏览器无法连接桌面、容器日志出现 `disallowed Origin`，请在 `.env` 中设置 `SELKIES_ALLOWED_ORIGINS=https://wechat.example.com`（精确匹配浏览器地址栏的协议、域名和非默认端口，多个来源用逗号分隔），然后重建容器。

---

## AI Agent 通过 API 操作微信

先在浏览器桌面登录微信。你的 AI Agent 可以通过内置 Pelorus API 打开指定会话、读取界面上可见的消息，或按你的指示发送消息。API 默认开启，地址是桌面网址后加 `/api/pelorus/`，无需在容器中配置模型密钥。

### 安装微信操作技能

在运行 Agent 的电脑上，进入你希望使用技能的项目目录。使用 Node.js 22.20 或更高版本运行以下命令，按提示选择 Codex、Claude Code 或其他受支持的 Agent：

```bash
npx skills add CosmoGao/wechat-selkies --skill wechat-selkies
```

默认只安装到当前项目。要在多个项目中使用，可在命令末尾加 `-g`。没有 Node.js 时，也可将 [SKILL.md](skills/wechat-selkies/SKILL.md) 直接交给能调用 HTTP 的 Agent 阅读。[安装工具说明](https://github.com/vercel-labs/skills#install-a-skill)

### 调用鉴权示例

- **飞书 OAuth 2.0 模式（推荐独立 `PELORUS_API_TOKEN`）**

  在 `.env` 中配置高强度随机 `PELORUS_API_TOKEN`（或 `PELORUS_API_TOKEN_FILE`），调用 `/api/pelorus/*` 时携带 `Authorization: Bearer` 头。该 Token 的权限**严格限定于 `/api/pelorus/*`**，无法访问 `/api/status` 或桌面 Web 界面：

  ```bash
  curl -kfsS -H "Authorization: Bearer ${PELORUS_API_TOKEN}" https://localhost:3001/api/pelorus/desktop
  ```

- **默认 Basic Auth 模式（或飞书模式下同时配置了 `PASSWORD`）**

  下面的命令会提示输入 Web 密码并列出桌面窗口。用户名默认是 `abc`，`-k` 仅用于本机自签名证书：

  ```bash
  curl -kfsS -u abc https://localhost:3001/api/pelorus/desktop
  ```

配置完成后，可以试着对 Agent 说：“使用 wechat-selkies 技能打开文件传输助手，读出最新一条可见消息。”

`/pelorus/` 是可选的网页助手。只有想直接在这个页面给助手下指令时，才需要在页面中配置模型。

---

## 从旧版升级或回滚

1. **记录并备份。** 保留原 Compose 文件、`.env` 和镜像版本或摘要。如果旧配置没有写 `PUID`、`PGID`，可在停机前运行 `docker exec wechat-selkies id abc` 查看旧 LinuxServer 容器的实际身份。停止容器后备份完整的 `/config`，备份应保留数字属主和权限。
2. **沿用原配置。** 新容器继续挂载同一份 `/config`，保留原容器的 UID/GID。仓库提供的 Compose 默认使用 `1000:100`，直接 `docker run` 默认使用 `911:911`。如果切换了部署方式，请显式填写旧值。
3. **验证与回滚。** 重建后打开微信，检查原账号和聊天记录。若数据看似为空或提示权限不足，先核对挂载路径，再检查当前账号目录的属主和 NAS ACL。旧账号可以只读归档，无需递归修改整个卷的权限。如需回滚，停掉新版，恢复备份和原部署配置，用记录的镜像版本或摘要启动。

以下三项只涉及定制部署：

- **反向代理**。如果 SWAG 已将整个站点转发到 `https://wechat-selkies:3001` 并启用 WebSocket，可以沿用这条转发规则。若以前单独转发到 `CUSTOM_WS_PORT`，请改为与网页相同的上游地址和端口。`CUSTOM_PORT` 和 `CUSTOM_HTTPS_PORT` 仍可指定容器的 Web 端口。若日志出现 `disallowed Origin`，请配置 `SELKIES_ALLOWED_ORIGINS`。
- **桌面限制**。如果启用了 LinuxServer 的 `HARDEN_DESKTOP`、`HARDEN_OPENBOX`、`DISABLE_SUDO` 等开关，新容器会提示并退出。先确认新版部署满足原有访问限制，再从 Compose 中移除相应开关。
- **自定义脚本**。如果用宿主机目录覆盖了容器的 `/scripts`，请把新版脚本同步到该目录。

---

## 配置说明

### 环境变量配置

若需在精简 Compose 示例中使用更多 `.env` 变量，请将相应项加入服务的 `environment`。完整列表可参考仓库的 [docker-compose.yml](docker-compose.yml) 与 [.env.example](.env.example)。

#### 基础与桌面变量

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `TITLE` | `WeChat-Selkies` | Web UI 标题 |
| `PUID` | Compose 为 `1000`，`docker run` 为 `911` | 桌面会话的用户 ID |
| `PGID` | Compose 为 `100`，`docker run` 为 `911` | 桌面会话的组 ID |
| `TZ` | `Asia/Shanghai` | 时区设置 |
| `LC_ALL` | `zh_CN.UTF-8` | 语言环境 |
| `SUBFOLDER` / `SELKIES_SUBFOLDER` | `/` | 子路径前缀（如 `/wechat`） |
| `CUSTOM_USER` | `abc` | Web UI 用户名（Basic Auth 与应急密码登录） |
| `PASSWORD` | - | 访问密码（默认模式必填；飞书模式下仅在开启应急密码回退时必填） |
| `SELKIES_ALLOWED_ORIGINS` | - | 反向代理场景下允许连接桌面的浏览器来源列表（逗号分隔） |
| `SELKIES_PELORUS` | `true` | 是否启用内置 Pelorus 桌面控制 API |
| `AUTO_START_WECHAT` | `true` | 是否自动启动微信客户端 |
| `ENABLE_WECHAT_NIGHTLY_RESTART` | `false` | 是否启用凌晨定时停止与自动重启微信 |
| `WECHAT_NIGHTLY_STOP_TIME` | `23:30` | 每日自动关闭微信的时刻（HH:MM 格式） |
| `WECHAT_NIGHTLY_START_TIME` | `01:30` | 每日自动重新启动微信的时刻（HH:MM 格式） |
| `ENABLE_WECHAT_AUTO_LOGIN` | Compose 为 `false`，`docker run` 为 `true` | 是否在微信启动/重启后自动识别并点击登录按钮 |
| `AUTO_LOGIN_DELAY` | `3` | 微信启动后等待 UI 渲染完成的秒数 |

使用密码文件时，留空 `PASSWORD`，在容器环境中设置 `SELKIES_BASIC_AUTH_PASSWORD_FILE` 指向桌面用户可读的文件；旧 LinuxServer 部署可继续使用 `FILE__PASSWORD`。

#### 飞书 OAuth 2.0 与 Pelorus 鉴权变量

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `FEISHU_AUTH_ENABLED` | `false` | 是否启用内置飞书 OAuth 2.0 鉴权网关 |
| `FEISHU_APP_ID` | - | 飞书应用 App ID（启用飞书模式时必填） |
| `FEISHU_APP_SECRET` / `FEISHU_APP_SECRET_FILE` | - | 飞书应用 App Secret 或密钥文件路径（启用飞书模式时二选一必填） |
| `FEISHU_ALLOWED_OPEN_IDS` | - | 允许登录的飞书 `open_id` 白名单（逗号分隔，禁止 `*`） |
| `FEISHU_ALLOWED_UNION_IDS` | - | 允许登录的飞书 `union_id` 白名单（逗号分隔，禁止 `*`） |
| `FEISHU_ALLOWED_EMAILS` | - | 允许登录的飞书邮箱白名单（不区分大小写，逗号分隔，禁止 `*`） |
| `PUBLIC_BASE_URL` | - | 反代外部访问基础地址（如 `https://wechat.example.com`），用于自动推导回调 URL |
| `FEISHU_REDIRECT_URI` | - | 显式指定完整飞书回调 URL（优先级高于 `PUBLIC_BASE_URL` 与请求头推导） |
| `FEISHU_ALLOW_PASSWORD_FALLBACK` | `false` | 是否在飞书登录页开放应急密码登录（设为 `true` 时必须提供非空密码） |
| `FEISHU_SESSION_SECRET` / `FEISHU_SESSION_SECRET_FILE` | 启动随机生成 | 会话 Cookie HMAC-SHA256 签名密钥或密钥文件路径 |
| `FEISHU_SESSION_TTL` | `12h` | 登录会话有效期（支持 Go 时长如 `12h` 或纯秒数，最低 `60s`） |
| `FEISHU_OAUTH_BASE_URL` | `https://accounts.feishu.cn` | 飞书 OAuth 授权地址（国际版 Lark 可覆盖） |
| `FEISHU_API_BASE_URL` | `https://open.feishu.cn` | 飞书 OpenAPI 地址（国际版 Lark 可覆盖） |
| `FEISHU_TOKEN_URL` | `<API_BASE>/open-apis/authen/v2/oauth/token` | 自定义换票端点（按需覆盖） |
| `FEISHU_OAUTH_SCOPE` | - | 可选自定义 OAuth `scope` 参数 |
| `PELORUS_API_TOKEN` / `PELORUS_API_TOKEN_FILE` | - | AI Agent 非交互 Bearer Token（仅限 `/api/pelorus/*`） |
| `AUTH_GATEWAY_INTERNAL_PORT` | `18080` | 飞书模式下 Selkies 内部回环监听端口（`127.0.0.1`） |

### 端口配置

- Compose 的 `HTTP_PORT` 和 `HTTPS_PORT` 是宿主机端口，默认分别为 `3000` 和 `3001`。
- 如需修改容器监听端口，在服务的 `environment` 中设置 `SELKIES_PORT` 或 `SELKIES_HTTPS_PORT`，并同步修改 `ports` 映射右侧的端口。

### 数据卷挂载

- `./config:/config`：微信配置、聊天记录与自定义 TLS 证书（`/config/ssl/cert.pem`、`/config/ssl/cert.key`）持久化目录。

## 高级配置

### 硬件加速

如果宿主机有 `/dev/dri` 且需要 GPU 硬件加速，可在 Compose 服务下启用以下设备映射：

```yaml
devices:
  - /dev/dri:/dev/dri
```

## 目录结构

```text
wechat-selkies/
├── Dockerfile                         # 多阶段镜像构建文件（Go 网关 + Selkies Ubuntu 26.04 + WeChat + PCManFM）
├── docker-compose.yml                 # Docker Compose 配置文件（默认指向 GHCR 单一镜像）
├── .env.example                       # 环境变量示例文件（基础模式 + 飞书 OAuth + Pelorus Token）
├── auth-gateway/                      # 内置飞书 OAuth 2.0 鉴权网关源码与 Go 单元测试（零第三方依赖）
├── root/                              # 注入容器根目录的运行文件
│   ├── wechat-container-start         # 容器入口（身份映射、卷迁移与飞书模式 Fail-Closed 预检）
│   ├── defaults/                      # Openbox 默认菜单与自启动脚本模板
│   ├── etc/
│   │   ├── service/                   # s6 服务定义（selkies 回环隔离与 auth-gateway 守护）
│   │   └── xdg/openbox/               # Openbox 窗口规则模板
│   └── scripts/                       # 桌面、菜单刷新与微信启动/自动登录/定时重启脚本
├── skills/
│   └── wechat-selkies/SKILL.md        # AI Agent 操作微信的 Pelorus Skill 说明
├── versions/
│   └── upstream.env                   # 自动追踪的 WeChat AMD64/ARM64 版本与 SHA256 状态文件
├── .github/
│   ├── scripts/detect-upstream.sh     # 上游 WeChat .deb 版本检测脚本
│   ├── tests/                         # Python 上游检测单测、卷迁移测试与鉴权冒烟测试脚本
│   └── workflows/                     # GHCR CI/CD（docker.yml）与上游检测（detect-upstream.yml）工作流
├── AGENTS.md                          # 维护与本地验证指南
├── LICENSE                            # MIT License
├── README.md                          # 中文说明文档
└── README_en.md                       # 英文说明文档
```

## CI 与镜像标签策略

镜像统一通过 GitHub Actions 构建并发布至 GitHub Container Registry：**`ghcr.io/cosmogao/wechat-selkies`**（多架构：`linux/amd64`、`linux/arm64`，附带构建溯源证明 Build Provenance Attestation）。

| 触发事件 | 执行门禁 | 推送目标与标签 |
| --- | --- | --- |
| `pull_request`（目标 `master`） | Compose 校验 + Python 单测 + Go `-race` 单测 + Shell 语法校验 + AMD64 卷迁移测试 + AMD64 飞书鉴权冒烟测试 + ARM64 构建校验 | **不推送**（仅验证） |
| `push` 到 `master` / 上游检测触发的 `workflow_dispatch` | 全部前置门禁 + AMD64 卷迁移测试 + AMD64 飞书鉴权冒烟测试 | `ghcr.io/cosmogao/wechat-selkies:latest`、`ghcr.io/cosmogao/wechat-selkies:<short-sha>`（7 位短 SHA） |
| `push` 稳定语义化标签（如 `v1.2.3`） | 全部前置门禁 + AMD64 卷迁移测试 + AMD64 飞书鉴权冒烟测试 | `1.2.3`、`1.2`、`1` 以及更新 `latest` |
| `push` 预发布标签（如 `v1.2.3-rc.1`） | 全部前置门禁 + AMD64 卷迁移测试 + AMD64 飞书鉴权冒烟测试 | 仅推送 `1.2.3-rc.1`（不覆盖 `latest`） |

## 故障排除

### 更新微信版本

当微信提示“版本过期”时，拉取新版镜像并重建容器即可，聊天记录和配置不受影响：

```bash
# 使用 GHCR 预构建镜像
docker compose pull && docker compose up -d

# 使用源码构建
git pull && docker compose up -d --build
```

> **注意：** 微信使用官方更新地址，检测失败时按上次记录的地址和默认官方地址回退。CI 构建使用 `versions/upstream.env` 中的地址和 SHA256 校验安装包。

对于仓库维护者，当前自动化流程如下：

1. `Detect Upstream Package Updates`（`.github/workflows/detect-upstream.yml`）每 6 小时检查一次微信官方安装包，也支持手动触发。
2. 如果检测到实际下载地址、版本号或安装包哈希变化，工作流会更新 `versions/upstream.env` 并提交到 `master`。
3. 提交完成后，通过 `workflow_dispatch` 显式触发 `Build and Publish Docker Image`（`.github/workflows/docker.yml`），经完整单测与容器冒烟验证后发布新的 `latest` 与 `<short-sha>` 多架构镜像。

版本状态文件位于 `versions/upstream.env`，记录了微信 AMD64/ARM64 的下载地址、版本号、SHA256 哈希与最近变更检测时间。

### 常见问题

1. **无法访问 Web UI**
   - 检查宿主机端口 `3000` / `3001` 是否被占用
   - 确认 Docker 容器正常运行：`docker ps`
   - 若开启了 `FEISHU_AUTH_ENABLED=true` 且容器反复退出，请执行 `docker compose logs wechat-selkies` 检查是否遗漏了必填白名单或飞书应用凭据
2. **微信顶部搜索框闪退或输入落到聊天框**
   如果使用自定义 `/config/.config/openbox/rc.xml`，请把 [镜像配置](root/etc/xdg/openbox/rc.xml) 中的 `<application>` 规则复制到第一个 `<applications>` 段，放在通用微信规则和通配规则之前，然后重启容器。

### 日志查看

查看容器运行日志：

```bash
docker compose logs -f wechat-selkies
```

## 技术架构

- **基础镜像**：`ghcr.io/selkies-project/selkies/base:main-ubuntu26.04`
- **鉴权网关**：Go 1.24 标准库零依赖反代网关（`auth-gateway/`，编译为 `/usr/local/bin/wechat-auth-gateway`）
- **微信客户端**：官方微信 Linux 版本 + 内置 PCManFM 文件管理器
- **Web 技术**：Selkies WebRTC
- **桌面与 API**：Selkies 内置 X11 窗口管理器读取 Openbox 格式菜单和部分窗口规则，Pelorus 提供桌面操作 API。[上游接口](https://github.com/selkies-project/selkies/blob/f956c26/crates/selkies/src/pelorus.rs)
- **容器化**：Docker + Docker Compose + GHCR 多架构镜像

## 贡献指南

欢迎提交 Issue 和 Pull Request！

1. Fork 本项目
2. 基于 `master` 创建特性分支：`git checkout -b feature/your-feature`
3. 提交更改：`git commit -am 'Add some feature'`
4. 推送分支：`git push origin feature/your-feature`
5. 向 `master` 提交 Pull Request

## 许可证与上游致谢

本项目沿用 **MIT License** 开源协议，完整条款与原始版权声明见 [LICENSE](LICENSE) 文件。

- **上游项目致谢**：本项目 Fork 自 [nickrunning/wechat-selkies](https://github.com/nickrunning/wechat-selkies)（Copyright (c) 2025 Nick007，MIT License），在此向原作者及社区贡献者致谢。
- **本仓库源码**：[https://github.com/CosmoGao/wechat-selkies](https://github.com/CosmoGao/wechat-selkies)

## 免责声明与版权声明

### 🚨 重要声明

**本项目与腾讯公司、飞书/字节跳动无任何关联，属于独立的第三方开源项目。**

### 📋 版权声明

- **微信®** 是 **腾讯公司** 的注册商标和版权作品
- 本项目中使用的微信相关图标、logo 等视觉元素的版权归腾讯公司所有
- 本项目仅为技术展示和学习目的，不用于商业用途
- **如有版权争议，将立即移除相关内容**

### ⚖️ 法律合规与使用条款

- 本项目仅供学习、研究和个人使用，禁止用于任何商业目的或盈利活动
- 用户应遵守当地法律法规、微信及飞书相关用户协议与服务条款，自行承担使用风险和法律责任

## 相关链接

- [上游项目 nickrunning/wechat-selkies](https://github.com/nickrunning/wechat-selkies)
- [微信官方网站](https://weixin.qq.com/)
- [飞书开放平台](https://open.feishu.cn/)
- [Selkies WebRTC](https://github.com/selkies-project)
- [xiaoheiCat/docker-wechat-sogou-pinyin](https://github.com/xiaoheiCat/docker-wechat-sogou-pinyin)
