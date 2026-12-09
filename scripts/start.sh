#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────
#  start.sh - DockRadar development launcher (Linux / macOS / WSL)
#  Runs the Go hub (API on :8086, data in ./data) and the Vite dev
#  server (UI on :5173, proxying /api to the hub). Run from the repo root.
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
error()   { echo -e "${RED}[DockRadar]${NC} $1"; exit 1; }

command -v go >/dev/null 2>&1   || error "Go not found. Install it from https://go.dev/dl/"
command -v yarn >/dev/null 2>&1 || error "Yarn not found. Install it with: npm install -g yarn"
info "Using $(go version | awk '{print $3}')  |  Yarn $(yarn --version)"

YARN_MARKER="frontend/node_modules/.yarn_installed_marker"
if [ ! -f "$YARN_MARKER" ] || [ frontend/yarn.lock -nt "$YARN_MARKER" ] || [ frontend/package.json -nt "$YARN_MARKER" ]; then
    info "Installing frontend dependencies with Yarn..."
    (cd frontend && yarn install --silent)
    touch "$YARN_MARKER"
fi

if [ ! -f .env ] && [ -f .env.example ]; then
    cp .env.example .env
    warn ".env created from .env.example - review it and re-run."
    exit 0
fi

HUB_PID=""
UI_PID=""
cleanup() {
    echo ""
    info "Shutting down..."
    kill "$HUB_PID" "$UI_PID" 2>/dev/null || true
    wait "$HUB_PID" "$UI_PID" 2>/dev/null || true
    success "Stopped."
}
trap cleanup EXIT INT TERM

echo ""
success "Starting DockRadar..."
echo -e "  ${CYAN}Hub (API)${NC} → http://localhost:8086"
echo -e "  ${CYAN}UI       ${NC} → http://localhost:5173"
echo ""

go run ./cmd/hub &
HUB_PID=$!
(cd frontend && yarn dev --host 0.0.0.0) &
UI_PID=$!

wait "$HUB_PID" "$UI_PID"
