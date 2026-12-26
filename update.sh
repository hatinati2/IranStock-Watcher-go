#!/usr/bin/env bash
set -Eeuo pipefail

APP_DIR="/opt/iranstock-watcher-go/app"
BIN_DIR="/opt/iranstock-watcher-go/bin"
TOOLCHAIN_DIR="/opt/iranstock-watcher-go/toolchain/go"
SERVICE_NAME="iranstock-watcher-go"
ENV_FILE="/etc/default/${SERVICE_NAME}"
BINARY="${BIN_DIR}/iranstock-watcher-go"

log() { printf '[iranstock-go-update] %s\n' "$*"; }
go_version_is_supported() {
    local version="${1:-}" major minor
    [[ "$version" =~ ^go([0-9]+)\.([0-9]+) ]] || return 1
    major="${BASH_REMATCH[1]}"
    minor="${BASH_REMATCH[2]}"
    (( major > 1 || (major == 1 && minor >= 22) ))
}
die() { printf '[iranstock-go-update] ERROR: %s\n' "$*" >&2; exit 1; }

[[ "${EUID}" -eq 0 ]] || die "Run as root: sudo bash ${APP_DIR}/update.sh"
[[ -d "${APP_DIR}/.git" ]] || die "Source repository not found: ${APP_DIR}"
systemctl cat "$SERVICE_NAME" >/dev/null 2>&1 || die "Service is not installed. Run install.sh first."
command -v git >/dev/null 2>&1 || die "git is required."
command -v curl >/dev/null 2>&1 || die "curl is required."

if [[ -x "${TOOLCHAIN_DIR}/bin/go" ]]; then
    export GOROOT="$TOOLCHAIN_DIR"
    export PATH="${GOROOT}/bin:${PATH}"
elif command -v go >/dev/null 2>&1; then
    version="$(go env GOVERSION 2>/dev/null || true)"
    go_version_is_supported "$version" || die "Go 1.22+ is required. Re-run install.sh."
else
    die "Go toolchain not found. Re-run install.sh."
fi
export GOTOOLCHAIN=local
GO_BIN="$(command -v go)"

[[ -x "$BINARY" ]] || die "Installed binary not found: ${BINARY}"
[[ -f "$ENV_FILE" ]] || die "Service environment file not found: ${ENV_FILE}"
# shellcheck disable=SC1090
source "$ENV_FILE"
[[ -n "${ADMIN_USER:-}" && -n "${ADMIN_PASSWORD_HASH:-}" && -n "${SESSION_SECRET:-}" ]] || die "Go admin login is not configured. Run install.sh interactively before updating this release."
[[ -z "$(git -C "$APP_DIR" status --porcelain)" ]] || die "Source directory has local changes. Refusing to overwrite them."

was_active=0
systemctl is-active --quiet "$SERVICE_NAME" && was_active=1
old_commit="$(git -C "$APP_DIR" rev-parse HEAD)"
old_binary="${BIN_DIR}/iranstock-watcher-go.previous"
new_binary="${BIN_DIR}/.iranstock-watcher-go.new.$$"
cleanup() { rm -f "$new_binary"; }
trap cleanup EXIT

log "Fetching latest main branch"
git -C "$APP_DIR" fetch --prune origin main
git -C "$APP_DIR" checkout main
git -C "$APP_DIR" pull --ff-only origin main

log "Building updated binary"
if ! (cd "$APP_DIR" && "$GO_BIN" build -trimpath -ldflags="-s -w" -o "$new_binary" ./cmd/server); then
    log "Build failed; restoring source revision ${old_commit}"
    git -C "$APP_DIR" reset --hard "$old_commit"
    die "Build failed. Previous binary and service have been left untouched."
fi
chmod 0755 "$new_binary"
cp -f "$BINARY" "$old_binary"
mv -f "$new_binary" "$BINARY"

# Migrate defaults from older releases without overwriting custom settings.
if grep -qx 'HTTP_ADDR=127.0.0.1:8080' "$ENV_FILE"; then
    sed -i 's/^HTTP_ADDR=127\.0\.0\.1:8080$/HTTP_ADDR=0.0.0.0:8080/' "$ENV_FILE"
fi
if ! grep -q '^PANEL_PATH=' "$ENV_FILE"; then
    printf '\nPANEL_PATH=/iranstock\n' >> "$ENV_FILE"
fi
# shellcheck disable=SC1090
source "$ENV_FILE"
HTTP_ADDR="${HTTP_ADDR:-0.0.0.0:8080}"
PANEL_PATH="${PANEL_PATH:-/iranstock}"
PANEL_PATH="${PANEL_PATH%/}"
HEALTH_PORT="${HTTP_ADDR##*:}"

if [[ "$was_active" -eq 1 ]]; then
    log "Restarting previously active service"
    if ! systemctl restart "$SERVICE_NAME"; then
        mv -f "$old_binary" "$BINARY"
        git -C "$APP_DIR" reset --hard "$old_commit"
        systemctl restart "$SERVICE_NAME" || true
        die "Restart failed; previous binary and source revision restored."
    fi

    healthy=0
    for attempt in $(seq 1 15); do
        if systemctl is-active --quiet "$SERVICE_NAME" && curl -fsS --max-time 2 "http://127.0.0.1:${HEALTH_PORT}${PANEL_PATH}/healthz" >/dev/null; then
            healthy=1
            break
        fi
        sleep 1
    done

    if [[ "$healthy" -ne 1 ]]; then
        log "Health check failed; rolling back source and binary"
        mv -f "$old_binary" "$BINARY"
        git -C "$APP_DIR" reset --hard "$old_commit"
        systemctl restart "$SERVICE_NAME" || true
        die "Update rolled back because the local HTTP health check failed."
    fi
    rm -f "$old_binary"
    log "Update completed; service is active and local HTTP health check passed."
else
    rm -f "$old_binary"
    log "Update completed. Service was inactive before update and remains stopped."
fi

git -C "$APP_DIR" log -1 --oneline
