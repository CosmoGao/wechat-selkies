# WeChat Selkies

[![GitHub Stars](https://img.shields.io/github/stars/CosmoGao/wechat-selkies?style=flat-square&logo=github&color=yellow)](https://github.com/CosmoGao/wechat-selkies/stargazers)
[![GitHub Forks](https://img.shields.io/github/forks/CosmoGao/wechat-selkies?style=flat-square&logo=github&color=blue)](https://github.com/CosmoGao/wechat-selkies/network/members)
[![GitHub Issues](https://img.shields.io/github/issues/CosmoGao/wechat-selkies?style=flat-square&logo=github&color=red)](https://github.com/CosmoGao/wechat-selkies/issues)
[![GitHub License](https://img.shields.io/github/license/CosmoGao/wechat-selkies?style=flat-square&color=green)](https://github.com/CosmoGao/wechat-selkies/blob/master/LICENSE)
[![GitHub Workflow Status](https://img.shields.io/github/actions/workflow/status/CosmoGao/wechat-selkies/docker.yml?style=flat-square&logo=github-actions&label=build)](https://github.com/CosmoGao/wechat-selkies/actions)
[![GitHub Last Commit](https://img.shields.io/github/last-commit/CosmoGao/wechat-selkies?style=flat-square&logo=github&color=purple)](https://github.com/CosmoGao/wechat-selkies/commits)

English | [中文](README.md)

Docker-based WeChat Linux client (single standard image with built-in PCManFM file manager and optional Feishu OAuth 2.0 authentication gateway) with browser access powered by Selkies WebRTC, published to GitHub Container Registry (`ghcr.io/cosmogao/wechat-selkies`). AI agents can operate WeChat through the Pelorus API with an installable [Agent Skill](#control-wechat-through-the-api-with-an-ai-agent).

> This repository is a customized fork of [nickrunning/wechat-selkies](https://github.com/nickrunning/wechat-selkies) (MIT License): it removes QQ, consolidates into a single standard image with PCManFM, adds a built-in Feishu OAuth 2.0 auth gateway, and publishes multi-architecture images exclusively to GHCR. Many thanks to the upstream author and contributors.

## Project Overview

This project packages the official WeChat Linux client, PCManFM file manager, and a zero-dependency Go authentication reverse proxy in a single standard Docker image, enabling direct WeChat access in a browser via Selkies WebRTC without local installation. It is well suited for server deployments, remote work, private personal WeChat desktops, and AI agent automation.

## Upgrade Notes

Before upgrading an older deployment to the new `latest`, back up `/config` and keep the `PUID` and `PGID` from your existing Compose file. WeChat may ask you to scan a QR code or confirm on your phone after an update. [Upgrade and rollback steps](#upgrade-or-roll-back-from-an-older-image)

> This repository includes automatic upstream WeChat version detection: GitHub Actions periodically checks the official `.deb` packages, updates `versions/upstream.env` when changes are detected, and triggers the multi-arch build and verification workflow.

## Features

- 🌐 **Browser Access**: Use WeChat directly in modern web browsers without local installation
- 🔐 **Built-in Feishu OAuth 2.0 Login (Optional)**: Supports Feishu OAuth 2.0 + PKCE S256, mandatory fail-closed allowlists, opt-in emergency password fallback (disabled by default), and loopback-only internal Selkies isolation; 100% backward-compatible with HTTP Basic Auth when disabled
- 🤖 **AI Agent API Support**: Built-in Pelorus `/api/pelorus/` API with scope-isolated `PELORUS_API_TOKEN` (Bearer Token) and HTTP Basic Auth compatibility
- 🐳 **Single Standard GHCR Image**: Hosted on GHCR (`ghcr.io/cosmogao/wechat-selkies`) without split variants
- 🔒 **Data Persistence**: Persists configurations and chat history while preserving existing `PUID`/`PGID` and volume migration compatibility
- 🎨 **Chinese Localization**: Complete Chinese fonts, locale support, and local Chinese input method support
- 📁 **File Transfer**: Upload and download files in the browser sidebar's Files panel (defaults to `/config/Desktop` inside the container)
- 🖥️ **AMD64 and ARM64 Support**: Multi-architecture builds for both x86_64 and ARM64 hosts
- 🔧 **Hardware Acceleration**: Optional GPU hardware acceleration support
- ⏰ **Auto-Start & Scheduled Restart**: Configurable WeChat auto-start, optional auto-login clicker, and nightly restart schedule
- 📋 **Desktop Shortcut Integration**: Automatically merges `.desktop` shortcuts from `~/Desktop/` into the right-click menu (use **Reload Menu** to refresh manually)
- 📂 **File Manager**: Built-in PCManFM lightweight file manager accessible from the right-click menu

## Screenshots

![WeChat Screenshot](./docs/images/wechat-selkies-1.jpg)

## Quick Start

### Requirements

- Docker
- Docker Compose
- Modern browser with WebRTC support (Chrome, Firefox, Safari, etc.)

### Quick Deployment (Default Basic Auth Mode)

Create a `.env` file with a non-empty `PASSWORD` and optionally set `CUSTOM_USER` (default `abc`). To use Feishu OAuth 2.0 login instead, see [Feishu OAuth 2.0 Authentication](#feishu-oauth-20-authentication).

1. **Run directly from GHCR**

   ```bash
   docker run -it --env-file .env -p 3001:3001 -v ./config:/config ghcr.io/cosmogao/wechat-selkies:latest
   ```

2. **Access WeChat**

   Open in your browser: `https://localhost:3001` or `https://<server-ip>:3001`

   > **Note**: Port `3000` serves HTTP and port `3001` serves HTTPS. HTTPS (or TLS termination at a reverse proxy) is strongly recommended.

### Docker Compose Deployment

Use this example for a fresh deployment. When upgrading, keep your existing Compose file and `.env`. [Upgrade and rollback steps](#upgrade-or-roll-back-from-an-older-image)

1. **Create a project directory and enter it**

   ```bash
   mkdir wechat-selkies
   cd wechat-selkies
   ```

2. **Create `docker-compose.yml`**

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

   For Feishu OAuth 2.0 login or advanced configuration, use the full [docker-compose.yml](docker-compose.yml) and [.env.example](.env.example) from this repository.

3. **Set the access password in `.env`**

   ```dotenv
   PASSWORD=replace-with-your-password
   ```

4. **Start the service**

   ```bash
   docker compose up -d
   ```

### Source Code Deployment

1. **Clone the repository**

   ```bash
   git clone https://github.com/CosmoGao/wechat-selkies.git
   cd wechat-selkies
   ```

2. **Copy the configuration, edit `.env` (set `PASSWORD` or Feishu OAuth 2.0 settings), and build**

   ```bash
   cp .env.example .env
   # Edit .env before running the next command.
   docker compose up -d --build
   ```

3. **Access WeChat**

   Open in your browser: `https://localhost:3001` or `https://<server-ip>:3001`

---

## Feishu OAuth 2.0 Authentication

By default `FEISHU_AUTH_ENABLED=false`, so the container uses upstream Selkies HTTP Basic Auth with 100% backward compatibility.

When `FEISHU_AUTH_ENABLED=true`, the container runs its built-in zero-dependency Go authentication gateway (`wechat-auth-gateway`) on external ports `3000`/`3001` and isolates Selkies on loopback `127.0.0.1:18080` (default) protected by a per-boot random 256-bit internal Basic Auth secret. External traffic cannot bypass the gateway, while `/api/health` remains unauthenticated for container health checks.

### 1. Create a Feishu App and Configure Redirect URLs

1. Sign in to the [Feishu Open Platform](https://open.feishu.cn/app) (for international Lark, override `FEISHU_OAUTH_BASE_URL=https://accounts.larksuite.com` and `FEISHU_API_BASE_URL=https://open.larksuite.com`) and create a **Custom App**.
2. Copy the **App ID** (`cli_...`) and **App Secret** from **Credentials & Basic Info**.
3. Enable **Web App** capability under **Add Features**.
4. Under **Security Settings → Redirect URLs**, add the exact callback URL matching how browsers reach your instance:
   - Behind a reverse proxy (recommended): `https://wechat.example.com/auth/feishu/callback`
   - With a subfolder (`SUBFOLDER=/wechat` or `SELKIES_SUBFOLDER=/wechat`): `https://wechat.example.com/wechat/auth/feishu/callback`
   - Local testing only: `https://localhost:3001/auth/feishu/callback`
5. Check required permissions under **Permissions & Scopes**:
   - `FEISHU_ALLOWED_OPEN_IDS` and `FEISHU_ALLOWED_UNION_IDS` work with standard OAuth user identity info (`open_id` / `union_id`).
   - If you match users via `FEISHU_ALLOWED_EMAILS`, grant email read permission (e.g. `contact:user.email:readonly`) and optionally set `FEISHU_OAUTH_SCOPE`.
6. Create and **publish an app version** with visibility covering your account.

### 2. Configure `.env` (Mandatory Allowlist & Fail-Closed)

Copy `.env.example` to `.env` and configure the following minimum settings:

```dotenv
FEISHU_AUTH_ENABLED=true
FEISHU_APP_ID=cli_your_app_id
FEISHU_APP_SECRET=your_app_secret

# Mandatory allowlist (comma-separated, set at least one; '*' is forbidden; fail-closed if empty)
FEISHU_ALLOWED_OPEN_IDS=ou_your_open_id
# FEISHU_ALLOWED_UNION_IDS=on_your_union_id
# FEISHU_ALLOWED_EMAILS=you@example.com

# PASSWORD is optional in Feishu mode unless FEISHU_ALLOW_PASSWORD_FALLBACK=true
# (or you want HTTP Basic Auth on /api/pelorus/*)
PASSWORD=
FEISHU_ALLOW_PASSWORD_FALLBACK=false

# Recommended dedicated Bearer token for AI agents (scoped strictly to /api/pelorus/*)
PELORUS_API_TOKEN=replace-with-random-pelorus-token

# Recommended when deployed behind a reverse proxy
PUBLIC_BASE_URL=https://wechat.example.com
# FEISHU_REDIRECT_URI=https://wechat.example.com/auth/feishu/callback
SELKIES_ALLOWED_ORIGINS=https://wechat.example.com
```

> **Security Guarantee (Fail-Closed)**:
> - When `FEISHU_AUTH_ENABLED=true`, **at least one allowlist variable MUST be configured** (`FEISHU_ALLOWED_OPEN_IDS`, `FEISHU_ALLOWED_UNION_IDS`, or `FEISHU_ALLOWED_EMAILS`) and wildcards (`*`) are strictly rejected. If any required credential or allowlist is missing, preflight validation (`wechat-auth-gateway --check-config`) exits non-zero immediately so other members in the same Feishu tenant can never enter your personal WeChat desktop.
> - To avoid storing secrets in `.env`, use Docker Secrets with `FEISHU_APP_SECRET_FILE`, `FEISHU_SESSION_SECRET_FILE`, and `PELORUS_API_TOKEN_FILE`.

### 3. Emergency Password Fallback (Disabled by Default)

- `FEISHU_ALLOW_PASSWORD_FALLBACK` defaults to `false`:
  - `/auth/login` displays only the Feishu login button without any password form;
  - `POST /auth/password` returns `403 Forbidden`.
- Only enable `FEISHU_ALLOW_PASSWORD_FALLBACK=true` if you explicitly want an emergency password fallback. When enabled, a non-empty `PASSWORD` (or `SELKIES_BASIC_AUTH_PASSWORD_FILE` / `FILE__PASSWORD`) is strictly required; otherwise startup fails closed. The password login endpoint enforces same-origin validation and per-IP rate limiting.
- Sessions default to `12h` (`FEISHU_SESSION_TTL`) and can be ended at `/auth/logout`. Provide `FEISHU_SESSION_SECRET` (or `FEISHU_SESSION_SECRET_FILE`) to persist login sessions across container restarts; otherwise a random 32-byte key is generated on each start.

### 4. Reverse Proxy Notes

When running behind Nginx, Caddy, Traefik, or SWAG:

1. **Callback URL**: Set `PUBLIC_BASE_URL=https://wechat.example.com` (the gateway derives `<PUBLIC_BASE_URL><SUBFOLDER>/auth/feishu/callback`) or set the exact `FEISHU_REDIRECT_URI` (takes highest precedence), and register the identical URL in Feishu Open Platform.
2. **WebSocket & Forwarding Headers**: Forward `Upgrade` and `Connection` headers for Selkies WebRTC signaling WebSockets, along with `Host`, `X-Forwarded-Proto`, and `X-Forwarded-Host`.
3. **Origin Check**: If Feishu login succeeds but the desktop cannot connect and container logs report `disallowed Origin`, set `SELKIES_ALLOWED_ORIGINS=https://wechat.example.com` in `.env` (matching the exact browser scheme, hostname, and any non-default port, comma-separated for multiple origins) and recreate the container.

---

## Control WeChat through the API with an AI Agent

Sign in to WeChat in the browser desktop. Your AI agent can then open a specific chat, read visible messages, or send messages at your request via the built-in Pelorus API at `<desktop-url>/api/pelorus/`. No model API key is required inside the container.

### Install the WeChat Skill

On the machine where your agent runs, open the project directory where you want to install the skill. With Node.js 22.20 or later, run:

```bash
npx skills add CosmoGao/wechat-selkies --skill wechat-selkies
```

By default, the skill is installed into the current project. Append `-g` to install globally. Without Node.js, you can pass [SKILL.md](skills/wechat-selkies/SKILL.md) directly to any agent capable of HTTP requests. [Installer documentation](https://github.com/vercel-labs/skills#install-a-skill)

### Authentication Examples

- **Feishu OAuth 2.0 Mode (Recommended `PELORUS_API_TOKEN`)**

  Configure a strong random `PELORUS_API_TOKEN` (or `PELORUS_API_TOKEN_FILE`) and send `Authorization: Bearer <PELORUS_API_TOKEN>` to `/api/pelorus/*`. Token access is **strictly scoped to `/api/pelorus/*`** (requests to `/api/status` or the web desktop return `401`):

  ```bash
  curl -kfsS -H "Authorization: Bearer ${PELORUS_API_TOKEN}" https://localhost:3001/api/pelorus/desktop
  ```

- **Default Basic Auth Mode (or Feishu Mode with `PASSWORD` configured)**

  The command below prompts for your web password and lists desktop windows (default user `abc`; `-k` is only for local self-signed certificates):

  ```bash
  curl -kfsS -u abc https://localhost:3001/api/pelorus/desktop
  ```

Then try asking your agent: "Use the wechat-selkies skill to open File Transfer Assistant and read the latest visible message."

The optional `/pelorus/` web page hosts a built-in browser assistant; configure a model there only if you wish to use that page directly.

---

## Upgrade or Roll Back from an Older Image

1. **Record settings and back up.** Keep your Compose file, `.env`, and current image version or digest. If you omitted `PUID` and `PGID`, run `docker exec wechat-selkies id abc` before stopping an old LinuxServer container to inspect its actual IDs. Stop the container and back up all of `/config`, preserving numeric ownership and permissions.
2. **Reuse existing configuration.** Mount the same data at `/config` and keep the previous container's UID/GID. The supplied Compose file defaults to `1000:100`, while a direct `docker run` defaults to `911:911`. Set the old IDs explicitly when switching deployment methods.
3. **Verify or roll back.** Open WeChat after recreating the container and verify your account and chat history. If data appears empty or access is denied, check the volume path, active account ownership, and any NAS ACLs. Archived accounts can remain read-only; avoid recursive ownership changes across the volume. To roll back, stop the new container, restore your backup and previous config, and start the recorded image digest.

Additional notes for customized deployments:

- **Reverse proxy**: Existing SWAG rules forwarding the whole site (including WebSockets) to `https://wechat-selkies:3001` continue to work. If WebSockets were previously routed to `CUSTOM_WS_PORT`, point them to the same upstream address and port as the web UI. Configure `SELKIES_ALLOWED_ORIGINS` if container logs report `disallowed Origin`.
- **Desktop restrictions**: Legacy LinuxServer flags such as `HARDEN_DESKTOP`, `HARDEN_OPENBOX`, or `DISABLE_SUDO` cause startup to exit with an error; verify equivalent Selkies restrictions before removing them.
- **Custom scripts**: If a host directory is mounted over `/scripts`, sync updated scripts into that directory.

---

## Configuration

### Environment Variables

To use additional `.env` variables with a minimal Compose file, add them to the service's `environment` section. See the full [docker-compose.yml](docker-compose.yml) and [.env.example](.env.example).

#### Core & Desktop Variables

| Variable | Default | Description |
| --- | --- | --- |
| `TITLE` | `WeChat-Selkies` | Web UI title |
| `PUID` | `1000` in Compose, `911` with `docker run` | Desktop session user ID |
| `PGID` | `100` in Compose, `911` with `docker run` | Desktop session group ID |
| `TZ` | `Asia/Shanghai` | Timezone setting |
| `LC_ALL` | `zh_CN.UTF-8` | Locale setting |
| `SUBFOLDER` / `SELKIES_SUBFOLDER` | `/` | Optional URL subfolder prefix (e.g. `/wechat`) |
| `CUSTOM_USER` | `abc` | Web UI username (Basic Auth and emergency password fallback) |
| `PASSWORD` | - | Access password (required when Feishu auth is off; optional in Feishu mode unless password fallback is enabled) |
| `SELKIES_ALLOWED_ORIGINS` | - | Comma-separated browser origins allowed behind a reverse proxy |
| `SELKIES_PELORUS` | `true` | Enable built-in Pelorus desktop control API |
| `AUTO_START_WECHAT` | `true` | Automatically start the WeChat client |
| `ENABLE_WECHAT_NIGHTLY_RESTART` | `false` | Enable nightly scheduled stop and restart of WeChat |
| `WECHAT_NIGHTLY_STOP_TIME` | `23:30` | Daily scheduled stop time (HH:MM) |
| `WECHAT_NIGHTLY_START_TIME` | `01:30` | Daily scheduled start time (HH:MM) |
| `ENABLE_WECHAT_AUTO_LOGIN` | `false` in Compose, `true` with `docker run` | Automatically detect and click the WeChat login button on start/restart |
| `AUTO_LOGIN_DELAY` | `3` | Seconds to wait for UI rendering before auto-login check |

To supply a password via file, leave `PASSWORD` empty and set `SELKIES_BASIC_AUTH_PASSWORD_FILE` to a file readable by the desktop user (`FILE__PASSWORD` remains supported for legacy LinuxServer deployments).

#### Feishu OAuth 2.0 & Pelorus Variables

| Variable | Default | Description |
| --- | --- | --- |
| `FEISHU_AUTH_ENABLED` | `false` | Enable the built-in Feishu OAuth 2.0 authentication gateway |
| `FEISHU_APP_ID` | - | Feishu app ID (required when Feishu auth is enabled) |
| `FEISHU_APP_SECRET` / `FEISHU_APP_SECRET_FILE` | - | Feishu app secret or secret file path (required when Feishu auth is enabled) |
| `FEISHU_ALLOWED_OPEN_IDS` | - | Comma-separated allowlist of Feishu `open_id` values (`*` forbidden) |
| `FEISHU_ALLOWED_UNION_IDS` | - | Comma-separated allowlist of Feishu `union_id` values (`*` forbidden) |
| `FEISHU_ALLOWED_EMAILS` | - | Case-insensitive comma-separated allowlist of Feishu emails (`*` forbidden) |
| `PUBLIC_BASE_URL` | - | External reverse-proxy base URL (e.g. `https://wechat.example.com`) used to derive callback URL |
| `FEISHU_REDIRECT_URI` | - | Explicit full Feishu OAuth callback URL (overrides `PUBLIC_BASE_URL` and forwarded headers) |
| `FEISHU_ALLOW_PASSWORD_FALLBACK` | `false` | Show and enable emergency password login on `/auth/login` (requires non-empty password) |
| `FEISHU_SESSION_SECRET` / `FEISHU_SESSION_SECRET_FILE` | Random per boot | HMAC-SHA256 signing key (or file path) for session cookies |
| `FEISHU_SESSION_TTL` | `12h` | Session lifetime (Go duration like `12h` or integer seconds, minimum `60s`) |
| `FEISHU_OAUTH_BASE_URL` | `https://accounts.feishu.cn` | Feishu OAuth authorization base URL (override for Lark) |
| `FEISHU_API_BASE_URL` | `https://open.feishu.cn` | Feishu OpenAPI base URL (override for Lark) |
| `FEISHU_TOKEN_URL` | `<API_BASE>/open-apis/authen/v2/oauth/token` | Optional override for OAuth token exchange endpoint |
| `FEISHU_OAUTH_SCOPE` | - | Optional custom OAuth `scope` parameter |
| `PELORUS_API_TOKEN` / `PELORUS_API_TOKEN_FILE` | - | Non-interactive Bearer token (or file path) scoped strictly to `/api/pelorus/*` |
| `AUTH_GATEWAY_INTERNAL_PORT` | `18080` | Internal loopback (`127.0.0.1`) port used by Selkies behind `auth-gateway` |

### Port Configuration

- Compose uses `HTTP_PORT` and `HTTPS_PORT` for host ports, defaulting to `3000` and `3001`.
- To change container listener ports, set `SELKIES_PORT` or `SELKIES_HTTPS_PORT` in `environment` and update the container side of the `ports` mapping accordingly.

### Volume Mounts

- `./config:/config`: Persistent storage for WeChat data, settings, and optional custom TLS certificates (`/config/ssl/cert.pem`, `/config/ssl/cert.key`).

## Advanced Configuration

### Hardware Acceleration

If your host provides `/dev/dri`, add the following mapping to the Compose service:

```yaml
devices:
  - /dev/dri:/dev/dri
```

## Directory Structure

```text
wechat-selkies/
├── Dockerfile                         # Multi-stage build (Go auth gateway + Selkies Ubuntu 26.04 + WeChat + PCManFM)
├── docker-compose.yml                 # Docker Compose config (defaults to GHCR single image)
├── .env.example                       # Environment example (Basic Auth, Feishu OAuth, Pelorus Token)
├── auth-gateway/                      # Built-in zero-dependency Go 1.24 Feishu OAuth 2.0 gateway & unit tests
├── root/                              # Container root filesystem overlay
│   ├── wechat-container-start         # Entrypoint (UID/GID mapping, volume migration, fail-closed auth preflight)
│   ├── defaults/                      # Default Openbox menu & autostart templates
│   ├── etc/
│   │   ├── service/                   # s6 service definitions (loopback Selkies & auth-gateway)
│   │   └── xdg/openbox/               # Default Openbox window rules
│   └── scripts/                       # Desktop, menu refresh, and WeChat start/auto-login/nightly-restart scripts
├── skills/
│   └── wechat-selkies/SKILL.md        # AI Agent skill for Pelorus WeChat automation
├── versions/
│   └── upstream.env                   # Tracked WeChat AMD64/ARM64 package URLs, versions, and SHA256 hashes
├── .github/
│   ├── scripts/detect-upstream.sh     # Upstream WeChat .deb update detector
│   ├── tests/                         # Python detector unit tests, volume migration test, and auth gateway smoke test
│   └── workflows/                     # GHCR CI/CD (docker.yml) and upstream tracking (detect-upstream.yml)
├── AGENTS.md                          # Maintainer & local verification guide
├── LICENSE                            # MIT License
├── README.md                          # Chinese documentation
└── README_en.md                       # English documentation
```

## CI & Image Tagging Policy

Multi-architecture images (`linux/amd64`, `linux/arm64`) are built via GitHub Actions and published exclusively to GitHub Container Registry: **`ghcr.io/cosmogao/wechat-selkies`** with Build Provenance Attestations.

| Trigger | Verification Gates | Published Tags |
| --- | --- | --- |
| `pull_request` (targeting `master`) | Compose check + Python unit tests + Go `-race` tests + shell syntax checks + AMD64 volume migration & auth gateway smoke tests + ARM64 build verification | **No push** (verification only) |
| `push` to `master` / `workflow_dispatch` on `master` | All pre-checks + AMD64 volume migration & auth gateway smoke tests | `ghcr.io/cosmogao/wechat-selkies:latest` and `ghcr.io/cosmogao/wechat-selkies:<short-sha>` (7-char SHA) |
| `push` stable semver tag (e.g. `v1.2.3`) | All pre-checks + AMD64 volume migration & auth gateway smoke tests | `1.2.3`, `1.2`, `1`, and updates `latest` |
| `push` prerelease tag (e.g. `v1.2.3-rc.1`) | All pre-checks + AMD64 volume migration & auth gateway smoke tests | `1.2.3-rc.1` only (does **not** overwrite `latest`) |

## Troubleshooting

### WeChat Search Closes or Typing Goes to Chat

If you use a custom `/config/.config/openbox/rc.xml`, copy the `<application>` rule from [root/etc/xdg/openbox/rc.xml](root/etc/xdg/openbox/rc.xml) into the first `<applications>` block, ahead of general WeChat or wildcard rules, then restart the container.

### Updating WeChat Version

When WeChat reports an outdated version, pull the latest GHCR image and recreate the container (chat history and settings are preserved):

```bash
# Using pre-built GHCR image
docker compose pull && docker compose up -d

# Using source build
git pull && docker compose up -d --build
```

> **Note:** WeChat uses its official download URLs and falls back to the previously working URL and default official URL if checks fail. CI verifies package SHA256 hashes from `versions/upstream.env`.

For maintainers, the automated update pipeline works as follows:

1. `Detect Upstream Package Updates` (`.github/workflows/detect-upstream.yml`) checks official WeChat `.deb` packages every 6 hours (or on manual dispatch).
2. When a download URL, version, or SHA256 hash changes, it commits the updated `versions/upstream.env` to `master`.
3. It then triggers `Build and Publish Docker Image` (`.github/workflows/docker.yml`) via `workflow_dispatch` to test and publish updated `latest` and `<short-sha>` multi-arch images to GHCR.

### Common Issues

1. **Unable to access Web UI**
   - Verify ports `3000` / `3001` are free on the host
   - Confirm the container is running: `docker ps`
   - If `FEISHU_AUTH_ENABLED=true` and the container exits immediately, inspect `docker compose logs wechat-selkies` for fail-closed configuration errors (such as a missing allowlist or Feishu credential)

### Log Viewing

```bash
docker compose logs -f wechat-selkies
```

## Technical Architecture

- **Base Image**: `ghcr.io/selkies-project/selkies/base:main-ubuntu26.04`
- **Auth Gateway**: Zero-dependency Go 1.24 reverse proxy (`auth-gateway/`, compiled to `/usr/local/bin/wechat-auth-gateway`)
- **WeChat Client**: Official WeChat Linux client + built-in PCManFM file manager
- **Web Streaming**: Selkies WebRTC
- **Desktop & API**: Built-in Selkies X11 window manager + Pelorus desktop control API ([upstream API](https://github.com/selkies-project/selkies/blob/f956c26/crates/selkies/src/pelorus.rs))
- **Containerization**: Docker + Docker Compose + multi-arch GHCR publishing

## Contributing

Issues and Pull Requests are welcome!

1. Fork this repository
2. Create a feature branch from `master`: `git checkout -b feature/your-feature`
3. Commit your changes: `git commit -am 'Add some feature'`
4. Push the branch: `git push origin feature/your-feature`
5. Open a Pull Request targeting `master`

## License & Upstream Attribution

This project is licensed under the **MIT License**. See [LICENSE](LICENSE) for full terms and copyright notices.

- **Upstream Attribution**: Forked from [nickrunning/wechat-selkies](https://github.com/nickrunning/wechat-selkies) (Copyright (c) 2025 Nick007, MIT License). Thanks to the upstream author and contributors.
- **Repository Source**: [https://github.com/CosmoGao/wechat-selkies](https://github.com/CosmoGao/wechat-selkies)

## Disclaimer and Copyright Notice

### 🚨 Important Statement

**This project has no affiliation with Tencent or Feishu/ByteDance and is an independent third-party open-source project.**

### 📋 Copyright Notice

- **WeChat®** is a registered trademark and copyrighted work of **Tencent**
- Copyright of WeChat-related icons, logos, and visual assets belongs to Tencent
- This project is intended strictly for technical demonstration, learning, and personal use
- **In case of copyright disputes, relevant content will be removed immediately**

### ⚖️ Legal Compliance & Terms of Use

- For personal, learning, and research use only; commercial or profit-making use is prohibited
- Users are solely responsible for complying with local laws and the applicable WeChat and Feishu terms of service

## Related Links

- [Upstream nickrunning/wechat-selkies](https://github.com/nickrunning/wechat-selkies)
- [WeChat Official Website](https://weixin.qq.com/)
- [Feishu Open Platform](https://open.feishu.cn/)
- [Selkies WebRTC](https://github.com/selkies-project)
- [xiaoheiCat/docker-wechat-sogou-pinyin](https://github.com/xiaoheiCat/docker-wechat-sogou-pinyin)
