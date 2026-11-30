"""
DockRadar - Registry Service
Queries Docker Hub (and compatible registries) for the latest image tags.
Implements a TTL-based in-memory cache to reduce API calls.
"""

import base64
import logging
import threading
import time
from typing import Any, Callable, Optional
from urllib.parse import urljoin

import re
import requests

from app.core.config import config
from app.core.registry_auth import DOCKERHUB, normalize_host

# (host) → (username, password) or None. Defaults to the saved-credential
# store's lookup; tests pass their own.
CredentialLookup = Callable[[str], Optional[tuple[str, str]]]

# Most tag-list pages to follow (GHCR returns long tag lists in pages).
MAX_TAG_PAGES = 20

logger = logging.getLogger(__name__)

DOCKERHUB_API = "https://hub.docker.com/v2"
DOCKERHUB_TOKEN_URL = "https://auth.docker.io/token"
DOCKERHUB_REGISTRY = "https://registry-1.docker.io/v2"

# Accept header required by Docker Registry v2 to return digests
MANIFEST_ACCEPT = (
    "application/vnd.docker.distribution.manifest.v2+json,"
    "application/vnd.docker.distribution.manifest.list.v2+json,"
    "application/vnd.oci.image.manifest.v1+json,"
    "application/vnd.oci.image.index.v1+json"
)


class RegistryError(Exception):
    """A registry lookup failed for a known, human-explainable reason.

    The message is surfaced to the UI (shown on hover over the Error status
    pill), so keep it short and free of stack noise.
    """


class RegistryCache:
    """Simple TTL cache for registry results."""

    def __init__(self, ttl: int = 300):
        self._store: dict[str, tuple[float, Any]] = {}
        self._ttl = ttl

    def get(self, key: str) -> Optional[Any]:
        entry = self._store.get(key)
        if entry and (time.time() - entry[0]) < self._ttl:
            return entry[1]
        return None

    def set(self, key: str, value: Any):
        self._store[key] = (time.time(), value)

    def invalidate(self, key: str):
        self._store.pop(key, None)

    def invalidate_prefix(self, prefix: str):
        for key in [k for k in self._store if k.startswith(prefix)]:
            self._store.pop(key, None)

    def clear(self):
        self._store.clear()

    def set_ttl(self, ttl: int):
        """Change the TTL; cached entries are dropped so the new value applies at once."""
        self._ttl = ttl
        self._store.clear()


def _auth_hint(host: str) -> str:
    """Registry-specific advice on what a token needs."""
    if host == "ghcr.io":
        return " (use a classic GitHub token with the read:packages scope)"
    if host == DOCKERHUB:
        return " (use a Docker Hub access token with read access)"
    return ""


class RegistryService:
    """Service for checking Docker image versions against registries."""

    def __init__(self, credentials: Optional[CredentialLookup] = None):
        self._cache = RegistryCache(ttl=config.REGISTRY_CACHE_TTL)
        self._session = requests.Session()
        self._session.headers.update({"User-Agent": "DockRadar/1.0"})
        if credentials is None:
            from app.core.registry_auth import get_credential_store
            credentials = get_credential_store().get
        self._credentials = credentials
        # (realm, service, scope, username) → (expires_at, token)
        self._tokens: dict[tuple, tuple[float, str]] = {}
        self._tokens_lock = threading.Lock()
        # Whether saved credentials were rejected during the current lookup
        # (per thread - scans check containers in parallel).
        self._local = threading.local()

    def _creds(self, host: str) -> Optional[tuple[str, str]]:
        try:
            return self._credentials(normalize_host(host))
        except Exception as exc:
            logger.debug("Credential lookup for %s failed: %s", host, exc)
            return None

    def credentials_changed(self):
        """Saved credentials were edited: forget cached results and tokens."""
        with self._tokens_lock:
            self._tokens.clear()
        self._cache.clear()

    def set_cache_ttl(self, ttl: int):
        """Apply a new REGISTRY_CACHE_TTL (from the Settings page) without a restart."""
        self._cache.set_ttl(ttl)

    def get_latest_tag(self, repository: str, current_tag: str, local_digest: Optional[str] = None) -> tuple[str, str, Optional[str]]:
        """
        Return (latest_tag, status, error) where status is:
        'up_to_date' | 'update_available' | 'error'
        and error is a short human reason when status == 'error', else None.

        When current_tag is 'latest', local_digest is used to detect real
        upstream changes even when the tag name itself hasn't changed.
        """
        return self.check_image(repository, current_tag, local_digest)[:3]

    def check_image(self, repository: str, current_tag: str,
                    local_digest: Optional[str] = None) -> tuple[str, str, Optional[str], bool]:
        """get_latest_tag plus whether the local digest was actually compared
        with the registry's and matched. False when the registry's digest
        couldn't be fetched, even though the status may be 'up_to_date'."""
        # The digest is part of the key: containers on the same tag can run
        # different images, so one's result says nothing about the other's.
        cache_key = f"{repository}:{current_tag}@{local_digest or ''}"
        cached = self._cache.get(cache_key)
        if cached is not None:
            logger.debug("Cache hit for %s", cache_key)
            return cached

        self._local.digest_verified = False
        latest_tag, status, error = self._fetch_latest_tag(repository, current_tag, local_digest)
        verified = status == "up_to_date" and self._local.digest_verified
        result = (latest_tag, status, error, verified)
        self._cache.set(cache_key, result)
        return result

    def _fetch_latest_tag(self, repository: str, current_tag: str, local_digest: Optional[str] = None) -> tuple[str, str, Optional[str]]:
        """Determine the latest available tag for a repository.

        The inner checks raise RegistryError with a human reason on known
        failures; anything else is turned into a short message here so the UI
        can explain why a container shows as 'error'.
        """
        self._local.rejected = False
        try:
            repo = self._normalize_repo(repository)
            is_official = "/" not in repo

            if self._is_dockerhub(repository):
                latest_tag, status = self._check_dockerhub(repo, current_tag, is_official, local_digest)
            else:
                latest_tag, status = self._check_registry_v2(repository, current_tag, local_digest)
            return latest_tag, status, None

        except RegistryError as exc:
            if getattr(self._local, "rejected", False):
                host = normalize_host(self._split_registry(self._normalize_repo(repository))[0])
                exc = RegistryError(
                    f"Credentials for {host} were rejected - check the username and token{_auth_hint(host)}"
                )
            logger.warning("Registry check failed for %s: %s", repository, exc)
            return "unknown", "error", str(exc)[:300]
        except requests.RequestException as exc:
            logger.warning("Network error checking registry for %s: %s", repository, exc)
            return "unknown", "error", "Network error reaching registry"
        except Exception as exc:
            logger.warning("Unexpected error checking registry for %s: %s", repository, exc)
            return "unknown", "error", f"Check failed: {exc}"[:300]

    def _check_dockerhub(self, repo: str, current_tag: str, is_official: bool, local_digest: Optional[str] = None) -> tuple[str, str]:
        """Check Docker Hub for updates.

        Strategy (in order):
        1. Tag comparison  - if a newer tag exists, report update_available immediately.
           Special case: if latest is the only "newer" tag and we have a local digest,
           compare digests first - the running container may already be the latest image
           just labelled with a concrete version tag (e.g. 2024.5.13-a0bc346 == latest).
        2. Digest comparison - if tags are identical, compare manifest digests to catch
                               silent image rebuilds (important for 'latest').
        3. Fallback         - if digest fetch fails, trust the tag match as up_to_date.
        """
        if is_official:
            image_path = f"library/{repo}"
        else:
            image_path = repo

        # ── Step 1: Tag comparison ────────────────────────────────────────────
        url = f"{DOCKERHUB_API}/repositories/{image_path}/tags"
        params = {"page_size": 25, "ordering": "last_updated"}

        resp = self._session.get(url, params=params, timeout=10)
        if resp.status_code in (401, 403, 404) and self._creds(DOCKERHUB):
            # Private repositories are hidden from the anonymous Hub API (it
            # answers 404); the registry API accepts the saved credentials.
            logger.debug("Docker Hub API returned %d for %s - using the registry API with saved credentials",
                         resp.status_code, image_path)
            return self._check_registry_v2(f"registry-1.docker.io/{image_path}", current_tag, local_digest)
        if resp.status_code == 404:
            logger.warning("Repository not found on Docker Hub: %s", repo)
            raise RegistryError(
                "Repository not found on Docker Hub - if it is private, "
                "add credentials for docker.io in Settings → Registries"
            )
        resp.raise_for_status()

        data = resp.json()
        results = data.get("results", [])
        if not results:
            raise RegistryError("No tags found in registry")

        tag_map = {t["name"]: t for t in results}

        if current_tag == "latest":
            latest_tag = "latest"
        else:
            latest_tag = self._find_latest_semver(list(tag_map.keys()), current_tag)

        if latest_tag == "unknown":
            raise RegistryError(f"No tag comparable to '{current_tag}' found in registry")

        if latest_tag != current_tag:
            if latest_tag == "latest" and local_digest:
                remote_digest = self._get_remote_digest_dockerhub(image_path, "latest")
                if remote_digest and remote_digest == local_digest:
                    self._local.digest_verified = True
                    logger.info(
                        "%s: running %s which matches latest digest - up to date",
                        repo, current_tag,
                    )
                    return current_tag, "up_to_date"

            logger.info("Tag update available for %s: %s → %s", repo, current_tag, latest_tag)
            return latest_tag, "update_available"

        # ── Step 2: Digest comparison (tags are identical) ────────────────────
        if local_digest:
            remote_digest = self._get_remote_digest_dockerhub(image_path, current_tag)
            if remote_digest:
                if remote_digest != local_digest:
                    logger.info(
                        "%s:%s same tag but digest mismatch - image was rebuilt\n  local : %s\n  remote: %s",
                        repo, current_tag, local_digest[:19], remote_digest[:19],
                    )
                    return current_tag, "update_available"
                else:
                    self._local.digest_verified = True
                    logger.info("%s:%s tag and digest both match - fully up to date", repo, current_tag)
                    return current_tag, "up_to_date"
            # Digest fetch failed - trust the tag match
            logger.debug("%s:%s digest fetch failed, trusting tag match", repo, current_tag)

        # ── Step 3: Fallback - tags matched, no digest available ──────────────
        return current_tag, "up_to_date"

    def _get_remote_digest_dockerhub(self, image_path: str, tag: str) -> Optional[str]:
        """
        Fetch the manifest digest for image_path:tag from Docker Hub registry.
        Returns the Docker-Content-Digest header value (sha256:...) or None on failure.
        """
        try:
            # Step 1: get a pull token from Docker Hub auth (signed in when
            # credentials are saved - which also lifts the anonymous rate limit)
            token = self._fetch_token(
                DOCKERHUB_TOKEN_URL, "registry.docker.io",
                f"repository:{image_path}:pull", DOCKERHUB,
            )
            if not token:
                return None

            # Step 2: HEAD request to the registry manifest endpoint
            manifest_url = f"{DOCKERHUB_REGISTRY}/{image_path}/manifests/{tag}"
            resp = self._session.head(
                manifest_url,
                headers={
                    "Authorization": f"Bearer {token}",
                    "Accept": MANIFEST_ACCEPT,
                },
                timeout=10,
            )
            if resp.status_code != 200:
                logger.debug("Manifest HEAD returned %d for %s:%s", resp.status_code, image_path, tag)
                return None

            digest = resp.headers.get("Docker-Content-Digest")
            logger.debug("Remote digest for %s:%s → %s", image_path, tag, (digest or "none")[:19])
            return digest

        except Exception as exc:
            logger.debug("Could not fetch remote digest for %s:%s - %s", image_path, tag, exc)
            return None

    def _check_registry_v2(self, repository: str, current_tag: str, local_digest: Optional[str] = None) -> tuple[str, str]:
        """Check a generic Docker v2 registry (lscr.io, ghcr.io, gcr.io, etc.).

        Strategy (in order):
        1. Tag comparison  - list tags, handling Bearer auth challenges automatically.
        2. Digest comparison - if tags are identical, compare manifest digests.
        3. Digest-only fallback - if tag listing is unavailable (auth required with
           no public token), fall back to a digest-only check which many registries
           allow anonymously (e.g. lscr.io manifest endpoint with a Bearer token).
        4. Final fallback   - trust the tag match if nothing else works.
        """
        registry, name = self._split_registry(repository)

        # ── Step 1: Tag comparison (with automatic Bearer / Basic auth) ───────
        url = f"https://{registry}/v2/{name}/tags/list"
        resp, authorization = self._get_with_auth(url, registry, name)

        if resp.status_code == 200:
            tags = self._read_all_tags(resp, authorization)
            latest_tag = self._find_latest_semver(tags, current_tag)

            if latest_tag != current_tag:
                # When the "newer" tag is `latest` and we know our local
                # digest, compare digests first - a pinned version tag often
                # points at exactly the same image as `latest`.
                if latest_tag == "latest" and local_digest:
                    remote_digest = self._get_remote_digest_v2(registry, name, "latest")
                    if remote_digest and remote_digest == local_digest:
                        self._local.digest_verified = True
                        logger.info(
                            "%s/%s: %s matches latest digest - up to date",
                            registry, name, current_tag,
                        )
                        return current_tag, "up_to_date"
                return latest_tag, "update_available"

            # ── Step 2: Digest comparison (tags are identical) ────────────────
            if local_digest:
                remote_digest = self._get_remote_digest_v2(registry, name, current_tag)
                if remote_digest:
                    if remote_digest != local_digest:
                        logger.info(
                            "%s/%s:%s same tag but digest mismatch - image was rebuilt",
                            registry, name, current_tag,
                        )
                        return current_tag, "update_available"
                    self._local.digest_verified = True
                    return current_tag, "up_to_date"

            return current_tag, "up_to_date"

        # ── Step 3: Tag list unavailable - try digest-only check ──────────────
        # Some registries (e.g. lscr.io with latest tag) allow manifest fetches
        # even when tag listing is restricted.
        if resp.status_code in (401, 403) and local_digest:
            logger.debug(
                "%s tag listing returned %d - falling back to digest-only check",
                registry, resp.status_code,
            )
            remote_digest = self._get_remote_digest_v2(registry, name, current_tag)
            if remote_digest:
                if remote_digest != local_digest:
                    logger.info(
                        "%s/%s:%s digest mismatch (tag list unavailable) - update available",
                        registry, name, current_tag,
                    )
                    return current_tag, "update_available"
                self._local.digest_verified = True
                logger.info("%s/%s:%s digest matches - up to date", registry, name, current_tag)
                return current_tag, "up_to_date"

        # ── Step 4: Nothing worked ────────────────────────────────────────────
        if resp.status_code in (401, 403):
            host = normalize_host(registry)
            if self._creds(host):
                raise RegistryError(
                    f"Credentials for {host} were rejected or can't read this image - "
                    f"check the username and token{_auth_hint(host)}"
                )
            raise RegistryError(
                f"Registry requires authentication to read tags - "
                f"add credentials for {host} in Settings → Registries"
            )
        logger.warning("Unexpected status %d from %s for %s", resp.status_code, registry, name)
        raise RegistryError(f"Registry returned HTTP {resp.status_code}")

    def _get_remote_digest_v2(self, registry: str, name: str, tag: str) -> Optional[str]:
        """Fetch manifest digest from a generic v2 registry, handling Bearer auth."""
        try:
            url = f"https://{registry}/v2/{name}/manifests/{tag}"
            resp, _ = self._get_with_auth(url, registry, name, method="HEAD",
                                          headers={"Accept": MANIFEST_ACCEPT})
            if resp.status_code != 200:
                return None
            return resp.headers.get("Docker-Content-Digest")
        except Exception as exc:
            logger.debug("Could not fetch remote digest for %s/%s:%s - %s", registry, name, tag, exc)
            return None

    def _request(self, method: str, url: str, headers: dict) -> "requests.Response":
        if method == "HEAD":
            return self._session.head(url, headers=headers, timeout=10)
        return self._session.get(url, headers=headers, timeout=10)

    def _get_with_auth(
        self, url: str, registry: str, name: str, method: str = "GET",
        headers: Optional[dict] = None,
    ) -> tuple["requests.Response", Optional[str]]:
        """Request url, answering a 401 challenge (Bearer token or Basic) with
        an anonymous token or the saved credentials for the registry.
        Returns (response, the Authorization header used or None)."""
        headers = dict(headers or {})
        resp = self._request(method, url, headers)
        if resp.status_code != 401:
            return resp, None
        authorization = self._authorization_for(resp, registry, name)
        if not authorization:
            return resp, None
        headers["Authorization"] = authorization
        return self._request(method, url, headers), authorization

    def _authorization_for(self, challenge_resp: "requests.Response", registry: str, name: str) -> Optional[str]:
        """Authorization header answering a WWW-Authenticate challenge."""
        auth_header = challenge_resp.headers.get("WWW-Authenticate", "")
        scheme = auth_header.split(" ", 1)[0].lower()
        if scheme == "basic":
            creds = self._creds(registry)
            if not creds:
                return None
            raw = base64.b64encode(f"{creds[0]}:{creds[1]}".encode()).decode()
            return f"Basic {raw}"
        if scheme == "bearer":
            token = self._get_bearer_token_v2(challenge_resp, registry, name)
            return f"Bearer {token}" if token else None
        return None

    def _get_bearer_token_v2(self, challenge_resp: "requests.Response", registry: str, name: str) -> Optional[str]:
        """
        Parse a WWW-Authenticate Bearer challenge and fetch a token - signed in
        with the saved credentials for the registry when there are any, else
        anonymous.

        Works for registries like lscr.io, ghcr.io, gcr.io that use the
        standard Docker token auth spec (https://distribution.github.io/distribution/spec/auth/token/).
        """
        auth_header = challenge_resp.headers.get("WWW-Authenticate", "")
        if not auth_header.lower().startswith("bearer "):
            return None
        realm = re.search(r'realm="([^"]+)"', auth_header)
        service = re.search(r'service="([^"]+)"', auth_header)
        scope = re.search(r'scope="([^"]+)"', auth_header)
        if not realm:
            return None
        return self._fetch_token(
            realm.group(1),
            service.group(1) if service else None,
            scope.group(1) if scope else f"repository:{name}:pull",
            registry,
        )

    def _fetch_token(self, realm: str, service: Optional[str], scope: Optional[str], registry: str) -> Optional[str]:
        """Get (and briefly cache) a token from a registry token realm."""
        creds = self._creds(registry)
        key = (realm, service, scope, creds[0] if creds else None)
        now = time.time()
        with self._tokens_lock:
            cached = self._tokens.get(key)
            if cached and cached[0] > now:
                return cached[1]

        params: dict = {}
        if service:
            params["service"] = service
        if scope:
            params["scope"] = scope
        try:
            token_resp = self._session.get(
                realm, params=params, auth=creds if creds else None, timeout=10,
            )
            if creds and token_resp.status_code in (401, 403):
                logger.warning("%s rejected the registry credentials (HTTP %d)",
                               normalize_host(registry), token_resp.status_code)
                self._local.rejected = True
                return None
            token_resp.raise_for_status()
            data = token_resp.json()
        except Exception as exc:
            logger.debug("Could not get Bearer token from %s: %s", registry, exc)
            return None
        token = data.get("token") or data.get("access_token")
        if not token:
            return None
        try:
            ttl = int(data.get("expires_in") or 60)
        except (TypeError, ValueError):
            ttl = 60
        with self._tokens_lock:
            self._tokens[key] = (now + max(10, ttl - 10), token)
        return token

    def _read_all_tags(self, first: "requests.Response", authorization: Optional[str]) -> list[str]:
        """Tags from a tag-list response, following `Link: <...>; rel="next"`
        pages (GHCR and others page long tag lists)."""
        tags = list(first.json().get("tags") or [])
        resp = first
        for _ in range(MAX_TAG_PAGES - 1):
            link = (getattr(resp, "headers", None) or {}).get("Link", "")
            m = re.search(r'<([^>]+)>\s*;\s*rel="?next"?', link or "")
            if not m:
                break
            next_url = urljoin(getattr(resp, "url", "") or "", m.group(1))
            headers = {"Authorization": authorization} if authorization else {}
            try:
                resp = self._session.get(next_url, headers=headers, timeout=10)
            except requests.RequestException as exc:
                logger.debug("Stopped reading tag pages at %s: %s", next_url, exc)
                break
            if resp.status_code != 200:
                break
            tags.extend(resp.json().get("tags") or [])
        return tags

    def test_credentials(self, host: str, username: str, password: str,
                         repository: Optional[str] = None) -> tuple[bool, str]:
        """Try signing in to a registry and, when a repository is given,
        reading its tags. Returns (ok, human message)."""
        host = normalize_host(host)
        api_host = "registry-1.docker.io" if host == DOCKERHUB else host
        name = None
        if repository and repository.strip():
            name = repository.strip()
            for prefix in (f"{host}/", f"{api_host}/", "docker.io/", "index.docker.io/"):
                if name.startswith(prefix):
                    name = name[len(prefix):]
                    break
            name = name.split("@", 1)[0]
            if ":" in name.split("/")[-1]:
                name = name.rsplit(":", 1)[0]
            if host == DOCKERHUB and "/" not in name:
                name = f"library/{name}"

        tester = RegistryService(credentials=lambda _h: (username, password))
        tester._session = self._session
        tester._local.rejected = False
        url = f"https://{api_host}/v2/{name}/tags/list?n=1" if name else f"https://{api_host}/v2/"
        try:
            resp, _ = tester._get_with_auth(url, api_host, name or "")
            if not name and resp.status_code == 401 and not tester._local.rejected:
                # /v2/ asks for a token without a scope on some registries:
                # fetch one anyway to check the login itself.
                m = re.search(r'realm="([^"]+)"', resp.headers.get("WWW-Authenticate", ""))
                s = re.search(r'service="([^"]+)"', resp.headers.get("WWW-Authenticate", ""))
                if m and tester._fetch_token(m.group(1), s.group(1) if s else None, None, api_host):
                    return True, f"Signed in to {host}."
        except requests.RequestException as exc:
            return False, f"Could not reach {api_host} ({exc.__class__.__name__})."

        if tester._local.rejected:
            return False, f"{host} rejected the username or token{_auth_hint(host)}."
        if resp.status_code == 200:
            return True, (f"Signed in - {name} can be read." if name else f"Signed in to {host}.")
        if resp.status_code in (401, 403):
            if name:
                return False, f"{name} can't be read with these credentials{_auth_hint(host)}."
            return False, f"{host} rejected the username or token{_auth_hint(host)}."
        if resp.status_code == 404 and name:
            return False, f"{name} was not found on {host}."
        return False, f"{api_host} returned HTTP {resp.status_code}."

    @staticmethod
    def _normalize_repo(repository: str) -> str:
        """Remove registry prefix if it's Docker Hub."""
        prefixes = ("docker.io/", "index.docker.io/")
        for p in prefixes:
            if repository.startswith(p):
                return repository[len(p):]
        return repository

    @staticmethod
    def _is_dockerhub(repository: str) -> bool:
        """Return True if the image is hosted on Docker Hub."""
        if repository.startswith(("docker.io/", "index.docker.io/")):
            return True
        # Has no registry prefix (no dots before first slash or no slash)
        parts = repository.split("/")
        if len(parts) == 1:
            return True
        if len(parts) == 2 and "." not in parts[0] and ":" not in parts[0]:
            return True
        return False

    @staticmethod
    def _split_registry(repository: str) -> tuple[str, str]:
        """Split 'registry.example.com/image/name' → ('registry.example.com', 'image/name')."""
        parts = repository.split("/", 1)
        if len(parts) == 2 and ("." in parts[0] or ":" in parts[0]):
            return parts[0], parts[1]
        return "registry-1.docker.io", repository

    @staticmethod
    def _find_latest_semver(tags: list[str], current_tag: str) -> str:
        """
        From a list of tags, find the 'best' tag to compare with current_tag.
        Prefers 'latest', then tries numeric semver comparison.
        """
        if not tags:
            return "unknown"

        if "latest" in tags:
            if current_tag == "latest":
                return "latest"
            # If current is a specific version and 'latest' exists, keep current logic
            return "latest"

        # Filter tags that look like semver (digits and dots)
        semver_tags = [t for t in tags if re.match(r"^\d+(\.\d+)*$", t)]
        if not semver_tags:
            return current_tag  # Can't determine; treat as up to date

        def version_key(v: str):
            try:
                return tuple(int(x) for x in v.split("."))
            except ValueError:
                return (0,)

        latest = max(semver_tags, key=version_key)
        return latest

    def invalidate_cache(self, repository: Optional[str] = None):
        """Invalidate all cached tags for a repository, or all entries."""
        if repository:
            self._cache.invalidate_prefix(f"{repository}:")
        else:
            self._cache.clear()
            logger.info("Registry cache cleared.")
