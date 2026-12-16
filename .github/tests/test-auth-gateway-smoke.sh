#!/bin/bash
# Run against a locally built image: bash .github/tests/test-auth-gateway-smoke.sh IMAGE
set -euo pipefail

image=${1:?Pass the local image tag}

work=$(mktemp -d)
volume=$(docker volume create)
container=
neg_container="wechat-auth-smoke-neg-$$"

feishu_app_id="cli_smoke_test_app_id"
feishu_app_secret="smoke-secret-feishu-9f8e7d6c5b4a"
pelorus_token="smoke-secret-pelorus-1a2b3c4d5e6f"
allowed_open_id="ou_smoke_allowed_user"

cleanup() {
    docker rm -f "$neg_container" >/dev/null 2>&1 || true
    if [[ -n $container ]]; then
        docker rm -f "$container" >/dev/null 2>&1 || true
    fi
    docker volume rm "$volume" >/dev/null 2>&1 || true
    rm -rf "$work"
}
trap cleanup EXIT

fail() {
    echo "FAIL: $*" >&2
    if [[ -n $container ]]; then
        echo "--- container logs (redacted) ---" >&2
        docker logs "$container" 2>&1 \
            | sed -e "s/${feishu_app_secret}/[REDACTED_FEISHU_SECRET]/g" \
                  -e "s/${pelorus_token}/[REDACTED_PELORUS_TOKEN]/g" \
            | tail -n 80 >&2 || true
    fi
    exit 1
}

# 1. Single-image content verification: pcmanfm & auth gateway present, QQ removed.
echo "[1/4] Verifying single-image contents (pcmanfm present, QQ absent)..."
docker run --rm --network none --entrypoint /bin/bash "$image" -eu -c '
    command -v pcmanfm >/dev/null
    command -v wechat-auth-gateway >/dev/null
    ! command -v qq >/dev/null
    [[ ! -e /usr/bin/qq && ! -e /opt/QQ && ! -e /scripts/qq ]]
'

# 2. Fail-Closed negative checks (must exit quickly with non-zero status and zero secret leakage).
echo "[2/4] Verifying Feishu auth gateway fail-closed checks..."

expect_fail_closed() {
    local desc=$1
    local expected_pattern=$2
    shift 2

    docker rm -f "$neg_container" >/dev/null 2>&1 || true
    local rc=0
    timeout --signal=TERM 20 docker run --rm --name "$neg_container" --network none \
        -v "$volume:/config" -e PUID=1000 -e PGID=100 "$@" "$image" \
        >"$work/neg.out" 2>&1 || rc=$?
    docker rm -f "$neg_container" >/dev/null 2>&1 || true

    if (( rc == 0 )); then
        cat "$work/neg.out" >&2
        fail "$desc: container unexpectedly exited 0"
    fi
    if (( rc == 124 )); then
        cat "$work/neg.out" >&2
        fail "$desc: container timed out instead of failing closed quickly"
    fi
    if ! grep -Eqi "$expected_pattern" "$work/neg.out"; then
        cat "$work/neg.out" >&2
        fail "$desc: output did not match expected error pattern '$expected_pattern'"
    fi
    if grep -Fq "$feishu_app_secret" "$work/neg.out"; then
        fail "$desc: output leaked FEISHU_APP_SECRET"
    fi
}

# 2a. Missing allowlist with valid App ID/Secret
expect_fail_closed \
    "Feishu enabled without allowlist" \
    "allowlist" \
    -e PASSWORD= \
    -e FEISHU_AUTH_ENABLED=true \
    -e FEISHU_APP_ID="$feishu_app_id" \
    -e FEISHU_APP_SECRET="$feishu_app_secret"

# 2b. Missing FEISHU_APP_SECRET
expect_fail_closed \
    "Feishu enabled without FEISHU_APP_SECRET" \
    "FEISHU_APP_SECRET" \
    -e PASSWORD= \
    -e FEISHU_AUTH_ENABLED=true \
    -e FEISHU_APP_ID="$feishu_app_id" \
    -e FEISHU_ALLOWED_OPEN_IDS="$allowed_open_id"

# 2c. Emergency password fallback enabled without PASSWORD
expect_fail_closed \
    "Password fallback enabled without PASSWORD" \
    "FEISHU_ALLOW_PASSWORD_FALLBACK" \
    -e PASSWORD= \
    -e FEISHU_AUTH_ENABLED=true \
    -e FEISHU_APP_ID="$feishu_app_id" \
    -e FEISHU_APP_SECRET="$feishu_app_secret" \
    -e FEISHU_ALLOWED_OPEN_IDS="$allowed_open_id" \
    -e FEISHU_ALLOW_PASSWORD_FALLBACK=true

# 3. Feishu runtime validation without PASSWORD (allowlist + PELORUS_API_TOKEN).
echo "[3/4] Starting container in Feishu OAuth mode (without PASSWORD)..."
container=$(docker run -d --network none --shm-size 1g -v "$volume:/config" \
    -e PUID=1000 -e PGID=100 \
    -e PASSWORD= \
    -e FEISHU_AUTH_ENABLED=true \
    -e FEISHU_APP_ID="$feishu_app_id" \
    -e FEISHU_APP_SECRET="$feishu_app_secret" \
    -e FEISHU_ALLOWED_OPEN_IDS="$allowed_open_id" \
    -e PELORUS_API_TOKEN="$pelorus_token" \
    -e ENABLE_WECHAT_AUTO_LOGIN=false \
    -e SELKIES_ENABLE_DUAL_MODE=false \
    "$image")

ready=false
for ((attempt=0; attempt<60; attempt++)); do
    if [[ $(docker inspect -f '{{.State.Running}}' "$container" 2>/dev/null || echo false) != true ]]; then
        fail "Feishu-mode container exited prematurely during startup"
    fi
    http_health=$(docker exec "$container" curl -s --max-time 2 -o /dev/null -w '%{http_code}' http://localhost:3000/api/health 2>/dev/null || true)
    https_health=$(docker exec "$container" curl -ks --max-time 2 -o /dev/null -w '%{http_code}' https://localhost:3001/api/health 2>/dev/null || true)
    # Wait until both listeners report healthy and Pelorus responds 200.
    if [[ $http_health == 200 && $https_health == 200 ]]; then
        if docker exec "$container" curl -ksf --max-time 2 \
            -H "Authorization: Bearer ${pelorus_token}" \
            https://localhost:3001/api/pelorus/desktop >/dev/null 2>&1; then
            ready=true
            break
        fi
    fi
    sleep 1
done

if [[ $ready != true ]]; then
    fail "Timed out waiting for auth-gateway health and Pelorus readiness"
fi

echo "[4/4] Running Feishu gateway, Pelorus scope, loopback isolation, and log redaction assertions..."

# 3a. Health endpoints on HTTP 3000 and HTTPS 3001
http_health_code=$(docker exec "$container" curl -sS --max-time 5 -o /dev/null -w '%{http_code}' http://localhost:3000/api/health)
[[ $http_health_code == 200 ]] || fail "Expected HTTP /api/health 200, got $http_health_code"

https_health_code=$(docker exec "$container" curl -ksS --max-time 5 -o /dev/null -w '%{http_code}' https://localhost:3001/api/health)
[[ $https_health_code == 200 ]] || fail "Expected HTTPS /api/health 200, got $https_health_code"

# 3b. Unauthenticated browser navigation on HTTP 3000 redirects (302) to /auth/login
docker exec "$container" curl -sS --max-time 5 -H 'Accept: text/html' -D - -o /dev/null http://localhost:3000/ > "$work/root.headers"
python3 - "$work/root.headers" <<'PY'
import sys

with open(sys.argv[1], "r", encoding="utf-8", errors="replace") as fh:
    lines = [line.rstrip("\r\n") for line in fh]

if not lines or " 302 " not in lines[0]:
    raise SystemExit(f"Expected 302 on GET /, got: {lines[0] if lines else '<empty>'}")

location = ""
for line in lines[1:]:
    if ":" in line:
        k, v = line.split(":", 1)
        if k.strip().lower() == "location":
            location = v.strip()
            break

if not (location == "/auth/login" or location.startswith("/auth/login?")):
    raise SystemExit(f"Expected Location to /auth/login, got: {location!r}")
PY

# 3c. Login page on HTTPS 3001 returns 200 with Feishu login link and no password form
docker exec "$container" curl -ksS --max-time 5 -w '\n%{http_code}' https://localhost:3001/auth/login > "$work/login.out"
login_code=$(tail -n1 "$work/login.out")
sed '$d' "$work/login.out" > "$work/login.html"
[[ $login_code == 200 ]] || fail "Expected GET /auth/login 200, got $login_code"
grep -Fq '/auth/feishu/login' "$work/login.html" || fail "Login page missing /auth/feishu/login link"
if grep -Eqi '(/auth/password|<form|name="password")' "$work/login.html"; then
    fail "Login page unexpectedly rendered a password login form when fallback is disabled"
fi

# 3d. POST /auth/password returns 403 when emergency password fallback is disabled
pw_post_code=$(docker exec "$container" curl -ksS --max-time 5 -X POST -o /dev/null -w '%{http_code}' https://localhost:3001/auth/password)
[[ $pw_post_code == 403 ]] || fail "Expected POST /auth/password 403, got $pw_post_code"

# 3e. /api/pelorus/desktop requires valid Bearer token (401 without or wrong token, 200 + JSON with windows)
pelorus_unauth_code=$(docker exec "$container" curl -ksS --max-time 5 -o /dev/null -w '%{http_code}' https://localhost:3001/api/pelorus/desktop)
[[ $pelorus_unauth_code == 401 ]] || fail "Expected unauthenticated /api/pelorus/desktop 401, got $pelorus_unauth_code"

pelorus_bad_code=$(docker exec "$container" curl -ksS --max-time 5 \
    -H 'Authorization: Bearer invalid-smoke-token' \
    -o /dev/null -w '%{http_code}' https://localhost:3001/api/pelorus/desktop)
[[ $pelorus_bad_code == 401 ]] || fail "Expected wrong-token /api/pelorus/desktop 401, got $pelorus_bad_code"

docker exec "$container" curl -ksS --max-time 5 \
    -H "Authorization: Bearer ${pelorus_token}" \
    -w '\n%{http_code}' https://localhost:3001/api/pelorus/desktop > "$work/pelorus.out"
pelorus_ok_code=$(tail -n1 "$work/pelorus.out")
sed '$d' "$work/pelorus.out" > "$work/pelorus.json"
[[ $pelorus_ok_code == 200 ]] || fail "Expected valid-token /api/pelorus/desktop 200, got $pelorus_ok_code"
python3 - "$work/pelorus.json" <<'PY'
import json
import sys

with open(sys.argv[1], "r", encoding="utf-8") as fh:
    data = json.load(fh)
if not isinstance(data, dict) or not isinstance(data.get("windows"), list):
    raise SystemExit(f"Expected JSON object with list field 'windows', got: {data!r}")
PY

# 3f. Token scope isolation: PELORUS_API_TOKEN must NOT authorize /api/status
status_scope_code=$(docker exec "$container" curl -ksS --max-time 5 \
    -H "Authorization: Bearer ${pelorus_token}" \
    -o /dev/null -w '%{http_code}' https://localhost:3001/api/status)
[[ $status_scope_code == 401 ]] || fail "Expected /api/status with PELORUS_API_TOKEN to return 401, got $status_scope_code"

# 3g. Loopback-only binding & internal Basic Auth defense-in-depth on port 18080
docker exec -i "$container" python3 - <<'PY'
import socket
import struct

target_port = 18080
listeners = []

def parse_proc_net(path, family):
    try:
        with open(path, "r", encoding="utf-8") as fh:
            lines = fh.readlines()[1:]
    except FileNotFoundError:
        return
    for line in lines:
        parts = line.split()
        if len(parts) < 4:
            continue
        local_addr, state = parts[1], parts[3]
        if state != "0A":  # TCP_LISTEN
            continue
        ip_hex, port_hex = local_addr.split(":")
        port = int(port_hex, 16)
        if port != target_port:
            continue
        if family == socket.AF_INET:
            raw = struct.pack("=I", int(ip_hex, 16))
        else:
            raw = b"".join(struct.pack("=I", int(ip_hex[i:i + 8], 16)) for i in range(0, 32, 8))
        listeners.append(socket.inet_ntop(family, raw))

parse_proc_net("/proc/net/tcp", socket.AF_INET)
parse_proc_net("/proc/net/tcp6", socket.AF_INET6)

if not listeners:
    raise SystemExit(f"No listening socket found on internal port {target_port}")
non_loopback = [addr for addr in listeners if addr != "127.0.0.1"]
if non_loopback:
    raise SystemExit(f"Internal port {target_port} must only bind 127.0.0.1, found: {listeners}")
PY

internal_anon_code=$(docker exec "$container" curl -sS --max-time 5 -o /dev/null -w '%{http_code}' http://127.0.0.1:18080/api/pelorus/desktop)
[[ $internal_anon_code == 401 ]] || fail "Expected anonymous internal 127.0.0.1:18080/api/pelorus/desktop 401, got $internal_anon_code"

# 3h. Ensure container logs contain no plaintext secrets
docker logs "$container" >"$work/container.log" 2>&1
if grep -Fq "$feishu_app_secret" "$work/container.log"; then
    fail "Container logs leaked FEISHU_APP_SECRET"
fi
if grep -Fq "$pelorus_token" "$work/container.log"; then
    fail "Container logs leaked PELORUS_API_TOKEN"
fi

echo "Auth gateway smoke checks passed"
