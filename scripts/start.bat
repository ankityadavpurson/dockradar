@echo off
:: ─────────────────────────────────────────────────────────────
::  start.bat - DockRadar development launcher (Windows CMD)
::  Runs the Go hub (API on :8086) and the Vite dev server (UI on :5173)
::  in separate windows. Run from the repo root.
:: ─────────────────────────────────────────────────────────────

where go >nul 2>&1
if errorlevel 1 ( echo [ERROR] Go not found. Install it from https://go.dev/dl/ & pause & exit /b 1 )
where yarn >nul 2>&1
if errorlevel 1 ( echo [ERROR] Yarn not found. Install with: npm install -g yarn & pause & exit /b 1 )

if not exist "frontend\node_modules\" (
    echo [DockRadar] Installing frontend dependencies with Yarn...
    pushd frontend & call yarn install --silent & popd
)

if not exist ".env" if exist ".env.example" (
    copy ".env.example" ".env" >nul
    echo [DockRadar] .env created from .env.example - review it and re-run.
    pause & exit /b 0
)

echo.
echo [DockRadar] Starting DockRadar...
echo   Hub (API) -^> http://localhost:8086
echo   UI        -^> http://localhost:5173
echo.

start "DockRadar Hub" cmd /k "go run ./cmd/hub"
start "DockRadar UI"  cmd /k "cd frontend && yarn dev --host 0.0.0.0"

echo [DockRadar] Both started in separate windows. Close them to stop.
pause
