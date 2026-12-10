CREATE TABLE board_awards (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    card_id    INTEGER NOT NULL,
    author_id  INTEGER NOT NULL REFERENCES authors(id) ON DELETE CASCADE,
    points     INTEGER NOT NULL CHECK (points > 0),
    title      TEXT NOT NULL,
    closed_at  INTEGER NOT NULL,
    PRIMARY KEY (project_id, card_id)
);

CREATE INDEX idx_board_awards_closed_at ON board_awards(project_id, closed_at);
