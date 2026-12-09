#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────
#  install.sh - native installer for DockRadar (Linux and macOS)
#
#  Installs the DockRadar hub (the dashboard) or, with --agent, the agent that
#  connects another Docker host to a hub. Each is one binary run as a
#  background service: systemd on Linux, a per-user LaunchAgent on macOS.
#
#  Hub - install / upgrade (latest release):
#    Linux:  curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/install.sh | sudo bash
#    macOS:  curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/install.sh | bash
#            (on macOS, run as your normal user - without sudo)
#
#  Agent - copy the command from the hub (Settings → Hosts → Add host):
#    curl -fsSL …/install.sh | sudo bash -s -- --agent --hub-url URL --token TOKEN --hub-key KEY
#
#  Options (when piping, pass them after "bash -s --"):
#    --agent             install the agent instead of the hub
#    --hub-url URL       agent: the hub's address
#    --token TOKEN       agent: the host token shown by the hub
#    --hub-key KEY       agent: the hub's public key shown by the hub
#    --readonly          agent: only monitor - refuse updates and removals
#    --version X.Y.Z     install a specific release instead of the latest
#    --tarball PATH      install from a local dockradar-X.Y.Z-OS-ARCH.tar.gz
#    --non-interactive   accepted for compatibility (the installer never prompts)
#    --uninstall         remove DockRadar (runs uninstall.sh)
#    --purge             with --uninstall: also delete config, data and logs
#
#  Upgrading a v13 install keeps its configuration and data folder; the hub
#  imports them on first start (old files are kept as *.v13.bak).
#
#  Linux layout:
#    /usr/local/bin/dockradar, dockradar-agent   binaries
#    /etc/dockradar/dockradar.env                hub configuration
#    /etc/dockradar/agent.env                    agent configuration (token)
#    /var/lib/dockradar, /var/lib/dockradar-agent  data
#    /var/log/dockradar                          logs (also: journalctl -u dockradar)
#
#  macOS layout (per user):
#    ~/Library/Application Support/DockRadar/bin   binaries
#    ~/Library/Application Support/DockRadar/      configuration and data
#    ~/Library/Logs/DockRadar                      logs
#    ~/Library/LaunchAgents/com.dockradar*.plist   LaunchAgents
#
#  Written for bash 3.2+ (the bash that ships with macOS).
# ─────────────────────────────────────────────────────────────

set -euo pipefail
umask 022

REPO="${DOCKRADAR_REPO:-ankityadavpurson/dockradar}"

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
        echo "Usage: install.sh [--agent --hub-url URL --token TOKEN --hub-key KEY [--readonly]] [--version X.Y.Z] [--tarball PATH] [--uninstall [--purge]]"
    fi
    exit 0
}

# ── Arguments ─────────────────────────────────────────────────
ROLE="hub"
VERSION=""
TARBALL=""
HUB_URL=""
TOKEN=""
HUB_KEY=""
READONLY=false
UNINSTALL=false
PURGE=false

while [ $# -gt 0 ]; do
    case "$1" in
        --agent)           ROLE="agent"; shift ;;
        --hub)             ROLE="hub"; shift ;;
        --hub-url)         HUB_URL="${2:?--hub-url needs a value}"; shift 2 ;;
        --token)           TOKEN="${2:?--token needs a value}"; shift 2 ;;
        --hub-key)         HUB_KEY="${2:?--hub-key needs a value}"; shift 2 ;;
        --readonly)        READONLY=true; shift ;;
        --version)         VERSION="${2:?--version needs a value}"; VERSION="${VERSION#v}"; shift 2 ;;
        --tarball)         TARBALL="${2:?--tarball needs a path}"; shift 2 ;;
        --non-interactive) shift ;;
        --uninstall)       UNINSTALL=true; shift ;;
        --purge)           PURGE=true; shift ;;
        -h|--help)         usage ;;
        *)                 error "Unknown option: $1 (see --help)" ;;
    esac
done

# ── Uninstall (handled by uninstall.sh) ───────────────────────
if [ "$UNINSTALL" = true ]; then
    UNINSTALL_ARGS=(--yes)
    [ "$PURGE" = false ] || UNINSTALL_ARGS+=(--purge)
    if [ -f "$0" ] && [ -f "$(dirname "$0")/uninstall.sh" ]; then
        exec bash "$(dirname "$0")/uninstall.sh" "${UNINSTALL_ARGS[@]}"
    fi
    info "Fetching uninstall.sh from the latest release..."
    UNINSTALLER="$(curl -fsSL "https://github.com/$REPO/releases/latest/download/uninstall.sh")" \
        || error "Could not download uninstall.sh - get it from https://github.com/$REPO/releases/latest"
    exec bash -c "$UNINSTALLER" uninstall.sh "${UNINSTALL_ARGS[@]}"
fi

if [ "$ROLE" = "agent" ]; then
    if [ -z "$HUB_URL" ] || [ -z "$TOKEN" ] || [ -z "$HUB_KEY" ]; then
        error "--agent needs --hub-url, --token and --hub-key - copy the command from the hub (Settings → Hosts → Add host)."
    fi
    case "$HUB_URL" in
        http://*|https://*) ;;
        *) error "--hub-url must start with http:// or https:// (got '$HUB_URL')" ;;
    esac
    case "$HUB_URL" in
        http://localhost*|http://127.*) ;;
        http://*) warn "The hub is reached over plain HTTP: traffic (including registry credentials sent with updates) isn't encrypted." ;;
    esac
fi

# ── Platform ──────────────────────────────────────────────────
case "$(uname -s)" in
    Linux)  OS="linux" ;;
    Darwin) OS="darwin" ;;
    *)      error "Unsupported operating system: $(uname -s). The native installer supports Linux and macOS - elsewhere, run DockRadar with Docker." ;;
esac
case "$(uname -m)" in
    x86_64|amd64)  ARCH="amd64" ;;
    aarch64|arm64) ARCH="arm64" ;;
    *)             error "Unsupported CPU: $(uname -m). Release builds exist for amd64 and arm64." ;;
esac

if [ "$OS" = "linux" ]; then
    [ "$(id -u)" -eq 0 ] || error "On Linux, run the installer as root: curl … | sudo bash"
    [ -d /run/systemd/system ] || error "systemd is required but does not appear to be running."
    BIN_DIR="/usr/local/bin"
    CONF_DIR="/etc/dockradar"
    LOG_DIR="/var/log/dockradar"
    DEFAULT_HOST="0.0.0.0"
    if [ "$ROLE" = "hub" ]; then
        SVC_NAME="dockradar"; SVC_USER="dockradar"; STATE_DIR="/var/lib/dockradar"
        ENV_FILE="$CONF_DIR/dockradar.env"
    else
        SVC_NAME="dockradar-agent"; SVC_USER="dockradar-agent"; STATE_DIR="/var/lib/dockradar-agent"
        ENV_FILE="$CONF_DIR/agent.env"
    fi
else
    [ "$(id -u)" -ne 0 ] || error "On macOS, run the installer as your normal user (without sudo): DockRadar runs as a per-user LaunchAgent."
    SUPPORT_DIR="$HOME/Library/Application Support/DockRadar"
    BIN_DIR="$SUPPORT_DIR/bin"
    CONF_DIR="$SUPPORT_DIR"
    LOG_DIR="$HOME/Library/Logs/DockRadar"
    # This Mac only, as before; set HOST=0.0.0.0 (and API_KEY) to open it up.
    DEFAULT_HOST="127.0.0.1"
    if [ "$ROLE" = "hub" ]; then
        SVC_NAME="com.dockradar"; STATE_DIR="$SUPPORT_DIR/data"; ENV_FILE="$SUPPORT_DIR/dockradar.env"
    else
        SVC_NAME="com.dockradar.agent"; STATE_DIR="$SUPPORT_DIR/agent"; ENV_FILE="$SUPPORT_DIR/agent.env"
    fi
    PLIST="$HOME/Library/LaunchAgents/$SVC_NAME.plist"
fi

command -v curl >/dev/null 2>&1 || error "curl is required."
command -v tar >/dev/null 2>&1 || error "tar is required."
if ! command -v docker >/dev/null 2>&1; then
    warn "The docker CLI wasn't found. DockRadar talks to the Docker daemon directly, but compose updates need 'docker compose'."
fi

# ── Download ──────────────────────────────────────────────────
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

sha256() {
    if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}'
    else shasum -a 256 "$1" | awk '{print $1}'; fi
}

if [ -n "$TARBALL" ]; then
    [ -f "$TARBALL" ] || error "No such file: $TARBALL"
    cp "$TARBALL" "$WORK/dockradar.tar.gz"
    info "Installing from $TARBALL"
else
    if [ -z "$VERSION" ]; then
        info "Looking up the latest release..."
        LATEST_URL="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest")" \
            || error "Could not reach GitHub to find the latest release (use --version or --tarball)."
        VERSION="${LATEST_URL##*/v}"
        case "$VERSION" in
            [0-9]*.[0-9]*.[0-9]*) ;;
            *) error "Could not work out the latest version from $LATEST_URL (use --version)." ;;
        esac
    fi
    ASSET="dockradar-$VERSION-$OS-$ARCH.tar.gz"
    BASE="https://github.com/$REPO/releases/download/v$VERSION"
    info "Downloading DockRadar $VERSION ($OS/$ARCH)..."
    curl -fSL --progress-bar -o "$WORK/dockradar.tar.gz" "$BASE/$ASSET" \
        || error "Download failed: $BASE/$ASSET"
    if curl -fsSL -o "$WORK/dockradar.tar.gz.sha256" "$BASE/$ASSET.sha256"; then
        WANT="$(awk '{print $1}' "$WORK/dockradar.tar.gz.sha256")"
        GOT="$(sha256 "$WORK/dockradar.tar.gz")"
        [ "$WANT" = "$GOT" ] || error "Checksum mismatch for $ASSET - not installing."
        info "Checksum verified."
    else
        warn "No checksum published for $ASSET - skipping verification."
    fi
fi

tar -xzf "$WORK/dockradar.tar.gz" -C "$WORK"
PKG="$(find "$WORK" -mindepth 1 -maxdepth 1 -type d -name 'dockradar-*' | head -1)"
if [ -z "$PKG" ] || [ ! -x "$PKG/dockradar" ] || [ ! -x "$PKG/dockradar-agent" ]; then
    error "The archive doesn't look like a DockRadar release (expected dockradar and dockradar-agent)."
fi
[ -n "$VERSION" ] || VERSION="$(cat "$PKG/VERSION" 2>/dev/null || echo unknown)"

if [ "$ROLE" = "hub" ]; then BIN_NAME="dockradar"; else BIN_NAME="dockradar-agent"; fi

# ── Configuration ─────────────────────────────────────────────
write_env_value() {   # file key value - set or replace KEY=value
    local file="$1" key="$2" value="$3" tmp
    tmp="$(mktemp)"
    if [ -f "$file" ]; then grep -v "^$key=" "$file" > "$tmp" || true; fi
    printf '%s=%s\n' "$key" "$value" >> "$tmp"
    cat "$tmp" > "$file"
    rm -f "$tmp"
}

mkdir -p "$CONF_DIR"
if [ "$ROLE" = "hub" ]; then
    if [ -f "$ENV_FILE" ]; then
        info "Keeping the configuration in $ENV_FILE"
        if grep -q '^COMPOSE_DIR=' "$ENV_FILE" && ! grep -q '^DATA_DIR=' "$ENV_FILE"; then
            info "v13 configuration found: its data folder is imported on first start."
        fi
    else
        {
            echo "# DockRadar hub configuration. Most settings can also be changed in the UI"
            echo "# (Settings); values saved there take priority over this file."
            echo "# Values are literal (no \$ expansion). See $PKG/.env.example for all options."
            echo "HOST=$DEFAULT_HOST"
            echo "PORT=8086"
            echo "DATA_DIR=$STATE_DIR"
            echo "LOG_FILE=$LOG_DIR/dockradar.log"
        } > "$ENV_FILE"
        for v in SMTP_HOST SMTP_PORT SMTP_USER SMTP_PASSWORD EMAIL_FROM EMAIL_TO APP_URL API_KEY; do
            if [ -n "${!v:-}" ]; then write_env_value "$ENV_FILE" "$v" "${!v}"; fi
        done
        chmod 600 "$ENV_FILE"
        info "Wrote $ENV_FILE"
    fi
else
    : > "$WORK/agent.env"
    write_env_value "$WORK/agent.env" HUB_URL "$HUB_URL"
    write_env_value "$WORK/agent.env" TOKEN "$TOKEN"
    write_env_value "$WORK/agent.env" HUB_KEY "$HUB_KEY"
    write_env_value "$WORK/agent.env" AGENT_READONLY "$READONLY"
    write_env_value "$WORK/agent.env" AGENT_DATA_DIR "$STATE_DIR"
    install -m 600 "$WORK/agent.env" "$ENV_FILE"
    info "Wrote $ENV_FILE"
fi

# ── Install ───────────────────────────────────────────────────
if [ "$OS" = "linux" ]; then
    if ! id "$SVC_USER" >/dev/null 2>&1; then
        useradd --system --home-dir "$STATE_DIR" --no-create-home --shell /usr/sbin/nologin "$SVC_USER"
        info "Created the system user $SVC_USER"
    fi
    if getent group docker >/dev/null 2>&1; then
        usermod -aG docker "$SVC_USER"
    else
        warn "No 'docker' group found - $SVC_USER may not be able to reach the Docker socket."
    fi
    chown root:"$SVC_USER" "$ENV_FILE"
    chmod 640 "$ENV_FILE"
    mkdir -p "$STATE_DIR"
    chown -R "$SVC_USER":"$SVC_USER" "$STATE_DIR"
    if [ "$ROLE" = "hub" ]; then mkdir -p "$LOG_DIR" && chown "$SVC_USER":"$SVC_USER" "$LOG_DIR"; fi

    systemctl stop "$SVC_NAME" 2>/dev/null || true
    install -m 755 "$PKG/$BIN_NAME" "$BIN_DIR/$BIN_NAME"
    install -m 644 "$PKG/packaging/$SVC_NAME.service" "/etc/systemd/system/$SVC_NAME.service"
    # Keep the uninstaller around.
    install -d /usr/local/share/dockradar
    install -m 755 "$PKG/uninstall.sh" /usr/local/share/dockradar/uninstall.sh

    # v13 ran from /opt/dockradar with a Python venv; the binary replaces it.
    if [ "$ROLE" = "hub" ] && [ -d /opt/dockradar ]; then
        rm -rf /opt/dockradar
        info "Removed the v13 application folder /opt/dockradar (configuration and data are kept)."
    fi

    systemctl daemon-reload
    systemctl enable "$SVC_NAME" >/dev/null 2>&1
    systemctl restart "$SVC_NAME"
    sleep 2
    systemctl is-active --quiet "$SVC_NAME" \
        || error "$SVC_NAME didn't start - see: journalctl -u $SVC_NAME -n 50"
    LOGS_HINT="journalctl -u $SVC_NAME -f"
else
    mkdir -p "$BIN_DIR" "$STATE_DIR" "$LOG_DIR" "$HOME/Library/LaunchAgents"
    launchctl bootout "gui/$(id -u)/$SVC_NAME" 2>/dev/null || true
    install -m 755 "$PKG/$BIN_NAME" "$BIN_DIR/$BIN_NAME"
    install -m 755 "$PKG/uninstall.sh" "$SUPPORT_DIR/uninstall.sh"
    # Downloads are quarantined by Gatekeeper; the binary was verified above.
    xattr -d com.apple.quarantine "$BIN_DIR/$BIN_NAME" 2>/dev/null || true
    if [ "$ROLE" = "hub" ]; then
        ARGS="<string>$BIN_DIR/$BIN_NAME</string>"
        ENV_XML="<key>DOCKRADAR_ENV_FILE</key><string>$ENV_FILE</string>"
    else
        ARGS="<string>$BIN_DIR/$BIN_NAME</string><string>-env-file</string><string>$ENV_FILE</string>"
        ENV_XML=""
    fi
    # v13 ran from app-X.Y.Z folders with a Python venv; the binary replaces them.
    if [ "$ROLE" = "hub" ]; then
        rm -rf "${SUPPORT_DIR:?}"/app-* "${SUPPORT_DIR:?}/current" "${SUPPORT_DIR:?}/venv" 2>/dev/null || true
    fi
    cat > "$PLIST" <<PLIST_EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$SVC_NAME</string>
  <key>ProgramArguments</key><array>$ARGS</array>
  <key>EnvironmentVariables</key><dict>$ENV_XML<key>PATH</key><string>/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin</string></dict>
  <key>WorkingDirectory</key><string>$STATE_DIR</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>$LOG_DIR/$BIN_NAME.out.log</string>
  <key>StandardErrorPath</key><string>$LOG_DIR/$BIN_NAME.err.log</string>
</dict>
</plist>
PLIST_EOF
    launchctl bootstrap "gui/$(id -u)" "$PLIST"
    LOGS_HINT="tail -f \"$LOG_DIR/$BIN_NAME.err.log\""
fi

# ── Done ──────────────────────────────────────────────────────
success "DockRadar $VERSION ($ROLE) is installed and running."
if [ "$ROLE" = "hub" ]; then
    PORT_NOW="$(grep '^PORT=' "$ENV_FILE" 2>/dev/null | tail -1 | cut -d= -f2)"
    HOST_NOW="$(grep '^HOST=' "$ENV_FILE" 2>/dev/null | tail -1 | cut -d= -f2)"
    if [ "$HOST_NOW" = "127.0.0.1" ]; then URL_HOST="localhost"; else URL_HOST="$(hostname)"; fi
    info "Open http://$URL_HOST:${PORT_NOW:-8086} - add more Docker hosts in Settings → Hosts."
else
    info "This host turns online in the hub's dashboard once the agent connects."
fi
info "Logs: $LOGS_HINT"
