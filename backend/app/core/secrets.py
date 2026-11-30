"""
DockRadar - Encryption of stored secrets

Secrets saved from the UI (the SMTP password and API key in settings.json, and
registry passwords / tokens in registries.json) are encrypted at rest with
Fernet (AES-128-CBC + HMAC-SHA256, from the `cryptography` package).

Encrypted values are stored as  "enc:v1:<fernet token>".

The key comes from, in order:
  1. DOCKRADAR_SECRET_KEY - a Fernet key (as printed by
     `python -c "from cryptography.fernet import Fernet; print(Fernet.generate_key().decode())"`)
     or any passphrase (a key is derived from it). Keeping the key here, away
     from the data folder, means a copy of the data folder alone can't be
     decrypted.
  2. <data folder>/secret.key - generated on first use with owner-only
     permissions. This protects the JSON files when they are copied, shared
     or backed up on their own, but not against someone who can read the
     whole data folder.

Values written before encryption existed (plain text) are still read, and are
re-saved encrypted the next time the store loads.
"""

from __future__ import annotations

import base64
import hashlib
import logging
import os
import tempfile
import threading
from pathlib import Path
from typing import Optional

from cryptography.fernet import Fernet, InvalidToken

logger = logging.getLogger(__name__)

PREFIX = "enc:v1:"
KEY_ENV = "DOCKRADAR_SECRET_KEY"
KEY_FILENAME = "secret.key"


class SecretDecryptError(ValueError):
    """A stored secret could not be decrypted (wrong or lost key)."""


def is_encrypted(value: object) -> bool:
    return isinstance(value, str) and value.startswith(PREFIX)


def _key_from_env(raw: str) -> bytes:
    raw = raw.strip()
    try:
        key = raw.encode()
        Fernet(key)          # already a valid Fernet key
        return key
    except (ValueError, TypeError):
        # Any other passphrase: derive a key from it.
        return base64.urlsafe_b64encode(hashlib.sha256(raw.encode()).digest())


def _load_or_create_key_file(path: Path) -> bytes:
    if path.is_file():
        key = path.read_bytes().strip()
        Fernet(key)          # raises if the file is corrupt
        return key
    path.parent.mkdir(parents=True, exist_ok=True)
    key = Fernet.generate_key()
    fd, tmp = tempfile.mkstemp(prefix=".secret-", suffix=".key", dir=path.parent)
    try:
        with os.fdopen(fd, "wb") as fh:
            fh.write(key)
        try:
            os.chmod(tmp, 0o600)
        except OSError:
            pass
        os.replace(tmp, path)
    except Exception:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise
    logger.info("Created encryption key for stored secrets: %s", path)
    return key


class SecretKeyError(OSError):
    """The encryption key can't be read, so nothing can be saved with it."""


class SecretBox:
    """Encrypts / decrypts stored secrets with the data folder's key."""

    def __init__(self, data_dir: Path):
        self._data_dir = Path(data_dir)
        self._fernet: Optional[Fernet] = None
        self._lock = threading.Lock()

    @property
    def key_source(self) -> str:
        return "env" if os.environ.get(KEY_ENV, "").strip() else "file"

    def _get(self, create: bool) -> Fernet:
        """The cipher. A missing key file is only created when encrypting:
        making a new key can't help decrypt anything."""
        with self._lock:
            if self._fernet is None:
                env = os.environ.get(KEY_ENV, "")
                if env.strip():
                    key = _key_from_env(env)
                else:
                    path = self._data_dir / KEY_FILENAME
                    if not create and not path.is_file():
                        raise SecretKeyError(f"{path} is missing")
                    try:
                        key = _load_or_create_key_file(path)
                    except (ValueError, OSError) as exc:
                        raise SecretKeyError(f"Can't use the encryption key {path}: {exc}") from exc
                self._fernet = Fernet(key)
            return self._fernet

    def encrypt(self, value: str) -> str:
        """Encrypt a secret. Empty values stay empty (nothing to hide)."""
        if not value or is_encrypted(value):
            return value
        return PREFIX + self._get(create=True).encrypt(value.encode("utf-8")).decode("ascii")

    def decrypt(self, value: str) -> str:
        """Decrypt a stored value; plain-text (legacy) values pass through."""
        if not is_encrypted(value):
            return value
        try:
            return self._get(create=False).decrypt(value[len(PREFIX):].encode("ascii")).decode("utf-8")
        except (InvalidToken, ValueError, OSError) as exc:
            raise SecretDecryptError(
                "can't be decrypted - the encryption key changed or was lost "
                f"(set {KEY_ENV} back, or restore {KEY_FILENAME}, or enter it again)"
            ) from exc


_boxes: dict[Path, SecretBox] = {}
_boxes_lock = threading.Lock()


def get_secret_box(data_dir: Path) -> SecretBox:
    """One SecretBox per data folder (so tests with temp folders stay apart)."""
    d = Path(data_dir).resolve()
    with _boxes_lock:
        box = _boxes.get(d)
        if box is None:
            box = _boxes[d] = SecretBox(d)
        return box
