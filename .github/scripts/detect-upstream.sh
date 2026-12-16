#!/usr/bin/env bash

set -euo pipefail

STATE_FILE="${STATE_FILE:-versions/upstream.env}"
TMP_DIR="$(mktemp -d)"
STAGED_STATE_FILE=""
CHANGE_DETECTED="false"
DOWNLOADED_URL=""
ENV_WECHAT_AMD64_URL="${WECHAT_AMD64_URL-__UNSET__}"
ENV_WECHAT_ARM64_URL="${WECHAT_ARM64_URL-__UNSET__}"

DEFAULT_WECHAT_AMD64_URL="https://dldir1v6.qq.com/weixin/Universal/Linux/WeChatLinux_x86_64.deb"
DEFAULT_WECHAT_ARM64_URL="https://dldir1v6.qq.com/weixin/Universal/Linux/WeChatLinux_arm64.deb"

cleanup() {
  rm -rf "$TMP_DIR"
  if [[ -n "$STAGED_STATE_FILE" ]]; then
    rm -f "$STAGED_STATE_FILE"
  fi
}

trap cleanup EXIT

if [[ -f "$STATE_FILE" ]]; then
  # shellcheck disable=SC1090
  source "$STATE_FILE"
fi

# Keep the tracked URLs before overrides replace them.
PREVIOUS_WECHAT_AMD64_URL="${WECHAT_AMD64_URL:-}"
PREVIOUS_WECHAT_ARM64_URL="${WECHAT_ARM64_URL:-}"

if [[ "$ENV_WECHAT_AMD64_URL" != "__UNSET__" ]]; then
  WECHAT_AMD64_URL="$ENV_WECHAT_AMD64_URL"
fi

if [[ "$ENV_WECHAT_ARM64_URL" != "__UNSET__" ]]; then
  WECHAT_ARM64_URL="$ENV_WECHAT_ARM64_URL"
fi

WECHAT_AMD64_URL="${WECHAT_AMD64_URL:-$DEFAULT_WECHAT_AMD64_URL}"
WECHAT_ARM64_URL="${WECHAT_ARM64_URL:-$DEFAULT_WECHAT_ARM64_URL}"

download_package() {
  local source_path="$1"
  local destination="$2"
  shift 2
  local candidate attempted_url already_attempted
  local -a attempted_urls=()

  for candidate in "$source_path" "$@"; do
    [[ -n "$candidate" ]] || continue
    already_attempted="false"
    for attempted_url in "${attempted_urls[@]}"; do
      if [[ "$candidate" == "$attempted_url" ]]; then
        already_attempted="true"
        break
      fi
    done
    [[ "$already_attempted" == "false" ]] || continue
    attempted_urls+=("$candidate")

    case "$candidate" in
      http://*|https://*)
        # Retry transient failures, but move on immediately for HTTP 403/404.
        if ! curl --fail --silent --show-error --location \
          --connect-timeout 30 --max-time 600 \
          --retry 3 --retry-delay 5 --retry-connrefused \
          -o "$destination" "$candidate"; then
          echo "::warning::Failed to download ${candidate}; trying the next package URL." >&2
          continue
        fi
        ;;
      *)
        if ! cp "$candidate" "$destination"; then
          echo "::warning::Failed to copy ${candidate}; trying the next package URL." >&2
          continue
        fi
        ;;
    esac

    if ! dpkg-deb --info "$destination" >/dev/null 2>&1; then
      echo "::warning::Invalid Debian package from ${candidate}; trying the next package URL." >&2
      continue
    fi

    DOWNLOADED_URL="$candidate"
    if [[ "$candidate" != "$source_path" ]]; then
      echo "::warning::Using fallback package from ${candidate} instead of ${source_path}." >&2
    fi
    return 0
  done

  return 1
}

read_metadata() {
  local package_name="$1"
  local arch="$2"
  local source_path="$3"
  shift 3
  local package_path="$TMP_DIR/${package_name}-${arch}.deb"
  local version_var="${package_name}_${arch}_VERSION"
  local sha_var="${package_name}_${arch}_SHA256"
  local url_var="${package_name}_${arch}_URL"
  local current_version="${!version_var:-}"
  local current_sha="${!sha_var:-}"
  local previous_url_var="PREVIOUS_${url_var}"
  local current_url="${!previous_url_var:-}"
  local detected_version
  local detected_sha

  echo "Checking ${package_name} ${arch} from ${source_path}"
  if ! download_package "$source_path" "$package_path" "$@"; then
    echo "::error::Failed to download a valid package from all configured URLs for ${source_path}." >&2
    return 1
  fi

  detected_version="$(dpkg-deb -f "$package_path" Version)" || return 1
  [[ -n "$detected_version" ]] || return 1
  detected_sha="$(sha256sum "$package_path" | awk '{print $1}')" || return 1

  printf -v "$version_var" '%s' "$detected_version"
  printf -v "$sha_var" '%s' "$detected_sha"
  printf -v "$url_var" '%s' "$DOWNLOADED_URL"

  if [[ "$current_version" != "$detected_version" || "$current_sha" != "$detected_sha" || "$current_url" != "$DOWNLOADED_URL" ]]; then
    CHANGE_DETECTED="true"
  fi
}

read_metadata "WECHAT" "AMD64" "$WECHAT_AMD64_URL" "$PREVIOUS_WECHAT_AMD64_URL" "$DEFAULT_WECHAT_AMD64_URL"
read_metadata "WECHAT" "ARM64" "$WECHAT_ARM64_URL" "$PREVIOUS_WECHAT_ARM64_URL" "$DEFAULT_WECHAT_ARM64_URL"

CHECKED_AT="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
if [[ "$CHANGE_DETECTED" == "true" || ! -f "$STATE_FILE" ]]; then
  WECHAT_LAST_CHECKED_AT="$CHECKED_AT"
fi

NEW_STATE_FILE="$TMP_DIR/upstream.env"
cat > "$NEW_STATE_FILE" <<EOF
# Upstream package state tracked by automation.

WECHAT_AMD64_URL="$WECHAT_AMD64_URL"
WECHAT_ARM64_URL="$WECHAT_ARM64_URL"

WECHAT_AMD64_VERSION="${WECHAT_AMD64_VERSION:-}"
WECHAT_ARM64_VERSION="${WECHAT_ARM64_VERSION:-}"

WECHAT_AMD64_SHA256="${WECHAT_AMD64_SHA256:-}"
WECHAT_ARM64_SHA256="${WECHAT_ARM64_SHA256:-}"

WECHAT_LAST_CHECKED_AT="${WECHAT_LAST_CHECKED_AT:-}"
EOF

state_dir="$(dirname "$STATE_FILE")"
mkdir -p "$state_dir"
if [[ ! -f "$STATE_FILE" ]] || ! cmp -s "$NEW_STATE_FILE" "$STATE_FILE"; then
  STAGED_STATE_FILE="$(mktemp "${state_dir}/.upstream.env.XXXXXX")"
  cp "$NEW_STATE_FILE" "$STAGED_STATE_FILE"
  if [[ -f "$STATE_FILE" ]]; then
    chmod --reference="$STATE_FILE" "$STAGED_STATE_FILE"
  else
    chmod 0644 "$STAGED_STATE_FILE"
  fi
  mv -f "$STAGED_STATE_FILE" "$STATE_FILE"
  STAGED_STATE_FILE=""
fi

echo "Change detected: $CHANGE_DETECTED"
echo "WECHAT_AMD64_VERSION=${WECHAT_AMD64_VERSION:-}"
echo "WECHAT_ARM64_VERSION=${WECHAT_ARM64_VERSION:-}"

if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
  {
    echo "changed=$CHANGE_DETECTED"
    echo "wechat_amd64_version=${WECHAT_AMD64_VERSION:-}"
    echo "wechat_arm64_version=${WECHAT_ARM64_VERSION:-}"
    echo "state_file=$STATE_FILE"
  } >> "$GITHUB_OUTPUT"
fi

if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
  {
    echo "## Upstream Detection"
    echo ""
    echo "- Changed: \`$CHANGE_DETECTED\`"
    echo "- WeChat amd64: \`${WECHAT_AMD64_VERSION:-}\`"
    echo "- WeChat arm64: \`${WECHAT_ARM64_VERSION:-}\`"
    echo "- State file: \`$STATE_FILE\`"
  } >> "$GITHUB_STEP_SUMMARY"
fi
