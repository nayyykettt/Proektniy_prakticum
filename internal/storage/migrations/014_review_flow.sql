-- Project-scoped aggregate. Version also guards against stale writers after lease expiry.
CREATE TABLE review_flow (
 project_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 version INTEGER NOT NULL DEFAULT 0,
 payload TEXT NOT NULL DEFAULT '{}',
 lease_until INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE review_hooks (
 project_id INTEGER REFERENCES projects(id) ON DELETE CASCADE,
 delivery TEXT NOT NULL, iid INTEGER NOT NULL, received INTEGER NOT NULL,
 processed INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(project_id,delivery)
);
CREATE INDEX pending_hooks ON review_hooks(project_id,processed);
CREATE TABLE review_bot (id INTEGER PRIMARY KEY, cursor INTEGER NOT NULL);

ALTER TABLE pull_settings ADD COLUMN generation INTEGER NOT NULL DEFAULT 1;
CREATE TRIGGER review_snapshot_changed AFTER UPDATE OF cache,config ON pull_settings
BEGIN
 UPDATE pull_settings SET generation=generation+1 WHERE project_id=NEW.project_id;
END;
CREATE TRIGGER review_assignment_changed AFTER INSERT ON pull_assignments
BEGIN
 UPDATE pull_settings SET generation=generation+1 WHERE project_id=NEW.project_id;
END;
