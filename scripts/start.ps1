# ─────────────────────────────────────────────────────────────
#  start.ps1 - DockRadar development launcher (Windows PowerShell)
#  Runs the Go hub (API on :8086, data in .\data) and the Vite dev
#  server (UI on :5173, proxying /api to the hub). Run from the repo root.
#
#  First time only:
#    Set-ExecutionPolicy -ExecutionPolicy RemoteSigned -Scope CurrentUser
#    .\scripts\start.ps1
# ─────────────────────────────────────────────────────────────

$ErrorActionPreference = "Stop"

function Write-Info    ($msg) { Write-Host "[DockRadar] $msg" -ForegroundColor Cyan   }
function Write-Success ($msg) { Write-Host "[DockRadar] $msg" -ForegroundColor Green  }
function Write-Warn    ($msg) { Write-Host "[DockRadar] $msg" -ForegroundColor Yellow }
function Write-Err     ($msg) { Write-Host "[ERROR] $msg"     -ForegroundColor Red; exit 1 }

if (-not (Get-Command go   -ErrorAction SilentlyContinue)) { Write-Err "Go not found. Install it from https://go.dev/dl/" }
if (-not (Get-Command yarn -ErrorAction SilentlyContinue)) { Write-Err "Yarn not found. Install with: npm install -g yarn" }
Write-Info "Using $((go version).Split(' ')[2])  |  Yarn $(yarn --version)"

$YarnMarker = "frontend/node_modules/.yarn_installed_marker"
$needsYarn = -not (Test-Path $YarnMarker)
if (-not $needsYarn) {
    $markerTime = (Get-Item $YarnMarker).LastWriteTime
    if ((Get-Item "frontend/yarn.lock").LastWriteTime -gt $markerTime -or
        (Get-Item "frontend/package.json").LastWriteTime -gt $markerTime) { $needsYarn = $true }
}
if ($needsYarn) {
    Write-Info "Installing frontend dependencies with Yarn..."
    Push-Location frontend; yarn install --silent; Pop-Location
    New-Item -ItemType File -Path $YarnMarker -Force | Out-Null
}

if (-not (Test-Path ".env") -and (Test-Path ".env.example")) {
    Copy-Item ".env.example" ".env"
    Write-Warn ".env created from .env.example - review it and re-run."
    exit 0
}

Write-Host ""
Write-Success "Starting DockRadar..."
Write-Host "  Hub (API) -> http://localhost:8086"
Write-Host "  UI        -> http://localhost:5173"
Write-Host ""

$hub = Start-Process -PassThru -NoNewWindow go -ArgumentList "run", "./cmd/hub"
try {
    Push-Location frontend
    yarn dev --host 0.0.0.0
} finally {
    Pop-Location
    if ($hub -and -not $hub.HasExited) { Stop-Process -Id $hub.Id -Force -ErrorAction SilentlyContinue }
    Write-Success "Stopped."
}
