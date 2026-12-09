# DockRadar agent

**Connects a Docker host to a [DockRadar](https://hub.docker.com/r/ankityadavpurson/dockradar) hub, so one dashboard can watch and update containers on many hosts.**

DockRadar is a self-hosted dashboard that checks your containers' images against their registries and updates them in one click. The **hub** (`ankityadavpurson/dockradar`) holds the dashboard, the database, the registry checks and the email alerts, and it watches the host it runs on by itself. Run this **agent** on every other Docker host you want in the same dashboard.

The agent is small and holds no state:

- It reports the host's containers to the hub, and again within seconds of any Docker event.
- It carries out the hub's commands: pull and recreate a container (with rollback if the new one doesn't stay up), remove one, or update a compose stack.
- It **connects out** to the hub over a WebSocket, so the agent host needs no open ports.

Source code: [github.com/ankityadavpurson/dockradar](https://github.com/ankityadavpurson/dockradar)

## Quick start

1. In the DockRadar dashboard, open **Settings → Hosts → Add host** and give the host a name.
2. Run the command it shows on the new host. The token is shown only once.

```bash
docker run -d --name dockradar-agent --restart unless-stopped \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v dockradar-agent:/data \
  -e HUB_URL='https://dockradar.example.com' \
  -e TOKEN='<token from the hub>' \
  -e HUB_KEY='<hub key from the hub>' \
  ankityadavpurson/dockradar-agent:latest
```

The host turns online in the dashboard as soon as the agent connects.

### Docker Compose

```yaml
services:
  dockradar-agent:
    image: ankityadavpurson/dockradar-agent:latest
    container_name: dockradar-agent
    restart: unless-stopped
    environment:
      HUB_URL: "https://dockradar.example.com"
      TOKEN: "<token from the hub>"
      HUB_KEY: "<hub key from the hub>"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - dockradar-agent:/data
      # For compose updates, mount your stack folders at the same paths:
      # - /srv/stacks:/srv/stacks

volumes:
  dockradar-agent:
```

## Environment variables

| Variable | Required | Description |
| --- | --- | --- |
| `HUB_URL` | yes | The hub's address, `https://…` or `http://…` (the hub's `APP_URL`) |
| `TOKEN` | yes | This host's token, from **Settings → Hosts** on the hub |
| `HUB_KEY` | yes | The hub's public key, shown with the token |
| `AGENT_READONLY` | no | `true` = only monitor: refuse updates and removals, whatever the hub asks |
| `AGENT_DATA_DIR` | no | Where the agent keeps its key. `/data` in this image |
| `DOCKER_HOST` | no | Docker daemon to use. Default: the mounted socket |
| `LOG_LEVEL` | no | `debug`, `info` (default), `warn` or `error` |

## Volumes

| Path | Purpose |
| --- | --- |
| `/var/run/docker.sock` | **Required.** Access to the host's Docker daemon. |
| `/data` | The agent's key, which the hub pins on first connection. Keep it on a volume: a new key means re-adding the host with a new token. |
| your stack folders | Optional. To update compose stacks, mount each stack directory at its **exact host path**, read-write, so the paths in the containers' `com.docker.compose.*` labels resolve. |

## Tags

| Tag | Description |
| --- | --- |
| `latest` | Latest release |
| `X.Y.Z` | Versioned releases (see [Releases](https://github.com/ankityadavpurson/dockradar/releases)) |
| `sha-<commit>` | Build of a specific commit |

Platforms: `linux/amd64`, `linux/arm64`. Also published as `ghcr.io/ankityadavpurson/dockradar-agent`. **Run the same version as the hub.**

No containers? The agent also installs natively, without Docker: **Settings → Hosts → Add host → Without Docker** gives a one-line installer for Linux (systemd) and macOS.

## Security

The agent has the Docker socket, so it is root-equivalent on its host. The connection is built around that:

- **Both sides prove who they are.** The agent sends its token (the hub stores only a hash) and signs with its own key, which the hub pins on first connection, so a copied token is useless from another machine. The hub signs with the key given in `HUB_KEY`, so a server pretending to be the hub gets nothing.
- **Use `https://` for `HUB_URL`** across any network you don't fully trust: registry credentials travel to the agent with an update.
- **Registry credentials stay on the hub.** The agent receives the one it needs for an update, uses it in memory, and never stores it.
- **Rotate the token** (**Settings → Hosts → New token**) if it or the agent's `/data` may have leaked. The old token stops working at once.
- **Monitor-only hosts:** set `AGENT_READONLY=true`. The agent then refuses changes itself, even if the hub is compromised.

More in [SECURITY.md](https://github.com/ankityadavpurson/dockradar/blob/main/SECURITY.md).

## Troubleshooting

`docker logs dockradar-agent`:

| Log says | Meaning |
| --- | --- |
| `connected to the hub` | All good. |
| `the hub doesn't accept this TOKEN` | The token was rotated or the host removed: copy a fresh command from the hub. |
| `the hub's signature doesn't match HUB_KEY` | `HUB_KEY` doesn't belong to the hub at `HUB_URL` (wrong key, or not your hub). |
| `this agent's key doesn't match the agent this host was enrolled with` | The agent's `/data` was lost or this is a different machine: click **New token** on the hub and use the new command. |
| `isn't supported by this hub` | Hub and agent versions are too far apart: run the same version. |
| `the server didn't start a DockRadar handshake` / `hub connection lost` | The agent can't reach the hub at `HUB_URL`: check the address, firewall, or reverse proxy (it must pass WebSocket upgrades on `/api/agent/ws`). The agent keeps retrying. |

## Links

- [The hub image](https://hub.docker.com/r/ankityadavpurson/dockradar)
- [Source code](https://github.com/ankityadavpurson/dockradar)
- [Releases](https://github.com/ankityadavpurson/dockradar/releases) · [Changelog](https://github.com/ankityadavpurson/dockradar/blob/main/CHANGELOG.md) · [Issues](https://github.com/ankityadavpurson/dockradar/issues)
- License: [MIT](https://github.com/ankityadavpurson/dockradar/blob/main/LICENSE)
