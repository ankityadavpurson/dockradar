-- Containers DockRadar updates by itself after a scan finds a new image.
-- mode is 'pull' (pull + recreate) or 'compose' (docker compose pull + up).
CREATE TABLE auto_updates (
    host_id         TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    container_name  TEXT NOT NULL,
    mode            TEXT NOT NULL,
    PRIMARY KEY (host_id, container_name)
);
