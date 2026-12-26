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

read_tty_default() {
    local prompt="$1" default="$2" value=""
    if [[ -r /dev/tty ]]; then
        read -r -p "${prompt} [${default}]: " value </dev/tty || true
    fi
    printf '%s' "${value:-$default}"
}

read_tty_secret() {
    local prompt="$1" value=""
    [[ -r /dev/tty ]] || return 1
    read -r -s -p "$prompt" value </dev/tty || return 1
    printf '\n' >/dev/tty
    printf '%s' "$value"
}

set_env_value() {
    local key="$1" value="$2" temp_file
    temp_file="$(mktemp)"
    if [[ -f "$ENV_FILE" ]]; then
        grep -v "^${key}=" "$ENV_FILE" > "$temp_file" || true
    fi
    printf "%s='%s'\n" "$key" "$value" >> "$temp_file"
    install -m 0600 -o root -g root "$temp_file" "$ENV_FILE"
    rm -f "$temp_file"
}

normalize_panel_path() {
    local value="$1" segment
    [[ "$value" == /* ]] || value="/$value"
    value="${value%/}"
    [[ "$value" =~ ^/[A-Za-z0-9._~/-]+$ ]] || return 1
    [[ "$value" != *"//"* ]] || return 1
    IFS='/' read -r -a segments <<< "${value#/}"
    for segment in "${segments[@]}"; do
        [[ -n "$segment" && "$segment" != "." && "$segment" != ".." ]] || return 1
    done
    printf '%s' "$value"
}

validate_port() {
    [[ "$1" =~ ^[0-9]{1,5}$ ]] || return 1
    (( 10#$1 >= 1 && 10#$1 <= 65535 ))
}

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

go_version_is_supported() {
    local version="${1:-}" major minor
    [[ "$version" =~ ^go([0-9]+)\.([0-9]+) ]] || return 1
    major="${BASH_REMATCH[1]}"
    minor="${BASH_REMATCH[2]}"
    (( major > 1 || (major == 1 && minor >= 22) ))
}

go_is_supported() {
    local candidate version
    candidate="$(command -v go 2>/dev/null || true)"
    [[ -n "$candidate" ]] || return 1
    version="$("$candidate" env GOVERSION 2>/dev/null || true)"
    go_version_is_supported "$version"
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
    go_version_is_supported "$version" || die "Could not determine a supported stable Go version."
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
tmp_hash_binary="${BIN_DIR}/.iranstock-password-hash.new"
(cd "$APP_DIR" && "$GO_BIN" build -trimpath -ldflags="-s -w" -o "$tmp_binary" ./cmd/server)
(cd "$APP_DIR" && "$GO_BIN" build -trimpath -ldflags="-s -w" -o "$tmp_hash_binary" ./cmd/password-hash)
chmod 0755 "$tmp_binary" "$tmp_hash_binary"
chown root:root "$tmp_binary" "$tmp_hash_binary"
mv -f "$tmp_binary" "${BIN_DIR}/iranstock-watcher-go"
mv -f "$tmp_hash_binary" "${BIN_DIR}/iranstock-password-hash"

install -d -m 0755 /etc/default
if [[ ! -f "$ENV_FILE" ]]; then
    port="$(read_tty_default "HTTP port" "8080")"
    validate_port "$port" || die "Invalid TCP port: $port"
    path_input="$(read_tty_default "Panel URL path (without host and port)" "iranstock")"
    panel_path="$(normalize_panel_path "$path_input")" || die "Invalid panel path. Use letters, numbers, dot, dash, underscore or tilde."
    cat > "$ENV_FILE" <<ENV
# HTTP only; the listener binds to all IPv4 interfaces.
HTTP_ADDR=0.0.0.0:${port}
PANEL_PATH=${panel_path}
ENV
    chmod 0600 "$ENV_FILE"
else
    if grep -qx 'HTTP_ADDR=127.0.0.1:8080' "$ENV_FILE"; then
        sed -i 's/^HTTP_ADDR=127\.0\.0\.1:8080$/HTTP_ADDR=0.0.0.0:8080/' "$ENV_FILE"
    fi
    if ! grep -q '^PANEL_PATH=' "$ENV_FILE"; then
        path_input="$(read_tty_default "Panel URL path (without host and port)" "iranstock")"
        panel_path="$(normalize_panel_path "$path_input")" || die "Invalid panel path. Use letters, numbers, dot, dash, underscore or tilde."
        printf '\nPANEL_PATH=%s\n' "$panel_path" >> "$ENV_FILE"
    fi
fi

# shellcheck disable=SC1090
source "$ENV_FILE"
HTTP_ADDR="${HTTP_ADDR:-0.0.0.0:8080}"
PANEL_PATH="$(normalize_panel_path "${PANEL_PATH:-/iranstock}")" || die "Invalid PANEL_PATH in ${ENV_FILE}"
HEALTH_PORT="${HTTP_ADDR##*:}"

# Configure Go administrator credentials separately from the Python app.
ADMIN_USER="${ADMIN_USER:-}"
ADMIN_PASSWORD_HASH="${ADMIN_PASSWORD_HASH:-}"
SESSION_SECRET="${SESSION_SECRET:-}"

if [[ -z "$ADMIN_USER" ]]; then
    ADMIN_USER="$(read_tty_default "Go panel admin username" "admin")"
fi
[[ "$ADMIN_USER" =~ ^[A-Za-z0-9_.-]{3,48}$ ]] || die "Admin username must be 3-48 letters, numbers, dot, dash or underscore."

if [[ -z "$ADMIN_PASSWORD_HASH" ]]; then
    [[ -r /dev/tty ]] || die "Admin password is not configured. Run install.sh interactively or set ADMIN_PASSWORD_HASH in the environment file."
    admin_password="$(read_tty_secret "Choose Go panel admin password (minimum 12 characters): ")" || die "Could not read admin password."
    admin_password_confirm="$(read_tty_secret "Confirm Go panel admin password: ")" || die "Could not read password confirmation."
    [[ "${#admin_password}" -ge 12 ]] || die "Admin password must contain at least 12 characters."
    [[ "$admin_password" == "$admin_password_confirm" ]] || die "Admin password confirmation does not match."
    ADMIN_PASSWORD_HASH="$(printf '%s' "$admin_password" | "${BIN_DIR}/iranstock-password-hash")" || die "Could not hash admin password."
    unset admin_password admin_password_confirm
fi

if [[ -z "$SESSION_SECRET" ]]; then
    SESSION_SECRET="$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')"
fi
[[ "${#SESSION_SECRET}" -ge 32 ]] || die "SESSION_SECRET must contain at least 32 characters."

set_env_value ADMIN_USER "$ADMIN_USER"
set_env_value ADMIN_PASSWORD_HASH "$ADMIN_PASSWORD_HASH"
set_env_value SESSION_SECRET "$SESSION_SECRET"
chmod 0600 "$ENV_FILE"
chown root:root "$ENV_FILE"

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
Environment=DATA_DIR=/var/lib/${SERVICE_NAME}/data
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

for attempt in $(seq 1 20); do
    if curl -fsS --max-time 2 "http://127.0.0.1:${HEALTH_PORT}${PANEL_PATH}/healthz" >/dev/null; then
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
  Panel:   http://SERVER-IP:${HEALTH_PORT}${PANEL_PATH}/
  Health:  http://127.0.0.1:${HEALTH_PORT}${PANEL_PATH}/healthz

No firewall rules were changed. The HTTP listener binds to all IPv4 interfaces by default.
The HTTP login page is available. The manager password is stored as a hash in a root-only environment file.
INFO
