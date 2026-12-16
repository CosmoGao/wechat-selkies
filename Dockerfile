# Build built-in Feishu OAuth 2.0 auth gateway (zero external Go dependencies)
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS auth-gateway-builder
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src/auth-gateway
COPY auth-gateway/ ./
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/wechat-auth-gateway .

# WeChat for Linux using Selkies baseimage
FROM ghcr.io/selkies-project/selkies/base:main-ubuntu26.04

USER 0
SHELL ["/bin/sh", "-c"]
WORKDIR /tmp

# Metadata labels
LABEL org.opencontainers.image.title="WeChat Selkies"
LABEL org.opencontainers.image.description="WeChat Linux client in a browser via Selkies WebRTC, with Pelorus API access for AI agents"
LABEL org.opencontainers.image.authors="CosmoGao (forked from nickrunning/wechat-selkies)"
LABEL org.opencontainers.image.source="https://github.com/CosmoGao/wechat-selkies"
LABEL org.opencontainers.image.documentation="https://github.com/CosmoGao/wechat-selkies#readme"
LABEL org.opencontainers.image.vendor="CosmoGao"
LABEL org.opencontainers.image.licenses="MIT"

# Build arguments for multi-arch support
ARG TARGETPLATFORM
ARG BUILDPLATFORM
RUN echo "🏗️ Building WeChat-Selkies on $BUILDPLATFORM, targeting $TARGETPLATFORM"

RUN apt-get update && apt-get install -y --no-install-recommends \
        fonts-noto-cjk python3-gi gir1.2-atspi-2.0 at-spi2-core inotify-tools xterm locales \
        libatk1.0-0t64 libatk-bridge2.0-0t64 pcmanfm && \
    localedef -i zh_CN -f UTF-8 zh_CN.UTF-8

# Install WeChat based on target architecture
# Its renderer wrapper disables the sandbox that needs extra container privileges.
ARG WECHAT_AMD64_URL="https://dldir1v6.qq.com/weixin/Universal/Linux/WeChatLinux_x86_64.deb"
ARG WECHAT_ARM64_URL="https://dldir1v6.qq.com/weixin/Universal/Linux/WeChatLinux_arm64.deb"
ARG WECHAT_AMD64_SHA256
ARG WECHAT_ARM64_SHA256
RUN case "$TARGETPLATFORM" in \
    "linux/amd64") \
        WECHAT_URL="$WECHAT_AMD64_URL"; \
        WECHAT_SHA256="$WECHAT_AMD64_SHA256"; \
        WECHAT_ARCH="x86_64" ;; \
    "linux/arm64") \
        WECHAT_URL="$WECHAT_ARM64_URL"; \
        WECHAT_SHA256="$WECHAT_ARM64_SHA256"; \
        WECHAT_ARCH="arm64" ;; \
    *) \
        echo "❌ Unsupported platform: $TARGETPLATFORM" >&2; \
        echo "Supported platforms: linux/amd64, linux/arm64" >&2; \
        exit 1 ;; \
    esac && \
    echo "📦 Downloading WeChat for $WECHAT_ARCH architecture..." && \
    curl -fsSL --connect-timeout 30 --max-time 600 --retry 3 --retry-delay 10 --retry-connrefused -o wechat.deb "$WECHAT_URL" && \
    if [ -n "$WECHAT_SHA256" ]; then echo "$WECHAT_SHA256  wechat.deb" | sha256sum -c -; fi && \
    echo "🔧 Installing WeChat..." && \
    (dpkg -i wechat.deb || (apt-get update && apt-get install -f -y && dpkg -i wechat.deb)) && \
    mv /opt/wechat/RadiumWMPF/runtime/WeChatAppEx /opt/wechat/RadiumWMPF/runtime/WeChatAppEx.bin && \
    rm -f wechat.deb && \
    echo "✅ WeChat installation completed for $WECHAT_ARCH"

# set app name
ENV TITLE="WeChat-Selkies"
ENV TZ="Asia/Shanghai"
ENV LANG="zh_CN.UTF-8" LANGUAGE="zh_CN:zh" LC_ALL="zh_CN.UTF-8"
ENV AUTO_START_WECHAT="true"
ENV ENABLE_WECHAT_NIGHTLY_RESTART="false"
ENV WECHAT_NIGHTLY_STOP_TIME="23:30"
ENV WECHAT_NIGHTLY_START_TIME="01:30"
ENV ENABLE_WECHAT_AUTO_LOGIN="true"
ENV AUTO_LOGIN_DELAY="3"

ENV HOME=/config \
    SELKIES_WM=true \
    SELKIES_DESKTOP=true \
    SELKIES_WM_MAXIMIZE=false \
    SELKIES_PELORUS=true \
    SELKIES_PORT="" \
    SELKIES_ENABLE_HTTPS=false \
    SELKIES_HTTPS_PORT="" \
    FEISHU_AUTH_ENABLED=false \
    QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1 \
    SELKIES_UI_ICON=/usr/share/icons/hicolor/512x512/apps/wechat.png

RUN mkdir -p /etc/xdg/openbox /config && chown ubuntu:ubuntu /config && \
    usermod -d /config ubuntu && rm -rf /var/lib/apt/lists/*
COPY --from=auth-gateway-builder /out/wechat-auth-gateway /usr/local/bin/wechat-auth-gateway
COPY root/ /
COPY root/defaults/autostart /etc/xdg/openbox/autostart
RUN chmod 755 /usr/local/bin/wechat-auth-gateway /wechat-container-start /etc/service/selkies /etc/service/selkies/run /etc/service/auth-gateway /etc/service/auth-gateway/run && \
    chown -R ubuntu:ubuntu /etc/service
VOLUME /config
WORKDIR /config
EXPOSE 3000 3001
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s --retries=3 \
    CMD prefix="${SELKIES_SUBFOLDER:-${SUBFOLDER:-/}}"; prefix="${prefix#/}"; prefix="${prefix%/}"; \
        url="localhost:${SELKIES_PORT:-${CUSTOM_PORT:-3000}}${prefix:+/${prefix}}/api/health"; \
        curl -fs -o /dev/null "http://$url" || curl -kfsS -o /dev/null "https://$url"
ENTRYPOINT ["/wechat-container-start"]
