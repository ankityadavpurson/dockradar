# Testing the Native Linux Install

Use this guide to test the native (systemd) install, upgrade and uninstall of
the DockRadar hub and agent on Linux **before a release exists on GitHub**.
Instead of downloading a release, you build the release archive from your
clone and point the installer at it with `--tarball`.

Works on any **systemd-based distribution** (Ubuntu, Debian, Fedora,
RHEL/Rocky/Alma, Arch, openSUSE) on a desktop, server or VM, on amd64 or arm64.

> **Using WSL on Windows?** This works in WSL2 too - read
> [Using WSL](#using-wsl) first.

Run every command in the **same terminal session**: step 1 sets shell
variables that later steps use. You need `sudo` rights.

---

## 0. Prerequisites

```bash
ps -p 1 -o comm=                  # must print: systemd
docker compose version            # Docker Engine + compose plugin
go version                        # Go 1.26+, only to build the archive
node --version && yarn --version  # Node 20+ and Yarn 1.x, only to build the UI
```

> Docker Engine: <https://docs.docker.com/engine/install/>. Go:
> <https://go.dev/dl/>. Yarn: `npm install -g yarn`.

Port 8086 must be free. If the Docker version of DockRadar is running, stop it
first (`docker compose down` in its folder).

---

## 1. Build the release archive

From the repo root:

```bash
sed -i 's/\r$//' scripts/*.sh packaging/*     # only needed for a clone with CRLF line endings
VERSION=14.0.0-test
ARCH=$(case "$(uname -m)" in aarch64|arm64) echo arm64;; *) echo amd64;; esac)
STAGE="dockradar-$VERSION"
TARBALL="$PWD/dockradar-$VERSION-linux-$ARCH.tar.gz"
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

This is the same archive the release pipeline builds.

---

## 2. Install the hub

```bash
sudo bash scripts/install.sh --tarball "$TARBALL"
```

It should end with `DockRadar 14.0.0-test (hub) is installed and running.`
To also test the piped form used by real releases:

```bash
cat scripts/install.sh | sudo bash -s -- --tarball "$TARBALL"
```

## 3. Verify the hub

```bash
systemctl status dockradar --no-pager          # active (running)
dockradar -version                             # 14.0.0-test
curl -s localhost:8086/api/health; echo        # "hosts_online":1 and "docker_connected":true
sudo ls -l /etc/dockradar /var/lib/dockradar   # dockradar.env (640), dockradar.db, secret.key once a secret is saved
id -nG dockradar                               # includes docker
journalctl -u dockradar -n 20 --no-pager
```

Open <http://localhost:8086>: the host's containers are listed. Run a scan.

## 4. Install an agent

Agents normally run on other machines, but the same machine works for a test
(the hub then sees the same containers twice: as its own host and as the
agent's).

1. In the UI open **Settings → Hosts → Add host**, name it `test-agent`, and
   open the **Without Docker** tab.
2. Copy the command, but replace the `curl … | sudo bash -s --` start with
   `sudo bash scripts/install.sh --tarball "$TARBALL"` and drop `--version …`:

   ```bash
   sudo bash scripts/install.sh --tarball "$TARBALL" --agent --hub-url 'http://localhost:8086' --token '…' --hub-key '…'
   ```

3. Check it:

   ```bash
   systemctl status dockradar-agent --no-pager
   sudo ls -l /etc/dockradar/agent.env /var/lib/dockradar-agent   # agent.env 640, agent.key
   journalctl -u dockradar-agent -n 20 --no-pager                 # "connected to the hub"
   ```

   In the UI the host turns **online**, a **Host** column and filter appear, and
   its containers are listed.
4. **Token rotation:** click **New token** on the host. The agent is
   disconnected and its reconnects are refused (`journalctl -u dockradar-agent`).
   Re-run step 2 with the new command and it comes back online.
5. **Read-only:** re-run the agent install with `--readonly` added. Updating
   one of that host's containers is refused.

## 5. Upgrade

Re-run the install commands (hub and agent). Configuration, the database and
the agent's key are kept; the hub shows the same hosts and settings.

## 6. Upgrade from a v13 install

On a machine with a v13 native install (`/opt/dockradar`,
`/var/lib/dockradar/compose_files`), install the hub as in step 2. Then:

```bash
journalctl -u dockradar -n 50 --no-pager | grep -i v13   # "imported DockRadar v13 data"
sudo ls /var/lib/dockradar/compose_files                 # *.v13.bak files, dockradar.db, secret.key
ls /opt/dockradar 2>&1                                    # gone
```

In the UI: settings, registry credentials (**Test** succeeds), the API key and
compose associations are all there.

## 7. Uninstall (keeps configuration and data)

```bash
sudo bash scripts/uninstall.sh
systemctl status dockradar dockradar-agent --no-pager   # both "could not be found"
ls /etc/dockradar /var/lib/dockradar                    # still there
```

## 8. Purge

```bash
sudo bash scripts/uninstall.sh --purge     # type "delete" to confirm (or add --yes)
ls /etc/dockradar /var/lib/dockradar 2>&1  # gone
id dockradar 2>&1                          # no such user
```

---

## Using WSL

The native install works inside **WSL2**:

1. **WSL2, not WSL1** - `wsl -l -v` in PowerShell shows `VERSION 2`.
2. **systemd** - if step 0 prints `init`, add this to `/etc/wsl.conf`, then run
   `wsl --shutdown` in PowerShell and reopen the terminal:

   ```ini
   [boot]
   systemd=true
   ```

3. **Docker** - install Docker Engine inside WSL, or enable **Docker Desktop →
   Settings → Resources → WSL integration** for the distribution.
4. **Opening the UI** - WSL forwards `localhost`, so <http://localhost:8086>
   works in the Windows browser.
5. DockRadar runs only while the WSL distribution runs; systemd starts it again
   when the distribution starts.

---

## Troubleshooting

| Symptom | Check |
| --- | --- |
| `No such file` for `$TARBALL` | New terminal session - re-run the variables in step 1. |
| `On Linux, run the installer as root` | Add `sudo`. |
| `systemd is required` | The installer needs systemd (on WSL, see above). |
| `dockradar didn't start` | `journalctl -u dockradar -n 50` - often port 8086 is in use (`sudo ss -ltnp \| grep 8086`). |
| No containers / Docker errors | `id -nG dockradar` includes `docker`; `ls -l /var/run/docker.sock`. |
| Agent stays offline | `journalctl -u dockradar-agent` - "rejected" means a wrong or rotated token; "hub key" means `--hub-key` doesn't match the hub; connection errors mean `--hub-url` isn't reachable from the agent. |
| UI unreachable from another device | Open port 8086 in the firewall and set `API_KEY`. |
| `$'\r': command not found` | Re-run the `sed` line in step 1. |

---

## Once a real release exists

```bash
curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/install.sh | sudo bash
curl -fsSL https://github.com/ankityadavpurson/dockradar/releases/latest/download/uninstall.sh | sudo bash
```
