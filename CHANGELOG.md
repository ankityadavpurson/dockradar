# Changelog

All notable changes to DockRadar will be documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.0.0/).
DockRadar uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [Unreleased]

## [14.7.0] - 2026-12-22

### Changed
- The container logs and the progress log use compact rows and share a
  **Timestamps** toggle, off by default. API: `GET /api/scan/status` has a new
  `log` list with the time and id of every line; `progress` is unchanged.
- The progress log panel is as wide as the container logs (680 px).

### Fixed
- Container logs: indentation is kept, terminal colour codes and redrawn
  progress bars no longer show as garbage, and a level the line states itself
  wins over words in its text. Busy containers no longer slow the page down.
  "Clear" also works in the timed refresh modes, and switching mode or
  container can't show late lines from the previous one.
- Lines written to stdout and stderr at the same time are no longer mixed.
- Progress log: keeps up to 1000 lines instead of the last 50, stays closed
  when closed during a run, and follows a single update that starts slowly.


## [14.6.0] - 2026-12-22

### Added
- **Settings → About** shows the uptime of each connected agent host. Agents now
  report their start time (`agent_started_at` in `GET /api/hosts`), so uptime
  shows once an agent is updated.

### Changed
- Every loading indicator uses the radar scanner instead of xedonium's fan or ring.

## [14.5.0] - 2026-12-21

### Added
- **Settings → About.** Shows the hub version, commit and uptime, platform, Go
  and agent protocol versions, the Docker Engine and Compose CLI on the hub's
  host, the version and status of each connected agent host, and the xedonium
  and React versions the page uses. API: `GET /api/about`.
- User feedback and automatic reconnection when the connection to the hub is
  lost.

### Changed
- Update emails follow the dashboard theme (Segoe UI, flat square panels, grey
  palette, dark variant for mail clients that support it) and no longer list
  the image digest.
- Upgraded xedonium to 1.32.0.
- The theme toggle's sun icon is black in the light theme.

## [14.4.0] - 2026-12-11

### Added
- mask secrets in logs, progress, server logs and API headers

### Changed
- mark fake secrets in redaction tests for gitleaks

## [14.3.0] - 2026-12-11

### Added
- live container logs drawer and 1px focus styling
- compose stacks with automatic linking, project folders and preflight checks

### Changed
- gofmt internal/protocol/wire.go

## [14.2.0] - 2026-12-11

### Added
- **Auto-update per container.** *Enable auto-update* in the row's ⋮ menu asks
  how to apply new images - *Pull + recreate*, or *Via compose* for containers
  with a compose project; *Disable auto-update* asks to confirm.
  After each scheduled, startup or manual scan, outdated containers with
  auto-update on are updated; an update that fails is retried at the next
  scan, not in a loop. Rows show an **Auto** badge. API:
  `PUT /api/containers/{name}/auto-update`.
- **Webhooks.** *Settings → Webhooks* creates a webhook for an image, with its
  own token (shown once) and ready-to-paste curl and GitHub Actions calls. A
  CI/CD pipeline or another app calls it after pushing the image, and every
  container running that image re-pulls its current tag and is recreated,
  through its compose project when it has one. Read-only hosts and containers
  pinned to a digest are skipped. `?wait=true` waits and fails (HTTP 500)
  when an update fails. A webhook can only update its own image and needs no
  `API_KEY`. API: `POST /api/hooks/update` with the token in an
  `Authorization: Bearer` header (never in the URL); manage them with
  `/api/webhooks`.
- **Compose stacks.** Compose files now have their own page (*Compose* in the toolbar, `#/compose`). An uploaded compose file is a *stack*: a compose
  project on a host. On upload DockRadar finds the running project that uses
  the file's services and links its containers automatically, with no
  per-container linking. Containers whose image matches a service are
  suggested. Unlinking an automatic match keeps it unlinked; *reset* matches it
  again. Every container shows which compose file an update would use, and
  why (`compose_source` in `GET /api/containers`). API: `PATCH /api/compose/{file_id}`,
  `GET /api/compose/{file_id}/links`, `POST /api/compose/associate/{name}/reset`.
- **Project folder and companion files.** A stack can run from its real
  project folder on the host (inferred from the containers' compose labels),
  so `.env`, `env_file`, configs and `./` mounts resolve as they do for you.
  Without a folder, `.env` and env files can be uploaded to the stack. They are
  stored encrypted and written next to the compose file on the agent.
- **Compose preflight.** Before a stack update, and on demand
  (`GET /api/compose/{file_id}/check`), the agent checks that the files the
  compose file refers to exist and that `docker compose config` accepts it. An
  update is refused when it would mount a relative path (`./data`) with no
  project folder, since that would point at an empty folder.

### Changed
- A container linked to an uploaded compose file by hand is now updated from
  that file even when DockRadar can read the container's own compose file. The
  link used to be ignored in that case.
- Editing a stack so that it drops a service no longer loses the links to it
  quietly. The links are kept and marked as broken until you relink or
  remove them, and `PUT /api/compose/{file_id}` returns them as `broken_links`.
- `GET /api/compose/associations` lists automatic matches too (`via`:
  `manual` or `auto`).

## [14.1.0] - 2026-12-10

### Added
- enhance UI components with compact styles and improved action menus
- implement code splitting for improved performance and lazy loading of components

## [14.0.1] - 2026-12-09

### Changed
- add the Docker Hub page for the agent image

## [14.0.0] - 2026-12-09

DockRadar 14 is a rewrite of the backend in Go, and watches containers on any
number of Docker hosts from one dashboard. Existing installs upgrade in place:
see *Upgrading* below.

### Added
- **Multiple Docker hosts.** The hub (the dashboard) watches its own host as
  before; each extra host runs a small agent that connects out to the hub over
  a WebSocket, so agent hosts need no open ports. Add hosts in
  **Settings → Hosts**, which shows a ready-to-run `docker run`, Compose or
  native install command for each one.
- A **Host** column and filter in the dashboard, and banners for offline hosts.
  Both appear only once there is more than one host.
- **Read-only hosts**, switched in the hub or enforced on the host with
  `AGENT_READONLY=true`: monitored, never changed.
- Updates on different hosts run in parallel; one registry check per image
  serves every host that runs it.
- Agent authentication: a per-host token (stored hashed) plus an agent key the
  hub pins on first connection; the hub proves itself with a key given in the
  install command. Tokens can be rotated from the UI.
- A new image, `ankityadavpurson/dockradar-agent`. Both images are now built
  for `linux/amd64` and `linux/arm64`.
- `install.sh --agent --hub-url … --token … --hub-key … [--readonly]`
  installs the agent natively (systemd or LaunchAgent).

### Changed
- The backend is a single Go binary (`dockradar`) instead of a Python app: no
  Python, venv or pip on native installs, and a smaller image. The HTTP API is
  unchanged apart from additions (`host_id`/`host_name` on containers,
  `?host=` on container routes, `/api/hosts`).
- Data lives in a SQLite database in `DATA_DIR` (`/data` in the image;
  `COMPOSE_DIR` is still accepted) instead of JSON files. Secrets are encrypted
  with AES-256-GCM, using the same key as before.
- **Direct updates keep the whole container configuration** - named volumes,
  every network and alias, capabilities, devices, resource limits,
  healthchecks - and roll back to the old container if the new one fails to
  start or stops within 10 seconds.
- Compose updates change only the `image:` value of the compose file; the
  rest of the file is left byte-for-byte as it was.
- Newer tags are compared within the same tag shape (`1.2` vs `1.2.x`, `-alpine`
  stays `-alpine`), so a pinned tag is never moved to `latest` or another
  variant.
- The native installer downloads a prebuilt binary for the OS and CPU
  (amd64/arm64) and verifies its checksum.

### Removed
- The Python backend (`backend/`) and the interactive API docs at `/docs`.
- `DOCKER_HOST=ssh://…` - run an agent on that host instead.

### Upgrading
- **Docker:** mount your old data folder at `/data` (e.g.
  `./backend/compose_files:/data`) and switch to the new image. On first start
  the hub imports v13's settings, registry credentials, API key, compose files,
  associations and sent notifications, and keeps the old files as `*.v13.bak`.
- **Native:** re-run the install command. Configuration and data are kept and
  imported the same way.


## [13.25.1] - 2026-11-30

### Changed
- render the whole UI with xedonium components

## [13.25.0] - 2026-11-30

### Added
- add a color legend and confirm removing registry credentials

### Fixed
- keep undecryptable secrets, fail closed on a lost API key, verify digests

## [13.24.0] - 2026-11-29

### Added
- encrypt stored secrets (registry tokens, SMTP password, API key)

### Changed
- add secret scan workflow (gitleaks + forbidden files check)

## [13.23.0] - 2026-11-29

### Added
- support private registry images with saved credentials and single-image scans

## [13.22.2] - 2026-11-25

### Changed
- improve Header component layout and responsiveness for stats display

## [13.22.1] - 2026-11-21

### Changed
- update imports to use individual component paths from xedonium

## [13.22.0] - 2026-11-21

### Added
- add Settings page and API key prompt to the UI

### Changed
- build the frontend on xedonium 1.28 components
- code structure and remove redundant changes

## [13.21.2] — 2026-11-01

### Fixed
- enhance installation instructions with styled bulleted lists

## [13.21.1] — 2026-10-31

### Changed
- update workflow references from release.yml to pipeline.yml in documentation and code comments

## [13.21.0] — 2026-10-31

### Added
- add landing page with Firebase Hosting deploy
- add blog post on automated versioning and release pipeline

## [13.20.0] — 2026-10-19

### Added
- replace PNG assets with SVG versions for favicon and logo; add radar loader SVG

### Changed
- Update SVG assets and loading animation in the frontend
- replace favicon.svg with favicon.png and update logo; bump xedonium to version 1.15.0

## [13.19.7] — 2026-10-07

### Changed
- update xedonium dependency to version 1.7.0 and adjust component layout

## [13.19.6] — 2026-10-07

### Changed
- update xedonium dependency to version 1.6.0

## [13.19.5] — 2026-10-07

### Changed
- update CI workflows to use ubuntu-24.04 for consistency

## [13.19.4] — 2026-10-07

### Changed
- streamline OCI metadata handling in Dockerfile and workflows

## [13.19.3] — 2026-10-07

### Changed
- Add OCI image metadata to Dockerfile

## [13.19.2] — 2026-10-06

### Changed
- replace div elements with Divider components for consistent styling in Header, InfoBar, and Toolbar
- remove unnecessary border styles from InfoBar and Toolbar components
- Refactor code structure for improved readability and maintainability
- replace lucide-react icons with xedonium components and remove theme management

## [13.19.1] — 2026-10-05

- Maintenance release.

## [13.19.0] - 2026-09-18

### Added
- surface scan error reason via a dialog on the Error pill

## [13.18.0] - 2026-09-18

### Added
- add compose actions and editing support to container details

## [13.17.0] - 2026-09-18

### Added
- add full-page loader and boot loader for initial loading state
- implement scan result persistence and restore on startup

## [13.16.3] - 2026-09-17

### Fixed
- create release before uploading assets so uploads can't strand it

### Changed
- dump full HTTP detail on release asset upload retries

## [13.16.2] - 2026-09-17

### Changed
- move actions to node24 majors and stop large asset uploads failing releases

## [13.16.1] - 2026-09-17

### Fixed
- preserve sequence indentation in compose YAML processing and enhance UI hover effects

## [13.16.0] - 2026-09-17

### Added
- make compose updates work on container installs and fail clearly when they can't

## [13.15.0] - 2026-09-17

### Added
- Separate `uninstall.sh` for native installs, published with each release and included in the install folder (`/opt/dockradar/current/uninstall.sh`). `--purge` now asks before deleting config and compose files (`--yes` skips the question). `install.sh --uninstall [--purge]` still works and hands off to it.
- The native installer and uninstaller show numbered steps (`[1/6]` …). The installer also shows a download progress bar, the Python package being installed, and a startup wait counter when run in a terminal. If `pip install` fails, its output is now printed.

### Fixed
- `install.sh` no longer exits silently after "Looking up the latest release…". The GitHub API lookup failed with a curl write error under `set -o pipefail`. API failures now show an error suggesting `--version X.Y.Z`.


## [13.14.0] - 2026-09-17

### Added
- rework compose updates to run against the real project and upgrade pinned tags

## [13.13.0] - 2026-09-16

### Added
- add Docker Hub description update step and create DOCKERHUB.md

## [13.12.0] - 2026-09-16

### Added
- add Docker Hub login and update README with image pull instructions

## [13.11.0] - 2026-09-16

### Added
- enhance RowMenu with improved positioning and accessibility features
- add fullscreen toggle and close functionality to ProgressLog component

### Changed
- update terminology in RowMenu, Toast, and CSS files for consistency
- update Toolbar component styles and functionality

## [13.10.0] - 2026-09-16

### Added
- add updatingNames state to manage containers with updates in flight

## [13.9.0] - 2026-09-16

### Changed
- Changelog is now actively maintained: every `13.x` release has been backfilled and [Keep a Changelog](https://keepachangelog.com/) compare links added.
- Release notes are generated automatically from conventional commits when the `[Unreleased]` section is empty, so each GitHub Release leads with a grouped summary (manual notes, when present, are used as-is).


## [13.8.0] - 2026-09-16

### Added
- Application version is exposed via `/api/health` and shown in the UI footer; the version is sourced from a dedicated `backend/app/version.py` module, kept in sync by the release workflow.

### Changed
- `X-Api-Key` is now compared in constant time, removing a timing side-channel.
- `SECURITY.md` reworked - accurate supported-version table, clearer vulnerability reporting, and new notes on data handling and known limitations.

### Fixed
- Email-notification dedup state now persists to disk, so restarting the backend no longer re-sends notifications for updates that were already announced.
- Added `httpx` to `requirements-dev.txt` so Starlette's `TestClient` tests run in CI.

## [13.7.0] - 2026-09-14

### Added
- Native install for Linux (systemd service) and macOS (per-user LaunchAgent) via a single `install.sh`, with WSL guidance.

### Fixed
- HOME-directory check on macOS during install.

## [13.6.0] - 2026-09-14

### Changed
- Notification email HTML structure and styling improved for readability; the test email now uses realistic container sample data.

## [13.5.0] - 2026-09-13

### Added
- Light / dark / system **theme toggle** in the header.
- `APP_URL` configuration adds an "Open DockRadar" link to notification emails.

### Changed
- README rewritten with a clearer project description and feature list.
- Notification emails sent as styled multipart (HTML + text) messages with improved layout.

### Fixed
- Docker-connection error handling: the health check runs before the error banner is shown, and next-scan info is displayed conditionally (no more banner flash on load).

## [13.4.0] - 2026-09-12

### Changed
- Documentation updated for Docker Compose usage and environment-variable handling.

## [13.3.0] - 2026-07-26

### Added
- Email configuration dialog with a "Send test email" action and optional SMTP settings.

### Changed
- Introduced a shared `Modal` component for consistent dialogs (EmailConfigDialog, ConfirmDialog, ComposeUpdateDialog).
- Improved header layout/responsiveness, CSS-variable theming groundwork, and button accessibility.

## [13.2.1] - 2026-07-19

### Fixed
- Clarified CI trigger conditions for pull requests vs the main branch.

## [13.2.0] - 2026-07-19

### Added
- CI workflow running backend tests and the frontend build.

## [13.1.0] - 2026-07-19

### Changed
- Release workflow now auto-calculates the version and handles manual dispatch inputs.

## [13.0.0] - 2026-07-19

### Added
- Docker image exported as a release asset so it can be downloaded and `docker load`-ed offline.

## [12.0.0] - 2026-07-19

### Added
- **Email notifications are now wired in**: scans that find new updates send a notification (deduplicated - the same update is announced only once). HTML content is escaped.
- Optional **API-key protection** via `API_KEY` - all `/api` routes except `/api/health` require the `X-Api-Key` header; the UI reads the key from `localStorage('dockradar_api_key')`.
- **`HIDDEN_REPOSITORY`** environment variable (comma-separated, case-insensitive container or repository names) to hide containers from listing, scanning, and bulk updates.
- Backend unit test suite (`backend/tests`, run with `pytest`) covering registry helpers, image-reference parsing, compose storage/associations, and hidden-container filtering; `requirements-dev.txt` added.
- Upload hardening for compose files: 1 MiB size cap, UTF-8 validation, missing-filename guard.
- **Native install for Linux and macOS** (no container): a single `install.sh` detects the OS and installs DockRadar from a prebuilt release tarball (`dockradar-X.Y.Z.tar.gz`) - as a systemd service on Linux, or a per-user LaunchAgent on macOS (config in `~/Library/Application Support/DockRadar`, localhost-only by default, auto-detects the Docker Desktop / OrbStack / Colima socket). Includes interactive email setup on first install, upgrade-in-place, and `--uninstall` / `--purge`. Releases now attach the tarball, its `.sha256`, and `install.sh`.
- **`DOCKRADAR_ENV_FILE`** environment variable to load configuration from an explicit file.
- **`COMPOSE_DIR`** environment variable to relocate compose-file storage (default unchanged: `backend/compose_files`).

### Changed
- Registry checks during a scan run in parallel (up to 8 workers), cutting scan time significantly.
- Scheduled scans skip email-less duplicate announcements; compose store path is now anchored to `backend/` regardless of working directory.
- "Update Selected" badge and confirmation now count the full selection (updates recreate even up-to-date containers).
- Update confirmation dialogs spell out which configuration is and isn't preserved.
- Compose file picker shows filenames instead of service lists.
- Accessibility: dialogs have proper dialog semantics with Escape-to-close and initial focus; table sort headers are keyboard-accessible buttons with `aria-sort`; checkboxes and status indicators are labeled; the progress log is a live region.
- The UI no longer loads fonts from Google Fonts (works fully offline).
- Removed unused `DOCKER_SOCKET` config and `PUID`/`PGID` from `.env.example`.
- **Documentation refresh** for public-release readiness: `README.md` updated to match current startup scripts, module entrypoint, and runtime modes; `CONTRIBUTING.md` updated to reflect actual folder structure and workflow; `SECURITY.md` disclosure guidance and deployment warnings reworked; `SUPPORT.md` added with support channels and response model; GitHub issue templates (bug report, feature request) and a pull-request template added.

### Fixed
- `docker-compose.yml` now loads `.env` via `env_file`, so SMTP/email, `API_KEY`, and all other settings actually reach the container (previously only `HOST`/`PORT`/`DOCKER_HOST`/`HIDDEN_REPOSITORY` were passed, making email impossible to configure in a Compose deployment). Container-critical values stay pinned in the compose file.
- "Update Selected" sent container IDs where the API expects names, so it always failed with 404.
- A crash during a scan or update could leave the busy flag stuck, blocking all further scans/updates until restart - workers now always release state.
- Scan/update state transitions are now atomic (thread lock); the scheduler skips its run instead of racing a user-triggered scan/update, and single-container updates now mark the app busy.
- Registry cache is invalidated for updated containers, so post-update rescans no longer report stale "update available".
- False "update available" for version-pinned tags on generic v2 registries (ghcr.io, lscr.io, …) - digests are now compared before flagging.
- Digest-pinned image references (`repo@sha256:…`) parsed incorrectly; they are now recognized and skipped during scans.
- `next_scan` is emitted as ISO-8601 (fixes "Invalid Date" in Safari).
- Toast notifications no longer disappear early when shown in quick succession.
- Default port unified to **8086** across `.env.example`, backend config, Vite dev proxy, and docs.
- Invalid numeric environment values fall back to defaults instead of crashing on startup.

## [2.0.0] - 2025

### Added
- Full rewrite: replaced NiceGUI with a proper **FastAPI** backend + **React 18 / Vite / Tailwind CSS** frontend
- **Two-step update detection**: tag comparison first, then manifest digest comparison for same-tag rebuilds (catches silent `latest` updates)
- **Remote Docker support** via SSH (`ssh://user@host`) using Paramiko, and TCP (`tcp://host:port`)
- **Image digest capture**: local running image digest stored and shown in the UI alongside the tag
- **Version Check column** in the dashboard - shows which checks were performed and their results (tag changed / tag match + digest match / digest changed / no digest)
- REST API with full **Swagger UI** at `/docs` and ReDoc at `/redoc`
- Background scan polling - UI polls `/api/scan/status` every 1.5s only while a scan or update is running
- Confirm dialogs before all destructive or update actions
- Toast notifications for all scan, update, and error events
- Client-side sortable table columns
- Search and "Outdated only" filter in the toolbar
- Select All / None / individual row checkboxes for bulk updates

### Changed
- Entry point moved to `backend/app/main.py` (run with `python -m app.main` from `backend/`)
- `requirements.txt` updated: removed `nicegui`, added `uvicorn`, `paramiko`
- `.gitignore` expanded to cover `frontend/node_modules`, `frontend/dist`, and all `.env.*` variants

### Removed
- NiceGUI dependency and all UI code in `ui/`
- NiceGUI-specific `/docs` workaround in `app.py`

## [1.0.0] - 2024

### Added
- Initial release
- NiceGUI-based dashboard
- Docker container discovery via Docker SDK
- Docker Hub tag comparison
- APScheduler background scans
- SMTP email notifications
- Container stop / remove / recreate with preserved config
- `.env`-based configuration via python-dotenv

---

[Unreleased]: https://github.com/ankityadavpurson/dockradar/compare/v14.7.0...HEAD
[14.7.0]: https://github.com/ankityadavpurson/dockradar/compare/v14.6.0...v14.7.0
[14.6.0]: https://github.com/ankityadavpurson/dockradar/compare/v14.5.0...v14.6.0
[14.5.0]: https://github.com/ankityadavpurson/dockradar/compare/v14.4.0...v14.5.0
[14.4.0]: https://github.com/ankityadavpurson/dockradar/compare/v14.3.0...v14.4.0
[14.3.0]: https://github.com/ankityadavpurson/dockradar/compare/v14.2.0...v14.3.0
[14.2.0]: https://github.com/ankityadavpurson/dockradar/compare/v14.1.0...v14.2.0
[14.1.0]: https://github.com/ankityadavpurson/dockradar/compare/v14.0.1...v14.1.0
[14.0.1]: https://github.com/ankityadavpurson/dockradar/compare/v14.0.0...v14.0.1
[14.0.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.25.1...v14.0.0
[13.25.1]: https://github.com/ankityadavpurson/dockradar/compare/v13.25.0...v13.25.1
[13.25.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.24.0...v13.25.0
[13.24.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.23.0...v13.24.0
[13.23.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.22.2...v13.23.0
[13.22.2]: https://github.com/ankityadavpurson/dockradar/compare/v13.22.1...v13.22.2
[13.22.1]: https://github.com/ankityadavpurson/dockradar/compare/v13.22.0...v13.22.1
[13.22.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.21.2...v13.22.0
[13.21.2]: https://github.com/ankityadavpurson/dockradar/compare/v13.21.1...v13.21.2
[13.21.1]: https://github.com/ankityadavpurson/dockradar/compare/v13.21.0...v13.21.1
[13.21.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.20.0...v13.21.0
[13.20.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.19.7...v13.20.0
[13.19.7]: https://github.com/ankityadavpurson/dockradar/compare/v13.19.6...v13.19.7
[13.19.6]: https://github.com/ankityadavpurson/dockradar/compare/v13.19.5...v13.19.6
[13.19.5]: https://github.com/ankityadavpurson/dockradar/compare/v13.19.4...v13.19.5
[13.19.4]: https://github.com/ankityadavpurson/dockradar/compare/v13.19.3...v13.19.4
[13.19.3]: https://github.com/ankityadavpurson/dockradar/compare/v13.19.2...v13.19.3
[13.19.2]: https://github.com/ankityadavpurson/dockradar/compare/v13.19.1...v13.19.2
[13.19.1]: https://github.com/ankityadavpurson/dockradar/compare/v13.19.0...v13.19.1
[13.19.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.18.0...v13.19.0
[13.18.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.17.0...v13.18.0
[13.17.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.16.3...v13.17.0
[13.16.3]: https://github.com/ankityadavpurson/dockradar/compare/v13.16.2...v13.16.3
[13.16.2]: https://github.com/ankityadavpurson/dockradar/compare/v13.16.1...v13.16.2
[13.16.1]: https://github.com/ankityadavpurson/dockradar/compare/v13.16.0...v13.16.1
[13.16.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.15.0...v13.16.0
[13.15.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.14.1...v13.15.0
[13.14.1]: https://github.com/ankityadavpurson/dockradar/compare/v13.14.0...v13.14.1
[13.14.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.13.0...v13.14.0
[13.13.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.12.0...v13.13.0
[13.12.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.11.0...v13.12.0
[13.11.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.10.0...v13.11.0
[13.10.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.9.0...v13.10.0
[13.9.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.8.0...v13.9.0
[13.8.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.7.0...v13.8.0
[13.7.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.6.0...v13.7.0
[13.6.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.5.0...v13.6.0
[13.5.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.4.0...v13.5.0
[13.4.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.3.0...v13.4.0
[13.3.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.2.1...v13.3.0
[13.2.1]: https://github.com/ankityadavpurson/dockradar/compare/v13.2.0...v13.2.1
[13.2.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.1.0...v13.2.0
[13.1.0]: https://github.com/ankityadavpurson/dockradar/compare/v13.0.0...v13.1.0
[13.0.0]: https://github.com/ankityadavpurson/dockradar/compare/v12.0.0...v13.0.0
[12.0.0]: https://github.com/ankityadavpurson/dockradar/releases/tag/v12.0.0
