-- Номера из подписанных ссылок и проверок доступа не должны переходить к новым записям.
-- Store.migrate отключает внешние ключи на время перестройки таблиц.

CREATE TABLE projects_new (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_id            INTEGER REFERENCES users(id) ON DELETE CASCADE, -- NULL — проект создан до появления учётных записей
    name                TEXT    NOT NULL,
    repo_url            TEXT    NOT NULL,
    branch              TEXT    NOT NULL DEFAULT '',
    provider            TEXT    NOT NULL DEFAULT 'none',
    provider_url        TEXT    NOT NULL DEFAULT '',
    provider_project_id TEXT    NOT NULL DEFAULT '',
    token_enc           BLOB,
    last_synced_sha     TEXT    NOT NULL DEFAULT '',
    sync_status         TEXT    NOT NULL DEFAULT 'never',
    sync_error          TEXT    NOT NULL DEFAULT '',
    last_sync_at        INTEGER,
    created_at          INTEGER NOT NULL,
    scoring_policy      TEXT    NOT NULL DEFAULT '',
    board_payload       TEXT    NOT NULL DEFAULT '',
    board_revision      INTEGER NOT NULL DEFAULT 0,
    delivery_tracking_at INTEGER NOT NULL DEFAULT 0,
    UNIQUE (owner_id, name)
);
INSERT INTO projects_new SELECT * FROM projects;
DROP TABLE projects;
ALTER TABLE projects_new RENAME TO projects;
CREATE INDEX idx_projects_owner ON projects(owner_id);
CREATE UNIQUE INDEX idx_projects_unowned_name ON projects(name) WHERE owner_id IS NULL;

CREATE TABLE authors_new (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name       TEXT    NOT NULL,
    email      TEXT    NOT NULL DEFAULT '',
    login      TEXT    NOT NULL DEFAULT ''
);
INSERT INTO authors_new SELECT * FROM authors;
DROP TABLE authors;
ALTER TABLE authors_new RENAME TO authors;
CREATE INDEX idx_authors_project ON authors(project_id);

CREATE TABLE reports_new (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id   INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    team_id      INTEGER NOT NULL DEFAULT 0,
    from_ts      INTEGER NOT NULL,
    to_ts        INTEGER NOT NULL,
    generated_at INTEGER NOT NULL,
    trigger      TEXT    NOT NULL,
    payload      BLOB    NOT NULL
);
INSERT INTO reports_new SELECT * FROM reports;
DROP TABLE reports;
ALTER TABLE reports_new RENAME TO reports;
CREATE INDEX idx_reports_project ON reports(project_id, generated_at);
