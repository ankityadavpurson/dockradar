#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────
#  uninstall.sh - removes a native DockRadar install (Linux and macOS)
#
#  Undoes what install.sh set up: the hub and agent services (systemd on
#  Linux, per-user LaunchAgents on macOS) and their binaries.
#
#  Uninstall (keeps configuration, data and logs):
#    Linux:  curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/uninstall.sh | sudo bash
#    macOS:  curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/uninstall.sh | bash
#
#  Offline, from the installed copy:
#    Linux:  sudo bash /usr/local/share/dockradar/uninstall.sh
#    macOS:  bash ~/Library/Application\ Support/DockRadar/uninstall.sh
#
#  Options (when piping, pass them after "bash -s --"):
#    --purge   also delete configuration, data (database, keys, compose files) and logs (asks first)
#    --yes     do not ask for confirmation
#
#  Written for bash 3.2+ (the bash that ships with macOS).
# ─────────────────────────────────────────────────────────────

set -euo pipefail

GREEN='\033[0;32m'
CYAN='\033[0;36m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
NC='\033[0m'

info()    { echo -e "${CYAN}[DockRadar]${NC} $1"; }
success() { echo -e "${GREEN}[DockRadar]${NC} $1"; }
warn()    { echo -e "${YELLOW}[DockRadar]${NC} $1"; }
error()   { echo -e "${RED}[DockRadar]${NC} $1" >&2; exit 1; }

usage() {
    if [ -f "$0" ]; then
        awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "$0"
    else
        echo "Usage: uninstall.sh [--purge] [--yes]"
    fi
    exit 0
}

PURGE=false
ASSUME_YES=false
while [ $# -gt 0 ]; do
    case "$1" in
        --purge)  PURGE=true; shift ;;
        -y|--yes) ASSUME_YES=true; shift ;;
        -h|--help) usage ;;
        *) error "Unknown option: $1 (see --help)" ;;
    esac
done

case "$(uname -s)" in
    Linux)  OS="linux" ;;
    Darwin) OS="darwin" ;;
    *)      error "Unsupported operating system: $(uname -s)" ;;
esac

if [ "$OS" = "linux" ]; then
    [ "$(id -u)" -eq 0 ] || error "Run as root: sudo bash uninstall.sh"
    DATA_PATHS=(/etc/dockradar /var/lib/dockradar /var/lib/dockradar-agent /var/log/dockradar)
else
    [ -n "${HOME:-}" ] || error "HOME is not set."
    SUPPORT_DIR="$HOME/Library/Application Support/DockRadar"
    DATA_PATHS=("$SUPPORT_DIR" "$HOME/Library/Logs/DockRadar")
fi

if [ "$PURGE" = true ] && [ "$ASSUME_YES" = false ]; then
    [ -r /dev/tty ] || error "--purge deletes your configuration and data. Without a terminal to confirm, add --yes."
    warn "--purge deletes: ${DATA_PATHS[*]}"
    warn "That includes the database, the encryption key and stored compose files - it can't be undone."
    printf 'Type "delete" to continue: ' > /dev/tty
    read -r answer < /dev/tty
    [ "$answer" = "delete" ] || error "Cancelled."
fi

if [ "$OS" = "linux" ]; then
    for svc in dockradar dockradar-agent; do
        if [ -f "/etc/systemd/system/$svc.service" ]; then
            systemctl disable --now "$svc" </dev/null 2>/dev/null || true
            rm -f "/etc/systemd/system/$svc.service"
            info "Removed the $svc service."
        fi
    done
    systemctl daemon-reload
    rm -f /usr/local/bin/dockradar /usr/local/bin/dockradar-agent
    rm -rf /usr/local/share/dockradar /opt/dockradar
    for u in dockradar dockradar-agent; do
        if [ "$PURGE" = true ] && id "$u" >/dev/null 2>&1; then userdel "$u" 2>/dev/null || true; fi
    done
else
    for label in com.dockradar com.dockradar.agent; do
        plist="$HOME/Library/LaunchAgents/$label.plist"
        if [ -f "$plist" ]; then
            launchctl bootout "gui/$(id -u)/$label" </dev/null 2>/dev/null || true
            rm -f "$plist"
            info "Removed the $label LaunchAgent."
        fi
    done
    rm -rf "${SUPPORT_DIR:?}/bin" "${SUPPORT_DIR:?}"/app-* "${SUPPORT_DIR:?}/current" "${SUPPORT_DIR:?}/venv" "${SUPPORT_DIR:?}/uninstall.sh"
fi

if [ "$PURGE" = true ]; then
    rm -rf "${DATA_PATHS[@]}"
    success "DockRadar, its configuration and its data are removed."
else
    success "DockRadar is removed. Configuration and data are kept in: ${DATA_PATHS[*]}"
    info "Run with --purge to delete them too."
fi
