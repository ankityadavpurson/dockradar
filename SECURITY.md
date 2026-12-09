# Security Policy

## Supported Versions

| Version        | Supported |
|----------------|-----------|
| 14.x (latest)  | Yes       |
| < 14.x         | No        |

Only the latest minor release on the current major line receives security
fixes. Older majors are not patched - upgrade to the latest `14.x` release.
The hub and its agents should run the same version.

## Reporting a Vulnerability

Do not report security vulnerabilities in public issues.

Preferred path:

- Use GitHub private vulnerability reporting (Security Advisories) for this repository.

Fallback path:

- Open a private maintainer contact request through repository Discussions and label it `security-contact-request`.

Include:

- Impact summary
- Reproduction steps or proof of concept
- Affected versions
- Suggested mitigation, if available

Target response times:

- Initial acknowledgement: within 72 hours
- Initial triage status: within 7 days

## Operational Security Notes

DockRadar can control Docker containers on every connected host. Treat the hub as a privileged service: anyone who controls it controls all of its hosts.

1. Docker socket / daemon access

- Mounting `/var/run/docker.sock` or exposing Docker TCP gives high privilege.
- Prefer least-exposed access patterns and isolated networks.

2. Docker TCP without TLS

- `tcp://...:2375` is unauthenticated and unencrypted.
- Use only in trusted local development scenarios.

3. Remote Docker over SSH

- `DOCKER_HOST=ssh://user@host` is preferred over raw TCP.
- Enforce SSH key hygiene and host key verification.

4. API exposure

- DockRadar has no user accounts or RBAC. An optional shared API key is available: set `API_KEY` in the environment and every `/api` route except `/api/health` will require the `X-Api-Key` header.
- The API key is a single shared secret sent per request - it is not a substitute for TLS or real authentication on untrusted networks.
- Do not expose the API directly to the public internet.
- For internet-facing deployments, use a reverse proxy with authentication and TLS in addition to `API_KEY`.
- Note: uploading a compose file and triggering a compose update effectively runs attacker-chosen container definitions - anyone with API access can control the Docker host.
- The UI holds the API key in the browser's `localStorage` (`dockradar_api_key`). It is readable by any script running on the page and persists on shared machines - clear it (`localStorage.removeItem('dockradar_api_key')`) when using a browser you do not control.
- Cross-origin browser access is limited to the `localhost`/`127.0.0.1` dev-server origins (`AllowedOrigins` in `internal/hub/api/api.go`). The UI is served by the hub itself, so a reverse proxy in front of it needs no CORS changes - do not widen the list to `*`.

5. Secrets handling

- Never commit `.env`. It holds live runtime secrets - Docker Compose loads it
  into the container via `env_file`, and it is excluded from the image by
  `.dockerignore` and from git by `.gitignore`.
- Restrict `.env` file permissions on the host (e.g. `chmod 600 .env`), since it
  contains the SMTP password and any `API_KEY`.
- Rotate SMTP/API credentials if exposure is suspected. For Gmail, revoke the
  App Password from your Google account.

6. Data handling

- The container-details API returns only environment-variable **names**, never their values, so secrets baked into a container's environment are not exposed through the UI or API.
- Uploaded compose files are stored **unencrypted** in the hub's database (`DATA_DIR/dockradar.db`, owner-only permissions) and may contain secrets. They are sent to an agent only for an update of a container associated with them. Restrict access to the data folder and its backups.
- "Update via compose" **reads and writes the real compose files** of managed stacks (rewriting a pinned `image:` tag, keeping a `.bak`). Grant DockRadar write access only to the stack directories you intend it to manage - on a container install this is scoped by which host paths you bind-mount read-write. Anyone with API access can trigger these edits and container recreations.

7. Agents (remote Docker hosts)

The agent runs next to a Docker socket, so it is root-equivalent on its host, and it does whatever the hub tells it. The trust model is built around that:

- **The agent connects out.** Agent hosts need no open ports; the agent dials `HUB_URL/api/agent/ws`.
- **The agent proves itself twice.** It sends the host's token (the hub stores only a SHA-256 hash and compares in constant time) and signs the hub's challenge with its own ed25519 key. The hub pins that key's fingerprint on the first successful connection (trust on first use), so a token copied later is useless from another machine.
- **The hub proves itself too.** The hub signs the agent's challenge with its ed25519 key, and the agent checks it against `HUB_KEY` from its install command. A server that merely pretends to be the hub (DNS spoofing, a wrong URL) gets nothing - no registry credentials, no commands are accepted from it. The hub's private key is stored encrypted in its database.
- **Use `wss://` (HTTPS) across any network you don't fully trust.** The handshake is safe over plain HTTP, but the session isn't encrypted: registry credentials are sent to the agent with an update, and inventories reveal your containers. The Hosts card warns when the hub's address is `http://` and not local.
- **Registry credentials stay on the hub.** An agent gets the credentials for the one registry an update needs, uses them in memory for that pull, and never stores them.
- **Rotating a token** (Hosts → New token) disconnects the agent, invalidates the old token and clears the pinned key; re-install the agent with the new command. Do this whenever a token or an agent's data folder (`agent.key`) may have leaked, or the host is rebuilt. **Removing** a host invalidates its token for good.
- **Read-only hosts.** For hosts that should only be watched, switch the host to read-only in the hub *and* run the agent with `AGENT_READONLY=true` (`--readonly` for the native installer): the agent then refuses updates and removals itself, even if the hub is compromised.
- **Protect the agent's configuration.** The token sits in the agent's environment (`/etc/dockradar/agent.env`, mode 640, root and the agent's user, for a native install); the agent's key is in `AGENT_DATA_DIR`.

8. Known limitations

- The `X-Api-Key` header is compared in constant time, but it remains a single shared secret with no per-user identity - treat `API_KEY` as a deployment gate behind TLS, not a hardened auth boundary.
- There is no rate limiting, account lockout, or audit log. Put DockRadar behind a proxy that provides these for any exposed deployment.

## Disclosure and Credit

After remediation, maintainers may publish:

- A changelog/security note
- CVE or advisory metadata (if applicable)
- Optional reporter credit, if requested
