ALTER TABLE projects ADD COLUMN delivery_tracking_at INTEGER NOT NULL DEFAULT 0;
UPDATE projects SET delivery_tracking_at = unixepoch();

CREATE TABLE accepted_tasks (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    card_id INTEGER NOT NULL,
    author_id INTEGER REFERENCES authors(id) ON DELETE SET NULL,
    title TEXT NOT NULL,
    task_type TEXT NOT NULL,
    task_size TEXT NOT NULL,
    started_at INTEGER,
    accepted_at INTEGER NOT NULL,
    effort_verified_at INTEGER,
    PRIMARY KEY (project_id, card_id)
);

INSERT INTO accepted_tasks (project_id, card_id, author_id, title, task_type, task_size, accepted_at)
SELECT project_id, card_id, author_id, title, '', '', closed_at FROM board_awards;

CREATE TABLE task_work (
    project_id INTEGER NOT NULL,
    card_id INTEGER NOT NULL,
    author_id INTEGER NOT NULL REFERENCES authors(id) ON DELETE CASCADE,
    started_at INTEGER NOT NULL,
    ended_at INTEGER NOT NULL CHECK (ended_at > started_at),
    PRIMARY KEY (project_id, card_id, author_id, started_at, ended_at),
    FOREIGN KEY (project_id, card_id) REFERENCES accepted_tasks(project_id, card_id) ON DELETE CASCADE
);

CREATE TABLE delivery_reviews (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    ref TEXT NOT NULL,
    author_id INTEGER REFERENCES authors(id) ON DELETE SET NULL,
    ready_at INTEGER NOT NULL,
    reviewed_at INTEGER,
    reviewer_id INTEGER REFERENCES authors(id) ON DELETE SET NULL,
    PRIMARY KEY (project_id, ref)
);

CREATE TABLE released_changes (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    ref TEXT NOT NULL,
    author_id INTEGER REFERENCES authors(id) ON DELETE SET NULL,
    released_at INTEGER NOT NULL,
    incident_at INTEGER,
    incident_kind TEXT NOT NULL,
    PRIMARY KEY (project_id, ref)
);
