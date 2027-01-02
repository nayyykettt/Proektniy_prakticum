CREATE TABLE pull_cache (
 project_id INTEGER REFERENCES projects(id) ON DELETE CASCADE,
 iid INTEGER NOT NULL,
 created INTEGER NOT NULL,
 snapshot TEXT NOT NULL,
 PRIMARY KEY(project_id,iid)
);
CREATE INDEX pull_fifo ON pull_cache(project_id,created,iid);
CREATE TABLE pull_settings (
 project_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 config TEXT, cache TEXT
);
CREATE TABLE pull_assignments (
 id INTEGER PRIMARY KEY,
 project_id INTEGER NOT NULL,
 iid INTEGER NOT NULL,
 entry TEXT NOT NULL,
 FOREIGN KEY(project_id,iid) REFERENCES pull_cache(project_id,iid) ON DELETE CASCADE
);
CREATE INDEX pull_audit ON pull_assignments(project_id,iid,id);
