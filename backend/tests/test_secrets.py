"""Encryption at rest for stored secrets (settings.json + registries.json)."""

import json
import os
import stat
import sys

import pytest

from app.core import secrets
from app.core.registry_auth import RegistryCredentialStore
from app.core.secrets import KEY_ENV, PREFIX, SecretBox, SecretDecryptError, get_secret_box
from app.core.settings import SettingsStore


@pytest.fixture(autouse=True)
def fresh_boxes(monkeypatch):
    """Each test gets its own key cache and no key from the environment."""
    monkeypatch.setattr(secrets, "_boxes", {})
    monkeypatch.delenv(KEY_ENV, raising=False)


class TestSecretBox:
    def test_roundtrip_and_prefix(self, tmp_path):
        box = SecretBox(tmp_path)
        enc = box.encrypt("ghp_secret")
        assert enc.startswith(PREFIX) and "ghp_secret" not in enc
        assert box.decrypt(enc) == "ghp_secret"

    def test_empty_and_plaintext_pass_through(self, tmp_path):
        box = SecretBox(tmp_path)
        assert box.encrypt("") == ""
        assert box.decrypt("legacy-plain") == "legacy-plain"

    def test_key_file_created_private_and_reused(self, tmp_path):
        enc = SecretBox(tmp_path).encrypt("x")
        key_file = tmp_path / "secret.key"
        assert key_file.is_file()
        if sys.platform != "win32":
            assert stat.S_IMODE(os.stat(key_file).st_mode) == 0o600
        assert SecretBox(tmp_path).decrypt(enc) == "x"   # new instance, same key

    def test_wrong_key_raises(self, tmp_path):
        enc = SecretBox(tmp_path / "a").encrypt("x")
        with pytest.raises(SecretDecryptError):
            SecretBox(tmp_path / "b").decrypt(enc)

    def test_env_key_used_instead_of_file(self, tmp_path, monkeypatch):
        monkeypatch.setenv(KEY_ENV, "a long passphrase from the environment")
        enc = SecretBox(tmp_path).encrypt("x")
        assert not (tmp_path / "secret.key").exists()
        assert SecretBox(tmp_path / "elsewhere").decrypt(enc) == "x"


class Cfg:
    SCAN_INTERVAL_HOURS = 6
    REGISTRY_CACHE_TTL = 300
    COMPOSE_TIMEOUT = 300
    HIDDEN_REPOSITORY = ""
    EMAIL_TO = ""
    EMAIL_FROM = "dockradar@example.com"
    SMTP_HOST = "smtp.gmail.com"
    SMTP_PORT = 587
    SMTP_USER = ""
    SMTP_PASSWORD = ""
    SMTP_USE_SSL = False
    SMTP_STARTTLS = True
    APP_URL = ""
    API_KEY = ""
    HOST = "0.0.0.0"
    PORT = 8086
    LOG_FILE = "dockradar.log"
    COMPOSE_DIR = None
    HIDDEN_NAMES = frozenset()


@pytest.fixture
def cfg(monkeypatch):
    for key in ("SMTP_PASSWORD", "API_KEY", "SMTP_USER", "EMAIL_TO"):
        monkeypatch.delenv(key, raising=False)
    return type("C", (Cfg,), {})


class TestSettingsEncryption:
    def test_secrets_encrypted_in_file(self, cfg, tmp_path):
        store = SettingsStore(cfg, tmp_path / "settings.json")
        store.load()
        store.update({"SMTP_PASSWORD": "hunter2!", "API_KEY": "abcdefgh12", "SMTP_USER": "me@x.com"})
        raw = json.loads((tmp_path / "settings.json").read_text())
        assert raw["SMTP_PASSWORD"].startswith(PREFIX)
        assert raw["API_KEY"].startswith(PREFIX)
        assert raw["SMTP_USER"] == "me@x.com"          # not a secret
        assert "hunter2!" not in (tmp_path / "settings.json").read_text()
        assert cfg.SMTP_PASSWORD == "hunter2!"         # in memory: plain

        cfg2 = type("C2", (Cfg,), {})
        again = SettingsStore(cfg2, tmp_path / "settings.json")
        again.load()
        assert cfg2.SMTP_PASSWORD == "hunter2!" and cfg2.API_KEY == "abcdefgh12"

    def test_plaintext_file_is_migrated(self, cfg, tmp_path):
        path = tmp_path / "settings.json"
        path.write_text(json.dumps({"SMTP_PASSWORD": "old-plain", "SCAN_INTERVAL_HOURS": 2}))
        store = SettingsStore(cfg, path)
        store.load()
        assert cfg.SMTP_PASSWORD == "old-plain"
        raw = json.loads(path.read_text())
        assert raw["SMTP_PASSWORD"].startswith(PREFIX)
        assert raw["SCAN_INTERVAL_HOURS"] == 2

    def test_undecryptable_secret_is_dropped_not_fatal(self, cfg, tmp_path):
        path = tmp_path / "settings.json"
        foreign = SecretBox(tmp_path / "other").encrypt("lost")
        path.write_text(json.dumps({"SMTP_PASSWORD": foreign, "SCAN_INTERVAL_HOURS": 3}))
        store = SettingsStore(cfg, path)
        store.load()
        assert cfg.SMTP_PASSWORD == ""                  # treated as not set
        assert cfg.SCAN_INTERVAL_HOURS == 3             # the rest still loads


class TestRegistryEncryption:
    def test_password_encrypted_in_file(self, tmp_path):
        store = RegistryCredentialStore(tmp_path / "registries.json")
        store.load()
        store.upsert("ghcr.io", "lokixed", "ghp_secret")
        text = (tmp_path / "registries.json").read_text()
        assert "ghp_secret" not in text
        assert json.loads(text)["ghcr.io"]["username"] == "lokixed"

        again = RegistryCredentialStore(tmp_path / "registries.json")
        again.load()
        assert again.get("ghcr.io") == ("lokixed", "ghp_secret")

    def test_plaintext_file_is_migrated(self, tmp_path):
        path = tmp_path / "registries.json"
        path.write_text(json.dumps({"ghcr.io": {"username": "u", "password": "plain"}}))
        store = RegistryCredentialStore(path)
        store.load()
        assert store.get("ghcr.io") == ("u", "plain")
        assert json.loads(path.read_text())["ghcr.io"]["password"].startswith(PREFIX)

    def test_undecryptable_entry_skipped(self, tmp_path):
        path = tmp_path / "registries.json"
        foreign = SecretBox(tmp_path / "other").encrypt("lost")
        path.write_text(json.dumps({
            "ghcr.io": {"username": "u", "password": foreign},
            "docker.io": {"username": "d", "password": get_secret_box(tmp_path).encrypt("ok")},
        }))
        store = RegistryCredentialStore(path)
        store.load()
        assert store.get("ghcr.io") is None
        assert store.get("docker.io") == ("d", "ok")
