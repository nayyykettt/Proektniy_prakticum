-- Provider review evidence; historical aggregate counts are not decisions.
ALTER TABLE merge_requests ADD COLUMN reviews_complete INTEGER NOT NULL DEFAULT 0;
ALTER TABLE merge_requests ADD COLUMN head_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE merge_requests ADD COLUMN provider_bot INTEGER NOT NULL DEFAULT 0;
ALTER TABLE merge_requests ADD COLUMN provider_author_id INTEGER NOT NULL DEFAULT 0;
CREATE TABLE mr_review_events (
    project_id INTEGER NOT NULL,
    iid INTEGER NOT NULL,
    event_key TEXT NOT NULL,
    author_id INTEGER NOT NULL REFERENCES authors(id),
    provider_actor_id INTEGER NOT NULL DEFAULT 0,
    kind TEXT NOT NULL,
    revision TEXT NOT NULL DEFAULT '',
    paths TEXT NOT NULL DEFAULT '[]',
    at INTEGER NOT NULL,
    PRIMARY KEY(project_id,iid,event_key),
    FOREIGN KEY(project_id,iid) REFERENCES merge_requests(project_id,iid) ON DELETE CASCADE
);
CREATE INDEX idx_mr_review_events_author ON mr_review_events(author_id);
