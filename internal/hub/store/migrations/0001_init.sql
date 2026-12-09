-- DockRadar hub schema, version 1.

-- Hub-wide key/value state: the hub's ed25519 signing key (encrypted),
-- the v13 import marker, etc.
CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- Settings saved from the UI. value is JSON (number, bool or string);
-- secret settings hold an "enc:v1:"/"enc:v2:" string.
CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- One row per Docker host (agent). The local in-process agent is a host too.
CREATE TABLE hosts (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    token_hash      TEXT NOT NULL DEFAULT '',   -- hex sha256 of the agent token; '' for the local agent
    agent_key_fp    TEXT NOT NULL DEFAULT '',   -- pinned agent public key fingerprint ('' until first connect)
    readonly        INTEGER NOT NULL DEFAULT 0,
    is_local        INTEGER NOT NULL DEFAULT 0,
    agent_version   TEXT NOT NULL DEFAULT '',
    docker_version  TEXT NOT NULL DEFAULT '',
    os_arch         TEXT NOT NULL DEFAULT '',
    compose_cli     INTEGER NOT NULL DEFAULT 0,
    last_seen       TEXT,                       -- RFC 3339, NULL if never connected
    created_at      TEXT NOT NULL
);

-- Last container snapshot reported by each agent.
CREATE TABLE containers (
    host_id          TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    container_id     TEXT NOT NULL,
    name             TEXT NOT NULL,
    image            TEXT NOT NULL,
    repository       TEXT NOT NULL,
    tag              TEXT NOT NULL,
    local_digest     TEXT NOT NULL DEFAULT '',
    state            TEXT NOT NULL,
    compose_project  TEXT NOT NULL DEFAULT '',
    compose_service  TEXT NOT NULL DEFAULT '',
    compose_workdir  TEXT NOT NULL DEFAULT '',
    compose_files    TEXT NOT NULL DEFAULT '',   -- JSON array of config file paths
    raw_json         TEXT NOT NULL DEFAULT '{}', -- details shown in the drawer
    updated_at       TEXT NOT NULL,
    PRIMARY KEY (host_id, container_id)
);
CREATE INDEX containers_by_name ON containers(name);

-- Registry check results, per image, shared by every host running it.
CREATE TABLE image_checks (
    repository       TEXT NOT NULL,
    tag              TEXT NOT NULL,
    local_digest     TEXT NOT NULL DEFAULT '',
    latest_tag       TEXT,
    status           TEXT NOT NULL,             -- up_to_date | update_available | error | unknown
    error            TEXT,
    digest_verified  INTEGER NOT NULL DEFAULT 0,
    checked_at       TEXT NOT NULL,
    PRIMARY KEY (repository, tag, local_digest)
);

-- Private registry credentials. password is "enc:v2:..." (or an unreadable
-- older value kept as stored).
CREATE TABLE registry_credentials (
    host      TEXT PRIMARY KEY,
    username  TEXT NOT NULL,
    password  TEXT NOT NULL DEFAULT ''
);

-- Compose files uploaded through the UI ("stored" mode).
CREATE TABLE compose_files (
    file_id     TEXT PRIMARY KEY,
    filename    TEXT NOT NULL,
    label       TEXT NOT NULL DEFAULT '',
    services    TEXT NOT NULL DEFAULT '[]',     -- JSON array of service names
    content     TEXT NOT NULL,
    created_at  TEXT NOT NULL
);

-- Container -> stored compose file links.
CREATE TABLE compose_associations (
    host_id         TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    container_name  TEXT NOT NULL,
    file_id         TEXT NOT NULL REFERENCES compose_files(file_id) ON DELETE CASCADE,
    service_name    TEXT NOT NULL,
    PRIMARY KEY (host_id, container_name)
);

-- Updates already emailed about, so each one is sent once.
CREATE TABLE notified_updates (
    host_id         TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    container_name  TEXT NOT NULL,
    latest_tag      TEXT NOT NULL,
    PRIMARY KEY (host_id, container_name, latest_tag)
);
