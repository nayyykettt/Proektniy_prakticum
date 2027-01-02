-- Имя может принадлежать нескольким людям. Уникальны только логины и адреса.
CREATE TABLE aliases_new (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    value TEXT NOT NULL,
    author_id INTEGER NOT NULL REFERENCES authors(id) ON DELETE CASCADE,
    PRIMARY KEY (project_id, kind, value, author_id)
);
INSERT INTO aliases_new SELECT project_id, kind, value, author_id FROM author_aliases;
DROP TABLE author_aliases;
ALTER TABLE aliases_new RENAME TO author_aliases;
CREATE UNIQUE INDEX idx_author_identity ON author_aliases(project_id, kind, value) WHERE kind <> 'name';
