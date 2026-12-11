-- Compose stacks: an uploaded compose file runs as a project on a host,
-- optionally from a real project folder, and containers are matched to its
-- services automatically.
ALTER TABLE compose_files ADD COLUMN project     TEXT NOT NULL DEFAULT '';  -- compose project name ('' = not set)
ALTER TABLE compose_files ADD COLUMN host_id     TEXT NOT NULL DEFAULT '';  -- host the stack runs on ('' = any)
ALTER TABLE compose_files ADD COLUMN project_dir TEXT NOT NULL DEFAULT '';  -- project folder on that host ('' = none)

-- 'link' pins a container to a service (manual override);
-- 'exclude' stops a container being matched automatically.
ALTER TABLE compose_associations ADD COLUMN kind TEXT NOT NULL DEFAULT 'link';

-- Files a stack needs next to its compose file (.env, env_file targets,
-- configs), by path relative to the project folder. content is encrypted
-- ("enc:v2:...") because .env files usually hold secrets.
CREATE TABLE compose_stack_files (
    file_id     TEXT NOT NULL REFERENCES compose_files(file_id) ON DELETE CASCADE,
    path        TEXT NOT NULL,
    content     TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    PRIMARY KEY (file_id, path)
);
