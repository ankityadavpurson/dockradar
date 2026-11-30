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


    def test_unreadable_secret_survives_unrelated_saves(self, cfg, tmp_path):
        path = tmp_path / "settings.json"
        foreign = SecretBox(tmp_path / "other").encrypt("lost")
        path.write_text(json.dumps({"SMTP_PASSWORD": foreign}))
        store = SettingsStore(cfg, path)
        store.load()
        store.update({"SCAN_INTERVAL_HOURS": 3})
        assert json.loads(path.read_text()) == {"SMTP_PASSWORD": foreign, "SCAN_INTERVAL_HOURS": 3}
        store.update({"SMTP_PASSWORD": "new"})
        assert json.loads(path.read_text())["SMTP_PASSWORD"] != foreign
        assert cfg.SMTP_PASSWORD == "new"

    @pytest.mark.parametrize("change", [{"values": {"SMTP_PASSWORD": ""}}, {"reset": ["SMTP_PASSWORD"]}])
    def test_unreadable_secret_can_be_cleared(self, cfg, tmp_path, change):
        path = tmp_path / "settings.json"
        path.write_text(json.dumps({"SMTP_PASSWORD": SecretBox(tmp_path / "other").encrypt("lost")}))
        store = SettingsStore(cfg, path)
        store.load()
        store.update(**change)
        assert json.loads(path.read_text()) == {}

    def test_failed_save_keeps_unreadable_secret(self, cfg, tmp_path, monkeypatch):
        path = tmp_path / "settings.json"
        foreign = SecretBox(tmp_path / "other").encrypt("lost")
        path.write_text(json.dumps({"SMTP_PASSWORD": foreign}))
        store = SettingsStore(cfg, path)
        store.load()
        with monkeypatch.context() as m:
            m.setattr(store._box, "encrypt", lambda v: (_ for _ in ()).throw(OSError("disk")))
            with pytest.raises(OSError):
                store.update({"SMTP_PASSWORD": "new"})
        store.update({"SCAN_INTERVAL_HOURS": 3})
        assert json.loads(path.read_text())["SMTP_PASSWORD"] == foreign

    def test_unreadable_api_key_fails_closed(self, cfg, tmp_path):
        path = tmp_path / "settings.json"
        path.write_text(json.dumps({"API_KEY": SecretBox(tmp_path / "other").encrypt("abcdefgh12")}))
        store = SettingsStore(cfg, path)
        store.load()
        assert cfg.API_KEY and cfg.API_KEY != "abcdefgh12"
        store.update({"SCAN_INTERVAL_HOURS": 3})
        assert cfg.API_KEY                              # still closed after a save

    def test_unreadable_api_key_falls_back_to_env(self, cfg, tmp_path):
        cfg.API_KEY = "from-the-env"
        path = tmp_path / "settings.json"
        path.write_text(json.dumps({"API_KEY": SecretBox(tmp_path / "other").encrypt("abcdefgh12")}))
        SettingsStore(cfg, path).load()
        assert cfg.API_KEY == "from-the-env"

    def test_corrupt_key_file_is_not_fatal_or_overwritten(self, cfg, tmp_path):
        (tmp_path / "secret.key").write_text("garbage")
        path = tmp_path / "settings.json"
        foreign = SecretBox(tmp_path / "other").encrypt("lost")
        path.write_text(json.dumps({"SMTP_PASSWORD": foreign}))
        store = SettingsStore(cfg, path)
        store.load()
        with pytest.raises(OSError):                    # the API reports this
            store.update({"SMTP_PASSWORD": "new"})
        assert json.loads(path.read_text()) == {"SMTP_PASSWORD": foreign}
        assert (tmp_path / "secret.key").read_text() == "garbage"


class TestRegistryEncryption:
    def test_unreadable_entry_survives_saves(self, tmp_path):
        path = tmp_path / "registries.json"
        foreign = SecretBox(tmp_path / "other").encrypt("lost")
        path.write_text(json.dumps({"ghcr.io": {"username": "u", "password": foreign}}))
        store = RegistryCredentialStore(path)
        store.load()
        store.upsert("docker.io", "d", "x")
        store.delete("docker.io")
        assert json.loads(path.read_text()) == {"ghcr.io": {"username": "u", "password": foreign}}
        assert store.list() == [
            {"host": "ghcr.io", "username": "u", "has_password": False, "locked": True}]
        with pytest.raises(ValueError):
            store.upsert("ghcr.io", "u", "")           # nothing usable to keep
        # Entering it again, or removing it, is the only thing that replaces it.
        store.upsert("ghcr.io", "u", "new")
        assert store.get("ghcr.io") == ("u", "new")
        assert store.list()[0]["locked"] is False

    def test_unreadable_entry_survives_migration_and_can_be_removed(self, tmp_path):
        path = tmp_path / "registries.json"
        foreign = SecretBox(tmp_path / "other").encrypt("lost")
        path.write_text(json.dumps({
            "ghcr.io": {"username": "u", "password": foreign},
            "docker.io": {"username": "d", "password": "plain"},
        }))
        store = RegistryCredentialStore(path)
        store.load()
        assert json.loads(path.read_text())["ghcr.io"]["password"] == foreign
        assert store.delete("ghcr.io") is True
        assert "ghcr.io" not in json.loads(path.read_text())

    def test_restoring_the_key_recovers_the_token(self, tmp_path, monkeypatch):
        path = tmp_path / "registries.json"
        first = RegistryCredentialStore(path)
        first.upsert("ghcr.io", "u", "tok")
        key = (tmp_path / "secret.key").read_bytes()

        (tmp_path / "secret.key").unlink()
        monkeypatch.setattr(secrets, "_boxes", {})
        lost = RegistryCredentialStore(path)
        lost.load()
        assert not (tmp_path / "secret.key").exists()   # reading makes no new key
        lost.upsert("docker.io", "d", "x")              # saving does

        (tmp_path / "secret.key").write_bytes(key)
        monkeypatch.setattr(secrets, "_boxes", {})
        back = RegistryCredentialStore(path)
        back.load()
        assert back.get("ghcr.io") == ("u", "tok")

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
