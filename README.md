# DockRadar

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Python](https://img.shields.io/badge/Python-3.11%2B-blue)](https://www.python.org/)
[![React](https://img.shields.io/badge/React-18-61dafb)](https://react.dev/)

Know when your containers are out of date - and update them in one click.

DockRadar is a self-hosted dashboard that keeps an eye on the Docker images running on your host. It periodically checks each container's image against its upstream registry, tells you which ones have a newer tag or digest available, and lets you apply updates - one container, a selected few, or all at once - without dropping to the command line. For containers managed by Compose, it edits and re-runs the compose file for you; for the rest, it recreates the container from its captured configuration. Optional email alerts mean you don't even have to open the dashboard to find out something needs attention.

Built with a FastAPI backend and a React frontend, it runs as a single container next to your Docker socket.

## Features

- Container discovery (running and stopped)
- Tag + digest-based update detection (parallel registry checks)
- Single, selected, or bulk updates
- Optional docker-compose based update flow
- Per-container detail view (ports, mounts, env keys, networks, labels, update coverage)
- Background scan scheduler
- Optional email notifications (sent when a scan finds new updates; deduplicated so the same update is only announced once)
- Optional API-key protection (`API_KEY`)
- Hide containers from the dashboard (`HIDDEN_REPOSITORY`)
- Dark / light / system theme toggle

## Project Layout

```text
dockradar/
├── backend/
│   ├── app/
│   │   ├── main.py
│   │   ├── api/routes.py
│   │   ├── core/{config.py,logging.py}
│   │   └── services/{docker.py,registry.py,update.py,compose.py,scheduler.py,email.py}
│   ├── tests/
│   ├── requirements.txt
│   └── requirements-dev.txt
├── frontend/
│   ├── src/
│   ├── package.json
│   └── vite.config.js
├── scripts/{start.sh,start.ps1,start.bat}
├── docker-compose.yml
├── Dockerfile
└── .env.example
```

## Requirements

- Python 3.11+
- Node.js 18+
- Yarn 1.x (the start scripts use Yarn)
- Docker daemon access (local socket, SSH, or TCP)

## Quick Start

1. Clone:

```bash
git clone https://github.com/{YOUR_USERNAME}/dockradar.git
cd dockradar
```

2. Run one of the platform start scripts:

- Linux/macOS/WSL:

```bash
chmod +x scripts/start.sh
./scripts/start.sh
```

- Windows PowerShell:

```powershell
Set-ExecutionPolicy -ExecutionPolicy RemoteSigned -Scope CurrentUser
.\scripts\start.ps1
```

- Windows CMD:

```cmd
scripts\start.bat
```

Notes:

- On first run, the script creates `.env` from `.env.example` and exits.
- Review `.env`, then re-run the script.
- Scripts start backend and frontend dev servers.

Default development URLs:

- API: `http://localhost:8086`
- Docs: `http://localhost:8086/docs`
- Frontend: `http://localhost:5173`

## Manual Setup

Backend:

```bash
python -m venv venv
# Linux/macOS/WSL
source venv/bin/activate
# Windows PowerShell
# venv\Scripts\Activate.ps1

pip install -r backend/requirements.txt
cp .env.example .env
cd backend
python -m app.main
```

Frontend:

```bash
cd frontend
yarn install
yarn dev
```

## Install on Linux (native, without Docker)

Run DockRadar directly on a Linux host as a systemd service. One `install.sh`
serves Linux and macOS - it detects the OS (see the macOS section below). Nothing is
built on the host - the installer downloads a release tarball with the
frontend prebuilt.

Requirements: systemd, Python 3.10+ with `venv` (Debian/Ubuntu:
`sudo apt install python3-venv`), and Docker Engine with the compose plugin.

```bash
curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/install.sh | sudo bash
```

The installer works through six numbered steps (`[1/6]` … `[6/6]`), showing a
download progress bar and the Python packages as they install. On first install
it offers to set up email notifications (SMTP host, port, user, app password,
recipient) and then starts the service on port `8086`. Running natively also enables compose-based updates, since the host's
`docker compose` is available.

| What | Where |
| --- | --- |
| Configuration (SMTP, `API_KEY`, `PORT`, …) | `/etc/dockradar/dockradar.env` |
| Compose files (data) | `/var/lib/dockradar/compose_files` |
| Logs | `journalctl -u dockradar -f` or `/var/log/dockradar/` |
| Application | `/opt/dockradar/current` |

- **Change settings** (e.g. email): edit `/etc/dockradar/dockradar.env`, run
  `sudo systemctl restart dockradar`, then use **Send test email** in the UI.
- **Upgrade**: re-run the install command (config and data are kept). Pin a
  version with `… | sudo bash -s -- --version 2.1.0`.
- **Unattended install** (values after `sudo`, which strips your environment):

  ```bash
  curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/install.sh | sudo SMTP_HOST=smtp.gmail.com EMAIL_TO=you@example.com bash -s -- --non-interactive
  ```

- **Uninstall** (keeps config, data and logs):

  ```bash
  curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/uninstall.sh | sudo bash
  ```

  Use `bash -s -- --purge` to also delete `/etc/dockradar`, `/var/lib/dockradar`,
  `/var/log/dockradar` and the `dockradar` user (it asks first; add `--yes` to skip).
  Offline, the uninstaller is also on disk: `sudo bash /opt/dockradar/current/uninstall.sh`.

> The `dockradar` service user is added to the `docker` group, which is
> root-equivalent on the host. Set `API_KEY` if port 8086 is reachable from
> other machines.

## Install on macOS (native, without Docker)

Run DockRadar as a per-user LaunchAgent that starts at login. It is the same
`install.sh` and release tarball as Linux - the installer detects macOS, and
nothing is built on your Mac.

Requirements: Python 3.10+ (`brew install python@3.12`) and Docker Desktop,
OrbStack or Colima. Run the installer as **your normal user - not with sudo**
(Docker Desktop's socket belongs to your user).

```bash
curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/install.sh | bash
```

As on Linux, the first install offers to set up email notifications. By default
DockRadar listens on `127.0.0.1:8086` (this Mac only) - set `HOST=0.0.0.0` and
`API_KEY` in the config to reach it from other devices.

| What | Where |
| --- | --- |
| Configuration (SMTP, `API_KEY`, `HOST`, …) | `~/Library/Application Support/DockRadar/dockradar.env` |
| Compose files (data) | `~/Library/Application Support/DockRadar/compose_files` |
| Logs | `~/Library/Logs/DockRadar/` |
| LaunchAgent | `~/Library/LaunchAgents/com.dockradar.plist` |

- **Change settings**: edit the config file, run
  `launchctl kickstart -k gui/$(id -u)/com.dockradar`, then use **Send test email** in the UI.
- **Upgrade**: re-run the install command (config and data are kept).
- **Uninstall**:

  ```bash
  curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/uninstall.sh | bash
  ```

  Use `bash -s -- --purge` to also delete the config, compose files and logs.

## Docker

### Docker Compose (recommended)

```bash
cp .env.example .env    # then edit .env (SMTP/email, API_KEY, …)
docker compose up -d --build
```

`docker-compose.yml` reads your `.env` automatically (via `env_file`), so every
setting - including SMTP/email and `API_KEY` - applies inside the container.
`.env` is optional; without it the app starts on sensible defaults. Regardless
of what `.env` contains, the container always listens on port `8086` and reaches
Docker through the mounted socket (`HOST`, `PORT`, and `DOCKER_HOST` are pinned
in the compose file). Requires Docker Compose v2.24+.

### Prebuilt image

Published images are available on Docker Hub and GHCR:

```bash
docker pull ankityadavpurson/dockradar:latest
# or
docker pull ghcr.io/ankityadavpurson/dockradar:latest
```

Use either name in place of `dockradar:latest` below to skip the local build.

### Docker Run (single container)

```bash
docker build -t dockradar:latest .
docker run --rm -p 8086:8086 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v $(pwd)/backend/compose_files:/app/backend/compose_files \
  --env-file .env \
  dockradar:latest
```

## API Endpoints

Core:

- `GET /api/health`
- `GET /api/settings` - current settings, their defaults and where each value comes from
- `PUT /api/settings` - save settings from the UI (applied without a restart)
- `POST /api/email/test`
- `GET /api/containers`
- `GET /api/containers/{name}`
- `GET /api/containers/{name}/details`
- `POST /api/scan`
- `GET /api/scan/status`
- `POST /api/containers/{name}/update`
- `POST /api/update/selected`
- `POST /api/update/all`
- `DELETE /api/containers/{name}`

Private registries:

- `GET /api/registries` - registries with saved credentials (never the password)
- `PUT /api/registries/{host}` - add or change credentials (a blank password keeps the saved one)
- `DELETE /api/registries/{host}`
- `POST /api/registries/test` - check credentials, optionally against an image

Compose management:

- `POST /api/compose`
- `GET /api/compose`
- `DELETE /api/compose/{file_id}`
- `GET /api/compose/{file_id}/content`
- `PUT /api/compose/{file_id}`
- `GET /api/compose/{file_id}/download`
- `GET /api/compose/associations`
- `POST /api/compose/associate`
- `DELETE /api/compose/associate/{name}`
- `GET /api/containers/{name}/compose-diff`
- `POST /api/containers/{name}/compose-update`

## Environment Variables

Most settings can also be changed in the UI: open **Settings** (the gear icon
in the header). Changes there apply immediately, without a restart, and are
saved to `settings.json` in the data folder (`COMPOSE_DIR`). A value saved in
the UI takes priority over the environment; **Reset** on a setting makes it
follow the environment (or the default) again. `HOST`, `PORT`, `LOG_FILE`,
`COMPOSE_DIR` and `DOCKER_HOST` are only read at startup, so they are shown
read-only there and stay in the env file / `docker-compose.yml`.

See `.env.example` for the full list. Configuration is delivered via
environment variables, loaded automatically depending on how you run DockRadar:

- **Docker Compose** - reads `.env` in the project root (`env_file: .env`).
- **`docker run`** - pass `--env-file .env`.
- **Start scripts / manual run** - `.env` is loaded from the project root.

Most important values:

- `DOCKER_HOST`
- `SCAN_INTERVAL_HOURS`
- `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASSWORD`
- `EMAIL_FROM`, `EMAIL_TO`
- `APP_URL` - public URL of the UI; adds an "Open DockRadar" link to notification emails
- `HOST`, `PORT`
- `API_KEY` - optional; when set, every `/api` route except `/api/health` requires the `X-Api-Key` header. The UI asks for the key once and keeps it in the browser; it can also be set or generated on the Settings page
- `HIDDEN_REPOSITORY` - comma-separated container or repository names (case-insensitive, exact match) to hide from DockRadar entirely: not listed, not scanned, not auto-updated
- `REGISTRY_CACHE_TTL`
- `COMPOSE_TIMEOUT` - max seconds a single `docker compose` pull/up may run (default 300)

### Email notifications (Gmail)

Gmail requires an [App Password](https://myaccount.google.com/apppasswords) -
not your account password - and 2-Step Verification must be enabled to create
one. Set:

```bash
SMTP_USER=you@gmail.com
SMTP_PASSWORD=your_16_char_app_password
EMAIL_FROM=you@gmail.com
EMAIL_TO=where-to-notify@example.com
```

`SMTP_HOST`/`SMTP_PORT` default to `smtp.gmail.com:587` (STARTTLS); use port
`465` for implicit SSL. After setting these, restart DockRadar, then click the
ⓘ icon next to **Email** in the UI → **Send test email** to verify. Scans that
find new updates then send a notification (deduplicated so the same update is
announced only once).

## Private images

Images on private registries show **Error - Registry requires authentication**
until DockRadar can sign in. Open **Settings → Registries** (or click **Add
credentials** in the scan error dialog), enter the registry host, a username and
an access token, use **Test** to check it, and save. The credentials are used
for scans, single-container updates and `docker compose` pulls.

| Registry | Username | Token |
|---|---|---|
| `ghcr.io` | your GitHub username | a **classic** personal access token with only `read:packages` (fine-grained tokens don't support GHCR) |
| `docker.io` | your Docker Hub username | a Docker Hub access token with read access |
| self-hosted (`registry:2`, Harbor, GitLab, …) | registry user | password or read-only token |

Credentials are stored in `COMPOSE_DIR/registries.json` (owner-only permissions)
and are never returned by the API. Use read-only tokens.

### Encrypted secrets

Secrets saved from the UI - registry passwords/tokens, the SMTP password and the
API key - are encrypted in `registries.json` / `settings.json` (Fernet:
AES-128 + HMAC-SHA256). Files saved by older versions are encrypted
automatically the next time DockRadar starts.

The key is read from `DOCKRADAR_SECRET_KEY` if set, otherwise from
`COMPOSE_DIR/secret.key`, which is created on first use (owner-only
permissions).

- With the default `secret.key`, the JSON files are safe to copy, share or back
  up on their own, but anyone who can read the whole data folder can still
  decrypt them. Set `DOCKRADAR_SECRET_KEY` (in `.env` or your service manager,
  not in the data folder) to keep the key apart from the data.
- **Keep the key.** If `secret.key` is deleted or `DOCKRADAR_SECRET_KEY`
  changes, saved secrets can't be decrypted. DockRadar logs a warning and leaves
  them unused, but keeps the encrypted values in the files: restore the key and
  restart to get them back, or enter them again. Include `secret.key` in backups
  of the data folder.
- **An unreadable API key locks the API** rather than opening it: requests are
  refused until you restore the key or set `API_KEY` in the environment, and
  restart.

## Update Limitations

The direct (non-compose) update flow recreates containers from a captured subset of their configuration. Preserved: ports, bind mounts, environment variables, restart policy, network mode, labels, command/entrypoint, hostname, user, working dir.

**Not preserved:** named volumes attached via the `Mounts` API (`--mount`), membership in multiple networks, network aliases, and advanced options (cap_add, devices, resource limits, healthchecks, …).

For containers that rely on those, associate them with a compose file and use the compose update flow instead - `docker compose` recreates the container from its full definition.

## Compose updates: native vs container

"Update via compose" runs `docker compose pull` + `up -d` against a service's own
compose file (discovered from its `com.docker.compose.*` labels - no upload
needed), and for a **pinned tag** it rewrites that file's `image:` line to the
newer tag (keeping a `.bak` backup) so the container actually moves to it. For
that to work, DockRadar's process needs three things:

1. **A `docker compose` CLI** it can call. `/api/health` reports `compose_cli`;
   the UI disables the Compose button when it's missing.
2. **The real compose file reachable at its labelled path**, and **read-write**
   (write is needed to update the tag and create the `.bak`). Each container's
   `compose.reachable` / `compose.writable` flags drive the UI's warnings.
3. **Access to the Docker socket.**

### Native install (systemd)

The service runs as the system user **`dockradar`**, which doesn't own your
stacks. Grant it read/write on the directories that hold your compose files:

```bash
sudo chgrp -R dockradar /path/to/stacks
sudo chmod -R g+rwX /path/to/stacks
sudo find /path/to/stacks -type d -exec chmod g+s {} +   # new .bak files inherit the group
```

You may want to add your own user to the `dockradar` group so your manual edits
still work. Docker-socket access is granted automatically (the installer adds
`dockradar` to the `docker` group). If a stack lives under `/etc`, also add
`ReadWritePaths=/that/dir` to the unit (`ProtectSystem=full` makes `/etc`
read-only). The simplest alternative is to set `User=`/`Group=` in
`/etc/systemd/system/dockradar.service` to an account that already owns the
stacks.

### Docker container

The published image includes the Docker CLI + compose plugin. To update **other**
stacks, bind-mount each stack directory **at its exact host path** (so the
labelled paths - and any relative `./` volumes/build contexts - resolve inside
the container), read-write:

```yaml
services:
  app:
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - /srv/stacks:/srv/stacks          # one line per stack root, same path both sides
```

The container runs as root, so the mounted files are writable. Without the mount,
those stacks show as "not reachable" and only the direct (pull + recreate) update
applies. For the widest compose support, a **native** install is the simplest -
it sees the host filesystem directly.

## Security Notice

DockRadar controls Docker on its host - treat it as a privileged service. It has no user accounts or RBAC. Do not expose the API directly to the public internet.

- Set `API_KEY` to require an `X-Api-Key` header on all API routes (except `/api/health`).
- For anything internet-facing, additionally put it behind a reverse proxy with authentication and TLS.
- Anyone who can reach the unauthenticated API (or upload compose files) can effectively control the Docker host.

Additional guidance is in `SECURITY.md`.

## Testing

Backend unit tests (registry/image parsing, compose storage, hidden-container filtering):

```bash
pip install -r backend/requirements-dev.txt
cd backend
pytest
```

## Development Notes

- Frontend uses relative `/api` requests and Vite proxy in development.
- Backend serves `frontend/dist` when a production build exists.
- Uploaded compose/runtime data is stored in `backend/compose_files/` (override with `COMPOSE_DIR`) and should not be committed.

## Documentation

- Testing the native Linux install (including WSL): [`docs/testing-native-install-linux.md`](docs/testing-native-install-linux.md)
- Testing the native macOS install: [`docs/testing-native-install-macos.md`](docs/testing-native-install-macos.md)
- Security policy: `SECURITY.md`
- Contributing guide: `CONTRIBUTING.md`
- Changelog: `CHANGELOG.md`
- Support: `SUPPORT.md`
