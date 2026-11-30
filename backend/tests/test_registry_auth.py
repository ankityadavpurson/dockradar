"""Tests for private-registry credentials: the store, authenticated registry
lookups (GHCR Bearer, Basic, Docker Hub private), tag paging and the
temporary DOCKER_CONFIG used for compose pulls."""

import base64
import json
import logging
import os
import stat
import sys
from pathlib import Path

import pytest

from app.core.registry_auth import (
    DOCKERHUB_CONFIG_KEY,
    RegistryCredentialError,
    RegistryCredentialStore,
    normalize_host,
    registry_host_of,
)
from app.services.registry import RegistryService


# ── Store ────────────────────────────────────────────────────────────────────

@pytest.fixture
def store(tmp_path):
    s = RegistryCredentialStore(tmp_path / "registries.json")
    s.load()
    return s


class TestHosts:
    @pytest.mark.parametrize("raw,expected", [
        ("ghcr.io", "ghcr.io"),
        ("https://GHCR.io/", "ghcr.io"),
        ("index.docker.io", "docker.io"),
        ("registry-1.docker.io", "docker.io"),
        ("registry.example.com:5000/path", "registry.example.com:5000"),
    ])
    def test_normalize(self, raw, expected):
        assert normalize_host(raw) == expected

    @pytest.mark.parametrize("repo,expected", [
        ("nginx", "docker.io"),
        ("lokixed/app", "docker.io"),
        ("ghcr.io/lokixed/filebrowser", "ghcr.io"),
        ("localhost:5000/app", "localhost:5000"),
        ("docker.io/library/nginx", "docker.io"),
    ])
    def test_registry_host_of(self, repo, expected):
        assert registry_host_of(repo) == expected


class TestStore:
    def test_save_and_list_never_returns_password(self, store):
        store.upsert("ghcr.io", "lokixed", "ghp_secret")
        assert store.list() == [
            {"host": "ghcr.io", "username": "lokixed", "has_password": True, "locked": False}]
        assert "ghp_secret" not in json.dumps(store.list())
        assert store.get("GHCR.IO") == ("lokixed", "ghp_secret")

    def test_persists_and_reloads(self, store, tmp_path):
        store.upsert("ghcr.io", "lokixed", "ghp_secret")
        again = RegistryCredentialStore(tmp_path / "registries.json")
        again.load()
        assert again.get("ghcr.io") == ("lokixed", "ghp_secret")

    def test_blank_password_keeps_saved(self, store):
        store.upsert("ghcr.io", "lokixed", "ghp_secret")
        store.upsert("ghcr.io", "other", None)
        assert store.get("ghcr.io") == ("other", "ghp_secret")

    def test_new_host_needs_password(self, store):
        with pytest.raises(RegistryCredentialError) as exc:
            store.upsert("ghcr.io", "lokixed", "")
        assert "password" in exc.value.errors

    @pytest.mark.parametrize("host,user", [("not a host", "u"), ("ghcr.io", ""), ("ghcr.io", "a b")])
    def test_invalid_rejected(self, store, host, user):
        with pytest.raises(RegistryCredentialError):
            store.upsert(host, user, "pw")

    def test_delete(self, store):
        store.upsert("ghcr.io", "lokixed", "pw")
        assert store.delete("ghcr.io") is True
        assert store.get("ghcr.io") is None
        assert store.delete("ghcr.io") is False

    def test_change_listener_called(self, store):
        calls = []
        store.on_change(lambda: calls.append(1))
        store.upsert("ghcr.io", "lokixed", "pw")
        store.delete("ghcr.io")
        assert len(calls) == 2

    @pytest.mark.skipif(sys.platform == "win32", reason="POSIX permissions")
    def test_file_is_private(self, store, tmp_path):
        store.upsert("ghcr.io", "lokixed", "pw")
        mode = stat.S_IMODE(os.stat(tmp_path / "registries.json").st_mode)
        assert mode == 0o600

    def test_sdk_auth_config(self, store):
        store.upsert("ghcr.io", "lokixed", "pw")
        assert store.sdk_auth_config("ghcr.io/lokixed/filebrowser") == {"username": "lokixed", "password": "pw"}
        assert store.sdk_auth_config("nginx") is None

    def test_docker_config_env(self, store, tmp_path, monkeypatch):
        user_cfg = tmp_path / "user-docker"
        user_cfg.mkdir()
        (user_cfg / "config.json").write_text(json.dumps({
            "auths": {"other.io": {"auth": "eA=="}},
            "credsStore": "desktop",
            "credHelpers": {"ghcr.io": "gh", "gcr.io": "gcloud"},
        }))
        monkeypatch.setenv("DOCKER_CONFIG", str(user_cfg))
        store.upsert("ghcr.io", "lokixed", "pw")
        store.upsert("docker.io", "hubuser", "hubpw")

        with store.docker_config_env() as env:
            tmp_dir = Path(env["DOCKER_CONFIG"])
            cfg = json.loads((tmp_dir / "config.json").read_text())
        assert not tmp_dir.exists()   # removed afterwards
        assert base64.b64decode(cfg["auths"]["ghcr.io"]["auth"]).decode() == "lokixed:pw"
        assert base64.b64decode(cfg["auths"][DOCKERHUB_CONFIG_KEY]["auth"]).decode() == "hubuser:hubpw"
        assert cfg["auths"]["other.io"] == {"auth": "eA=="}
        assert cfg["credHelpers"] == {"gcr.io": "gcloud"}
        assert "credsStore" not in cfg

    def test_docker_config_env_none_without_credentials(self, store):
        with store.docker_config_env() as env:
            assert env is None


# ── Authenticated registry lookups ───────────────────────────────────────────

class Resp:
    def __init__(self, status, body=None, headers=None, url=""):
        self.status_code = status
        self._body = body or {}
        self.headers = headers or {}
        self.url = url

    def json(self):
        return self._body

    def raise_for_status(self):
        if self.status_code >= 400:
            import requests
            raise requests.HTTPError(f"HTTP {self.status_code}")


GHCR_CHALLENGE = {
    "WWW-Authenticate": 'Bearer realm="https://ghcr.io/token",service="ghcr.io",'
                        'scope="repository:lokixed/filebrowser:pull"'
}


class FakeGhcr:
    """ghcr.io for a private image: anonymous tokens are refused, the right
    username/token gets a token that can list tags."""

    def __init__(self, user="lokixed", token="ghp_good", tag_pages=None):
        self.user, self.token = user, token
        self.tag_pages = tag_pages or [["1.0", "latest"]]
        self.calls = []

    def get(self, url, headers=None, params=None, auth=None, timeout=None):
        self.calls.append(("GET", url, headers, params, auth))
        if url == "https://ghcr.io/token":
            if auth != (self.user, self.token):
                return Resp(401, {"errors": [{"code": "UNAUTHORIZED"}]})
            return Resp(200, {"token": "registry-token", "expires_in": 300})
        if "/tags/list" in url:
            if (headers or {}).get("Authorization") != "Bearer registry-token":
                return Resp(401, headers=GHCR_CHALLENGE)
            page = 0 if "last=" not in url else int(url.rsplit("page", 1)[1])
            link = {}
            if page + 1 < len(self.tag_pages):
                link = {"Link": f'</v2/lokixed/filebrowser/tags/list?last=x&page{page + 1}>; rel="next"'}
            return Resp(200, {"tags": self.tag_pages[page]}, headers=link,
                        url="https://ghcr.io/v2/lokixed/filebrowser/tags/list")
        raise AssertionError(f"unexpected GET {url}")

    def head(self, url, headers=None, timeout=None):
        self.calls.append(("HEAD", url, headers, None, None))
        if (headers or {}).get("Authorization") != "Bearer registry-token":
            return Resp(401, headers=GHCR_CHALLENGE)
        return Resp(200, headers={"Docker-Content-Digest": "sha256:remote"})


def make_svc(fake, creds):
    svc = RegistryService(credentials=lambda host: creds.get(host))
    svc._session = fake
    return svc


class TestGhcrPrivate:
    def test_without_credentials_explains_how_to_fix(self):
        svc = make_svc(FakeGhcr(), {})
        tag, status, error = svc.get_latest_tag("ghcr.io/lokixed/filebrowser", "latest")
        assert status == "error"
        assert "add credentials for ghcr.io" in error

    def test_with_credentials_reads_tags_and_digest(self):
        fake = FakeGhcr()
        svc = make_svc(fake, {"ghcr.io": ("lokixed", "ghp_good")})
        tag, status, error = svc.get_latest_tag("ghcr.io/lokixed/filebrowser", "latest", "sha256:remote")
        assert (tag, status, error) == ("latest", "up_to_date", None)
        token_calls = [c for c in fake.calls if c[1] == "https://ghcr.io/token"]
        assert token_calls[0][4] == ("lokixed", "ghp_good")
        assert token_calls[0][3]["scope"] == "repository:lokixed/filebrowser:pull"
        # The token is reused for the digest check.
        assert len(token_calls) == 1

    def test_digest_mismatch_reports_update(self):
        svc = make_svc(FakeGhcr(), {"ghcr.io": ("lokixed", "ghp_good")})
        _, status, _ = svc.get_latest_tag("ghcr.io/lokixed/filebrowser", "latest", "sha256:old")
        assert status == "update_available"

    def test_rejected_credentials_message(self, caplog):
        svc = make_svc(FakeGhcr(), {"ghcr.io": ("lokixed", "ghp_wrong")})
        with caplog.at_level(logging.DEBUG):
            _, status, error = svc.get_latest_tag("ghcr.io/lokixed/filebrowser", "latest")
        assert status == "error"
        assert "rejected" in error and "read:packages" in error
        assert "ghp_wrong" not in caplog.text

    def test_follows_tag_pages(self):
        fake = FakeGhcr(tag_pages=[["1.0", "1.1"], ["1.2"], ["2.0"]])
        svc = make_svc(fake, {"ghcr.io": ("lokixed", "ghp_good")})
        tag, status, _ = svc.get_latest_tag("ghcr.io/lokixed/filebrowser", "1.0")
        assert (tag, status) == ("2.0", "update_available")
        # Later pages carry the same token.
        page_calls = [c for c in fake.calls if "last=" in c[1]]
        assert page_calls and all(c[2]["Authorization"] == "Bearer registry-token" for c in page_calls)

    def test_credentials_changed_clears_cache(self):
        creds = {}
        svc = make_svc(FakeGhcr(), creds)
        assert svc.get_latest_tag("ghcr.io/lokixed/filebrowser", "latest")[1] == "error"
        creds["ghcr.io"] = ("lokixed", "ghp_good")
        svc.credentials_changed()
        assert svc.get_latest_tag("ghcr.io/lokixed/filebrowser", "latest")[1] == "up_to_date"

    def test_test_credentials(self):
        svc = make_svc(FakeGhcr(), {})
        ok, msg = svc.test_credentials("ghcr.io", "lokixed", "ghp_good", "ghcr.io/lokixed/filebrowser:latest")
        assert ok, msg
        ok, msg = svc.test_credentials("ghcr.io", "lokixed", "ghp_bad", "ghcr.io/lokixed/filebrowser")
        assert not ok and "rejected" in msg


class TestDigestVerified:
    REPO = "ghcr.io/lokixed/filebrowser"
    CREDS = {"ghcr.io": ("lokixed", "ghp_good")}

    @pytest.mark.parametrize("tag", ["latest", "1.0"])
    def test_matching_digest(self, tag):
        assert make_svc(FakeGhcr(), self.CREDS).check_image(self.REPO, tag, "sha256:remote") == (
            tag, "up_to_date", None, True)

    @pytest.mark.parametrize("digest", ["sha256:remote", None])
    def test_not_verified_when_digest_cannot_be_compared(self, digest):
        fake = FakeGhcr()
        fake.head = lambda *a, **k: Resp(500)
        assert make_svc(fake, self.CREDS).check_image(self.REPO, "latest", digest) == (
            "latest", "up_to_date", None, False)

    def test_result_is_not_shared_between_different_images(self):
        svc = make_svc(FakeGhcr(), self.CREDS)
        assert svc.check_image(self.REPO, "latest", "sha256:remote")[1::2] == ("up_to_date", True)
        assert svc.check_image(self.REPO, "latest", "sha256:old")[1] == "update_available"
        assert svc.check_image(self.REPO, "latest", "sha256:old")[3] is False
        assert svc.check_image(self.REPO, "latest", "sha256:remote")[3] is True   # cached

    @pytest.mark.parametrize("remote,verified", [("sha256:a", True), (None, False)])
    def test_docker_hub(self, monkeypatch, remote, verified):
        class Hub:
            def get(self, *a, **k):
                return Resp(200, {"results": [{"name": "latest"}]})
        svc = make_svc(Hub(), {})
        monkeypatch.setattr(svc, "_get_remote_digest_dockerhub", lambda *a: remote)
        assert svc.check_image("nginx", "latest", "sha256:a") == ("latest", "up_to_date", None, verified)


class FakeBasicRegistry:
    """Self-hosted registry:2 with htpasswd (Basic auth)."""

    def __init__(self):
        self.good = "Basic " + base64.b64encode(b"me:pw").decode()

    def get(self, url, headers=None, timeout=None, **_):
        if (headers or {}).get("Authorization") != self.good:
            return Resp(401, headers={"WWW-Authenticate": 'Basic realm="Registry Realm"'})
        return Resp(200, {"tags": ["1.0", "1.5"]})

    def head(self, url, headers=None, timeout=None):
        return Resp(404)


class TestBasicAuthRegistry:
    def test_basic_credentials_used(self):
        svc = make_svc(FakeBasicRegistry(), {"registry.example.com:5000": ("me", "pw")})
        tag, status, _ = svc.get_latest_tag("registry.example.com:5000/app", "1.0")
        assert (tag, status) == ("1.5", "update_available")

    def test_basic_without_credentials(self):
        svc = make_svc(FakeBasicRegistry(), {})
        _, status, error = svc.get_latest_tag("registry.example.com:5000/app", "1.0")
        assert status == "error" and "registry.example.com:5000" in error


class FakeDockerHubPrivate:
    def __init__(self):
        self.calls = []

    def get(self, url, headers=None, params=None, auth=None, timeout=None):
        self.calls.append(url)
        if url.startswith("https://hub.docker.com/v2/repositories/"):
            return Resp(404)
        if url == "https://auth.docker.io/token":
            if auth != ("hubuser", "hubtoken"):
                return Resp(401)
            return Resp(200, {"token": "hub-token"})
        if url == "https://registry-1.docker.io/v2/hubuser/private/tags/list":
            if (headers or {}).get("Authorization") != "Bearer hub-token":
                return Resp(401, headers={"WWW-Authenticate":
                    'Bearer realm="https://auth.docker.io/token",service="registry.docker.io",'
                    'scope="repository:hubuser/private:pull"'})
            return Resp(200, {"tags": ["1.0", "2.0"]})
        raise AssertionError(url)

    def head(self, url, headers=None, timeout=None):
        return Resp(404)


class TestDockerHubPrivate:
    def test_falls_back_to_registry_api_with_credentials(self):
        svc = make_svc(FakeDockerHubPrivate(), {"docker.io": ("hubuser", "hubtoken")})
        tag, status, error = svc.get_latest_tag("hubuser/private", "1.0")
        assert (tag, status, error) == ("2.0", "update_available", None)

    def test_without_credentials_hints_private(self):
        svc = make_svc(FakeDockerHubPrivate(), {})
        _, status, error = svc.get_latest_tag("hubuser/private", "1.0")
        assert status == "error" and "docker.io" in error


# ── API ──────────────────────────────────────────────────────────────────────

@pytest.fixture
def api(tmp_path, monkeypatch):
    from starlette.testclient import TestClient
    from app.core import registry_auth
    from app.core.config import config
    from app.api import routes
    from app.main import app

    monkeypatch.setattr(config, "API_KEY", "", raising=False)
    s = RegistryCredentialStore(tmp_path / "registries.json")
    s.load()
    s.on_change(routes.registry_svc.credentials_changed)
    monkeypatch.setattr(registry_auth, "_store", s)
    monkeypatch.setattr(routes, "get_credential_store", lambda: s)
    return TestClient(app), s


class TestApi:
    def test_crud_never_returns_password(self, api):
        client, store = api
        r = client.put("/api/registries/ghcr.io", json={"username": "lokixed", "password": "ghp_x"})
        assert r.status_code == 200
        assert "ghp_x" not in r.text
        assert client.get("/api/registries").json()["registries"][0]["host"] == "ghcr.io"
        assert store.get("ghcr.io") == ("lokixed", "ghp_x")
        assert client.delete("/api/registries/ghcr.io").json() == {"registries": []}
        assert client.delete("/api/registries/ghcr.io").status_code == 404

    def test_validation_errors(self, api):
        client, _ = api
        r = client.put("/api/registries/ghcr.io", json={"username": "lokixed"})
        assert r.status_code == 422
        assert "password" in r.json()["detail"]["errors"]

    def test_test_uses_saved_password_when_blank(self, api, monkeypatch):
        client, store = api
        from app.api import routes
        store.upsert("ghcr.io", "lokixed", "ghp_saved")
        seen = {}

        def fake_test(host, username, password, image):
            seen.update(host=host, username=username, password=password, image=image)
            return True, "Signed in"
        monkeypatch.setattr(routes.registry_svc, "test_credentials", fake_test)
        r = client.post("/api/registries/test", json={"host": "ghcr.io", "image": "ghcr.io/lokixed/fb"})
        assert r.json() == {"success": True, "message": "Signed in"}
        assert seen == {"host": "ghcr.io", "username": "lokixed", "password": "ghp_saved",
                        "image": "ghcr.io/lokixed/fb"}
