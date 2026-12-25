#!/usr/bin/env bash
set -Eeuo pipefail

SERVICE_NAME="iranstock-watcher-go"
SERVICE_FILE="/etc/systemd/system/${SERVICE_NAME}.service"
APP_ROOT="/opt/iranstock-watcher-go"
ENV_FILE="/etc/default/${SERVICE_NAME}"
PURGE=0

[[ "${EUID}" -eq 0 ]] || { echo "Run as root: sudo bash uninstall.sh" >&2; exit 1; }
if [[ "${1:-}" == "--purge" ]]; then PURGE=1; fi

systemctl disable --now "$SERVICE_NAME" 2>/dev/null || true
rm -f "$SERVICE_FILE"
systemctl daemon-reload
systemctl reset-failed "$SERVICE_NAME" 2>/dev/null || true
rm -f "${APP_ROOT}/bin/iranstock-watcher-go" "${APP_ROOT}/bin/iranstock-watcher-go.previous" "${APP_ROOT}/bin/iranstock-password-hash"

if [[ "$PURGE" -eq 1 ]]; then
    read -r -p "This removes source, Go toolchain and service configuration too. Type DELETE to confirm: " answer
    [[ "$answer" == "DELETE" ]] || { echo "Purge cancelled; service has been removed."; exit 0; }
    rm -rf "$APP_ROOT" "/var/lib/${SERVICE_NAME}" "$ENV_FILE"
    if id iranstock-go >/dev/null 2>&1; then userdel iranstock-go || true; fi
    if getent group iranstock-go >/dev/null 2>&1; then groupdel iranstock-go || true; fi
    echo "Service and all project files/configuration removed."
else
    echo "Service removed. Source and configuration were preserved at:"
    echo "  ${APP_ROOT}"
    echo "  ${ENV_FILE}"
    echo "To remove everything, run uninstall.sh --purge and confirm DELETE."
fi
