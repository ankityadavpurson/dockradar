-- Webhooks other apps and CI pipelines call to update the containers
-- running one image. Only the sha256 of each token is stored.
-- tag '' matches every tag of the image.
CREATE TABLE webhooks (
    id                 TEXT PRIMARY KEY,
    name               TEXT NOT NULL UNIQUE,
    image              TEXT NOT NULL,              -- canonical repository, e.g. docker.io/library/nginx
    tag                TEXT NOT NULL DEFAULT '',
    token_hash         TEXT NOT NULL UNIQUE,
    created_at         TEXT NOT NULL,
    last_triggered_at  TEXT,                       -- RFC 3339, NULL if never triggered
    last_result        TEXT NOT NULL DEFAULT ''
);
