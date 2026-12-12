ALTER TABLE accepted_tasks ADD COLUMN issue_iid INTEGER;
CREATE UNIQUE INDEX idx_accepted_issue ON accepted_tasks(project_id, issue_iid) WHERE issue_iid IS NOT NULL;
