# Contributing to DockRadar

Thanks for your interest in improving DockRadar.

## Getting Started

1. Fork this repository.
2. Clone your fork:

```bash
git clone https://github.com/your-username/dockradar-v2.git
cd dockradar-v2
```

3. Add upstream:

```bash
git remote add upstream https://github.com/OWNER/dockradar-v2.git
```

## Local Development

### Option A: Start scripts (recommended)

Use one of:

- `scripts/start.sh`
- `scripts/start.ps1`
- `scripts/start.bat`

These scripts install the frontend dependencies, create `.env` from `.env.example` when missing, and run the Go hub (`:8086`) and the Vite dev server (`:5173`).

### Option B: Manual

Hub (Go 1.26+; data goes to `./data`):

```bash
cp .env.example .env
go run ./cmd/hub
```

An agent against your dev hub (add a host in Settings → Hosts first, and put its `HUB_URL`, `TOKEN` and `HUB_KEY` in `agent.env`):

```bash
go run ./cmd/agent -env-file agent.env
```

Frontend:

```bash
cd frontend
yarn install
yarn dev
```

## Code Layout

- `cmd/hub`, `cmd/agent`: the two binaries.
- `internal/protocol`: messages between hub and agent.
- `internal/agent`: the agent - hub connection, Docker (inventory, update with rollback), compose.
- `internal/hub/api`: REST endpoints and SPA serving.
- `internal/hub/agents`: connected hosts, the WebSocket handshake and RPC.
- `internal/hub/core`: scans, updates, progress log.
- `internal/hub/{registry,creds,settings,secrets,notify,composestore,store,importv13}`: the rest of the hub.
- `frontend/src/`: React UI components, hooks, and API client (xedonium components only - `yarn check:ui`).

## Running Tests

```bash
go vet ./...
go test ./...
gofmt -l .                      # must print nothing
cd frontend && yarn build       # UI check + production build
```

Run these before opening a PR (CI runs them too, plus `go test -race`, shellcheck and an image build); add tests when you change parsing, registry, update or protocol logic.

## Branch and Commit Rules

- Do not commit directly to `main`.
- Keep commits scoped and descriptive.

Example commit messages:

- `feat: add compose file validation guard`
- `fix: handle docker registry timeout gracefully`
- `docs: align setup instructions with current scripts`

## Pull Requests

Before opening a PR:

1. Rebase onto the latest `main`.
2. Ensure your change is tested manually.
3. Update docs when behavior/config changed.

When opening a PR:

1. Use the PR template.
2. Describe what changed and why.
3. Include validation steps and screenshots for UI changes.

## Coding Standards

Go:

- `gofmt`, `go vet` clean; standard library first, few dependencies.
- Doc comments on exported identifiers.
- Return errors with context (`fmt.Errorf("doing x: %w", err)`); don't swallow them silently.

Frontend:

- Functional React components only.
- Keep components focused.
- Avoid introducing global mutable state outside hooks unless needed.

General:

- Never commit secrets or `.env` files.
- Do not commit runtime data (`data/`, `*.db`, `secret.key`, `agent.key`).
- Keep PRs small enough to review safely.

## Reporting Bugs and Features

- Use GitHub issue templates:
   - Bug report
   - Feature request
- For security issues, do not open public issues. Use the process in `SECURITY.md`.
