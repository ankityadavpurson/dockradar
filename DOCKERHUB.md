# DockRadar

**Know when your containers are out of date - and update them in one click, on one Docker host or many.**

DockRadar is a self-hosted dashboard that watches the Docker images running on your hosts. It periodically checks each container's image against its upstream registry, shows which ones have a newer tag or digest available, and lets you apply updates - one container, a selected few, or all at once. Compose-managed containers are updated by editing and re-running their compose file; the rest are recreated with their full configuration and rolled back if the new container doesn't stay up. Optional email alerts tell you when something needs attention.

Two images:

- **`ankityadavpurson/dockradar`** - the hub: dashboard, API, scheduler and email. On its own it watches the Docker host it runs on.
- **`ankityadavpurson/dockradar-agent`** - the agent, one per extra Docker host. It connects out to the hub, so agent hosts need no open ports.

Source code: [github.com/ankityadavpurson/dockradar](https://github.com/ankityadavpurson/dockradar)

## Features

- Containers (running and stopped) across any number of Docker hosts, with a host filter
- Tag + digest-based update detection; one registry check per image across all hosts
- Single, selected, or bulk updates; hosts update in parallel
- Direct updates keep the full container configuration and roll back on failure
- Compose-based update flow
- Read-only hosts for monitoring without changes
- Background scans, deduplicated email notifications
- Optional API-key protection, encrypted secrets
- Dark / light / system theme

## Tags

| Tag | Description |
| --- | --- |
| `latest` | Latest build from the `main` branch |
| `X.Y.Z` | Versioned releases (see [Releases](https://github.com/ankityadavpurson/dockradar/releases)) |
| `sha-<commit>` | Build of a specific commit |

Platforms: `linux/amd64`, `linux/arm64`. Also published as `ghcr.io/ankityadavpurson/dockradar` and `ghcr.io/ankityadavpurson/dockradar-agent`. Run the hub and its agents at the same version.

## Quick start - the hub

```bash
docker run -d --name dockradar --restart unless-stopped \
  -p 8086:8086 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v dockradar-data:/data \
  --env-file .env \
  ankityadavpurson/dockradar:latest
```

`--env-file` is optional. Then open `http://<your-host>:8086`.

Docker Compose:

```yaml
services:
  dockradar:
    image: ankityadavpurson/dockradar:latest
    container_name: dockradar
    volumes:
      - ./data:/data
      - /var/run/docker.sock:/var/run/docker.sock
    env_file:
      - path: .env
        required: false   # requires Docker Compose v2.24+
    ports:
      - "8086:8086"
    restart: unless-stopped
```

## Adding hosts - the agent

In the dashboard, open **Settings → Hosts → Add host**. It shows the command for the new host, with its token and the hub's key filled in:

```bash
docker run -d --name dockradar-agent --restart unless-stopped \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v dockradar-agent:/data \
  -e HUB_URL='https://dockradar.example.com' \
  -e TOKEN='…' \
  -e HUB_KEY='…' \
  ankityadavpurson/dockradar-agent:latest
```

Set `APP_URL` on the hub to the address agents should use. Add `-e AGENT_READONLY=true` for a host that should only be monitored.

## Volumes and ports

| Path / Port | Image | Purpose |
| --- | --- | --- |
| `/var/run/docker.sock` | both | **Required.** Access to the Docker daemon. |
| `/data` | hub | Database, encryption key, uploaded compose files. Mount it so they survive recreation. |
| `/data` | agent | The agent's key, which the hub pins. |
| `8086` | hub | Web UI and API (health check at `/api/health`). The agent opens no ports. |

To update compose stacks from the UI, also bind-mount each stack directory at its exact host path, read-write (e.g. `-v /srv/stacks:/srv/stacks`).

## Upgrading from v13

Mount your old data folder at `/data` - e.g. `./backend/compose_files:/data` instead of `./backend/compose_files:/app/backend/compose_files`. On first start the hub imports v13's settings, registry credentials, API key, compose files and associations, and keeps the old files as `*.v13.bak`.

## Hub environment variables

All are optional and most can also be changed in the UI (Settings). The full annotated list is in [`.env.example`](https://github.com/ankityadavpurson/dockradar/blob/main/.env.example).

| Variable | Default | Description |
| --- | --- | --- |
| `SCAN_INTERVAL_HOURS` | `6` | How often automatic scans run |
| `EMAIL_TO` | *(empty)* | Notification recipient. Leave empty to disable email |
| `EMAIL_FROM` | `dockradar@example.com` | Sender address |
| `SMTP_HOST` / `SMTP_PORT` | `smtp.gmail.com` / `587` | SMTP server (`465` switches to implicit SSL) |
| `SMTP_USER` / `SMTP_PASSWORD` | *(empty)* | SMTP credentials. Omit for unauthenticated relays |
| `APP_URL` | *(empty)* | The hub's public URL: link in emails, address in agent install commands |
| `API_KEY` | *(empty)* | When set, every `/api` route except `/api/health` requires the `X-Api-Key` header |
| `HIDDEN_REPOSITORY` | *(empty)* | Comma-separated container or repository names to ignore |
| `REGISTRY_CACHE_TTL` | `300` | Registry response cache, in seconds |
| `LOCAL_AGENT` | `auto` | Watch the hub's own Docker host (`auto`: if the socket is reachable) |
| `DOCKRADAR_SECRET_KEY` | *(empty)* | Encryption key for saved secrets; default is `/data/secret.key` |
| `LOG_FILE` | *(empty)* | Also log to this file (console only by default) |

## Security

Mounting the Docker socket gives DockRadar full control of the Docker host, and the hub controls every connected agent - treat it as a privileged service. It has no user accounts.

- Set `API_KEY`, and put the hub behind a reverse proxy with TLS for anything beyond your LAN.
- Agents authenticate with a token plus a key the hub pins; the hub proves itself with the key in the agent's command. Use `https://` for `HUB_URL` across untrusted networks.

See [SECURITY.md](https://github.com/ankityadavpurson/dockradar/blob/main/SECURITY.md) for details.

## Links

- [Source code](https://github.com/ankityadavpurson/dockradar)
- [Releases](https://github.com/ankityadavpurson/dockradar/releases)
- [Changelog](https://github.com/ankityadavpurson/dockradar/blob/main/CHANGELOG.md)
- [Issues](https://github.com/ankityadavpurson/dockradar/issues)
- License: [MIT](https://github.com/ankityadavpurson/dockradar/blob/main/LICENSE)
