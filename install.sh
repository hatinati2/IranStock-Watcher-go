#!/usr/bin/env bash
set -Eeuo pipefail

REPO_URL="https://github.com/hatinati2/IranStock-Watcher-go.git"
APP_ROOT="/opt/iranstock-watcher-go"
APP_DIR="${APP_ROOT}/app"
BIN_DIR="${APP_ROOT}/bin"
TOOLCHAIN_DIR="${APP_ROOT}/toolchain"
SERVICE_NAME="iranstock-watcher-go"
SERVICE_FILE="/etc/systemd/system/${SERVICE_NAME}.service"
ENV_FILE="/etc/default/${SERVICE_NAME}"
SERVICE_USER="iranstock-go"
SERVICE_GROUP="iranstock-go"

log() { printf '[iranstock-go] %s\n' "$*"; }
die() { printf '[iranstock-go] ERROR: %s\n' "$*" >&2; exit 1; }

[[ "${EUID}" -eq 0 ]] || die "Run this installer as root."
[[ -r /etc/os-release ]] || die "This installer supports Ubuntu/Debian servers."

for command_name in curl git tar; do
    if ! command -v "$command_name" >/dev/null 2>&1; then
        command -v apt-get >/dev/null 2>&1 || die "Missing $command_name and apt-get is unavailable."
        log "Installing prerequisites"
        apt-get update
        DEBIAN_FRONTEND=noninteractive apt-get install -y ca-certificates curl git tar gzip
        break
    fi
done
command -v systemctl >/dev/null 2>&1 || die "systemd is required."

go_is_supported() {
    local candidate version major minor
    candidate="$(command -v go 2>/dev/null || true)"
    [[ -n "$candidate" ]] || return 1
    version="$("$candidate" env GOVERSION 2>/dev/null || true)"
    [[ "$version" =~ ^go([0-9]+)\.([0-9]+) ]] || return 1
    major="${BASH_REMATCH[1]}"
    minor="${BASH_REMATCH[2]}"
    (( major > 1 || (major == 1 && minor >= 22) ))
}

if go_is_supported; then
    GO_BIN="$(command -v go)"
    log "Using installed Go: $("$GO_BIN" env GOVERSION)"
else
    machine="$(uname -m)"
    case "$machine" in
        x86_64|amd64) arch="amd64" ;;
        aarch64|arm64) arch="arm64" ;;
        *) die "Unsupported CPU architecture: $machine (supported: amd64, arm64)." ;;
    esac
    version="$(curl -fsSL 'https://go.dev/VERSION?m=text' | sed -n '1p')"
    [[ "$version" =~ ^go[0-9]+\.[0-9]+(\.[0-9]+)?$ ]] || die "Could not determine the current stable Go version."
    archive="${version}.linux-${arch}.tar.gz"
    log "Downloading official Go toolchain ${version} for linux/${arch}"
    mkdir -p "$TOOLCHAIN_DIR"
    temp_dir="$(mktemp -d)"
    if ! curl -fL --retry 3 --connect-timeout 15 "https://go.dev/dl/${archive}" -o "${temp_dir}/${archive}"; then
        rm -rf "$temp_dir"
        die "Go toolchain download failed."
    fi
    rm -rf "${TOOLCHAIN_DIR}/go"
    mkdir -p "${TOOLCHAIN_DIR}/go"
    tar -xzf "${temp_dir}/${archive}" -C "${TOOLCHAIN_DIR}/go" --strip-components=1
    rm -rf "$temp_dir"
    export GOROOT="${TOOLCHAIN_DIR}/go"
    export PATH="${GOROOT}/bin:${PATH}"
    GO_BIN="${GOROOT}/bin/go"
fi
export GOTOOLCHAIN=local

if ! getent group "$SERVICE_GROUP" >/dev/null 2>&1; then
    groupadd --system "$SERVICE_GROUP"
fi
if ! id "$SERVICE_USER" >/dev/null 2>&1; then
    useradd --system --gid "$SERVICE_GROUP" --home-dir "/var/lib/${SERVICE_NAME}" --shell /usr/sbin/nologin "$SERVICE_USER"
fi

mkdir -p "$APP_ROOT" "$BIN_DIR" "$TOOLCHAIN_DIR" "/var/lib/${SERVICE_NAME}"
if [[ -d "${APP_DIR}/.git" ]]; then
    [[ -z "$(git -C "$APP_DIR" status --porcelain)" ]] || die "Existing source has local changes: ${APP_DIR}"
    git -C "$APP_DIR" fetch --prune origin main
    git -C "$APP_DIR" checkout -B main origin/main
else
    [[ ! -e "$APP_DIR" ]] || die "Path exists but is not a Git repository: ${APP_DIR}"
    git clone --depth 1 --branch main "$REPO_URL" "$APP_DIR"
fi

log "Building Go application"
tmp_binary="${BIN_DIR}/.iranstock-watcher-go.new"
(cd "$APP_DIR" && "$GO_BIN" build -trimpath -ldflags="-s -w" -o "$tmp_binary" ./cmd/server)
chmod 0755 "$tmp_binary"
chown root:root "$tmp_binary"
mv -f "$tmp_binary" "${BIN_DIR}/iranstock-watcher-go"

if [[ ! -f "$ENV_FILE" ]]; then
    install -d -m 0755 /etc/default
    cat > "$ENV_FILE" <<'ENV'
# HTTP only. Listen on all IPv4 interfaces; port is configurable.
HTTP_ADDR=0.0.0.0:8080
ENV
    chmod 0644 "$ENV_FILE"
fi

# Migrate only the previous installer default; preserve any administrator-selected address or port.
if grep -qx 'HTTP_ADDR=127.0.0.1:8080' "$ENV_FILE"; then
    sed -i 's/^HTTP_ADDR=127\.0\.0\.1:8080$/HTTP_ADDR=0.0.0.0:8080/' "$ENV_FILE"
fi

cat > "$SERVICE_FILE" <<UNIT
[Unit]
Description=IranStock Watcher Go (HTTP only)
After=network.target
Wants=network.target

[Service]
Type=simple
User=${SERVICE_USER}
Group=${SERVICE_GROUP}
WorkingDirectory=${APP_DIR}
EnvironmentFile=-${ENV_FILE}
Environment=HOME=/var/lib/${SERVICE_NAME}
Environment=GOTOOLCHAIN=local
ExecStart=${BIN_DIR}/iranstock-watcher-go
Restart=on-failure
RestartSec=3
TimeoutStopSec=15
KillSignal=SIGTERM
StateDirectory=${SERVICE_NAME}
UMask=0027

NoNewPrivileges=true
PrivateTmp=true
PrivateDevices=true
ProtectSystem=strict
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
LockPersonality=true
RestrictSUIDSGID=true
RestrictRealtime=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6

StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
UNIT

chown -R root:root "$APP_DIR" "$BIN_DIR" "$TOOLCHAIN_DIR"
chmod 0755 "$APP_DIR" "$BIN_DIR"
systemctl daemon-reload
systemctl enable --now "$SERVICE_NAME"

# shellcheck disable=SC1090
source "$ENV_FILE"
HTTP_ADDR="${HTTP_ADDR:-0.0.0.0:8080}"
HEALTH_PORT="${HTTP_ADDR##*:}"
for attempt in $(seq 1 20); do
    if curl -fsS --max-time 2 "http://127.0.0.1:${HEALTH_PORT}/healthz" >/dev/null; then
        log "Installation completed and local HTTP health check passed."
        break
    fi
    if [[ "$attempt" -eq 20 ]]; then
        systemctl --no-pager --full status "$SERVICE_NAME" || true
        die "Service did not pass its local HTTP health check."
    fi
    sleep 1
done

cat <<INFO

Installed:
  Service: ${SERVICE_NAME}
  Source:  ${APP_DIR}
  Binary:  ${BIN_DIR}/iranstock-watcher-go
  Config:  ${ENV_FILE}
  Bind:    ${HTTP_ADDR}
  Check:   http://127.0.0.1:${HEALTH_PORT}/healthz

No firewall rules were changed. The HTTP listener binds to all IPv4 interfaces by default.
The project uses an HTTP listener only; HTTPS listeners, WebSocket and tunnels are not enabled.
INFO
