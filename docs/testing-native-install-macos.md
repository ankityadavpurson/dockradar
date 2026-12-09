# Testing the Native macOS Install

Use this guide to test the native (LaunchAgent) install, upgrade and uninstall
of the DockRadar hub and agent on macOS **before a release exists on GitHub**.
Instead of downloading a release, you build the release archive from your clone
and point the installer at it with `--tarball`.

Run every command in **Terminal** as **your normal user - never with `sudo`**,
in the **same terminal session** (step 1 sets shell variables that later steps
use). Apple silicon and Intel Macs both work.

---

## 0. Prerequisites

```bash
docker compose version            # Docker Desktop, OrbStack or Colima
go version                        # Go 1.26+, only to build the archive (brew install go)
node --version && yarn --version  # Node 20+ and Yarn 1.x, only to build the UI
```

Port 8086 must be free (`lsof -nP -iTCP:8086 -sTCP:LISTEN` prints nothing).

---

## 1. Build the release archive

From the repo root:

```bash
VERSION=14.0.0-test
ARCH=$(case "$(uname -m)" in arm64) echo arm64;; *) echo amd64;; esac)
STAGE="dockradar-$VERSION"
TARBALL="$PWD/dockradar-$VERSION-darwin-$ARCH.tar.gz"
LDFLAGS="-s -w -X github.com/ankityadavpurson/dockradar/internal/version.Version=$VERSION"

(cd frontend && yarn install --frozen-lockfile && yarn build)
rm -rf dist-native && mkdir -p "dist-native/$STAGE"
CGO_ENABLED=0 go build -trimpath -tags embedfrontend -ldflags "$LDFLAGS" -o "dist-native/$STAGE/dockradar" ./cmd/hub
CGO_ENABLED=0 go build -trimpath -ldflags "$LDFLAGS" -o "dist-native/$STAGE/dockradar-agent" ./cmd/agent
cp -r packaging .env.example LICENSE README.md scripts/install.sh scripts/uninstall.sh "dist-native/$STAGE/"
echo "$VERSION" > "dist-native/$STAGE/VERSION"
tar -C dist-native -czf "$TARBALL" "$STAGE"
ls -lh "$TARBALL"
```

---

## 2. Install the hub

```bash
bash scripts/install.sh --tarball "$TARBALL"
```

It should end with `DockRadar 14.0.0-test (hub) is installed and running.`

## 3. Verify the hub

```bash
launchctl print gui/$(id -u)/com.dockradar | grep -E 'state|pid'   # state = running
curl -s localhost:8086/api/health; echo                            # "hosts_online":1
ls -l ~/Library/Application\ Support/DockRadar ~/Library/Application\ Support/DockRadar/data
tail -n 20 ~/Library/Logs/DockRadar/dockradar.err.log
```

Open <http://localhost:8086>: your containers are listed. The hub listens on
`127.0.0.1` only; set `HOST=0.0.0.0` (and `API_KEY`) in
`~/Library/Application Support/DockRadar/dockradar.env`, then
`launchctl kickstart -k gui/$(id -u)/com.dockradar`, to reach it from other
devices.

## 4. Install an agent

1. In the UI open **Settings → Hosts → Add host**, name it `test-agent`, and
   open the **Without Docker** tab.
2. Copy the command, replacing the `curl … | sudo bash -s --` start with
   `bash scripts/install.sh --tarball "$TARBALL"` (no `sudo` on macOS) and
   dropping `--version …`:

   ```bash
   bash scripts/install.sh --tarball "$TARBALL" --agent --hub-url 'http://localhost:8086' --token '…' --hub-key '…'
   ```

3. Check it:

   ```bash
   launchctl print gui/$(id -u)/com.dockradar.agent | grep -E 'state|pid'
   tail -n 20 ~/Library/Logs/DockRadar/dockradar-agent.err.log   # "connected to the hub"
   ```

   In the UI the host turns **online** and a **Host** column and filter appear.
4. **Token rotation:** click **New token**; the agent's reconnects are refused
   until you re-run step 2 with the new command.

## 5. Upgrade

Re-run the install commands; configuration, data and the agent's key are kept.

## 6. Upgrade from a v13 install

On a Mac with a v13 native install (`~/Library/Application Support/DockRadar/compose_files`),
install the hub as in step 2, then:

```bash
grep -i v13 ~/Library/Logs/DockRadar/dockradar.err.log      # "imported DockRadar v13 data"
ls ~/Library/Application\ Support/DockRadar/compose_files   # *.v13.bak, dockradar.db
ls ~/Library/Application\ Support/DockRadar                 # no app-*, current or venv
```

In the UI: settings, registry credentials, the API key and compose
associations are all there.

## 7. Uninstall (keeps configuration and data)

```bash
bash scripts/uninstall.sh
launchctl print gui/$(id -u)/com.dockradar 2>&1 | head -1   # not found
ls ~/Library/Application\ Support/DockRadar                 # config and data still there
```

## 8. Purge

```bash
bash scripts/uninstall.sh --purge    # type "delete" to confirm (or add --yes)
ls ~/Library/Application\ Support/DockRadar 2>&1   # gone
```

---

## Troubleshooting

| Symptom | Check |
| --- | --- |
| `On macOS, run the installer as your normal user` | Drop `sudo`. |
| Hub not running | `tail ~/Library/Logs/DockRadar/dockradar.err.log` - often port 8086 in use (`lsof -nP -iTCP:8086`). |
| No containers / Docker errors | Docker Desktop (or OrbStack/Colima) is running; `docker ps` works in Terminal. For Colima, set `DOCKER_HOST=unix://$HOME/.colima/default/docker.sock` in the env file. |
| "cannot be opened because the developer cannot be verified" | The installer clears the quarantine flag; for a hand-copied binary run `xattr -d com.apple.quarantine <file>`. |
| Agent stays offline | Its log: "rejected" means a wrong or rotated token, "hub key" a wrong `--hub-key`, connection errors a wrong `--hub-url`. |

---

## Once a real release exists

```bash
curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/install.sh | bash
curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/uninstall.sh | bash
```
