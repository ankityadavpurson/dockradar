# DockRadar

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26-00add8)](https://go.dev/)
[![React](https://img.shields.io/badge/React-18-61dafb)](https://react.dev/)

Know when your containers are out of date - and update them in one click, on one Docker host or many.

DockRadar is a self-hosted dashboard that keeps an eye on the Docker images running on your hosts. It periodically checks each container's image against its upstream registry, tells you which ones have a newer tag or digest available, and lets you apply updates - one container, a selected few, or all at once - without dropping to the command line. For containers managed by Compose, it edits and re-runs the compose file for you; for the rest, it recreates the container with its full configuration and rolls back if the new one doesn't stay up. Optional email alerts mean you don't even have to open the dashboard to find out something needs attention.

It is two small Go programs: the **hub** (the dashboard, API and scheduler) and an **agent** for each extra Docker host. A single-host install is just the hub - it watches the Docker host it runs on by itself.

## Features

- Container discovery (running and stopped) across any number of Docker hosts
- Tag + digest-based update detection; one registry check per image, however many hosts run it
- Single, selected, or bulk updates; updates on different hosts run in parallel
- Direct updates keep the whole container configuration (mounts, networks, aliases, limits, healthchecks, ...) and roll back on failure
- Compose-based update flow, using the stack's own compose file or an uploaded one
- Per-container detail view (ports, mounts, env keys, networks, labels, update coverage)
- Background scan scheduler and optional email notifications (each update announced once)
- Webhooks: let a CI/CD pipeline or another app update the containers running an image right after it pushes a build
- Read-only hosts: monitor a production host without allowing changes from the dashboard
- Optional API-key protection (`API_KEY`), encrypted secrets
- Hide containers from the dashboard (`HIDDEN_REPOSITORY`)
- Dark / light / system theme

## How it works

```text
            Browser
               │  /api  (X-Api-Key)
┌──────────────▼───────────────────────────┐
│ HUB  (dockradar)                         │
│  UI · API · SQLite · scheduler · email   │
│  registry checks · credentials · secrets │
│  [built-in agent for its own host]       │
└──────▲───────────────▲───────────────────┘
       │ wss://hub/api/agent/ws  (the agent dials out)
  ┌────┴─────┐    ┌────┴─────┐
  │  AGENT   │    │  AGENT   │   one per extra Docker host
  │  docker  │    │  docker  │
  └──────────┘    └──────────┘
```

- The **hub** keeps all state and makes every decision: what's outdated, what to update, when to email. Registry credentials stay on the hub; an agent receives the one it needs with each update and doesn't store it.
- An **agent** holds no state. It reports its host's containers (again within seconds of any Docker event) and carries out the hub's commands: pull and recreate, remove, read or update a compose stack.
- Agents connect **out** to the hub over a WebSocket, so agent hosts need no open ports. Each side proves who it is: the agent with a token and a key the hub pins on first connection, the hub by signing with the key given in the agent's install command. See [SECURITY.md](SECURITY.md).
- A host whose agent is offline keeps its containers listed from the last report; they can't be updated until it reconnects.

## Quick start (Docker)

```bash
curl -fsSLO https://raw.githubusercontent.com/ankityadavpurson/dockradar/main/docker-compose.yml
docker compose up -d
```

or

```bash
docker run -d --name dockradar --restart unless-stopped -p 8086:8086 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v dockradar-data:/data \
  ankityadavpurson/dockradar:latest
```

Open `http://<host>:8086`. The containers of the host DockRadar runs on appear straight away.

Images are on Docker Hub (`ankityadavpurson/dockradar`, `ankityadavpurson/dockradar-agent`) and GHCR (`ghcr.io/ankityadavpurson/dockradar`, `…/dockradar-agent`), for `linux/amd64` and `linux/arm64`.

Configuration goes in a `.env` file next to `docker-compose.yml` (see [`.env.example`](.env.example)) or in **Settings** in the UI.

## Adding Docker hosts

1. In the dashboard, open **Settings → Hosts → Add host** and give it a name.
2. Run the command shown on the new host. There are three versions: `docker run`, a Compose service, or a native install without Docker. The command contains the host's token, which is shown only once (you can make a new one later with **New token**).
3. The host turns online as soon as its agent connects, and its containers join the dashboard with a **Host** column and filter.

The agent needs to reach the hub's address - set **`APP_URL`** (Settings → General) to the URL agents should use, e.g. `https://dockradar.example.com`; the install commands are built from it. Use `https://` when agents connect over a network you don't fully trust.

Per host you can **rename** it, switch it to **read-only** (the hub refuses updates and removals there; setting `AGENT_READONLY=true` on the agent enforces the same on the host itself), issue a **new token** (the old one stops working and the agent must be re-installed with the new command), or **remove** it.

Agent settings (environment variables of the agent):

| Variable | Meaning |
| --- | --- |
| `HUB_URL` | the hub's address (`https://…` or `http://…`) |
| `TOKEN` | the host's token, from the hub |
| `HUB_KEY` | the hub's public key, from the hub |
| `AGENT_READONLY` | `true` = only monitor; refuse updates and removals |
| `AGENT_DATA_DIR` | where the agent keeps its key (`/data` in the image) |
| `DOCKER_HOST` | Docker daemon to use (default: the local socket) |
| `LOG_LEVEL` | `debug`, `info`, `warn` or `error` |

## Install natively (Linux and macOS, without Docker)

DockRadar runs as a single binary: a systemd service on Linux, a per-user LaunchAgent on macOS. The installer downloads the release for your OS and CPU (amd64 or arm64) and checks its checksum. Docker must be installed (Docker Engine on Linux; Docker Desktop, OrbStack or Colima on macOS); the `docker compose` plugin is used for compose updates.

**Hub**

```bash
# Linux
curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/install.sh | sudo bash
# macOS - as your normal user, without sudo
curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/install.sh | bash
```

**Agent** - copy the command from **Settings → Hosts → Add host** (it ends in `--agent --hub-url … --token … --hub-key …`; add `--readonly` for a monitor-only host).

| What | Linux | macOS |
| --- | --- | --- |
| Hub configuration | `/etc/dockradar/dockradar.env` | `~/Library/Application Support/DockRadar/dockradar.env` |
| Agent configuration (holds the token) | `/etc/dockradar/agent.env` | `~/Library/Application Support/DockRadar/agent.env` |
| Data | `/var/lib/dockradar`, `/var/lib/dockradar-agent` | `~/Library/Application Support/DockRadar/data`, `…/agent` |
| Logs | `journalctl -u dockradar -f`, `/var/log/dockradar/` | `~/Library/Logs/DockRadar/` |
| Binaries | `/usr/local/bin/dockradar`, `dockradar-agent` | `~/Library/Application Support/DockRadar/bin/` |

- **Change settings**: most can be changed in the UI. For the rest, edit the hub configuration and restart: `sudo systemctl restart dockradar` (macOS: `launchctl kickstart -k gui/$(id -u)/com.dockradar`).
- **Upgrade**: re-run the install command; configuration and data are kept. Pin a version with `… | sudo bash -s -- --version 14.0.0`.
- **Uninstall** (keeps configuration and data; add `-s -- --purge` to delete them too):

  ```bash
  curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/uninstall.sh | sudo bash
  ```

> The service users (`dockradar`, `dockradar-agent`) are added to the `docker` group, which is root-equivalent on the host. On macOS the hub listens on `127.0.0.1` by default; set `HOST=0.0.0.0` and `API_KEY` to reach it from other devices.

## Upgrading from v13

v14 replaces the Python backend with the Go hub. On first start the hub imports everything v13 kept in its data folder: settings, registry credentials, the API key, uploaded compose files and their associations, and which updates were already announced. Secrets are re-encrypted with the same key (`secret.key` or `DOCKRADAR_SECRET_KEY`), so nothing needs to be entered again. The old files stay in place, renamed to `*.v13.bak`.

- **Docker Compose**: point the data volume at your old folder - change `./backend/compose_files:/app/backend/compose_files` to `./backend/compose_files:/data` - and use the new image. (Or set `V13_DATA_DIR` to where the old folder is mounted.)
- **Native install**: re-run the install command. It keeps `/etc/dockradar/dockradar.env`, whose `COMPOSE_DIR` still points at the old folder, and replaces the Python app in `/opt/dockradar` with the binary.

The containers of the host the hub runs on show up as before; the new Hosts card is where other hosts are added.

## Configuration

Most settings can be changed in the UI under **Settings**; changes apply immediately and are stored in the hub's database. A value saved in the UI takes priority over the environment; **Reset** makes a setting follow the environment (or the default) again. `HOST`, `PORT`, `LOG_FILE`, `DATA_DIR` and `DOCKER_HOST` are read only at startup and are shown read-only.

See [`.env.example`](.env.example) for the full list. The most important ones:

- `SCAN_INTERVAL_HOURS` - how often to scan automatically
- `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASSWORD`, `EMAIL_FROM`, `EMAIL_TO` - email notifications
- `APP_URL` - the hub's public URL: the link in emails and the address in agent install commands
- `API_KEY` - when set, every `/api` route except `/api/health` requires the `X-Api-Key` header. The UI asks for it once; it can also be set or generated in Settings
- `HIDDEN_REPOSITORY` - comma-separated container or repository names to ignore entirely
- `REGISTRY_CACHE_TTL`, `COMPOSE_TIMEOUT`
- `DATA_DIR` - database, key and compose files (`/data` in the image; `COMPOSE_DIR` is accepted too)
- `LOCAL_AGENT` - `auto` (default: watch the hub's own Docker host if its socket is reachable), `true` or `false`
- `DOCKRADAR_SECRET_KEY` - see *Encrypted secrets*

### Email notifications (Gmail)

Gmail requires an [App Password](https://myaccount.google.com/apppasswords) (2-Step Verification must be on). Set `SMTP_USER`, `SMTP_PASSWORD` (the app password), `EMAIL_FROM` and `EMAIL_TO`; `SMTP_HOST`/`SMTP_PORT` default to `smtp.gmail.com:587` (STARTTLS, or port `465` for implicit SSL). Then use **Send test email** in Settings. Scans that find new updates send one email, and each update is announced only once.

## Private images

Images on private registries show **Error - Registry requires authentication** until DockRadar can sign in. Open **Settings → Registries** (or **Add credentials** in the scan error dialog), enter the registry host, a username and an access token, **Test**, and save. The credentials are used for scans, updates and `docker compose` pulls on every host.

| Registry | Username | Token |
|---|---|---|
| `ghcr.io` | your GitHub username | a **classic** personal access token with only `read:packages` |
| `docker.io` | your Docker Hub username | a Docker Hub access token with read access |
| self-hosted (`registry:2`, Harbor, GitLab, …) | registry user | password or read-only token |

### Encrypted secrets

Registry tokens, the SMTP password and the API key are stored encrypted (AES-256-GCM) in the hub's database. The key comes from `DOCKRADAR_SECRET_KEY` if set, otherwise from `DATA_DIR/secret.key`, created on first use.

- Set `DOCKRADAR_SECRET_KEY` (in `.env` or your service manager, not in the data folder) to keep the key apart from the data.
- **Keep the key.** Without it, saved secrets can't be decrypted: DockRadar logs a warning and keeps the encrypted values until the key is restored. Include `secret.key` in backups.
- **An unreadable API key locks the API** rather than opening it.

## Updates

**Direct update** (containers not managed by Compose): DockRadar pulls the new image, renames the old container, creates the new one from the old container's full configuration (everything `docker inspect` shows: mounts, every network with its aliases, capabilities, devices, limits, healthcheck, …) and starts it. If it doesn't start or stops within 10 seconds, the new container is removed and the old one is renamed back and restarted. Environment, labels, command and entrypoint values that only came from the old image's defaults follow the new image.

**Compose update** runs `docker compose pull` + `up -d` against the service's own compose file (found from its `com.docker.compose.*` labels) or an uploaded one. For a **pinned tag** it rewrites the `image:` line to the newer tag first (keeping a `.bak` copy) and leaves the rest of the file untouched. This runs on the container's host, so the hub or agent there needs:

1. a `docker compose` CLI (both images include it; the UI disables Compose when it's missing),
2. the compose file at its labelled path, writable, and
3. the Docker socket.

**In a container**, bind-mount each stack directory at its exact host path, read-write:

```yaml
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - /srv/stacks:/srv/stacks          # same path on both sides
```

**Natively**, the service user (`dockradar` or `dockradar-agent`) needs read/write on the stack folders:

```bash
sudo chgrp -R dockradar /path/to/stacks
sudo chmod -R g+rwX /path/to/stacks
sudo find /path/to/stacks -type d -exec chmod g+s {} +   # new .bak files inherit the group
```

(For a stack under `/etc`, also add `ReadWritePaths=/that/dir` to the unit; `ProtectSystem=full` makes `/etc` read-only.)

## Webhooks

A webhook lets a CI/CD pipeline (or any other app) update the containers running an image as soon as it pushes a new build, without waiting for the next scan and without the admin `API_KEY`.

Add one in **Settings → Webhooks** with a name and an image (`ghcr.io/owner/app`, `nginx`, …). Add a tag (`ghcr.io/owner/app:main`) to update only the containers on that tag. DockRadar shows the webhook's token **once**, with ready-to-paste calls. Each webhook can only update its own image, and you can give it a new token or remove it at any time.

A trigger updates every container running the image, on every host. Each container **pulls the tag it already runs again** (`:latest`, `:main`, …) and is recreated. It is never moved to another tag. Containers with a compose project are updated through it (`docker compose pull` + `up -d`), and their compose file is left as it is. Containers on read-only or offline hosts, and containers pinned to a digest, are skipped.

```bash
# Wait for the updates: HTTP 200 when they all worked, 500 if one failed.
curl -fsS -X POST -H "Authorization: Bearer $DOCKRADAR_WEBHOOK_TOKEN" \
  "https://dockradar.example.com/api/hooks/update?wait=true"

# Or start them in the background (HTTP 202) and return at once.
curl -fsS -X POST -H "Authorization: Bearer $DOCKRADAR_WEBHOOK_TOKEN" \
  https://dockradar.example.com/api/hooks/update
```

In GitHub Actions, save the token as a repository secret and add a step after the one that pushes the image:

```yaml
- name: Update containers running ghcr.io/owner/app
  run: >-
    curl -fsS -X POST
    -H "Authorization: Bearer ${{ secrets.DOCKRADAR_WEBHOOK_TOKEN }}"
    "https://dockradar.example.com/api/hooks/update?wait=true"
```

- **Token**: always send it in the `Authorization: Bearer <token>` header. It is never accepted in the URL, where proxies and access logs would record it.
- **Tag**: `?tag=main` or a JSON body `{"tag": "main"}` limits a trigger to the containers on that tag.
- **Responses**: `401` bad token, `404` no container runs the image, `409` a scan or update is already running (retry later), `422` every matching container was skipped or the tag isn't the webhook's.

The token travels with every call, so put the hub behind HTTPS before calling it over a network you don't trust.

## API

All routes are under `/api` and need `X-Api-Key` when `API_KEY` is set (except `/api/health`, and webhook triggers, which use their own token).

- `GET /health`, `GET|PUT /settings`, `POST /email/test`
- `GET /containers`, `GET /containers/{name}`, `GET /containers/{name}/details`, `DELETE /containers/{name}`
- `POST /scan`, `GET /scan/status`
- `POST /containers/{name}/update`, `POST /update/selected` (`{"ids": [...]}`), `POST /update/all`
- `PUT /containers/{name}/auto-update` (`{"mode": "off" | "pull" | "compose"}`)
- `GET /registries`, `PUT|DELETE /registries/{host}`, `POST /registries/test`
- `GET|POST /compose`, `GET|PUT|DELETE /compose/{file_id}`, `GET /compose/{file_id}/content`, `GET /compose/{file_id}/download`
- `GET /compose/associations`, `POST /compose/associate`, `DELETE /compose/associate/{name}`
- `GET /containers/{name}/compose-diff`, `POST /containers/{name}/compose-update`
- `GET|POST /hosts`, `PATCH|DELETE /hosts/{id}`, `POST /hosts/{id}/rotate-token`
- `GET|POST /webhooks` (`{"name": ..., "image": ...}`), `DELETE /webhooks/{id}`, `POST /webhooks/{id}/rotate-token`
- `POST /hooks/update` (`Authorization: Bearer <token>`), with optional `?wait=true` (see [Webhooks](#webhooks))

Container routes take `?host=<id>` to pick the host when the same name runs on several.

## Security

DockRadar controls Docker on every connected host - treat the hub as a privileged service. It has no user accounts. Don't expose it to the internet without `API_KEY`, TLS and preferably an authenticating reverse proxy. Read [SECURITY.md](SECURITY.md) for the agent trust model.

## Development

Requirements: Go 1.26+, Node.js 20+ and Yarn 1.x, and a Docker daemon.

```bash
./scripts/start.sh          # or scripts\start.ps1 / scripts\start.bat on Windows
```

This runs the hub (`go run ./cmd/hub`, API on `:8086`, data in `./data`) and the Vite dev server (`http://localhost:5173`, proxying `/api` to the hub).

```bash
go test ./...                                     # hub and agent tests
go run ./cmd/agent -env-file agent.env            # a local agent against your dev hub
cd frontend && yarn build                         # UI check + production bundle
go build -tags embedfrontend -o dockradar ./cmd/hub   # hub with the UI embedded
docker build --target hub -t dockradar .          # images (--target agent for the agent)
```

```text
cmd/hub, cmd/agent        the two binaries
internal/protocol         hub ↔ agent messages
internal/agent            agent: connection, Docker, compose
internal/hub              hub: API, agents, scans, registry, settings, secrets, store, importv13
frontend                  React UI (embedded into the hub with -tags embedfrontend)
packaging, scripts        systemd units, installer, dev launchers
```

## Documentation

- Testing the native install: [Linux](docs/testing-native-install-linux.md), [macOS](docs/testing-native-install-macos.md)
- [Security policy](SECURITY.md) · [Contributing](CONTRIBUTING.md) · [Changelog](CHANGELOG.md) · [Support](SUPPORT.md)
