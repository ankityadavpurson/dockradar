"""
DockRadar - REST API
Exposes all core DockRadar functionality as JSON endpoints via FastAPI.

Endpoints
---------
GET     /api/containers                        List all containers with their scan status
GET     /api/containers/{name}                 Get a single container by name
GET     /api/containers/{name}/details         Get full container configuration details
GET     /api/containers/{name}/compose-diff    Preview compose file changes before update
POST    /api/containers/{name}/compose-update  Update a container via docker compose
POST    /api/scan                              Trigger a full scan (async background task)
GET     /api/scan/status                       Get current scan/update status + progress log
POST    /api/containers/{name}/scan            Check one container against its registry now
POST    /api/containers/{name}/update          Update a single container
POST    /api/update/selected                   Update a list of containers by name
POST    /api/update/all                        Update all outdated containers
DELETE  /api/containers/{name}               Stop + remove a container (no recreate)
GET     /api/health                            Health check - Docker connectivity + scheduler
GET     /api/settings                          Current settings with defaults and where each comes from
PUT     /api/settings                          Save settings from the UI (applied without a restart)
GET     /api/registries                        Registries with saved credentials (no passwords)
PUT     /api/registries/{host}                 Add or change credentials for a registry
DELETE  /api/registries/{host}                 Remove credentials for a registry
POST    /api/registries/test                   Test credentials (optionally against an image)
"""

import json
import logging
import os
import threading
from concurrent.futures import ThreadPoolExecutor, as_completed
from datetime import datetime, timezone
from pathlib import Path
from typing import Optional

from fastapi import APIRouter, BackgroundTasks, HTTPException, UploadFile, File
from pydantic import BaseModel

from app.services.docker import DockerService, ContainerInfo, compose_labels
from app.services.email import EmailService
from app.services.registry import RegistryService
from app.services.update import UpdateService
from app.services.scheduler import SchedulerService
from app.services.compose import ComposeService
from app.core.config import config
from app.core.settings import SettingsValidationError, get_store as get_settings_store
from app.core.registry_auth import RegistryCredentialError, get_credential_store, normalize_host
from app.version import __version__

logger = logging.getLogger(__name__)

# Apply values saved from the Settings page before the services below read
# their configuration (e.g. the registry cache TTL).
get_settings_store()

# ---------------------------------------------------------------------------
# Shared service instances
# These are imported into app.py so they share state with the dashboard UI.
# ---------------------------------------------------------------------------

docker_svc    = DockerService()
registry_svc  = RegistryService()
update_svc    = UpdateService(docker_svc)
compose_svc   = ComposeService()
scheduler_svc = SchedulerService()
email_svc     = EmailService()

# New or changed registry credentials must apply to the very next scan.
get_credential_store().on_change(registry_svc.credentials_changed)

# ---------------------------------------------------------------------------
# In-memory task state  (shared with dashboard via api_state import)
# ---------------------------------------------------------------------------

class ApiState:
    """Shared scan/update state.

    The busy flags must only be claimed via try_begin() and released via
    end() - workers run in threads, and a bare check-then-set would let a
    scan and an update start concurrently.
    """

    def __init__(self):
        self._lock = threading.Lock()
        self.scanning:   bool = False
        self.updating:   bool = False
        self.progress:   list[str] = []
        self.containers: list[ContainerInfo] = []
        # ISO timestamp of the last completed scan (None until one has run)
        self.last_scan:  Optional[str] = None

    def try_begin(self, kind: str) -> bool:
        """Atomically claim the 'scanning' or 'updating' flag. False if busy."""
        with self._lock:
            if self.scanning or self.updating:
                return False
            setattr(self, kind, True)
            return True

    def end(self, kind: str):
        with self._lock:
            setattr(self, kind, False)

api_state = ApiState()


# ---------------------------------------------------------------------------
# Pydantic schemas
# ---------------------------------------------------------------------------

class ContainerOut(BaseModel):
    id: str
    short_id: str
    name: str
    image_name: str
    repository: str
    tag: str
    status: str
    latest_tag: Optional[str] = None
    update_status: str
    local_digest: Optional[str] = None
    # True only when the last check compared the local digest with the
    # registry's and they matched - drives the "Verified" badge.
    digest_verified: bool = False
    # Why the last scan couldn't determine status (only set when update_status is
    # 'error') - shown on hover over the Error pill in the UI.
    error_message: Optional[str] = None
    # Present when the container was created by Docker Compose - lets the UI offer
    # a compose update without a manual file upload/association.
    compose: Optional[dict] = None

    @classmethod
    def from_info(cls, c: ContainerInfo) -> "ContainerOut":
        cl = compose_labels(c)
        compose = None
        if cl:
            files = cl["config_files"]
            reachable = all(Path(f).is_file() for f in files)
            # Writable = the file AND its directory (needed to create the .bak
            # backup) can be written by DockRadar's user. False → pinned-tag
            # upgrade can't rewrite the file (permission or read-only mount).
            writable = reachable and all(
                os.access(f, os.W_OK) and os.access(str(Path(f).parent), os.W_OK)
                for f in files
            )
            compose = {
                "project": cl["project"],
                "service": cl["service"],
                # Whether DockRadar can read the real compose file (label mode).
                # False under remote Docker or when the path isn't mounted.
                "reachable": reachable,
                "writable": writable,
            }
        return cls(
            id=c.id,
            short_id=c.short_id,
            name=c.name,
            image_name=c.image_name,
            repository=c.repository,
            tag=c.tag,
            status=c.status,
            latest_tag=c.latest_tag,
            update_status=c.update_status,
            local_digest=c.local_digest,
            error_message=c.error_message,
            digest_verified=c.digest_verified,
            compose=compose,
        )


class ScanStatusOut(BaseModel):
    scanning: bool
    updating: bool
    container_count: int
    outdated_count: int
    progress: list[str]
    next_scan: Optional[str]
    last_scan: Optional[str] = None


class UpdateRequest(BaseModel):
    names: list[str]


class UpdateResultOut(BaseModel):
    container: str
    success: bool
    steps: list[dict]
    error: Optional[str] = None



class AssociateRequest(BaseModel):
    container_name: str
    file_id: str
    service_name: str


class AssociationOut(BaseModel):
    container_name: str
    file_id: str
    service_name: str
    filename: str

# ---------------------------------------------------------------------------
# Background workers
# ---------------------------------------------------------------------------

def _do_scan():
    """Blocking scan worker - the caller must have claimed the 'scanning'
    flag via api_state.try_begin('scanning') before scheduling this."""
    try:
        _scan_work()
    finally:
        api_state.end("scanning")


def _scheduled_scan():
    """Entry point for the APScheduler job - skips if a scan/update is busy."""
    if not api_state.try_begin("scanning"):
        logger.info("Skipping scheduled scan - a scan or update is already running.")
        return
    _do_scan()


def _check_container(c: ContainerInfo):
    """Check one container against its registry, filling in its scan fields."""
    if c.tag.startswith("sha256:"):
        # Digest-pinned container - there is no tag to compare against.
        c.latest_tag, c.update_status, c.error_message, c.digest_verified = None, "unknown", None, False
        return
    c.latest_tag, c.update_status, c.error_message, c.digest_verified = registry_svc.check_image(
        c.repository, c.tag, c.local_digest
    )


def _scan_work():
    logger.info("[API] Scan started.")
    api_state.progress.clear()
    api_state.progress.append("🔍 Discovering containers...")

    containers = docker_svc.get_all_containers()
    api_state.progress.append(f"📦 Found {len(containers)} containers. Checking registries...")

    done = 0
    if containers:
        with ThreadPoolExecutor(max_workers=min(8, len(containers))) as pool:
            futures = {pool.submit(_check_container, c): c for c in containers}
            for fut in as_completed(futures):
                c = futures[fut]
                done += 1
                try:
                    fut.result()
                    api_state.progress.append(
                        f"  [{done}/{len(containers)}] {c.name}: {c.update_status.replace('_', ' ')}"
                    )
                except Exception as exc:
                    c.update_status = "error"
                    c.error_message = f"Check failed: {exc}"[:300]
                    c.digest_verified = False
                    api_state.progress.append(
                        f"  [{done}/{len(containers)}] {c.name}: check failed ({exc})"
                    )

    api_state.containers = containers
    api_state.last_scan = datetime.now(timezone.utc).isoformat()
    outdated_infos = [c for c in containers if c.update_status == "update_available"]
    api_state.progress.append(
        f"✅ Scan complete - {len(containers)} containers, {len(outdated_infos)} update(s) available."
    )
    logger.info("[API] Scan complete: %d containers, %d updates.", len(containers), len(outdated_infos))
    _save_scan_results()
    _maybe_notify(outdated_infos)


# Updates already announced by email, as "name:latest_tag" keys.
# Persisted to disk (alongside compose state) so a backend restart does not
# re-announce updates that were already emailed.
_NOTIFIED_FILE: Path = config.COMPOSE_DIR / "notified_updates.json"


def _load_notified() -> set[str]:
    try:
        return set(json.loads(_NOTIFIED_FILE.read_text(encoding="utf-8")))
    except FileNotFoundError:
        return set()
    except Exception as exc:  # corrupt/unreadable - start clean rather than crash
        logger.warning("Could not load notified-updates state: %s", exc)
        return set()


def _save_notified(keys: set[str]) -> None:
    try:
        _NOTIFIED_FILE.write_text(json.dumps(sorted(keys), indent=2), encoding="utf-8")
    except Exception as exc:
        logger.warning("Could not save notified-updates state: %s", exc)


_notified_updates: set[str] = _load_notified()


# ---------------------------------------------------------------------------
# Scan-result persistence + startup scan
# ---------------------------------------------------------------------------
# api_state is in-memory, so a restart (of the process, container, or host)
# loses every scan result and containers show as "unknown" until the next scan
# - which the interval scheduler only fires SCAN_INTERVAL_HOURS later. We (A)
# run a scan on startup and (B) persist the last results so the UI shows the
# last-known statuses immediately after a restart while the fresh scan runs.
_SCAN_FILE: Path = config.COMPOSE_DIR / "scan_results.json"


def _save_scan_results() -> None:
    """Persist scan-derived fields per container (keyed by container id, which is
    stable across restarts unless a container is recreated)."""
    try:
        data = {
            "last_scan": api_state.last_scan,
            "results": {
                c.id: {
                    "latest_tag": c.latest_tag,
                    "update_status": c.update_status,
                    "error_message": c.error_message,
                    "digest_verified": c.digest_verified,
                }
                for c in api_state.containers
            },
        }
        _SCAN_FILE.write_text(json.dumps(data), encoding="utf-8")
    except Exception as exc:
        logger.warning("Could not save scan results: %s", exc)


def _load_scan_results() -> dict:
    try:
        return json.loads(_SCAN_FILE.read_text(encoding="utf-8"))
    except FileNotFoundError:
        return {}
    except Exception as exc:
        logger.warning("Could not load scan results: %s", exc)
        return {}


def _restore_scan_state() -> None:
    """Fill api_state from a live discovery merged with persisted scan results,
    so the UI shows last-known statuses immediately (a fresh scan then refreshes
    them). Recreated containers (new id) simply stay 'unknown' until rescanned."""
    saved = _load_scan_results()
    results = saved.get("results", {})
    containers = docker_svc.get_all_containers()
    for c in containers:
        r = results.get(c.id)
        if r:
            c.latest_tag = r.get("latest_tag")
            c.update_status = r.get("update_status", "unknown")
            c.error_message = r.get("error_message")
            c.digest_verified = bool(r.get("digest_verified", False))
    api_state.containers = containers
    api_state.last_scan = saved.get("last_scan")


def run_startup_scan() -> None:
    """Called from the app lifespan: restore last-known statuses instantly, then
    kick off a fresh scan in the background so startup isn't blocked."""
    try:
        _restore_scan_state()
    except Exception as exc:
        logger.warning("Could not restore scan state on startup: %s", exc)
    threading.Thread(target=_scheduled_scan, name="startup-scan", daemon=True).start()


def _maybe_notify(outdated: list[ContainerInfo]):
    """Send an email when a scan finds updates not previously announced."""
    global _notified_updates
    current = {f"{c.name}:{c.latest_tag}" for c in outdated}
    new_updates = current - _notified_updates
    if not new_updates:
        if current != _notified_updates:
            _notified_updates = current  # prune entries that were updated/removed
            _save_notified(_notified_updates)
        return
    if not config.email_configured():
        return
    def _short_digest(d: Optional[str]) -> str:
        return d.replace("sha256:", "")[:12] if d else "-"

    payload = [
        {
            "container_name": c.name,
            "image": c.repository,
            "tag": c.tag,
            "digest": _short_digest(c.local_digest),
        }
        for c in outdated
    ]
    if email_svc.send_update_notification(payload):
        _notified_updates = current
        _save_notified(_notified_updates)


def _do_update(containers: list[ContainerInfo]):
    """Blocking update worker - the caller must have claimed the 'updating'
    flag via api_state.try_begin('updating') before scheduling this."""
    try:
        api_state.progress.clear()

        def cb(name: str, msg: str):
            api_state.progress.append(f"[{name}] {msg}")

        update_svc.update_multiple(containers, progress_cb=cb)
        # Drop stale registry cache entries so the follow-up scan reflects
        # the freshly pulled images instead of pre-update results.
        for c in containers:
            registry_svc.invalidate_cache(c.repository)
    finally:
        api_state.end("updating")

    if api_state.try_begin("scanning"):
        _do_scan()


# ---------------------------------------------------------------------------
# Router
# ---------------------------------------------------------------------------

router = APIRouter(prefix="/api", tags=["DockRadar API"])

MAX_COMPOSE_FILE_SIZE = 1024 * 1024  # 1 MiB


# ── GET /api/health ──────────────────────────────────────────────────────────

@router.get("/health", summary="Health check")
def health():
    """Returns Docker connectivity status and scheduler info."""
    return {
        "status": "ok",
        "version": __version__,
        "docker_connected": docker_svc.is_connected(),
        # False when no `docker compose` CLI is callable (e.g. a container image
        # without the plugin) - the UI uses this to explain why compose updates
        # are unavailable instead of failing on click.
        "compose_cli": compose_svc.compose_cli_available(),
        "scheduler_running": scheduler_svc.is_running(),
        "next_scan": scheduler_svc.get_next_run(),
        "last_scan": api_state.last_scan,
        "scan_interval_hours": config.SCAN_INTERVAL_HOURS,
        "email_configured": config.email_configured(),
        "smtp_host": config.SMTP_HOST,
        "smtp_port": config.SMTP_PORT,
        "email_from": config.EMAIL_FROM,
        "email_to": config.EMAIL_TO,
        "smtp_auth": bool(config.SMTP_USER and config.SMTP_PASSWORD),
        "smtp_use_ssl": config.SMTP_USE_SSL,
        "smtp_starttls": config.SMTP_STARTTLS,
    }


# ── POST /api/email/test ─────────────────────────────────────────────────────

@router.post("/email/test", summary="Send a test notification email")
def send_test_email():
    """Send a test email to EMAIL_TO and return the result (or the SMTP error)."""
    ok, message = email_svc.send_test()
    return {"success": ok, "message": message}


# ── GET/PUT /api/settings ────────────────────────────────────────────────────

class SettingsIn(BaseModel):
    # Only the settings being changed; secrets are left out to keep them.
    values: dict[str, object] = {}
    # Settings to stop overriding, so they follow the env file / default again.
    reset: list[str] = []


@router.get("/settings", summary="Current settings")
def get_settings():
    """Every setting with its current value, default and source
    (saved / env / default). Secret values are never returned."""
    return get_settings_store().view()


@router.put("/settings", summary="Save settings")
def put_settings(body: SettingsIn):
    """Validate and save settings, then apply them without a restart."""
    try:
        changed = get_settings_store().update(body.values, body.reset)
    except SettingsValidationError as exc:
        raise HTTPException(status_code=422, detail={"errors": exc.errors})
    except OSError as exc:
        logger.error("Could not save settings: %s", exc)
        raise HTTPException(status_code=500, detail=f"Could not save settings: {exc}")

    if "SCAN_INTERVAL_HOURS" in changed and scheduler_svc.is_running():
        scheduler_svc.update_interval(config.SCAN_INTERVAL_HOURS)
    if "REGISTRY_CACHE_TTL" in changed:
        registry_svc.set_cache_ttl(config.REGISTRY_CACHE_TTL)
    if "HIDDEN_REPOSITORY" in changed and not (api_state.scanning or api_state.updating):
        # Rediscover on the next list so hidden containers drop out and
        # un-hidden ones come back (with their last saved scan result).
        api_state.containers = []

    return {"changed": sorted(changed), **get_settings_store().view()}


# ── /api/registries ──────────────────────────────────────────────────────────

class RegistryCredentialIn(BaseModel):
    username: str
    # Blank keeps the saved password / token.
    password: Optional[str] = None


class RegistryTestIn(BaseModel):
    host: str
    username: Optional[str] = None
    # Blank uses the saved password / token for the host.
    password: Optional[str] = None
    # Optional image to check read access to, e.g. ghcr.io/owner/app.
    image: Optional[str] = None


def _registries_view() -> dict:
    return {"registries": get_credential_store().list()}


@router.get("/registries", summary="Saved registry credentials")
def list_registries():
    """Registries with saved credentials (host and username - never the password)."""
    return _registries_view()


@router.put("/registries/{host:path}", summary="Add or change registry credentials")
def put_registry(host: str, body: RegistryCredentialIn):
    """Save credentials for a registry. A blank password keeps the saved one."""
    try:
        saved_host = get_credential_store().upsert(host, body.username, body.password)
    except RegistryCredentialError as exc:
        raise HTTPException(status_code=422, detail={"errors": exc.errors})
    except OSError as exc:
        logger.error("Could not save registry credentials: %s", exc)
        raise HTTPException(status_code=500, detail=f"Could not save registry credentials: {exc}")
    # The normalized host (e.g. index.docker.io → docker.io), so the UI can
    # rescan that registry's images.
    return {"host": saved_host, **_registries_view()}


@router.delete("/registries/{host:path}", summary="Remove registry credentials")
def delete_registry(host: str):
    try:
        removed = get_credential_store().delete(host)
    except OSError as exc:
        logger.error("Could not save registry credentials: %s", exc)
        raise HTTPException(status_code=500, detail=f"Could not save registry credentials: {exc}")
    if not removed:
        raise HTTPException(status_code=404, detail=f"No credentials saved for {normalize_host(host)}")
    return _registries_view()


@router.post("/registries/test", summary="Test registry credentials")
def test_registry(body: RegistryTestIn):
    """Try to sign in with the given (or saved) credentials and, when an image
    is given, read its tags. Nothing is saved."""
    store = get_credential_store()
    username, password = (body.username or "").strip(), body.password or ""
    saved = store.get(body.host)
    if not password and saved:
        password = saved[1]
        username = username or saved[0]
    try:
        store.validate(body.host, username, password, need_password=True)
    except RegistryCredentialError as exc:
        raise HTTPException(status_code=422, detail={"errors": exc.errors})
    ok, message = registry_svc.test_credentials(body.host, username, password, body.image)
    return {"success": ok, "message": message}


# ── GET /api/containers ──────────────────────────────────────────────────────

@router.get("/containers", response_model=list[ContainerOut], summary="List all containers")
def list_containers():
    """
    Return all known containers with their current scan results.
    If api_state is empty (e.g. just after a restart), discover live and merge
    the last persisted scan results so statuses aren't all "unknown".
    """
    if not api_state.containers:
        _restore_scan_state()
    return [ContainerOut.from_info(c) for c in api_state.containers]


# ── GET /api/containers/{name} ───────────────────────────────────────────────

@router.get("/containers/{name}", response_model=ContainerOut, summary="Get a single container")
def get_container(name: str):
    """Return details for a single container by name."""
    # Try cached state first
    for c in api_state.containers:
        if c.name == name:
            return ContainerOut.from_info(c)

    # Fall back to live Docker query
    containers = docker_svc.get_all_containers()
    for c in containers:
        if c.name == name:
            return ContainerOut.from_info(c)

    raise HTTPException(status_code=404, detail=f"Container '{name}' not found.")


# ── GET /api/containers/{name}/details ───────────────────────────────────────

@router.get("/containers/{name}/details", summary="Container configuration details")
def container_details(name: str):
    """
    Return the captured configuration for a container (ports, mounts, network,
    labels, …) as used by the recreate-on-update flow.

    Environment variables are returned as key names only - their values may
    contain secrets and are deliberately never exposed over the API.
    """
    container = next((c for c in api_state.containers if c.name == name), None)
    if container is None:
        live = docker_svc.get_all_containers()
        container = next((c for c in live if c.name == name), None)
    if container is None:
        raise HTTPException(status_code=404, detail=f"Container '{name}' not found.")

    cfg = container.raw_config or {}
    env = cfg.get("environment") or []
    env_keys = sorted(e.split("=", 1)[0] for e in env if isinstance(e, str))

    assoc = compose_svc.get_association(name)
    compose_info = None
    if assoc:
        cf = compose_svc.get_file(assoc[0])
        compose_info = {
            "filename": cf.filename if cf else "unknown",
            "service_name": assoc[1],
        }

    return {
        "name": container.name,
        "short_id": container.short_id,
        "image": container.image_name,
        "status": container.status,
        "repository": container.repository,
        "tag": container.tag,
        "latest_tag": container.latest_tag,
        "update_status": container.update_status,
        "local_digest": container.local_digest,
        "ports": cfg.get("ports") or {},
        "volumes": cfg.get("volumes") or [],
        "environment_keys": env_keys,
        "restart_policy": cfg.get("restart_policy") or {},
        "network_mode": cfg.get("network_mode"),
        "networks": cfg.get("networks") or [],
        "labels": cfg.get("labels") or {},
        "command": cfg.get("command"),
        "entrypoint": cfg.get("entrypoint"),
        "hostname": cfg.get("hostname"),
        "user": cfg.get("user"),
        "working_dir": cfg.get("working_dir"),
        "compose": compose_info,
    }


# ── POST /api/scan ───────────────────────────────────────────────────────────

@router.post("/scan", summary="Trigger a full scan")
def trigger_scan(background_tasks: BackgroundTasks):
    """
    Start a background scan of all containers against their registries.
    Returns immediately - poll GET /api/scan/status for progress.
    """
    if not api_state.try_begin("scanning"):
        raise HTTPException(status_code=409, detail="A scan or update is already in progress.")

    background_tasks.add_task(_do_scan)
    return {"message": "Scan started.", "poll": "/api/scan/status"}


# ── POST /api/containers/{name}/scan ─────────────────────────────────────────

@router.post("/containers/{name}/scan", response_model=ContainerOut, summary="Scan a single container")
def scan_container(name: str):
    """
    Check one container against its registry right away, skipping the cached
    result (e.g. after adding registry credentials). Blocks until done and
    returns the container with its new status.
    """
    if api_state.scanning or api_state.updating:
        raise HTTPException(status_code=409, detail="A scan or update is already in progress.")
    if not api_state.containers:
        _restore_scan_state()

    container = next((c for c in api_state.containers if c.name == name), None)
    if container is None:
        live = next((c for c in docker_svc.get_all_containers() if c.name == name), None)
        if live is None:
            raise HTTPException(status_code=404, detail=f"Container '{name}' not found.")
        api_state.containers.append(live)
        container = live

    registry_svc.invalidate_cache(container.repository)
    try:
        _check_container(container)
    except Exception as exc:
        container.latest_tag, container.update_status = "unknown", "error"
        container.error_message = f"Check failed: {exc}"[:300]
        container.digest_verified = False
    logger.info("[API] Scanned %s: %s", name, container.update_status)

    _save_scan_results()
    _maybe_notify([c for c in api_state.containers if c.update_status == "update_available"])
    return ContainerOut.from_info(container)


# ── GET /api/scan/status ─────────────────────────────────────────────────────

@router.get("/scan/status", response_model=ScanStatusOut, summary="Scan / update status")
def scan_status():
    """Return current scanning/updating state and the last 50 progress messages."""
    outdated = sum(1 for c in api_state.containers if c.update_status == "update_available")
    return ScanStatusOut(
        scanning=api_state.scanning,
        updating=api_state.updating,
        container_count=len(api_state.containers),
        outdated_count=outdated,
        progress=api_state.progress[-50:],
        next_scan=scheduler_svc.get_next_run(),
        last_scan=api_state.last_scan,
    )


# ── POST /api/containers/{name}/update ──────────────────────────────────────

@router.post(
    "/containers/{name}/update",
    response_model=UpdateResultOut,
    summary="Update a single container",
)
def update_container(name: str):
    """
    Synchronously pull + recreate a single container.
    Blocks until the update is complete and returns the result.
    """
    if not api_state.try_begin("updating"):
        raise HTTPException(status_code=409, detail="A scan or update is already running.")

    try:
        # Find in cache or live
        container: Optional[ContainerInfo] = None
        for c in api_state.containers:
            if c.name == name:
                container = c
                break

        if container is None:
            live = docker_svc.get_all_containers()
            for c in live:
                if c.name == name:
                    container = c
                    break

        if container is None:
            raise HTTPException(status_code=404, detail=f"Container '{name}' not found.")

        # Check registry for latest tag if not already done
        if not container.latest_tag or container.latest_tag == "unknown":
            latest_tag, update_status, error_message, verified = registry_svc.check_image(container.repository, container.tag, container.local_digest)
            container.latest_tag    = latest_tag
            container.update_status = update_status
            container.error_message = error_message
            container.digest_verified = verified

        messages: list[str] = []

        def progress(msg: str):
            messages.append(msg)
            logger.info("[API] [%s] %s", name, msg)

        result = update_svc.update_container(container, progress_cb=progress)
        if result.success:
            registry_svc.invalidate_cache(container.repository)
    finally:
        api_state.end("updating")

    return UpdateResultOut(
        container=result.container_name,
        success=result.success,
        steps=[{"step": s, "success": ok} for s, ok in result.steps],
        error=result.error,
    )


# ── POST /api/update/selected ────────────────────────────────────────────────

@router.post("/update/selected", summary="Update containers by name list")
def update_selected(body: UpdateRequest, background_tasks: BackgroundTasks):
    """
    Start a background update for the given container names.
    Returns immediately - poll GET /api/scan/status for progress.
    """
    if not api_state.try_begin("updating"):
        raise HTTPException(status_code=409, detail="A scan or update is already running.")

    try:
        name_set = set(body.names)
        targets = [c for c in api_state.containers if c.name in name_set]

        missing = name_set - {c.name for c in targets}
        if missing:
            raise HTTPException(
                status_code=404,
                detail=f"Containers not found in last scan: {sorted(missing)}. Run /api/scan first.",
            )

        if not targets:
            raise HTTPException(status_code=400, detail="No valid containers specified.")
    except HTTPException:
        api_state.end("updating")
        raise

    background_tasks.add_task(_do_update, targets)
    return {
        "message": f"Update started for {len(targets)} container(s).",
        "containers": [c.name for c in targets],
        "poll": "/api/scan/status",
    }


# ── POST /api/update/all ─────────────────────────────────────────────────────

@router.post("/update/all", summary="Update all outdated containers")
def update_all_outdated(background_tasks: BackgroundTasks):
    """
    Start a background update for every container with update_status == 'update_available'.
    Run /api/scan first to populate the list.
    """
    if not api_state.try_begin("updating"):
        raise HTTPException(status_code=409, detail="A scan or update is already running.")

    targets = [c for c in api_state.containers if c.update_status == "update_available"]

    if not targets:
        api_state.end("updating")
        return {"message": "No outdated containers found. Run /api/scan first.", "containers": []}

    background_tasks.add_task(_do_update, targets)
    return {
        "message": f"Update started for {len(targets)} outdated container(s).",
        "containers": [c.name for c in targets],
        "poll": "/api/scan/status",
    }


# ── DELETE /api/containers/{name} ────────────────────────────────────────────

@router.delete("/containers/{name}", summary="Stop and remove a container")
def delete_container(name: str):
    """
    Stop and remove a container. Does NOT pull or recreate it.
    Use the update endpoints to upgrade a container instead.
    """
    # Check it exists
    status = docker_svc.get_container_status(name)
    if status is None:
        raise HTTPException(status_code=404, detail=f"Container '{name}' not found.")

    stopped = docker_svc.stop_container(name)
    removed = docker_svc.remove_container(name)

    # Remove from cache
    api_state.containers = [c for c in api_state.containers if c.name != name]

    return {
        "container": name,
        "stopped": stopped,
        "removed": removed,
        "success": stopped and removed,
    }


# ── POST /api/compose ────────────────────────────────────────────────────────

@router.post("/compose", summary="Upload a docker-compose file")
async def upload_compose_file(file: UploadFile = File(...)):
    """
    Upload and store a docker-compose YAML file.
    The file is validated and saved to disk. Existing files with the same
    name are overwritten.
    """
    if not file.filename or not file.filename.endswith((".yml", ".yaml")):
        raise HTTPException(status_code=400, detail="Only .yml / .yaml files are accepted.")

    raw = await file.read()
    if len(raw) > MAX_COMPOSE_FILE_SIZE:
        raise HTTPException(status_code=413, detail="Compose file too large (max 1 MiB).")
    try:
        content = raw.decode("utf-8")
    except UnicodeDecodeError:
        raise HTTPException(status_code=400, detail="Compose file must be UTF-8 encoded text.")

    try:
        cf = compose_svc.save_file(file.filename, content)
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc))

    return {"message": "Compose file saved.", "compose_file": cf.to_dict()}


# ── GET /api/compose ─────────────────────────────────────────────────────────

@router.get("/compose", summary="List stored compose files")
def list_compose_files():
    """Return all stored compose files and their service names."""
    return compose_svc.list_files()


# ── DELETE /api/compose/{file_id} ────────────────────────────────────────────

@router.delete("/compose/{file_id}", summary="Delete a stored compose file")
def delete_compose_file(file_id: str):
    """Delete a stored compose file and remove all its container associations."""
    ok = compose_svc.delete_file(file_id)
    if not ok:
        raise HTTPException(status_code=404, detail=f"Compose file '{file_id}' not found.")
    return {"message": f"Compose file '{file_id}' deleted."}




# ── GET /api/compose/{file_id}/content ───────────────────────────────────────

@router.get("/compose/{file_id}/content", summary="Get raw content of a compose file")
def get_compose_file_content(file_id: str):
    """Return the raw YAML text of a stored compose file for editing."""
    content = compose_svc.get_file_content(file_id)
    if content is None:
        raise HTTPException(status_code=404, detail=f"Compose file '{file_id}' not found.")
    cf = compose_svc.get_file(file_id)
    return {"file_id": file_id, "filename": cf.filename, "content": content}


# ── PUT /api/compose/{file_id} ───────────────────────────────────────────────

class UpdateComposeBody(BaseModel):
    content: str

@router.put("/compose/{file_id}", summary="Update content of a stored compose file")
def update_compose_file(file_id: str, body: UpdateComposeBody):
    """Overwrite the YAML content of an existing compose file."""
    try:
        cf = compose_svc.update_file(file_id, body.content)
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc))
    return {"message": "Compose file updated.", "compose_file": cf.to_dict()}


# ── GET /api/compose/{file_id}/download ──────────────────────────────────────

from fastapi.responses import PlainTextResponse

@router.get("/compose/{file_id}/download", summary="Download a compose file")
def download_compose_file(file_id: str):
    """Return the raw YAML content as a downloadable file attachment."""
    content = compose_svc.get_file_content(file_id)
    if content is None:
        raise HTTPException(status_code=404, detail=f"Compose file '{file_id}' not found.")
    cf = compose_svc.get_file(file_id)
    return PlainTextResponse(
        content=content,
        media_type="text/yaml",
        headers={"Content-Disposition": f'attachment; filename="{cf.filename}"'},
    )

# ── GET /api/compose/associations ────────────────────────────────────────────

@router.get("/compose/associations", summary="List all container-service associations")
def list_associations():
    """Return all container → compose service mappings."""
    raw = compose_svc.all_associations()
    result = []
    for container_name, assoc in raw.items():
        cf = compose_svc.get_file(assoc["file_id"])
        result.append({
            "container_name": container_name,
            "file_id":        assoc["file_id"],
            "service_name":   assoc["service_name"],
            "filename":       cf.filename if cf else "unknown",
        })
    return result


# ── POST /api/compose/associate ──────────────────────────────────────────────

@router.post("/compose/associate", summary="Associate a container with a compose service")
def associate_container(body: AssociateRequest):
    """
    Link a container name to a service inside a stored compose file.
    This tells DockRadar to use `docker compose` for updates on this container.
    """
    ok = compose_svc.associate(body.container_name, body.file_id, body.service_name)
    if not ok:
        raise HTTPException(
            status_code=404,
            detail=f"File '{body.file_id}' or service '{body.service_name}' not found.",
        )
    return {
        "message": f"Associated '{body.container_name}' with {body.file_id}/{body.service_name}."
    }


# ── DELETE /api/compose/associate/{name} ─────────────────────────────────────

@router.delete("/compose/associate/{name}", summary="Remove a container's compose association")
def disassociate_container(name: str):
    """Remove the compose service link for a container."""
    compose_svc.disassociate(name)
    return {"message": f"Association removed for '{name}'."}



# ── GET /api/containers/{name}/compose-diff ──────────────────────────────────

@router.get("/containers/{name}/compose-diff", summary="Preview compose file changes before update")
def compose_diff(name: str):
    """
    Returns the current compose file content alongside a proposed version with
    the image tag updated to the latest available. The frontend uses this to
    show the user exactly what will change before they confirm the update.
    """
    # Find container in cache
    container = next((c for c in api_state.containers if c.name == name), None)
    if container is None:
        raise HTTPException(status_code=404, detail=f"Container '{name}' not found. Run a scan first.")

    labels = compose_labels(container)
    target = compose_svc.resolve_target(name, labels)
    if target is None:
        raise HTTPException(
            status_code=400,
            detail=f"No compose project found for '{name}' (no readable compose file, no association).",
        )

    service_name = target["service"]
    mode = target["mode"]

    if mode == "stored":
        # Uploaded copy - editable: the UI may hand-edit and save it before update.
        cf = compose_svc.get_file(target["file_id"])
        current_content = cf.content
        filename = cf.filename
        file_id = cf.file_id
        editable = True
        current_image = cf.service_image(service_name) or container.image_name
    else:
        # Label mode - read the container's real compose file (read-only preview).
        from pathlib import Path as _Path
        path = _Path(labels["config_files"][0])
        try:
            current_content = path.read_text(encoding="utf-8")
        except Exception as exc:
            raise HTTPException(status_code=500, detail=f"Could not read compose file {path}: {exc}")
        filename = path.name
        file_id = None
        editable = False
        try:
            import yaml as _yaml
            parsed = _yaml.safe_load(current_content) or {}
            current_image = (parsed.get("services", {}).get(service_name, {}) or {}).get("image") or container.image_name
        except Exception:
            current_image = container.image_name

    # Determine the latest image string
    latest_tag    = container.latest_tag or container.tag
    latest_image  = f"{container.repository}:{latest_tag}"

    # Build the proposed content by rewriting only this service's image line
    # (comment/format-preserving). Stored mode saves it via the dialog; label
    # mode applies it to the real file (with a backup) on confirm.
    has_change = bool(current_image and current_image != latest_image)
    proposed_content = current_content
    if has_change:
        proposed_content, _ = ComposeService._set_service_image(current_content, service_name, latest_image)

    return {
        "container_name":    name,
        "service_name":      service_name,
        "mode":              mode,          # "labels" | "stored"
        "editable":          editable,      # can the UI hand-edit the file?
        # Confirming will rewrite the compose file's image tag (both modes).
        "will_update_file":  has_change,
        "project":           target.get("label"),
        "filename":          filename,
        "file_id":           file_id,       # null in label mode
        "current_image":     current_image,
        "latest_image":      latest_image,
        "has_change":        has_change,
        "current_content":   current_content,
        "proposed_content":  proposed_content,
        "update_status":     container.update_status,
    }

# ── POST /api/containers/{name}/compose-update ───────────────────────────────

@router.post(
    "/containers/{name}/compose-update",
    summary="Update a container via docker compose",
)
def compose_update_container(name: str, background_tasks: BackgroundTasks):
    """
    Run `docker compose pull <service>` + `docker compose up -d <service>`
    for the compose service associated with this container.
    Returns immediately and runs in the background.
    Poll GET /api/scan/status for progress.
    """
    if not api_state.try_begin("updating"):
        raise HTTPException(status_code=409, detail="A scan or update is already running.")

    # Prefer the container's own compose project (labels); fall back to a stored
    # association. Reject only when neither is available.
    container = next((c for c in api_state.containers if c.name == name), None)
    labels = compose_labels(container) if container else None
    if compose_svc.resolve_target(name, labels) is None:
        api_state.end("updating")
        raise HTTPException(
            status_code=400,
            detail=(
                f"No compose project found for '{name}'. Associate a compose file "
                "(/api/compose/associate), or ensure its compose file is readable "
                "by DockRadar."
            ),
        )

    # Target image to move a pinned tag to (label mode rewrites the file to it).
    target_image = None
    if container and container.latest_tag and container.latest_tag != container.tag:
        target_image = f"{container.repository}:{container.latest_tag}"

    def _run():
        try:
            api_state.progress.clear()

            def cb(msg: str):
                api_state.progress.append(f"[{name}] {msg}")
                logger.info("[API] [%s] %s", name, msg)

            success, message = compose_svc.update_via_compose(
                name, progress_cb=cb, labels=labels, target_image=target_image
            )

            if success:
                api_state.progress.append(f"[{name}] \u2713 Compose update complete.")
                # Invalidate the registry cache for this container so the
                # post-update re-scan fetches fresh digest/tag data instead of
                # returning the stale "update_available" result from before.
                container = next((c for c in api_state.containers if c.name == name), None)
                if container:
                    registry_svc.invalidate_cache(container.repository)
            else:
                api_state.progress.append(f"[{name}] \u2717 Compose update failed: {message}")
        finally:
            api_state.end("updating")

        # Re-scan so the UI reflects the new state
        if api_state.try_begin("scanning"):
            _do_scan()

    background_tasks.add_task(_run)
    return {
        "message": f"Compose update started for '{name}'.",
        "poll": "/api/scan/status",
    }
