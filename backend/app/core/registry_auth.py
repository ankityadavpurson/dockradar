"""
DockRadar - Registry credentials

Usernames and passwords/tokens for private registries (ghcr.io, Docker Hub,
self-hosted registries, ...), edited on the Settings page and stored in
COMPOSE_DIR/registries.json (owner-only permissions, like settings.json).

They are used to:
  * check private images against their registry during a scan,
  * pull them through the Docker SDK (single-container update), and
  * pull them through `docker compose` (a temporary DOCKER_CONFIG is written
    for the command and removed afterwards).

Passwords are encrypted in the file (see app.core.secrets), and are never
returned by the API or logged.
"""

from __future__ import annotations

import base64
import contextlib
import json
import logging
import os
import re
import shutil
import tempfile
import threading
from pathlib import Path
from typing import Iterator, Optional

from app.core.secrets import SecretDecryptError, get_secret_box, is_encrypted

logger = logging.getLogger(__name__)

REGISTRIES_FILENAME = "registries.json"

DOCKERHUB = "docker.io"
DOCKERHUB_ALIASES = {
    "docker.io", "index.docker.io", "registry-1.docker.io",
    "registry.hub.docker.com", "hub.docker.com",
}
# Key the Docker CLI uses for Docker Hub in config.json "auths".
DOCKERHUB_CONFIG_KEY = "https://index.docker.io/v1/"

_HOST_RE = re.compile(r"^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:\d{1,5})?$")


class RegistryCredentialError(ValueError):
    """Raised with a {field: message} dict when submitted values are invalid."""

    def __init__(self, errors: dict[str, str]):
        super().__init__("; ".join(f"{k}: {v}" for k, v in errors.items()))
        self.errors = errors


def normalize_host(host: str) -> str:
    """'https://GHCR.io/' → 'ghcr.io'; every Docker Hub alias → 'docker.io'."""
    h = (host or "").strip().lower()
    h = re.sub(r"^[a-z]+://", "", h)
    h = h.split("/", 1)[0]
    if h in DOCKERHUB_ALIASES:
        return DOCKERHUB
    return h


def registry_host_of(repository: str) -> str:
    """Registry host of an image repository ('nginx' → 'docker.io',
    'ghcr.io/owner/app' → 'ghcr.io')."""
    parts = (repository or "").split("/", 1)
    if len(parts) == 2 and ("." in parts[0] or ":" in parts[0] or parts[0] == "localhost"):
        return normalize_host(parts[0])
    return DOCKERHUB


class RegistryCredentialStore:
    """Owns registries.json: {host: {"username": ..., "password": ...}}."""

    def __init__(self, path: Path):
        self._path = Path(path)
        # Passwords / tokens are encrypted in the file.
        self._box = get_secret_box(self._path.parent)
        self._lock = threading.Lock()
        self._creds: dict[str, dict[str, str]] = {}
        # Entries whose password can't be decrypted, as stored. Written back
        # untouched so restoring the key recovers them.
        self._locked: dict[str, dict[str, str]] = {}
        self._listeners: list = []

    @property
    def path(self) -> Path:
        return self._path

    def on_change(self, fn) -> None:
        """Call fn() after credentials are added, changed or removed."""
        self._listeners.append(fn)

    # ── Loading / saving ────────────────────────────────────────────────────

    def load(self) -> None:
        data: dict = {}
        try:
            if self._path.is_file():
                data = json.loads(self._path.read_text(encoding="utf-8")) or {}
                if not isinstance(data, dict):
                    raise ValueError("top level is not an object")
        except Exception as exc:
            logger.warning("Ignoring unreadable registry credentials file %s: %s", self._path, exc)
            data = {}

        creds: dict[str, dict[str, str]] = {}
        locked: dict[str, dict[str, str]] = {}
        plaintext = False
        for host, entry in data.items():
            if not isinstance(entry, dict):
                continue
            user, pw = entry.get("username"), entry.get("password")
            h = normalize_host(str(host))
            if isinstance(user, str) and isinstance(pw, str) and user and pw and _HOST_RE.match(h):
                if not is_encrypted(pw):
                    plaintext = True   # saved before encryption existed
                try:
                    pw = self._box.decrypt(pw)
                except SecretDecryptError as exc:
                    locked[h] = {"username": user, "password": pw}
                    logger.warning("Saved credentials for %s are kept but can't be used: the password %s", h, exc)
                    continue
                creds[h] = {"username": user, "password": pw}
            else:
                logger.warning("Ignoring invalid registry credentials for %s in %s", host, self._path)
        with self._lock:
            self._creds = creds
            self._locked = locked
            if plaintext and creds:
                try:
                    self._write(creds, locked)
                    logger.info("Encrypted the registry passwords stored in %s.", self._path)
                except Exception as exc:
                    logger.warning("Could not re-save %s encrypted: %s", self._path, exc)
        if creds:
            logger.info("Loaded registry credentials for %s.", ", ".join(sorted(creds)))

    def _write(self, creds: dict, locked: dict) -> None:
        self._path.parent.mkdir(parents=True, exist_ok=True)
        stored = {
            **locked,
            **{
                h: {"username": c["username"], "password": self._box.encrypt(c["password"])}
                for h, c in creds.items()
            },
        }
        fd, tmp = tempfile.mkstemp(prefix=".registries-", suffix=".json", dir=self._path.parent)
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as fh:
                json.dump(stored, fh, indent=2, sort_keys=True)
            try:
                os.chmod(tmp, 0o600)   # holds (encrypted) registry passwords / tokens
            except OSError:
                pass
            os.replace(tmp, self._path)
        except Exception:
            try:
                os.unlink(tmp)
            except OSError:
                pass
            raise

    def _changed(self) -> None:
        for fn in self._listeners:
            try:
                fn()
            except Exception as exc:
                logger.debug("Registry credential listener failed: %s", exc)

    # ── Public API ──────────────────────────────────────────────────────────

    def list(self) -> list[dict]:
        """Hosts and usernames only - passwords are never returned. `locked`
        entries can't be decrypted: their token has to be entered again."""
        with self._lock:
            return [
                {"host": h, "username": c["username"], "has_password": h in self._creds,
                 "locked": h not in self._creds}
                for h, c in sorted({**self._locked, **self._creds}.items())
            ]

    def get(self, host: str) -> Optional[tuple[str, str]]:
        """(username, password) for a registry host, or None."""
        with self._lock:
            c = self._creds.get(normalize_host(host))
        return (c["username"], c["password"]) if c else None

    def has_any(self) -> bool:
        with self._lock:
            return bool(self._creds)

    @staticmethod
    def validate(host: str, username: str, password: Optional[str], *, need_password: bool) -> str:
        """Check submitted values; returns the normalized host."""
        errors: dict[str, str] = {}
        h = normalize_host(host)
        if not h or not _HOST_RE.match(h):
            errors["host"] = "Enter a registry host, like ghcr.io or registry.example.com:5000."
        if not isinstance(username, str) or not username.strip():
            errors["username"] = "A username is required."
        elif re.search(r"[\s:]", username.strip()):
            errors["username"] = "Must not contain spaces or ':'."
        if password is not None and ("\n" in password or "\r" in password):
            errors["password"] = "Must be a single line."
        elif need_password and not password:
            errors["password"] = "A password or access token is required."
        if errors:
            raise RegistryCredentialError(errors)
        return h

    def upsert(self, host: str, username: str, password: Optional[str]) -> str:
        """Add or change credentials. A blank password keeps the saved one.
        Returns the normalized host."""
        h = normalize_host(host)
        with self._lock:
            existing = self._creds.get(h)
        h = self.validate(host, username, password, need_password=existing is None)
        with self._lock:
            creds = dict(self._creds)
            creds[h] = {
                "username": username.strip(),
                "password": password if password else creds[h]["password"],
            }
            locked = {k: v for k, v in self._locked.items() if k != h}
            self._write(creds, locked)
            self._creds, self._locked = creds, locked
        logger.info("Saved registry credentials for %s.", h)
        self._changed()
        return h

    def delete(self, host: str) -> bool:
        h = normalize_host(host)
        with self._lock:
            if h not in self._creds and h not in self._locked:
                return False
            creds = {k: v for k, v in self._creds.items() if k != h}
            locked = {k: v for k, v in self._locked.items() if k != h}
            self._write(creds, locked)
            self._creds, self._locked = creds, locked
        logger.info("Removed registry credentials for %s.", h)
        self._changed()
        return True

    def sdk_auth_config(self, repository: str) -> Optional[dict]:
        """auth_config for docker SDK images.pull(), or None."""
        creds = self.get(registry_host_of(repository))
        if not creds:
            return None
        return {"username": creds[0], "password": creds[1]}

    def docker_auths(self) -> dict:
        """config.json "auths" for every saved registry."""
        with self._lock:
            items = list(self._creds.items())
        auths = {}
        for host, c in items:
            key = DOCKERHUB_CONFIG_KEY if host == DOCKERHUB else host
            token = base64.b64encode(f"{c['username']}:{c['password']}".encode()).decode()
            auths[key] = {"auth": token}
        return auths

    @contextlib.contextmanager
    def docker_config_env(self) -> Iterator[Optional[dict]]:
        """Environment for a docker / docker compose subprocess that can pull
        from the saved registries, or None when there are no credentials.

        A temporary DOCKER_CONFIG folder is made with a config.json that keeps
        the user's own config (if any) and adds the saved credentials; the
        user's cli-plugins folder is linked in so `docker compose` still
        resolves. The folder is deleted when the block ends.
        """
        auths = self.docker_auths()
        if not auths:
            yield None
            return

        src_dir = Path(os.environ.get("DOCKER_CONFIG") or Path.home() / ".docker")
        base: dict = {}
        try:
            src = src_dir / "config.json"
            if src.is_file():
                base = json.loads(src.read_text(encoding="utf-8")) or {}
                if not isinstance(base, dict):
                    base = {}
        except Exception as exc:
            logger.debug("Could not read %s/config.json: %s", src_dir, exc)
            base = {}

        merged = dict(base)
        merged["auths"] = {**(base.get("auths") or {}), **auths}
        # Saved credentials must win over a credential helper for those hosts.
        helpers = dict(base.get("credHelpers") or {})
        for key in auths:
            helpers.pop(key, None)
            helpers.pop(re.sub(r"^https?://", "", key).split("/", 1)[0], None)
        if helpers:
            merged["credHelpers"] = helpers
        else:
            merged.pop("credHelpers", None)
        if merged.get("credsStore"):
            # A global store would be asked first and hide our entries.
            merged.pop("credsStore")

        tmp = Path(tempfile.mkdtemp(prefix="dockradar-docker-"))
        try:
            try:
                os.chmod(tmp, 0o700)
            except OSError:
                pass
            cfg = tmp / "config.json"
            fd = os.open(cfg, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            with os.fdopen(fd, "w", encoding="utf-8") as fh:
                json.dump(merged, fh)
            plugins = src_dir / "cli-plugins"
            if plugins.is_dir():
                try:
                    os.symlink(plugins, tmp / "cli-plugins", target_is_directory=True)
                except OSError:
                    shutil.copytree(plugins, tmp / "cli-plugins", symlinks=True)
            env = dict(os.environ)
            env["DOCKER_CONFIG"] = str(tmp)
            yield env
        finally:
            shutil.rmtree(tmp, ignore_errors=True)


_store: Optional[RegistryCredentialStore] = None
_store_lock = threading.Lock()


def get_credential_store() -> RegistryCredentialStore:
    """The process-wide store, created and loaded on first use."""
    global _store
    with _store_lock:
        if _store is None:
            from app.core.config import config
            _store = RegistryCredentialStore(config.COMPOSE_DIR / REGISTRIES_FILENAME)
            _store.load()
        return _store
